//go:build windows

package tools

import (
	"os/exec"
)

func sandboxCommand(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = nil
}
