package tools

import (
	"os/exec"
	"strconv"
)

// stopWhole makes stopping a command stop every program it started too.
func stopWhole(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid)).Run() == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
}

// ownSession: a Windows program has no terminal to share with the screen.
func ownSession(*exec.Cmd) {}
