//go:build darwin

package tools

import (
	"os/exec"
)

// wrapNative applies macOS's own sandbox. Reads stay broad because a build needs
// the toolchain; writes are limited to the project and temp, and the network is
// closed, which is the part that matters: a command cannot quietly send the
// owner's code anywhere.
func wrapNative(cmd *exec.Cmd, projectRoot string) SandboxMode {
	exe, err := exec.LookPath("sandbox-exec")
	if err != nil {
		return SandboxNone
	}
	profile := `(version 1)
(deny default)
(allow file-read*)
(allow file-write* (subpath "/dev") (subpath "/tmp") (subpath "/private/tmp"))
(allow process-exec)
(allow process-fork)
(allow signal)
(allow sysctl-read)
(allow mach-lookup)
`
	if projectRoot != "" {
		profile += `(allow file-write* (subpath "` + projectRoot + `"))
`
	}
	// The rule that makes this worth having: no outbound network.
	profile += `(deny network*)
`
	args := append([]string{"-p", profile, cmd.Path}, cmd.Args[1:]...)
	cmd.Path = exe
	cmd.Args = append([]string{"sandbox-exec"}, args...)
	return SandboxSeatbelt
}
