//go:build windows

package tools

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// On Windows a command runs with a restricted token, below the level the
// owner's programs run at. Each folder it may change has an identity of its
// own, allowed in that folder's permissions; the token carries the identities
// of its folders and no others. Keys and logins are marked with the owner's
// level, which nothing below it reads.

const (
	disableMaxPrivilege = 0x1
	writeRestricted     = 0x8
	fileDeleteChild     = 0x40

	// Deleting a child is left out, so a file kept from change stays.
	mayChange = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE | windows.FILE_GENERIC_EXECUTE | windows.DELETE
	// The level of a command, above a web page's and below the owner's.
	commandLevel = "S-1-16-6144"
	// The marks: a folder commands write, a file they only read, a place they
	// do not read.
	markOpen   = "S:(ML;OICI;NW;;;" + commandLevel + ")"
	markKept   = "S:(ML;OICI;NW;;;ME)"
	markClosed = "S:(ML;OICI;NRNW;;;ME)"
)

var createRestrictedToken = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")

// windowsStores are the package caches under the home folder, as storeFolders.
var windowsStores = []string{"AppData/Local/pip/cache", "AppData/Local/Yarn/Cache", "AppData/Local/pnpm/store", ".nuget/packages", ".gradle/caches", ".m2/repository"}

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

// aceOf finds an entry for sid of this kind that holds rights.
func aceOf(acl *windows.ACL, kind uint8, sid *windows.SID, rights windows.ACCESS_MASK) bool {
	if acl == nil {
		return false
	}
	for i := range uint32(acl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) == nil && ace.Header.AceType == kind && ace.Mask&rights == rights &&
			(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(sid) {
			return true
		}
	}
	return false
}

// setAccess adds one entry for sid to what is at path, unless it is there.
// The first time in a large folder Windows writes it on every file.
// shortcut: a file moved in from elsewhere keeps its old permissions, so a
// command cannot change it; mark it again if owners meet this.
func setAccess(path string, sid *windows.SID, rights windows.ACCESS_MASK, inherit uint32) error {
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
	if aceOf(acl, windows.ACCESS_ALLOWED_ACE_TYPE, sid, rights) {
		return nil
	}
	var pin runtime.Pinner
	defer pin.Unpin()
	pin.Pin(sid)
	merged, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{accessEntry(sid, windows.GRANT_ACCESS, rights, inherit)}, acl)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, merged, nil)
}

// setMark gives what is at path one of the marks, unless it has it. A path
// that is not there needs none.
func setMark(path, mark string) error {
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if !info.IsDir() {
		mark = strings.Replace(mark, "OICI", "", 1)
	}
	want, err := windows.SecurityDescriptorFromString(mark)
	if err != nil {
		return err
	}
	sacl, _, err := want.SACL()
	if err != nil {
		return err
	}
	var entry *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(sacl, 0, &entry); err != nil {
		return err
	}
	if sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.LABEL_SECURITY_INFORMATION); err != nil {
		return err
	} else if now, _, err := sd.SACL(); err == nil && now != nil && now.AceCount == 1 {
		var has *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(now, 0, &has) == nil && has.Mask == entry.Mask && aceOf(now, entry.Header.AceType, (*windows.SID)(unsafe.Pointer(&entry.SidStart)), entry.Mask) {
			return nil
		}
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.LABEL_SECURITY_INFORMATION, nil, nil, nil, sacl)
}

// restrictedToken is this account's token at a command's level, able to change
// only what one of the identities is allowed to.
func restrictedToken(folders []*windows.SID, network bool) (windows.Token, error) {
	var own windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_ADJUST_DEFAULT, &own); err != nil {
		return 0, err
	}
	defer own.Close()
	groups, err := own.GetTokenGroups()
	if err != nil {
		return 0, err
	}
	// The sign-in keeps pipes and the console.
	var signIn *windows.SID
	for _, group := range groups.AllGroups() {
		if group.Attributes&windows.SE_GROUP_LOGON_ID == windows.SE_GROUP_LOGON_ID {
			signIn = group.Sid
		}
	}
	if signIn == nil {
		return 0, errors.New("no sign-in identity")
	}
	// Sockets want Everyone. On most computers so do the empty device and
	// random numbers: windowsHolds tries whether programs run without it.
	basic := []windows.WELL_KNOWN_SID_TYPE{windows.WinRestrictedCodeSid}
	if network {
		basic = append(basic, windows.WinWorldSid)
	}
	folders = append(slices.Clone(folders), signIn)
	for _, kind := range basic {
		sid, err := windows.CreateWellKnownSid(kind)
		if err != nil {
			return 0, err
		}
		folders = append(folders, sid)
	}
	var pin runtime.Pinner
	defer pin.Unpin()
	var only []windows.SIDAndAttributes
	for _, sid := range folders {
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
	if err == nil {
		var level *windows.SID
		if level, err = windows.StringToSid(commandLevel); err == nil {
			pin.Pin(level)
			label := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: level, Attributes: windows.SE_GROUP_INTEGRITY}}
			err = windows.SetTokenInformation(token, windows.TokenIntegrityLevel, (*byte)(unsafe.Pointer(&label)), label.Size())
		}
	}
	if err != nil {
		token.Close()
		return 0, err
	}
	return token, nil
}

// holds makes cmd run with the token of these folders.
func holds(cmd *exec.Cmd, folders []*windows.SID, network bool) error {
	token, err := restrictedToken(folders, network)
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

// windowsHolds is what this computer holds, tried once and never assumed: a
// marked file is not read, and with the network closed nothing is reached.
var windowsHolds = sync.OnceValue(func() SandboxMode {
	dir, err := os.MkdirTemp("", "mrcode-sandbox-")
	if err != nil {
		return SandboxNone
	}
	defer os.RemoveAll(dir)
	marked := filepath.Join(dir, "marked.txt")
	if os.WriteFile(marked, []byte("marked words"), 0o600) != nil || setMark(marked, markClosed) != nil {
		return SandboxNone
	}
	door, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return SandboxNone
	}
	defer door.Close()
	var reached atomic.Bool
	go func() {
		for {
			conn, err := door.Accept()
			if err != nil {
				return
			}
			reached.Store(true)
			conn.Close()
		}
	}()
	system := filepath.Join(os.Getenv("SystemRoot"), "System32")
	try := func(network bool, name string, args ...string) (string, bool) {
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		cmd := exec.CommandContext(ctx, filepath.Join(system, name), args...)
		if holds(cmd, nil, network) != nil {
			return "", false
		}
		reached.Store(false)
		out, _ := cmd.CombinedOutput()
		return string(out), reached.Load()
	}
	if out, _ := try(true, "cmd.exe", "/d", "/c", "echo started& type "+marked); !strings.Contains(out, "started") || strings.Contains(out, "marked words") {
		return SandboxNone
	}
	knock := []string{"--silent", "--max-time", "3", "http://" + door.Addr().String()}
	if _, open := try(true, "curl.exe", knock...); !open {
		return SandboxOpenNet // the try itself does not work here
	}
	if _, open := try(false, "curl.exe", knock...); open {
		return SandboxOpenNet
	}
	if out, _ := try(false, "cmd.exe", "/d", "/c", "echo started> nul&& echo started"); !strings.Contains(out, "started") {
		return SandboxOpenNet
	}
	return SandboxWindows
})

// browserKept are the files of a browser's profile that hold logins, visits
// and cookies. The rest stays as it is: the browser's own small processes,
// which run below the owner's level too, read it.
var browserKept = []string{"Local State", "*/Login Data*", "*/Web Data*", "*/History*", "*/Cookies*", "*/Network/Cookies*",
	"Profiles/*/logins.json", "Profiles/*/key4.db", "Profiles/*/cookies.sqlite*", "Profiles/*/places.sqlite*"}

// closePlaces marks every place a command in this project does not read, and
// opens again what the owner opened since.
func closePlaces(home string, roots ...string) error {
	hidden, own := otherProjects(roots[0])
	for _, place := range append(secretPaths(home), hidden...) {
		if filepath.Base(place) != "User Data" && !strings.HasSuffix(place, "Firefox") && filepath.Base(place) != "BraveSoftware" {
			if err := setMark(place, markClosed); err != nil {
				return err
			}
			continue
		}
		for _, name := range browserKept {
			for _, base := range []string{place, filepath.Join(place, "Brave-Browser", "User Data")} {
				files, _ := filepath.Glob(filepath.Join(base, filepath.FromSlash(name)))
				for _, file := range files {
					if err := setMark(file, markClosed); err != nil {
						return err
					}
				}
			}
		}
	}
	closed := closedChats(roots[0])
	for _, chat := range chatPlaces {
		place, mark := filepath.Join(resolvedPath(home), filepath.FromSlash(chat.place)), markKept
		if slices.Contains(closed, place) {
			mark = markClosed
		}
		if err := setMark(place, mark); err != nil {
			return err
		}
	}
	// What .mrcodeignore named the last time and no longer does is opened.
	var private []string
	for _, root := range roots {
		for _, rel := range IgnoredPaths(root) {
			private = append(private, filepath.Join(root, filepath.FromSlash(rel)))
		}
	}
	record := filepath.Join(own, "closed.json")
	var before []string
	if data, err := os.ReadFile(record); err == nil {
		_ = json.Unmarshal(data, &before)
	}
	for _, place := range before {
		if !slices.Contains(private, place) {
			if err := setMark(place, markOpen); err != nil {
				return err
			}
		}
	}
	if own != "" && !slices.Equal(before, private) {
		data, _ := json.Marshal(private)
		if err := errors.Join(os.MkdirAll(own, 0o700), os.WriteFile(record, data, 0o600)); err != nil {
			return err
		}
	}
	for _, place := range private {
		if err := setMark(place, markClosed); err != nil {
			return err
		}
	}
	return nil
}

// wrapNative keeps a command to its folders and away from keys. Where Windows
// cannot, the command runs as before and the note says so.
func wrapNative(cmd *exec.Cmd, projectRoot, hiddenRoot string, network, keepSettings bool, writable []string) SandboxMode {
	mode := windowsHolds()
	// A git step the owner approved changes git's settings.
	if mode == SandboxNone || !keepSettings {
		return SandboxNone
	}
	if projectRoot == "" {
		return mode
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return SandboxNone
	}
	temp := ""
	if dir := toolCache(); dir != "" {
		temp = filepath.Join(dir, "tmp")
		_ = os.MkdirAll(temp, 0o700)
	}
	var sids []*windows.SID
	allow := func(dir string) error {
		if !isDir(dir) || !writableFolder(dir) {
			return nil
		}
		dir = resolvedPath(dir)
		sid, err := folderSID(dir)
		if err == nil {
			err = setAccess(dir, sid, mayChange, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
		}
		if err == nil {
			err = setMark(dir, markOpen)
		}
		if err == nil {
			sids = append(sids, sid)
		}
		return err
	}
	// Go keeps its build cache here: make it, or Go has nowhere to write.
	goCache := os.Getenv("GOCACHE")
	if !filepath.IsAbs(goCache) {
		goCache = filepath.Join(home, "AppData", "Local", "go-build")
	}
	_ = os.MkdirAll(goCache, 0o700)
	for _, dir := range append([]string{projectRoot, toolCache(), goCache}, writable...) {
		if allow(dir) != nil {
			return SandboxNone
		}
	}
	for _, dir := range append(slices.Clone(storeFolders), windowsStores...) {
		_ = allow(filepath.Join(home, filepath.FromSlash(dir)))
	}
	if closePlaces(home, slices.Compact([]string{cmp.Or(hiddenRoot, projectRoot), projectRoot})...) != nil {
		return SandboxNone
	}
	ignored := IgnoredPaths(projectRoot)
	for _, place := range keptPlaces(projectRoot, writable) {
		if rel, err := filepath.Rel(projectRoot, place); err == nil && slices.Contains(ignored, filepath.ToSlash(rel)) {
			continue // closed whole already
		}
		if setMark(place, markKept) != nil {
			return SandboxNone
		}
	}
	if holds(cmd, sids, network || mode == SandboxOpenNet) != nil {
		return SandboxNone
	}
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	if temp != "" {
		cmd.Env = append(cmd.Env, "TEMP="+temp, "TMP="+temp)
	}
	return mode
}

// keptPlaces are read and never changed by a command: git's hooks and
// settings, the rules files and the environment files.
func keptPlaces(projectRoot string, writable []string) []string {
	hooks, settings := gitPlaces(writable)
	kept := append(append(hooks, settings...), envFiles(projectRoot)...)
	kept = append(append(kept, gitHookFolders(projectRoot)...), gitSettingsFiles(projectRoot)...)
	for _, name := range closedToCommands(projectRoot) {
		kept = append(kept, filepath.Join(projectRoot, name))
	}
	return kept
}

// stayInPlace keeps the folders of the kept places from being moved aside and
// put back changed while a held command runs. Windows does not check a
// deletion against the identities of a token; it moves no folder that is open.
// shortcut: it ends with the command, not with a program it left running.
func stayInPlace(cmd *exec.Cmd) (release func()) {
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.Token == 0 || cmd.Dir == "" {
		return func() {}
	}
	folders := map[string]bool{filepath.Join(cmd.Dir, ".git"): true}
	for _, place := range keptPlaces(cmd.Dir, nil) {
		folders[filepath.Dir(place)] = true
	}
	var open []windows.Handle
	for folder := range folders {
		name, err := windows.UTF16PtrFromString(folder)
		if err != nil {
			continue
		}
		// Not sharing deletion is what holds it.
		if h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
			windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0); err == nil {
			open = append(open, h)
		}
	}
	return func() {
		for _, h := range open {
			_ = windows.CloseHandle(h)
		}
	}
}

// keepOutNative does nothing here: a change to a file in work is noticed after
// the command.
func keepOutNative(*exec.Cmd, SandboxMode, string, []string) bool { return false }
