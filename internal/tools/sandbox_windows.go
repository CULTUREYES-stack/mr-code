//go:build windows

package tools

import (
	"os/exec"
)

// sandboxCommand is a no-op on Windows. There is no in-process file sandbox for
// Windows in Mr. Code; a restricted token / job-object isolation is not implemented.
// Commands run with the owner's account permissions. For real isolation, use
// --sandbox-image=IMAGE (a local Docker/Podman container). The doctor and the
// approval prompt state this plainly rather than implying a sandbox that is not
// there.
func sandboxCommand(cmd *exec.Cmd, projectRoot string) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = nil
}
