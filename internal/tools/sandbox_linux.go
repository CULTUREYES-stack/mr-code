//go:build !darwin && !windows

package tools

import (
	"os"
	"os/exec"
)

// wrapNative applies Linux's own sandbox. The project is writable, everything
// else is read-only and the network is closed, so an approved command cannot
// reach out or rewrite the system even though the owner said yes to a build.
func wrapNative(cmd *exec.Cmd, projectRoot string) SandboxMode {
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
	for _, d := range []string{"/usr", "/bin", "/sbin", "/etc", "/lib", "/lib64", "/opt"} {
		if info, statErr := os.Stat(d); statErr == nil && info.IsDir() {
			args = append(args, "--ro-bind", d, d)
		}
	}
	if home, homeErr := os.UserHomeDir(); homeErr == nil && home != "" {
		args = append(args, "--ro-bind", home, home)
	}
	if projectRoot != "" {
		args = append(args, "--bind", projectRoot, projectRoot)
		args = append(args, "--chdir", projectRoot)
	}
	// No --share-net: the network stays closed. The old code passed it, which
	// left the one hole this is meant to close.
	args = append(args, "--unshare-net", "--die-with-parent", "--")
	args = append(args, cmd.Args...)
	cmd.Path = bwrap
	cmd.Args = append([]string{bwrap}, args...)
	return SandboxBubblewrap
}
