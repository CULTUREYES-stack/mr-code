//go:build !darwin && !windows

package tools

import (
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
func wrapNative(cmd *exec.Cmd, projectRoot string, network, keepSettings bool, writable []string) SandboxMode {
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return SandboxNone
	}
	// Its own process list, so no command reads Mr. Code's environment, and its
	// own session, so none types into the terminal; stopping it ends all of it.
	args := []string{"--unshare-pid", "--new-session", "--die-with-parent", "--proc", "/proc", "--dev", "/dev",
		"--setenv", "GOTMPDIR", "/tmp",
		"--setenv", "TMPDIR", "/tmp"}
	// /tmp is the project's own and stays between its commands, as on a Mac.
	// It lives in the project's own box, which other projects never see.
	if _, own := otherProjects(projectRoot); own != "" && projectRoot != "" {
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
	home, _ := os.UserHomeDir()
	if home == "" {
		bindProject()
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
		// What stays hidden goes on last, so no folder opened above uncovers
		// it. Keys and logins: an empty folder or file in their place.
		hide := func(path string) {
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				args = append(args, "--tmpfs", path)
			} else if err == nil {
				args = append(args, "--ro-bind", "/dev/null", path)
			}
		}
		for _, place := range secretPlaces {
			hide(filepath.Join(home, place))
		}
		// One project never reads another's chats: only its own stay open.
		hidden, own := otherProjects(projectRoot)
		for _, place := range hidden {
			hide(place)
		}
		if info, err := os.Stat(own); own != "" && err == nil && info.IsDir() {
			args = append(args, "--ro-bind", own, own)
			for _, name := range ownKeys {
				hide(filepath.Join(own, name))
			}
		}
		for _, path := range closedChats(projectRoot) {
			hide(path)
		}
	}
	if projectRoot != "" {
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
	for _, rel := range closedToCommands(projectRoot) {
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

// boxStarts tries once whether this system lets the box start: one that is
// installed may still be refused, inside a container for example.
var boxStarts = sync.OnceValue(func() bool {
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	return exec.CommandContext(ctx, "bwrap", "--dev-bind", "/", "/", "--", "/bin/sh", "-c", "true").Run() == nil
})
