//go:build !darwin && !windows

package tools

import (
	"os/exec"
)

func sandboxCommand(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return
	}
	args := []string{
		"--ro-bind", "/usr", "/usr",
		"--ro-bind", "/lib", "/lib",
		"--ro-bind", "/lib64", "/lib64",
		"--ro-bind", "/bin", "/bin",
		"--ro-bind", "/etc", "/etc",
		"--unshare-all",
		"--share-net",
		"--die-with-parent",
	}
	args = append(args, cmd.Args...)
	cmd.Path = bwrap
	cmd.Args = append([]string{bwrap}, args...)
}
