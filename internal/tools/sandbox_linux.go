//go:build !darwin && !windows

package tools

import (
	"os"
	"os/exec"
	"path/filepath"
)

// wrapNative applies Linux's own sandbox. The project is writable, everything
// else is read-only and the network is closed, so an approved command cannot
// reach out or rewrite the system even though the owner said yes to a build.
func wrapNative(cmd *exec.Cmd, projectRoot string, network, keepSettings bool, writable []string) SandboxMode {
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return SandboxNone
	}
	args := []string{"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp",
		// Give compilers a writable cache and temp inside the sandbox; the home
		// directory is read-only, so Go's default cache location fails a build.
		"--setenv", "GOCACHE", "/tmp/gocache",
		"--setenv", "GOTMPDIR", "/tmp",
		"--setenv", "TMPDIR", "/tmp"}
	// The graphics cards this computer has, and where programs look them up.
	cards, _ := filepath.Glob("/dev/nvidia*")
	for _, device := range append(cards, "/dev/dri", "/dev/kfd", "/dev/dxg") {
		args = append(args, "--dev-bind-try", device, device)
	}
	args = append(args, "--ro-bind-try", "/sys", "/sys")
	for _, d := range []string{"/usr", "/bin", "/sbin", "/etc", "/lib", "/lib64", "/opt"} {
		if info, statErr := os.Stat(d); statErr == nil && info.IsDir() {
			args = append(args, "--ro-bind", d, d)
		}
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		args = append(args, "--ro-bind", home, home)
		// Keys and logins are hidden: an empty folder or file in their place.
		for _, place := range secretPlaces {
			path := filepath.Join(home, place)
			if info, err := os.Stat(path); err == nil {
				if info.IsDir() {
					args = append(args, "--tmpfs", path)
				} else {
					args = append(args, "--ro-bind", "/dev/null", path)
				}
			}
		}
	}
	if home != "" {
		// What a package manager downloads, and Mr. Code's own folder for tools
		// that would keep their cache in the home folder.
		for _, dir := range storeFolders {
			path := filepath.Join(home, dir)
			args = append(args, "--bind-try", path, path)
		}
		if dir := toolCache(); dir != "" {
			args = append(args, "--bind", dir, dir)
		}
		for _, path := range closedChats(projectRoot) {
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				args = append(args, "--tmpfs", path)
			} else if err == nil {
				args = append(args, "--ro-bind", "/dev/null", path)
			}
		}
	}
	// The home folder is where Mr. Code is started, never a project: it stays
	// read-only even when it is the folder Mr. Code was opened in.
	if projectRoot != "" {
		bind := "--bind"
		if !writableFolder(projectRoot) {
			bind = "--ro-bind"
		}
		args = append(args, bind, projectRoot, projectRoot)
		args = append(args, "--chdir", projectRoot)
	}
	for _, dir := range writable {
		if writableFolder(dir) {
			args = append(args, "--bind", dir, dir)
		}
	}
	// Git's hooks, and the settings unless the owner approved this git step,
	// run code later outside the sandbox. Linux closes those that exist.
	guarded := gitHookFolders(projectRoot)
	if keepSettings {
		guarded = append(guarded, gitSettingsFiles(projectRoot)...)
	}
	for _, rel := range append(RulesFiles(projectRoot), IgnoreFile) {
		guarded = append(guarded, filepath.Join(projectRoot, rel))
	}
	guarded = append(guarded, envFiles(projectRoot)...)
	for _, place := range guarded {
		if _, err := os.Stat(place); err == nil {
			args = append(args, "--ro-bind", place, place)
		}
	}
	// What the owner keeps private is hidden: an empty folder or file in its place.
	for _, rel := range IgnoredPaths(projectRoot) {
		path := filepath.Join(projectRoot, filepath.FromSlash(rel))
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			args = append(args, "--tmpfs", path)
		} else if err == nil {
			args = append(args, "--ro-bind", "/dev/null", path)
		}
	}
	// No --share-net: the network stays closed. The old code passed it, which
	// left the one hole this is meant to close.
	if !network {
		args = append(args, "--unshare-net")
	}
	args = append(args, "--die-with-parent", "--")
	args = append(args, cmd.Args...)
	cmd.Path = bwrap
	cmd.Args = append([]string{bwrap}, args...)
	return SandboxBubblewrap
}
