//go:build darwin

package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// wrapNative applies macOS's own sandbox. Reads stay broad because a build needs
// the toolchain. Writes are limited to the project and the real temp folders —
// and macOS puts temp files under /var/folders, not /tmp, which is why a build
// failed inside an earlier version of this profile. The graphics chip is open,
// since a command that computes on it is refused nothing else, and so is the
// one name a browser needs to reach its own helpers.
func wrapNative(cmd *exec.Cmd, projectRoot, hiddenRoot string, network, keepSettings bool, writable []string) SandboxMode {
	// The project's own state and private files follow the real project, even
	// when the box is around a copy.
	stateRoot := projectRoot
	if hiddenRoot != "" {
		stateRoot = hiddenRoot
	}
	exe, err := exec.LookPath("sandbox-exec")
	if err != nil {
		return SandboxNone
	}
	allowWrite := func(dir string) string { return `(allow file-write* (subpath ` + sbplString(dir) + `))` + "\n" }
	profile := `(version 1)
(deny default)
(allow file-read*)
(allow file-write* (subpath "/dev") (subpath "/tmp") (subpath "/private/tmp") (subpath "/private/var/folders") (subpath "/var/folders"))
(allow process-exec)
(allow process-fork)
(allow signal)
(allow sysctl-read)
(allow mach-lookup)
(allow ipc-posix-shm)
(allow iokit-open (iokit-connection "IOAccelerator"))
(allow mach-register (global-name-regex #"MachPortRendezvousServer"))
`
	// The per-user temp folder, which is where compilers actually write.
	if tmp := os.TempDir(); tmp != "" {
		profile += allowWrite(tmp)
		if parent := filepath.Dir(tmp); parent != "" && parent != "/" {
			profile += allowWrite(parent)
		}
	}
	home, _ := os.UserHomeDir()
	// The home folder, or a folder holding it, is where Mr. Code is started,
	// never a project: a command is never given write access to it.
	for _, dir := range append([]string{projectRoot}, writable...) {
		if writableFolder(dir) {
			profile += allowWrite(dir)
		}
	}
	// A build writes its cache under the user's home; that is the last place it
	// needs, and it is the user's own area.
	if home != "" {
		for _, dir := range storeFolders {
			profile += allowWrite(filepath.Join(home, dir))
		}
		if dir := toolCache(); dir != "" {
			profile += allowWrite(dir)
		}
		for _, path := range closedChats(stateRoot) {
			profile += `(deny file-read* (subpath ` + sbplString(path) + `))` + "\n"
		}
		// Keys and logins are never read, from files or from the keychain.
		// The sandbox sees real paths, so links in the home path are resolved.
		// Nor changed, where the owner opened a folder above them.
		for _, place := range secretPaths(home) {
			profile += `(deny file-read* file-write* (subpath ` + sbplString(place) + `))` + "\n"
		}
		// One project never reads another's chats: only its own stay open.
		hidden, own := otherProjects(stateRoot)
		for _, place := range hidden {
			profile += `(deny file-read* (subpath ` + sbplString(resolvedPath(place)) + `))` + "\n"
		}
		if own != "" {
			profile += `(allow file-read* (subpath ` + sbplString(resolvedPath(own)) + `))` + "\n"
			for _, name := range ownKeys {
				profile += `(deny file-read* (subpath ` + sbplString(filepath.Join(resolvedPath(own), name)) + `))` + "\n"
			}
		}
		profile += `(deny mach-lookup (global-name "com.apple.SecurityServer") (global-name "com.apple.securityd"))` + "\n"
		// The tool folders on PATH: a program planted there would run later
		// as the user.
		for _, dir := range []string{"/go/bin", "/.cargo/bin"} {
			profile += `(deny file-write* (subpath ` + sbplString(resolvedPath(home)+dir) + `))` + "\n"
		}
	}
	// Git's hooks run later, outside the sandbox: no command adds one, in a
	// new repository or an old one. Only git init's *.sample hooks are
	// written, and git never runs those.
	if projectRoot != "" && !strings.Contains(projectRoot, `"`) {
		for _, root := range []string{projectRoot, resolvedPath(projectRoot)} {
			git := regexp.QuoteMeta(filepath.Join(root, ".git"))
			profile += `(deny file-write* (regex #"^` + git + `(/modules/.+)?/hooks/[^/]+$"))` + "\n"
			profile += `(allow file-write* (regex #"^` + git + `(/modules/.+)?/hooks/[^/]+\.sample$"))` + "\n"
		}
	}
	// A trial's box is the copy: the real project's private files stay out of reach too.
	if hiddenRoot != "" && hiddenRoot != projectRoot {
		// The real project is never written by a trial, even under a temp folder
		// every sandboxed command may write.
		for _, root := range []string{hiddenRoot, resolvedPath(hiddenRoot)} {
			profile += `(deny file-write* (subpath ` + sbplString(root) + `))` + "\n"
		}
		for _, rel := range IgnoredPaths(hiddenRoot) {
			for _, root := range []string{hiddenRoot, resolvedPath(hiddenRoot)} {
				profile += `(deny file-read* (subpath ` + sbplString(filepath.Join(root, filepath.FromSlash(rel))) + `))` + "\n"
			}
		}
	}
	// What the owner keeps private (.mrcodeignore) is never read.
	if projectRoot != "" {
		for _, rel := range IgnoredPaths(projectRoot) {
			for _, root := range []string{projectRoot, resolvedPath(projectRoot)} {
				path := filepath.Join(root, filepath.FromSlash(rel))
				profile += `(deny file-read* (subpath ` + sbplString(path) + `))` + "\n"
				// Nor moved, or its folder: under a new name it could be read.
				for ; path != root && len(path) > len(root); path = filepath.Dir(path) {
					profile += `(deny file-write-unlink (literal ` + sbplString(path) + `))` + "\n"
				}
			}
		}
	}
	// Rules files other agents read are changed only through the edit tool,
	// which asks the owner; a command writes none, in any folder.
	if projectRoot != "" && !strings.Contains(projectRoot, `"`) {
		for _, root := range []string{projectRoot, resolvedPath(projectRoot)} {
			profile += `(deny file-write* ` + rulesUnder(root, "") + `)` + "\n"
			// Packages ship documents by these names; in the folders no project
			// owns they are not the owner's rules.
			profile += `(allow file-write* ` + rulesUnder(root, skippedFolders()) + `)` + "\n"
			for _, name := range []string{IgnoreFile, ".mcp.json"} {
				profile += `(deny file-write* (regex #"^` + regexp.QuoteMeta(root) + `/` + anyCase(name) + `$"))` + "\n"
			}
		}
	}
	// The owner's environment files are read to run the app, never changed.
	for _, path := range envFiles(resolvedPath(projectRoot)) {
		profile += `(deny file-write* (literal ` + sbplString(path) + `))` + "\n"
	}
	if pointer := gitPointer(projectRoot); pointer != "" {
		profile += `(deny file-write* (literal ` + sbplString(pointer) + `) (literal ` + sbplString(resolvedPath(pointer)) + `))` + "\n"
	}
	hooks, settings := gitPlaces(writable)
	if !keepSettings {
		settings = nil
	}
	for _, place := range append(hooks, settings...) {
		profile += `(deny file-write* (subpath ` + sbplString(resolvedPath(place)) + `))` + "\n"
	}
	// An existing repository cannot be moved aside, changed and put back.
	if files := gitSettingsFiles(projectRoot); len(files) > 0 {
		for _, path := range []string{filepath.Join(projectRoot, ".git"), filepath.Join(resolvedPath(projectRoot), ".git")} {
			profile += `(deny file-write* (literal ` + sbplString(path) + `))` + "\n"
		}
	}
	if keepSettings {
		for _, place := range gitSettingsFiles(projectRoot) {
			rel, _ := filepath.Rel(projectRoot, place)
			for _, path := range []string{place, filepath.Join(resolvedPath(projectRoot), rel)} {
				profile += `(deny file-write* (literal ` + sbplString(path) + `) (literal ` + sbplString(path+".lock") + `))` + "\n"
			}
		}
	}
	// Another folder the owner let this command change keeps the same guards;
	// what is there may be deleted, never planted or rewritten.
	for _, dir := range writable {
		dir = resolvedPath(dir)
		if !writableFolder(dir) || strings.Contains(dir, `"`) {
			continue
		}
		at := `"^` + regexp.QuoteMeta(dir) + `/(.+/)?`
		profile += `(deny file-write-create file-write-data (regex #` + at + `\.git(/modules/.+)?/(hooks/[^/]+|config)$"))` + "\n"
		profile += `(allow file-write-create file-write-data (regex #` + at + `\.git(/modules/.+)?/hooks/[^/]+\.sample$"))` + "\n"
		profile += `(deny file-write-create file-write-data ` + rulesUnder(dir, "") + `)` + "\n"
		profile += `(allow file-write-create file-write-data ` + rulesUnder(dir, skippedFolders()) + `)` + "\n"
		for _, rel := range IgnoredPaths(dir) {
			profile += `(deny file-read* (subpath ` + sbplString(filepath.Join(dir, filepath.FromSlash(rel))) + `))` + "\n"
		}
	}
	// The network stays closed unless this command was approved with it open.
	if network {
		profile += "(allow network*)\n"
		// The way into the owner's browser stays shut: only Mr. Code goes there.
		profile += `(deny network-outbound (remote unix-socket (subpath ` + sbplString(resolvedPath(hostsFolder())) + `)))` + "\n"
		if home, err := os.UserHomeDir(); err == nil {
			// So does the way into the phone link.
			profile += `(deny network-outbound (remote unix-socket (subpath ` + sbplString(filepath.Join(resolvedPath(home), ".agent-phone")) + `)))` + "\n"
		}
	} else {
		profile += "(deny network*)\n"
	}
	args := append([]string{"-p", profile, cmd.Path}, cmd.Args[1:]...)
	cmd.Path = exe
	cmd.Args = append([]string{"sandbox-exec"}, args...)
	return SandboxSeatbelt
}

// sbplString quotes a path for the sandbox profile.
func sbplString(path string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path) + `"`
}

// anyCase is a regex for a name in any letter case, as the file system reads it.
func anyCase(name string) string {
	var b strings.Builder
	for _, r := range name {
		if lower, upper := strings.ToLower(string(r)), strings.ToUpper(string(r)); lower != upper {
			b.WriteString("[" + lower + upper + "]")
		} else {
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	return b.String()
}

// rulesUnder matches every rules file under a root, in any letter case. within
// limits it to files somewhere below one of those folders.
func rulesUnder(root, within string) string {
	names := make([]string, len(RulesNames))
	for i, name := range RulesNames {
		names[i] = anyCase(name)
	}
	if within != "" {
		within = `(` + within + `)/(.+/)?`
	}
	return `(regex #"^` + regexp.QuoteMeta(root) + `/(.+/)?` + within + `(` + strings.Join(names, `|`) + `)$")`
}

func skippedFolders() string {
	names := make([]string, len(skippedDirs))
	for i, name := range skippedDirs {
		names[i] = regexp.QuoteMeta(name)
	}
	return strings.Join(names, `|`)
}

// keepOutNative closes places to a command. The rules go last: the last one
// that fits decides. The folders above a place cannot be moved aside.
func keepOutNative(cmd *exec.Cmd, mode SandboxMode, root string, places []string) bool {
	rules := ""
	for _, place := range places {
		rules += `(deny file-write* (subpath ` + sbplString(place) + `))` + "\n"
		for dir := filepath.Dir(place); dir == root || strings.HasPrefix(dir, root+"/"); dir = filepath.Dir(dir) {
			rules += `(deny file-write-unlink (literal ` + sbplString(dir) + `))` + "\n"
		}
	}
	if mode == SandboxSeatbelt {
		cmd.Args[2] += rules
		return true
	}
	exe, err := exec.LookPath("sandbox-exec")
	if err != nil {
		return false
	}
	// The rest stays as the owner's own commands have it: programs that need
	// more rights, ps for example, and those that start a sandbox of their own.
	profile := `(version 1)
(allow default)
(allow process-exec* (with no-sandbox) (literal "/usr/bin/sandbox-exec"))
(allow process-exec* (with no-sandbox) (file-mode #o4000))
` + rules
	cmd.Args = append([]string{"sandbox-exec", "-p", profile, cmd.Path}, cmd.Args[1:]...)
	cmd.Path = exe
	return true
}
