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
	needsNetwork = regexp.MustCompile(`ENOTFOUND|EAI_AGAIN|ENETUNREACH|ENETDOWN|(?i:getaddrinfo|could not resolve host|name resolution|no such host|nodename nor servname|network is unreachable|unable to resolve host)|listen EPERM|connect EPERM|(?i:bind|connect)[^\n]{0,80}(?i:operation not permitted)|` + closedPort)
	needsBrowser = regexp.MustCompile(`browserType\.launch|ProcessSingleton|(?i:failed to launch the browser)|MachPortRendezvous|crashpad[^\n]{0,80}(?i:not permitted)`)
	// hidBrowser is the same refusal in a command that still ended well, as one
	// piped into head does: the error itself, not a file that mentions it.
	hidBrowser = regexp.MustCompile(`browserType\.launch: [A-Z]|bootstrap_check_in [^\n]*MachPortRendezvousServer[^\n]*Permission denied`)
	// hidNetwork is the same for a closed port, a local one included: a test run
	// piped into tail ends well and shows only the error's last lines.
	hidNetwork = regexp.MustCompile(`Error: (?:listen|connect) EPERM|` + closedPort)
	needsWrite = regexp.MustCompile(`EPERM|EROFS|(?i:operation not permitted|read-only file system)`)
)

// WebsiteBrowser says what opens a website that is not on this computer.
const WebsiteBrowser = "A website is opened and used with your own tool browser; never hand the owner a script or a setup to run instead."

// askOutside is the way past the sandbox: the owner's yes.
const askOutside = " When the work truly needs what was refused, run the command again with outside_sandbox true and the reason; the owner decides on the card."

// sandboxBlocked says in plain words when Mr. Code's own sandbox is why a
// command failed, so nobody looks for the fault in this computer.
func sandboxBlocked(output string, network bool) string {
	if needsBrowser.MatchString(output) {
		say := "Mr. Code's own sandbox stopped the browser this command started. Nothing is missing or broken on this computer: do not search for another browser."
		if !network {
			return say + " A browser needs the network open to reach its own parts: run the command again with network true. Chrome started by hand also needs --no-sandbox; Playwright sets it by itself. To see the app yourself use look_at_app, which needs none of this."
		}
		return say + " Chrome started by hand needs --no-sandbox. To see the app yourself use look_at_app. " + WebsiteBrowser + askOutside
	}
	if !network && needsNetwork.MatchString(output) {
		return "Mr. Code kept the network closed for this command, and the command needed it. Nothing is missing or broken on this computer, and a program running on it cannot be reached from here either: this does not mean it is down. Run it again with network true; the owner sees that on the approval. Never change the code or its tests to get around it."
	}
	if needsWrite.MatchString(output) {
		return "Mr. Code's own sandbox refused a step of this command, not this computer. The file permissions are fine: never change them, and never ask the owner to. A command writes in the project, the temp folders and the package stores. When a tool keeps its cache in the home folder, point its own setting at a folder under $MRCODE_TOOL_CACHE. The project's rules files, its .env files and git's hooks and settings are not changed by a command, and other agents' chats are read only with the owner's yes." + askOutside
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
	for _, pattern := range []string{".env*", "*/.env*", "*/*/.env*"} {
		matches, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern)))
		for _, path := range matches {
			rel, err := filepath.Rel(root, path)
			if info, statErr := os.Lstat(path); err == nil && statErr == nil && info.Mode().IsRegular() && isSecret(rel) && !inSkippedDir(rel) {
				found = append(found, path)
			}
		}
	}
	return found
}
