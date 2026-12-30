package tools

import (
	"crypto/sha256"
	"encoding/csv"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// SandboxMode is the protection a command had, as told to the owner.
type SandboxMode string

const (
	SandboxNone       SandboxMode = "none"
	SandboxSeatbelt   SandboxMode = "seatbelt"
	SandboxBubblewrap SandboxMode = "bubblewrap"
	SandboxContainer  SandboxMode = "container"
	SandboxWindows    SandboxMode = "windows"
	// SandboxOpenNet is the same where Windows could not close the network.
	SandboxOpenNet SandboxMode = "windows, network open"
)

// sandbox wraps a command in the strongest protection available here and
// reports which one ran. It is on by default; MRCODE_SANDBOX=off turns it off,
// and the note then says so.
func sandbox(cmd *exec.Cmd, projectRoot, image string, network bool, writable ...string) (SandboxMode, string) {
	return sandboxWith(cmd, projectRoot, "", image, network, true, writable)
}

// sandboxHidden is sandbox with a second root whose private files stay out of
// reach: a trial is boxed around its copy, while the project's own private
// files are still the project's.
func sandboxHidden(cmd *exec.Cmd, projectRoot, hiddenRoot, image string, network bool, writable ...string) (SandboxMode, string) {
	return sandboxWith(cmd, projectRoot, hiddenRoot, image, network, true, writable)
}

// sandboxGit protects a step of the git tool: a step the owner approved may
// change git's settings (a remote, a branch's upstream); hooks stay closed.
func sandboxGit(cmd *exec.Cmd, projectRoot string, approved bool, writable ...string) SandboxMode {
	mode, _ := sandboxWith(cmd, projectRoot, "", "", false, !approved, writable)
	return mode
}

func sandboxWith(cmd *exec.Cmd, projectRoot, hiddenRoot, image string, network, keepSettings bool, writable []string) (SandboxMode, string) {
	if cmd == nil {
		return SandboxNone, ""
	}
	if os.Getenv("MRCODE_SANDBOX") == "off" {
		return SandboxNone, ""
	}
	// A container is the only isolation that behaves the same everywhere, so it
	// is preferred whenever the owner named an image.
	if image != "" {
		docker, err := exec.LookPath("docker")
		windows := runtime.GOOS == "windows"
		path := strings.TrimPrefix(projectRoot, filepath.VolumeName(projectRoot))
		if err == nil && (windows || os.Getuid() > 0) && !strings.Contains(path, ":") && !strings.HasPrefix(image, "-") {
			name := fmt.Sprintf("mrcode-%d-%d", os.Getpid(), time.Now().UnixNano())
			args := []string{"run", "--rm", "--name", name, "--pull=never", "--network=none", "--read-only",
				"--cap-drop=ALL", "--security-opt=no-new-privileges",
				"--tmpfs", "/tmp:rw,nosuid,nodev", "--env", "HOME=/tmp",
				"--volume", projectRoot + ":/workspace:" + mountMode(projectRoot), "--workdir", "/workspace"}
			if !windows {
				// Windows has no such ids; Docker gives its files to the owner.
				args = append(args, "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()))
			}
			args = append(append(args, containerGuards(projectRoot)...), linkVolumes(projectRoot)...)
			args = append(append(args, image), cmd.Args...)
			cmd.Path, cmd.Args, cmd.Err = docker, append([]string{"docker"}, args...), nil
			return SandboxContainer, name
		}
	}
	// Otherwise the platform's own tool, if it is installed.
	return wrapNative(cmd, projectRoot, hiddenRoot, network, keepSettings, writable), ""
}

// secretPlaces are the folders and files under the home folder that hold
// keys and logins. A sandboxed command never reads them.
var secretPlaces = append([]string{".ssh", ".gnupg", ".aws", ".azure", ".kube", ".docker", ".config/gcloud", ".config/gh", ".netrc", ".git-credentials", "Library/Keychains",
	// Package registry tokens, the cargo home and its tokens, shell history.
	".npmrc", ".pypirc", ".gem/credentials", ".cargo/credentials", ".cargo/credentials.toml", ".pgpass", ".bash_history", ".zsh_history", ".local/share/fish/fish_history",
	// Browsers' profiles hold their cookies and sign-ins.
	".mozilla", "Library/Application Support/Firefox", ".config/google-chrome", ".config/chromium", ".config/BraveSoftware", ".config/microsoft-edge", "Library/Cookies",
	"Library/Application Support/Google/Chrome", "Library/Application Support/Microsoft Edge", "Library/Application Support/BraveSoftware", "Library/Application Support/Chromium", "Library/Application Support/Arc", "Library/Safari",
	// Other agents' sign-ins, model and vault tokens, password managers, and
	// the shell files where keys are often exported.
	".codex/auth.json", ".claude/.credentials.json", ".hermes/auth.json", ".hermes/.env", ".config/github-copilot", ".cache/huggingface/token", ".huggingface/token", ".vault-token", ".config/op",
	".zshrc", ".zshenv", ".zprofile", ".zlogin", ".bashrc", ".bash_profile", ".bash_login", ".profile", ".config/fish/config.fish", ".config/fish/conf.d",
	// The same on Windows.
	"_netrc", "AppData/Roaming/GitHub CLI", "AppData/Roaming/gcloud", "AppData/Local/github-copilot", "AppData/Local/1Password",
	"AppData/Local/Google/Chrome/User Data", "AppData/Local/Microsoft/Edge/User Data", "AppData/Local/BraveSoftware", "AppData/Local/Chromium/User Data", "AppData/Roaming/Mozilla/Firefox",
	"AppData/Roaming/Microsoft/Credentials", "AppData/Local/Microsoft/Credentials", "AppData/Roaming/Microsoft/Protect", "AppData/Roaming/Microsoft/Windows/PowerShell/PSReadLine",
	// The connected servers, and the phone link with its way in.
	".mrcode/mcp.json", ".agent-phone"}, browserPlace()...)

// secretPaths are the secretPlaces in full, and where each leads when it is a
// link, as with settings kept in a repository: a sandbox sees real paths.
func secretPaths(home string) []string {
	var paths []string
	for _, place := range secretPlaces {
		path := filepath.Join(resolvedPath(home), place)
		paths = append(paths, path)
		if to := resolvedPath(path); to != path && !LaunchFolder(to) {
			paths = append(paths, to)
		}
	}
	return paths
}

// browserHome holds the profiles of Mr. Code's own browser: the sites the
// owner signed in to there.
func browserHome() string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "browser")
}

// mrcodeState is where Mr. Code keeps every project's chats, logs and
// outputs; tests replace it.
var mrcodeState = func() string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode")
}

// ownKeys are what Mr. Code saved of keys, servers and sign-ins, in his own
// folder and in each project's box: no command and no read opens them.
var ownKeys = []string{"provider.json", "providers", "mcps", "mcp-sign-in", "backups.json"}

// savedKeys reports a path among the keys and servers Mr. Code saved, its own
// or any project's: no read opens them, whatever the owner opened beside them.
func savedKeys(path string) bool {
	base := mrcodeState()
	if base == "" {
		return false
	}
	rel, err := filepath.Rel(strings.ToLower(resolvedPath(base)), strings.ToLower(path))
	if err != nil {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if parts[0] == "projects" && len(parts) > 2 {
		parts = parts[2:]
	} else if parts[0] == "launch" && len(parts) > 1 {
		parts = parts[1:]
	}
	return slices.Contains(ownKeys, parts[0])
}

// otherProjects are the parts of Mr. Code's own folder that a command in this
// project never reads: every other project's chats, logs and outputs, and the
// saved provider keys, connected servers and sign-ins. Plugins stay readable,
// as their skills run their own scripts. own is this project's box, which
// stays open to it.
func otherProjects(root string) (hidden []string, own string) {
	base := mrcodeState()
	if base == "" {
		return nil, ""
	}
	for _, name := range append([]string{"projects", "launch", "schedules", "schedules.json"}, ownKeys...) {
		hidden = append(hidden, filepath.Join(base, name))
	}
	switch {
	case LaunchFolder(root):
		own = filepath.Join(base, "launch")
	case root != "":
		own = filepath.Join(base, "projects", fmt.Sprintf("%x", sha256.Sum256([]byte(root))))
	}
	return hidden, own
}

// browserPlace is browserHome as a place under the home folder.
func browserPlace() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	if place, err := filepath.Rel(home, browserHome()); err == nil && filepath.IsLocal(place) {
		return []string{place}
	}
	return nil
}

// containerGuards are the mounts that keep, inside a container, what the other
// sandboxes keep: git's hooks and settings and the rules files are read-only,
// and the owner's private files are hidden.
func containerGuards(root string) []string {
	if root == "" {
		return nil
	}
	var args []string
	inside := func(rel string) string { return path.Join("/workspace", filepath.ToSlash(rel)) }
	bind := func(source, target string) { args = append(args, readOnlyMount(source, target)...) }
	kept := closedToCommands(root)
	for _, place := range append(gitHookFolders(root), gitSettingsFiles(root)...) {
		if rel, err := filepath.Rel(root, place); err == nil {
			kept = append(kept, rel)
		}
	}
	for _, rel := range kept {
		source := filepath.Join(root, filepath.FromSlash(rel))
		if _, err := os.Stat(source); err == nil {
			bind(source, inside(rel))
		}
	}
	for _, rel := range IgnoredPaths(root) {
		if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err == nil && info.IsDir() {
			args = append(args, "--tmpfs", inside(rel))
		} else if err == nil {
			bind("/dev/null", inside(rel))
		}
	}
	return args
}

// readOnlyMount shows a container one place that it cannot change.
func readOnlyMount(source, target string) []string {
	var spec strings.Builder
	fields := csv.NewWriter(&spec)
	_ = fields.Write([]string{"type=bind", "source=" + source, "target=" + target, "readonly"})
	fields.Flush()
	return []string{"--mount", strings.TrimSpace(spec.String())}
}

func mountMode(root string) string {
	if writableFolder(root) {
		return "rw"
	}
	return "ro"
}

// sandboxNote is the sentence shown beside a command, so the owner always knows
// what ran and what it could reach.
func sandboxNote(mode SandboxMode, network bool) string {
	net := "network closed"
	if network {
		net = "network open for this command"
	}
	switch mode {
	case SandboxSeatbelt:
		return "sandboxed: writes limited to the project, temp folders and build caches, keys and logins unreadable, " + net
	case SandboxBubblewrap:
		return "sandboxed: project writable, the rest read-only, keys and logins hidden, " + net
	case SandboxContainer:
		return "in a container: only the project mounted, " + net
	case SandboxWindows:
		return "sandboxed: writes limited to the project, a temp folder and build caches, keys and logins unreadable, " + net
	case SandboxOpenNet:
		return "sandboxed: writes limited to the project, a temp folder and build caches, keys and logins unreadable; the network is open"
	}
	return "not sandboxed: this ran with your account's full access"
}

// OwnNote reports a line of a command's result that Mr. Code added, not one
// the command printed.
func OwnNote(line string) bool {
	return slices.ContainsFunc([]string{"sandboxed: ", "not sandboxed: ", "in a container: ", "The network was closed for this command", "This command could also change "}, func(start string) bool {
		return strings.HasPrefix(line, start)
	})
}

// LaunchFolder reports a folder that is only a place to start, never a
// project: the home folder, any folder that holds it (such as /Users), and the
// top of the disk.
func LaunchFolder(path string) bool {
	if path == "" {
		return false
	}
	path = resolvedPath(path)
	if filepath.Dir(path) == path {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	rel, err := filepath.Rel(path, resolvedPath(home))
	return err == nil && filepath.IsLocal(rel) || rel == "."
}

// writableFolder reports whether a command may be given write access to a
// folder: never a launch folder, and never a path the sandbox rules could not
// quote exactly.
func writableFolder(path string) bool {
	return path != "" && !LaunchFolder(path) && !strings.ContainsAny(path, "\n\r")
}

func resolvedPath(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return filepath.Clean(p)
}

// gitHookFolders are the hook folders of the project's repository and its
// submodules. A hook runs later, outside the sandbox, so a command never adds
// one; git init writes only *.sample hooks, which never run.
func gitHookFolders(projectRoot string) []string {
	return gitFiles(projectRoot, "hooks")
}

// gitSettingsFiles are the settings of a repository that already exists:
// they can name programs git runs later (core.sshCommand, core.hooksPath).
func gitSettingsFiles(projectRoot string) []string {
	return gitFiles(projectRoot, "config")
}

// gitPlaces are the hooks and settings of the git folders among these: a
// worktree keeps its repository somewhere else.
func gitPlaces(folders []string) (hooks, settings []string) {
	for _, dir := range folders {
		if _, err := os.Lstat(filepath.Join(dir, "HEAD")); err == nil {
			hooks = append(hooks, filepath.Join(dir, "hooks"))
			settings = append(settings, filepath.Join(dir, "config"))
		}
	}
	return hooks, settings
}

// gitPointer is a project's .git when it is a file that names its repository
// elsewhere, or "".
func gitPointer(projectRoot string) string {
	pointer := filepath.Join(projectRoot, ".git")
	if info, err := os.Lstat(pointer); projectRoot == "" || err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return pointer
}

func gitFiles(projectRoot, name string) []string {
	git := filepath.Join(projectRoot, ".git")
	if info, err := os.Stat(git); projectRoot == "" || err != nil || !info.IsDir() {
		return nil
	}
	found := []string{filepath.Join(git, name)}
	// A submodule's repository lies under modules at the submodule's path, and
	// may hold more of its own.
	var modules func(dir string)
	modules = func(dir string) {
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			module := filepath.Join(dir, entry.Name())
			_, head := os.Lstat(filepath.Join(module, "HEAD"))
			if _, err := os.Lstat(filepath.Join(module, name)); err == nil || head == nil {
				found = append(found, filepath.Join(module, name))
				modules(filepath.Join(module, "modules"))
			} else {
				modules(module)
			}
		}
	}
	modules(filepath.Join(git, "modules"))
	return found
}

// hookGuard remembers git's hooks and the files only the owner changes before
// a sandboxed command. Where the sandbox can close only what already exists,
// new ones are checked when the command ends.
type hookGuard struct {
	root   string
	before map[string]string
	rules  map[string]bool
}

// ownWrites are the files Mr. Code wrote himself, with the owner's yes or as
// his record: a command that ran meanwhile did not add them.
var ownWrites sync.Map

// OwnWrite marks a file Mr. Code is about to write himself.
func OwnWrite(path string) { ownWrites.Store(realPath(path), true) }

// ownersFiles are the owner's files that are there now.
func ownersFiles(root string) map[string]bool {
	there := map[string]bool{}
	for _, rel := range closedToCommands(root) {
		if _, err := os.Lstat(filepath.Join(root, rel)); err == nil {
			there[rel] = true
		}
	}
	return there
}

func guardHooks(root string, mode SandboxMode) hookGuard {
	// A quote in the path is one the Mac's rules cannot hold.
	if mode != SandboxBubblewrap && mode != SandboxContainer && mode != SandboxWindows && mode != SandboxOpenNet && (mode != SandboxSeatbelt || !strings.Contains(root, `"`)) {
		return hookGuard{}
	}
	g := hookGuard{root: root, before: map[string]string{}, rules: ownersFiles(root)}
	g.each(func(folder *os.Root, rel string) { g.before[rel] = hookText(folder, rel) })
	return g
}

// each visits every file git would run as a hook. Nothing is followed out of
// the project, nor through a link that stands for .git itself.
func (g hookGuard) each(visit func(folder *os.Root, rel string)) {
	if g.root == "" {
		return
	}
	folder, err := os.OpenRoot(g.root)
	if err != nil {
		return
	}
	defer folder.Close()
	if info, err := folder.Lstat(".git"); err != nil || !info.IsDir() {
		return
	}
	for _, place := range gitHookFolders(g.root) {
		rel, err := filepath.Rel(g.root, place)
		if err != nil {
			continue
		}
		if info, err := folder.Lstat(rel); err != nil {
			continue
		} else if !info.IsDir() {
			visit(folder, rel)
			continue
		}
		entries, _ := fs.ReadDir(folder.FS(), filepath.ToSlash(rel))
		for _, entry := range entries {
			if !entry.IsDir() && !strings.HasSuffix(entry.Name(), ".sample") && !strings.HasSuffix(entry.Name(), blockedHook) {
				visit(folder, filepath.Join(rel, entry.Name()))
			}
		}
	}
}

// blockedHook ends the name a hook is given so git does not run it.
const blockedHook = ".blocked"

func hookText(folder *os.Root, rel string) string {
	info, err := folder.Lstat(rel)
	if err != nil {
		return ""
	}
	if !info.Mode().IsRegular() {
		link, _ := folder.Readlink(rel)
		return info.Mode().String() + link
	}
	data, err := folder.ReadFile(rel)
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("%v %x", info.Mode(), sha256.Sum256(data))
}

// freeAside is the first free name with the ending blockedHook, so nothing set
// aside before is lost.
func freeAside(name string, taken func(string) bool) string {
	free := name + blockedHook
	for i := 2; taken(free); i++ {
		free = fmt.Sprintf("%s.%d%s", name, i, blockedHook)
	}
	return free
}

// check sets aside each hook the command added or changed and names them.
func (g hookGuard) check() (blocked []string) {
	g.each(func(folder *os.Root, rel string) {
		if text, known := g.before[rel]; known && text == hookText(folder, rel) {
			return
		}
		if err := folder.Rename(rel, freeAside(rel, func(name string) bool { _, err := folder.Lstat(name); return err == nil })); err != nil {
			blocked = append(blocked, filepath.ToSlash(rel)+" (still there: "+err.Error()+")")
			return
		}
		blocked = append(blocked, filepath.ToSlash(rel))
	})
	if g.root == "" {
		return blocked
	}
	for _, rel := range slices.Sorted(maps.Keys(ownersFiles(g.root))) {
		full := filepath.Join(g.root, rel)
		if _, own := ownWrites.Load(realPath(full)); own || g.rules[rel] {
			continue
		}
		if err := os.Rename(full, freeAside(full, func(name string) bool { _, err := os.Lstat(name); return err == nil })); err != nil {
			rel += " (still there: " + err.Error() + ")"
		}
		blocked = append(blocked, filepath.ToSlash(rel))
	}
	return blocked
}

// heldHere is the protection a command would get on this machine now,
// decided the same way, without running it.
func heldHere(image string) SandboxMode {
	mode, _ := sandbox(exec.Command("/bin/sh", "-c", "true"), "", image, false)
	return mode
}

// sandboxHere is the same where it also closes the network, and SandboxNone
// where it does not.
func sandboxHere(image string) SandboxMode {
	if mode := heldHere(image); mode != SandboxOpenNet {
		return mode
	}
	return SandboxNone
}

// openReach is the card's line for a command nothing keeps from the network.
func openReach(image string) string {
	if heldHere(image) == SandboxOpenNet {
		return "Network: open (the sandbox here cannot close it)"
	}
	return "Network: open (no sandbox on this system)"
}

// HeldHere is the protection a command gets here, also one that leaves the
// network open.
func HeldHere() SandboxMode { return heldHere("") }

// SandboxAvailable is the protection a command gets here, SandboxNone where
// the network stays open to it.
func SandboxAvailable() SandboxMode { return sandboxHere("") }
