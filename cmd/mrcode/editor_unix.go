//go:build !windows

package main

import (
	"os/exec"
	"strings"
)

// editorCommand opens a file in the owner's editor. The setting may carry its
// own arguments, so the shell reads it.
func editorCommand(editor, path string) *exec.Cmd {
	return exec.Command("/bin/sh", "-c", editor+" '"+strings.ReplaceAll(path, "'", `'\''`)+"'")
}
