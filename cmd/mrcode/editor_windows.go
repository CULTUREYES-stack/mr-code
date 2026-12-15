package main

import (
	"os/exec"
	"syscall"
)

// editorCommand opens a file in the owner's editor. The setting may carry its
// own arguments and quotes, so cmd reads the line exactly as written.
func editorCommand(editor, path string) *exec.Cmd {
	cmd := exec.Command("cmd")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /s /c "` + editor + ` "` + path + `""`}
	return cmd
}
