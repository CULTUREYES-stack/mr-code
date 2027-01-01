//go:build !darwin && !windows

package tools

import (
	"cmp"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// wrapNative applies Linux's own sandbox. The project is writable, everything
// else is read-only and the network is closed, so an approved command cannot
// reach out or rewrite the system even though the owner said yes to a build.
func wrapNative(cmd *exec.Cmd, projectRoot, hiddenRoot string, network, keepSettings bool, writable []string) SandboxMode {
	// The project's own state and private files follow the real project, even
	// when the box is around a copy.
	stateRoot := cmp.Or(hiddenRoot, projectRoot)
	bwrap, err := exec.LookPath("bwrap")
	if err != nil || !fullBoxStarts() {
		return SandboxNone
	}
	// Its own process list, so no command reads Mr. Code's environment, and its
	// own session, so none types into the terminal; stopping it ends all of it.
	args := []string{"--unshare-pid", "--new-session", "--die-with-parent", "--proc", "/proc", "--dev", "/dev",
		"--setenv", "GOTMPDIR", "/tmp",
		"--setenv", "TMPDIR", "/tmp"}
	// /tmp is the project's own and stays between its commands, as on a Mac.
	// It lives in the project's own box, which other projects never see.
	if _, own := otherProjects(stateRoot); own != "" && projectRoot != "" {
		tmp := filepath.Join(own, "tmp")
		if os.MkdirAll(tmp, 0o700) == nil {
			args = append(args, "--bind", tmp, "/tmp")
		} else {
			args = append(args, "--tmpfs", "/tmp")
		}
	} else {
		args = append(args, "--tmpfs", "/tmp")
	}
	// The graphics cards this computer has, and where programs look them up.
	cards, _ := filepath.Glob("/dev/nvidia*")
	for _, device := range append(cards, "/dev/dri", "/dev/kfd", "/dev/dxg") {
		args = append(args, "--dev-bind-try", device, device)
	}
	args = append(args, "--ro-bind-try", "/sys", "/sys")
	for _, d := range []string{"/usr", "/bin", "/sbin", "/etc", "/lib", "/lib64", "/opt", "/var", "/snap", "/nix"} {
		if info, statErr := os.Stat(d); statErr == nil && info.IsDir() {
			args = append(args, "--ro-bind", d, d)
		}
	}
	// Where /etc/resolv.conf points on most systems, so names are found once
	// the network is open; the rest of /run (the owner's sockets) stays out.
	for _, d := range []string{"/run/systemd/resolve", "/run/NetworkManager", "/run/resolvconf", "/run/current-system"} {
		args = append(args, "--ro-bind-try", d, d)
	}
	// The home folder is where Mr. Code is started, never a project: it stays
	// read-only even when it is the folder Mr. Code was opened in.
	bindProject := func() {
		if projectRoot != "" {
			bind := "--bind"
			if !writableFolder(projectRoot) {
				bind = "--ro-bind"
			}
			args = append(args, bind, projectRoot, projectRoot)
		}
	}
	// The folders the owner opened go on before what stays hidden, so none of
	// them uncovers it.
	bindOpened := func() {
		for _, dir := range writable {
			if writableFolder(dir) {
				args = append(args, "--bind", dir, dir)
			}
		}
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		bindProject()
		bindOpened()
	} else {
		args = append(args, "--ro-bind", home, home)
		// The project goes on before what stays hidden, even when it is the
		// home folder itself.
		bindProject()
		// What a package manager downloads, and Mr. Code's own folder for tools
		// that would keep their cache in the home folder.
		for _, dir := range storeFolders {
			path := filepath.Join(home, dir)
			// Go keeps its build cache in ~/.cache: make it, or Go has nowhere to write.
			if dir == ".cache" {
				_ = os.MkdirAll(path, 0o755)
			}
			args = append(args, "--bind-try", path, path)
		}
		if dir := toolCache(); dir != "" {
			args = append(args, "--bind", dir, dir)
		}
		bindOpened()
		// What stays hidden goes on last, so no folder opened above uncovers
		// it. Keys and logins: an empty folder or file in their place.
		hide := func(path string) {
			info, err := os.Lstat(path)
			if err != nil || info.Mode()&os.ModeSymlink != 0 {
				return // a link is hidden by what it leads to
			}
			if info.IsDir() {
				args = append(args, "--tmpfs", path)
			} else {
				args = append(args, "--ro-bind", "/dev/null", path)
			}
		}
		for _, place := range secretPaths(home) {
			hide(place)
		}
		// One project never reads another's chats: only its own stay open.
		hidden, own := otherProjects(stateRoot)
		for _, place := range hidden {
			hide(place)
		}
		if info, err := os.Stat(own); own != "" && err == nil && info.IsDir() {
			args = append(args, "--ro-bind", own, own)
			for _, name := range ownKeys {
				hide(filepath.Join(own, name))
			}
		}
		for _, path := range closedChats(stateRoot) {
			hide(path)
		}
	}
	if projectRoot != "" {
		args = append(args, "--chdir", projectRoot)
	}
	// Git's hooks, and the settings unless the owner approved this git step,
	// run code later outside the sandbox. Linux closes those that exist.
	hooks, settings := gitPlaces(writable)
	guarded := append(gitHookFolders(projectRoot), hooks...)
	if keepSettings {
		guarded = append(append(guarded, gitSettingsFiles(projectRoot)...), settings...)
	}
	if pointer := gitPointer(projectRoot); pointer != "" {
		guarded = append(guarded, pointer)
	}
	for _, rel := range closedToCommands(projectRoot) {
		guarded = append(guarded, filepath.Join(projectRoot, rel))
	}
	guarded = append(guarded, envFiles(projectRoot)...)
	for _, place := range guarded {
		if _, err := os.Stat(place); err == nil {
			args = append(args, "--ro-bind", place, place)
		}
	}
	// A copy's box keeps the real project read-only, even under a temp folder,
	// and its private files hidden.
	if hiddenRoot != "" && hiddenRoot != projectRoot {
		if _, err := os.Stat(hiddenRoot); err == nil {
			args = append(args, "--ro-bind", hiddenRoot, hiddenRoot)
		}
		for _, rel := range IgnoredPaths(hiddenRoot) {
			path := filepath.Join(hiddenRoot, filepath.FromSlash(rel))
			info, err := os.Lstat(path)
			if err != nil || info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if info.IsDir() {
				args = append(args, "--tmpfs", path)
			} else {
				args = append(args, "--ro-bind", "/dev/null", path)
			}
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
	if !network {
		args = append(args, "--unshare-net")
	}
	args = append(args, "--")
	args = append(args, cmd.Args...)
	cmd.Path = bwrap
	cmd.Args = append([]string{bwrap}, args...)
	return SandboxBubblewrap
}

// keepOutNative closes places to a command.
// shortcut: only a place that exists is closed, and a folder above one can
// still be moved; both are noticed after the command, as on a system without a
// sandbox. Mounting the folders above again would show what is hidden in them.
func keepOutNative(cmd *exec.Cmd, mode SandboxMode, _ string, places []string) bool {
	var binds []string
	for _, place := range places {
		if _, err := os.Stat(place); err == nil {
			binds = append(binds, "--ro-bind", place, place)
		}
	}
	if len(binds) == 0 {
		return false
	}
	if mode == SandboxBubblewrap {
		cmd.Args = slices.Insert(cmd.Args, slices.Index(cmd.Args, "--"), binds...)
		return true
	}
	bwrap, err := exec.LookPath("bwrap")
	if err != nil || !boxStarts() {
		return false
	}
	args := append(append([]string{bwrap, "--dev-bind", "/", "/"}, binds...), "--", cmd.Path)
	cmd.Args = append(args, cmd.Args[1:]...)
	cmd.Path = bwrap
	return true
}

// fullBoxStarts is boxStarts for a command's own box, with its own process
// list: where the system refuses that, a command runs without one and says so.
var fullBoxStarts = sync.OnceValue(func() bool {
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	return exec.CommandContext(ctx, "bwrap", "--unshare-pid", "--new-session", "--die-with-parent", "--ro-bind", "/", "/", "--proc", "/proc", "--dev", "/dev", "--", "/bin/sh", "-c", "true").Run() == nil
})

// boxStarts tries once whether this system lets the box start: one that is
// installed may still be refused, inside a container for example.
var boxStarts = sync.OnceValue(func() bool {
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	return exec.CommandContext(ctx, "bwrap", "--dev-bind", "/", "/", "--", "/bin/sh", "-c", "true").Run() == nil
})
