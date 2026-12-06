//go:build windows

package tools

import (
	"os/exec"
	"syscall"
)

func sandboxCommand(cmd *exec.Cmd, projectRoot string) {
	if cmd == nil || cmd.SysProcAttr != nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
}