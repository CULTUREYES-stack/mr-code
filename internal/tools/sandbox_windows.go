//go:build windows

package tools

import "os/exec"

// wrapNative reports the truth on Windows: there is no in-process file sandbox
// yet, so a command runs with the owner's account. The note beside the approval
// says exactly that. Real isolation on Windows is `--sandbox-image`, which is a
// container and behaves like every other system.
//
// This is a gap, not a decision. It is listed as not built until a native
// restricted-process sandbox exists.
func wrapNative(cmd *exec.Cmd, projectRoot, hiddenRoot string, network, keepSettings bool, writable []string) SandboxMode {
	_, _, _, _ = cmd, projectRoot, network, writable
	return SandboxNone
}

// keepOutNative does nothing here, for the same reason: a change to a file in
// work is noticed after the command.
func keepOutNative(*exec.Cmd, SandboxMode, string, []string) bool { return false }
