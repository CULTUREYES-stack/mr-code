package tools

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Unreadable says why the shell that runs a check cannot read a command, or
// "" when it can. Nothing of the command runs.
func (p *Project) Unreadable(ctx context.Context, command string) string {
	ctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	var cmd *exec.Cmd
	if runtime.GOOS != "windows" {
		// The same choice of shell as RunCommand makes for a check.
		script := `if ! (set -o pipefail) 2>/dev/null && command -v bash >/dev/null 2>&1; then exec bash -n -c "$1"; fi
exec /bin/sh -n -c "$1"`
		cmd = exec.CommandContext(ctx, "/bin/sh", "-c", script, "mrcode-check", command)
	} else if p.SandboxImage != "" {
		return "" // the container's own shell reads it
	} else {
		script := "$faults = $null; [void][System.Management.Automation.Language.Parser]::ParseInput('" + strings.ReplaceAll(command, "'", "''") +
			"', [ref]$null, [ref]$faults); if ($faults.Count) { [Console]::Error.WriteLine($faults[0].Message); exit 2 }"
		cmd = exec.CommandContext(ctx, WindowsShell(), "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", encodedScript(script))
	}
	cmd.Env = CommandEnv(nil)
	said, err := cmd.CombinedOutput()
	if _, ended := err.(*exec.ExitError); !ended || ctx.Err() != nil {
		return ""
	}
	return strings.TrimSpace(strings.ToValidUTF8(string(said), ""))
}
