//go:build !windows

package tools

import (
	"os/exec"
	"syscall"
)

// stopWhole makes stopping a command stop every program it started too.
func stopWhole(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
