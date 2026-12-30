//go:build !windows

package tools

import (
	"os/exec"
	"syscall"
)

// stopWhole makes stopping a command stop every program it started too. Its
// own session leaves it no terminal: nothing it starts can write over Mr.
// Code's screen or wait there for typing nobody sees.
func stopWhole(cmd *exec.Cmd) {
	ownSession(cmd)
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}

// ownSession starts a program in a session of its own, with no terminal.
func ownSession(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
}

// stayInPlace: the sandbox of this system keeps folders in place itself.
func stayInPlace(*exec.Cmd) (release func()) { return func() {} }
