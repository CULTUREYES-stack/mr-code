//go:build !darwin && !windows

package tools

import (
	"os"
	"os/exec"
)

func sandboxCommand(cmd *exec.Cmd, projectRoot string) {
	if cmd == nil {
		return
	}
	bwrap, bwErr := exec.LookPath("bwrap")
	if bwErr != nil {
		return
	}
	args := []string{
		"--ro-bind", "/usr", "/usr",
		"--ro-bind", "/lib", "/lib",
		"--ro-bind", "/lib64", "/lib64",
		"--ro-bind", "/bin", "/bin",
		"--ro-bind", "/etc", "/etc",
		"--proc", "/proc",
		"--dev", "/dev",
		"--tmpfs", "/tmp",
	}
	if projectRoot != "" {
		args = append(args, "--bind", projectRoot, projectRoot)
	}
	args = append(args, "--unshare-all", "--die-with-parent")
	args = append(args, cmd.Args...)
	cmd.Path = bwrap
	cmd.Args = append([]string{bwrap}, args...)
}