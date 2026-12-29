//go:build windows

package tools

import "os/exec"

// wrapNative has no sandbox to apply on Windows: the command runs with the
// owner's account, and the note says so. `--sandbox-image` isolates it.
// shortcut: no native box on Windows; add a restricted process.
func wrapNative(cmd *exec.Cmd, projectRoot, hiddenRoot string, network, keepSettings bool, writable []string) SandboxMode {
	_, _, _, _ = cmd, projectRoot, network, writable
	return SandboxNone
}

// keepOutNative does nothing here, for the same reason: a change to a file in
// work is noticed after the command.
func keepOutNative(*exec.Cmd, SandboxMode, string, []string) bool { return false }
