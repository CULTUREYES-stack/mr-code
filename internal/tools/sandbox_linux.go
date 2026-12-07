//go:build !darwin && !windows

package tools

import (
	"os"
	"os/exec"
)

// sandboxCommand wraps a command in bubblewrap when MRCODE_SANDBOX is set. It is
// opt-in because a wrongly-scoped sandbox silently breaks normal commands. When
// enabled: system dirs and the home directory are read-only, the project and
// /tmp are writable, and networking is preserved (the network control point is
// not yet implemented). Requires bwrap; otherwise the command runs unwrapped.
func sandboxCommand(cmd *exec.Cmd, projectRoot string) {
	if cmd == nil || os.Getenv("MRCODE_SANDBOX") == "" {
		return
	}
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return
	}
	args := []string{"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp"}
	for _, d := range []string{"/usr", "/bin", "/sbin", "/etc", "/lib", "/lib64", "/usr/lib", "/usr/lib64", "/opt", "/var"} {
		if info, statErr := os.Stat(d); statErr == nil && info.IsDir() {
			args = append(args, "--ro-bind", d, d)
		}
	}
	if home, homeErr := os.UserHomeDir(); homeErr == nil && home != "" {
		args = append(args, "--ro-bind", home, home)
	}
	if projectRoot != "" {
		args = append(args, "--bind", projectRoot, projectRoot)
	}
	args = append(args, "--share-net", "--die-with-parent")
	args = append(args, cmd.Args...)
	cmd.Path = bwrap
	cmd.Args = append([]string{bwrap}, args...)
}
