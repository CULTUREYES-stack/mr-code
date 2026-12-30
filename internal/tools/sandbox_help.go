package tools

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// toolCache is Mr. Code's own folder for tools that would keep their cache in
// the home folder, where a command cannot write.
func toolCache() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	dir = filepath.Join(dir, "mrcode", "tools")
	if os.MkdirAll(filepath.Join(dir, "expo"), 0o700) != nil {
		return ""
	}
	return dir
}

// storeFolders are the caches under the home folder a command may write: the
// download folders only, so a project's existing installs keep working. What
// runs later outside the sandbox stays closed: cargo's env file, settings and
// bin, ~/go/bin, and npx's packages (npm gets Mr. Code's own cache instead).
var storeFolders = []string{"Library/Caches", ".cache", "go/pkg", ".cargo/registry", ".cargo/git", "Library/pnpm/store", ".local/share/pnpm/store", ".yarn/berry/cache", ".bun/install/cache"}

// sandboxEnv fits a command's environment to its sandbox: tools keep their
// cache where they can write it, and with the network closed a package manager
// says so at once instead of trying again for minutes.
func sandboxEnv(env []string, network bool) []string {
	add := func(name, value string) {
		if !slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, name+"=") }) {
			env = append(env, name+"="+value)
		}
	}
	if dir := toolCache(); dir != "" {
		add("MRCODE_TOOL_CACHE", dir)
		add("__UNSAFE_EXPO_HOME_DIRECTORY", filepath.Join(dir, "expo"))
		add("npm_config_cache", filepath.Join(dir, "npm"))
		// On a computer that never built Go, ~/go/pkg does not exist and the
		// sandbox cannot make it: modules and their checksums then go to Mr.
		// Code's own cache.
		if home, err := os.UserHomeDir(); err == nil && os.Getenv("GOPATH") == "" {
			if _, err := os.Stat(filepath.Join(home, "go", "pkg")); err != nil {
				add("GOPATH", filepath.Join(dir, "gopath"))
			}
		}
	}
	if !network {
		for _, name := range []string{"npm_config_fetch_retries", "pnpm_config_fetch_retries", "YARN_HTTP_RETRY", "CARGO_NET_RETRY", "PIP_RETRIES"} {
			add(name, "0")
		}
	}
	return env
}

// closedPort is how Node and curl report a port the sandbox refused. curl
// only says it could not connect, as if nothing were running there.
const closedPort = `code: 'EPERM',\s+errno: -?\d+,\s+syscall: '(?:listen|connect)'|curl: \(7\) `

var (
	needsNetwork = regexp.MustCompile(`ENOTFOUND|EAI_AGAIN|ENETUNREACH|ENETDOWN|(?i:getaddrinfo|could not resolve host|name resolution|no such host|nodename nor servname|network is unreachable|unable to resolve host)|WinError 100(?:13|50|106)|WSAEACCES|EACCES[^\n]*(?:connect|listen)|(?i:requested service provider could not be loaded|access a socket in a way forbidden)|listen EPERM|connect EPERM|(?i:bind|connect)[^\n]{0,80}(?i:operation not permitted)|` + closedPort)
	needsBrowser = regexp.MustCompile(`browserType\.launch|ProcessSingleton|(?i:failed to launch the browser)|MachPortRendezvous|crashpad[^\n]{0,80}(?i:not permitted)`)
	// hidBrowser is the same refusal in a command that still ended well, as one
	// piped into head does: the error itself, not a file that mentions it.
	hidBrowser = regexp.MustCompile(`browserType\.launch: [A-Z]|bootstrap_check_in [^\n]*MachPortRendezvousServer[^\n]*Permission denied`)
	// hidNetwork is the same for a closed port, a local one included: a test run
	// piped into tail ends well and shows only the error's last lines.
	hidNetwork = regexp.MustCompile(`Error: (?:listen|connect) EPERM|` + closedPort)
	// needsShared is a program of Git for Windows (sh, grep, cat): it shares
	// memory with the owner's own, which no held command may write.
	needsShared = regexp.MustCompile(`fatal error - (?:NtCreateDirectoryObject|CreateFileMapping|couldn't create signal pipe)`)
	needsWrite  = regexp.MustCompile(`EPERM|EROFS|(?i:operation not permitted|read-only file system|access is denied|access to the path [^\n]* is denied)`)
)

// WebsiteBrowser says what opens a website that is not on this computer.
const WebsiteBrowser = "A website is opened and used with your own tool browser; never hand the owner a script or a setup to run instead."

// staysClosed is what to do with a file that is not opened.
const staysClosed = "It stays closed, outside the sandbox too. Go on without it, or say why it is needed."

// askOutside is the way past the sandbox: the owner's yes.
const askOutside = " When the work truly needs what was refused, run the command again with outside_sandbox true and the reason; the owner decides on the card."

// sandboxBlocked says in plain words when Mr. Code's own sandbox is why a
// command failed, so nobody looks for the fault in this computer.
func sandboxBlocked(output string, network bool) string {
	if needsShared.MatchString(output) {
		return "Git's own Unix programs (sh, grep, cat, git's hooks) cannot start in the sandbox of Windows. Nothing is broken on this computer.\nUse PowerShell's commands." + askOutside
	}
	if needsBrowser.MatchString(output) {
		say := "The sandbox stopped the browser this command started. Nothing is missing on this computer."
		if !network {
			return say + "\nRun it again with network true: a browser needs it for its own parts. Chrome started by hand also needs --no-sandbox. To see the app: look_at_app."
		}
		return say + " Chrome started by hand needs --no-sandbox. To see the app yourself use look_at_app. " + WebsiteBrowser + askOutside
	}
	if !network && needsNetwork.MatchString(output) {
		return "The network was closed for this command, for programs on this computer too. Nothing is broken or down.\nRun it again with network true. The code and its tests stay as they are."
	}
	if needsWrite.MatchString(output) {
		return "The sandbox refused a step of this command. This computer and its file permissions are fine; they stay as they are.\n- A command writes in the project, the temp folders and the package stores. A tool's own cache: a folder under $MRCODE_TOOL_CACHE.\n- Rules files, .env files and git's hooks and settings are not changed by a command. Other agents' chats need the owner's yes." + askOutside
	}
	return ""
}

// envFiles are the project's existing environment files. They hold the
// owner's keys: a command may read them to run the app, never change them.
func envFiles(root string) []string {
	var found []string
	if root == "" || LaunchFolder(root) {
		return nil
	}
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && skippedDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && strings.HasPrefix(d.Name(), ".env") && isSecret(d.Name()) {
			found = append(found, path)
		}
		return nil
	})
	return found
}
