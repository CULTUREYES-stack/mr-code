//go:build windows

package tools

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// On Windows a command runs with a write-restricted token. Each folder it may
// change has an identity of its own, allowed in that folder's permissions; the
// command's token carries the identities of its folders and no others. Reading
// and the network stay as the owner's: Windows holds neither this way.

const (
	disableMaxPrivilege = 0x1
	writeRestricted     = 0x8
	fileDeleteChild     = 0x40

	// Deleting a child is left out, so a file kept from change stays.
	mayChange = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE | windows.FILE_GENERIC_EXECUTE | windows.DELETE
	anyChange = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA | windows.FILE_WRITE_ATTRIBUTES |
		fileDeleteChild | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER
)

var createRestrictedToken = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")

// windowsStores are the package caches under the home folder, as storeFolders.
var windowsStores = []string{"AppData/Local/go-build", "AppData/Local/pip/cache", "AppData/Local/Yarn/Cache", "AppData/Local/pnpm/store", ".nuget/packages", ".gradle/caches", ".m2/repository"}

// folderSID is the identity of one folder, the same every time.
func folderSID(dir string) (*windows.SID, error) {
	sum := sha256.Sum256([]byte(strings.ToLower(resolvedPath(dir))))
	part := func(i int) uint32 { return binary.LittleEndian.Uint32(sum[i*4:]) }
	return windows.StringToSid(fmt.Sprintf("S-1-5-21-%d-%d-%d-%d", part(0), part(1), part(2), part(3)))
}

func accessEntry(sid *windows.SID, mode windows.ACCESS_MODE, rights windows.ACCESS_MASK, inherit uint32) windows.EXPLICIT_ACCESS {
	return windows.EXPLICIT_ACCESS{AccessPermissions: rights, AccessMode: mode, Inheritance: inherit,
		Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_UNKNOWN, TrusteeValue: windows.TrusteeValueFromSID(sid)}}
}

// setAccess adds one entry for sid to what is at path, unless it is there.
// The first time in a large folder Windows writes it on every file.
func setAccess(path string, sid *windows.SID, mode windows.ACCESS_MODE, rights windows.ACCESS_MASK, inherit uint32) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if acl == nil {
		return errors.New("this disk keeps no permissions")
	}
	kind := uint8(windows.ACCESS_ALLOWED_ACE_TYPE)
	if mode == windows.DENY_ACCESS {
		kind = windows.ACCESS_DENIED_ACE_TYPE
	}
	for i := range uint32(acl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) == nil && ace.Header.AceType == kind && ace.Mask&rights == rights &&
			(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(sid) {
			return nil
		}
	}
	var pin runtime.Pinner
	defer pin.Unpin()
	pin.Pin(sid)
	merged, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{accessEntry(sid, mode, rights, inherit)}, acl)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, merged, nil)
}

// restrictedToken is this account's token, able to change only what one of the
// identities is allowed to.
func restrictedToken(folders []*windows.SID) (windows.Token, error) {
	var own windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_ADJUST_DEFAULT, &own); err != nil {
		return 0, err
	}
	defer own.Close()
	groups, err := own.GetTokenGroups()
	if err != nil {
		return 0, err
	}
	// The sign-in and Everyone keep pipes, the console and the empty device.
	var signIn *windows.SID
	for _, group := range groups.AllGroups() {
		if group.Attributes&windows.SE_GROUP_LOGON_ID == windows.SE_GROUP_LOGON_ID {
			signIn = group.Sid
		}
	}
	if signIn == nil {
		return 0, errors.New("no sign-in identity")
	}
	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		return 0, err
	}
	var pin runtime.Pinner
	defer pin.Unpin()
	var only []windows.SIDAndAttributes
	for _, sid := range append(slices.Clone(folders), signIn, everyone) {
		pin.Pin(sid)
		only = append(only, windows.SIDAndAttributes{Sid: sid})
	}
	var token windows.Token
	if ok, _, err := createRestrictedToken.Call(uintptr(own), disableMaxPrivilege|writeRestricted, 0, 0, 0, 0,
		uintptr(len(only)), uintptr(unsafe.Pointer(&only[0])), uintptr(unsafe.Pointer(&token))); ok == 0 {
		return 0, err
	}
	// What the command starts must open its own pipes and children.
	user, err := own.GetTokenUser()
	if err == nil {
		pin.Pin(user.User.Sid)
		var acl *windows.ACL
		if acl, err = windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{
			accessEntry(user.User.Sid, windows.GRANT_ACCESS, windows.GENERIC_ALL, windows.NO_INHERITANCE),
			accessEntry(signIn, windows.GRANT_ACCESS, windows.GENERIC_ALL, windows.NO_INHERITANCE),
		}, nil); err == nil {
			pin.Pin(acl)
			err = windows.SetTokenInformation(token, windows.TokenDefaultDacl, (*byte)(unsafe.Pointer(&acl)), uint32(unsafe.Sizeof(acl)))
		}
	}
	if err != nil {
		token.Close()
		return 0, err
	}
	return token, nil
}

// holds makes cmd run with the token of these folders.
func holds(cmd *exec.Cmd, folders []*windows.SID) error {
	token, err := restrictedToken(folders)
	if err != nil {
		return err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Token = syscall.Token(token)
	runtime.AddCleanup(cmd, func(t windows.Token) { t.Close() }, token)
	return nil
}

// restrictedStarts reports, tried once, that a program starts this way here.
var restrictedStarts = sync.OnceValue(func() bool {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, "cmd.exe", "/d", "/c", "exit 0")
	return holds(cmd, nil) == nil && cmd.Run() == nil
})

// wrapNative keeps what a command changes inside its folders. Where Windows
// cannot, the command runs as before and the note says so.
func wrapNative(cmd *exec.Cmd, projectRoot, hiddenRoot string, network, keepSettings bool, writable []string) SandboxMode {
	_, _ = hiddenRoot, network
	// A git step the owner approved changes git's settings.
	if !keepSettings || !restrictedStarts() {
		return SandboxNone
	}
	if projectRoot == "" {
		return SandboxWrites
	}
	home, _ := os.UserHomeDir()
	temp := ""
	if dir := toolCache(); dir != "" {
		temp = filepath.Join(dir, "tmp")
		_ = os.MkdirAll(temp, 0o700)
	}
	var sids []*windows.SID
	allow := func(dir string) error {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() || !writableFolder(dir) {
			return nil
		}
		sid, err := folderSID(dir)
		if err == nil {
			err = setAccess(resolvedPath(dir), sid, windows.GRANT_ACCESS, mayChange, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
		}
		if err == nil {
			sids = append(sids, sid)
		}
		return err
	}
	for _, dir := range append([]string{projectRoot}, writable...) {
		if allow(dir) != nil {
			return SandboxNone
		}
	}
	for _, dir := range append(slices.Clone(storeFolders), windowsStores...) {
		_ = allow(filepath.Join(home, filepath.FromSlash(dir)))
	}
	if allow(cmp.Or(os.Getenv("GOCACHE"), temp)) != nil || allow(toolCache()) != nil {
		return SandboxNone
	}
	// Kept from every command: git's hooks and settings, the rules files and
	// the environment files.
	hooks, settings := gitPlaces(writable)
	kept := append(append(hooks, settings...), envFiles(projectRoot)...)
	kept = append(append(kept, gitHookFolders(projectRoot)...), gitSettingsFiles(projectRoot)...)
	for _, name := range closedToCommands(projectRoot) {
		kept = append(kept, filepath.Join(projectRoot, name))
	}
	for _, sid := range sids {
		for _, place := range kept {
			if _, err := os.Stat(place); err == nil && setAccess(place, sid, windows.DENY_ACCESS, anyChange, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT) != nil {
				return SandboxNone
			}
		}
		// The repository is not moved aside and put back changed.
		if git := filepath.Join(projectRoot, ".git"); isDir(git) && setAccess(git, sid, windows.DENY_ACCESS, windows.DELETE, windows.NO_INHERITANCE) != nil {
			return SandboxNone
		}
	}
	if holds(cmd, sids) != nil {
		return SandboxNone
	}
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	if temp != "" {
		cmd.Env = append(cmd.Env, "TEMP="+temp, "TMP="+temp)
	}
	return SandboxWrites
}

// keepOutNative does nothing here: a change to a file in work is noticed after
// the command.
func keepOutNative(*exec.Cmd, SandboxMode, string, []string) bool { return false }
