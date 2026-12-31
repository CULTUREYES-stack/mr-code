//go:build !windows

package main

import (
	"os"
	"os/exec"
	"runtime/debug"
	"strings"

	"golang.org/x/sys/unix"
)

// hushErrors keeps what the system itself writes on the error channel off the
// screen while it is drawn: macOS prints there from a command about to start.
// Mr. Code's own errors and a crash still reach the terminal.
func hushErrors() (restore func()) {
	screen := os.Stderr
	fd := int(screen.Fd())
	kept, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 3)
	if err != nil {
		return func() {}
	}
	terminal := os.NewFile(uintptr(kept), screen.Name())
	nowhere, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		terminal.Close()
		return func() {}
	}
	defer nowhere.Close()
	if debug.SetCrashOutput(terminal, debug.CrashOptions{}) != nil || unix.Dup2(int(nowhere.Fd()), fd) != nil {
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
		terminal.Close()
		return func() {}
	}
	os.Stderr = terminal
	return func() {
		_ = unix.Dup2(kept, fd)
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
		os.Stderr = screen
		terminal.Close()
	}
}

// editorCommand opens a file in the owner's editor. The setting may carry its
// own arguments, so the shell reads it.
func editorCommand(editor, path string) *exec.Cmd {
	return exec.Command("/bin/sh", "-c", editor+" '"+strings.ReplaceAll(path, "'", `'\''`)+"'")
}
