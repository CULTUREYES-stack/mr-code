package main

import (
	"os/exec"
	"syscall"
)

// hushErrors has nothing to do here: only macOS and Linux start a command from
// a copy of Mr. Code that shares its error channel.
func hushErrors() (restore func()) { return func() {} }

// editorCommand opens a file in the owner's editor. The setting may carry its
// own arguments and quotes, so cmd reads the line exactly as written.
func editorCommand(editor, path string) *exec.Cmd {
	cmd := exec.Command("cmd")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /s /c "` + editor + ` "` + path + `""`}
	return cmd
}
