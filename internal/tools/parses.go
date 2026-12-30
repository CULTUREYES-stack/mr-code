package tools

import (
	"context"
	"os"
	"os/exec"
	"regexp"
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
	cmd.Env = CommandEnv(os.Environ())
	said, err := cmd.CombinedOutput()
	if _, ended := err.(*exec.ExitError); !ended || ctx.Err() != nil {
		return ""
	}
	return strings.TrimSpace(strings.ToValidUTF8(string(said), ""))
}

var firstWord = regexp.MustCompile(`^\s*([\w.+-]+:?)(?:\s|$)`)

// powerShellWords are PowerShell's own, which it does not list as commands.
var powerShellWords = regexp.MustCompile(`(?i)^(if|for|foreach|while|do|switch|try|throw|exit|return|function|param|begin|process|end|trap|using)$`)

// NoProgram is the word a command begins with when this computer has no such
// program, or "".
func (p *Project) NoProgram(ctx context.Context, command string) string {
	first := firstWord.FindStringSubmatch(command)
	if first == nil {
		return ""
	}
	ctx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	args := []string{"/bin/sh", "-c", `command -v "$1" >/dev/null 2>&1 || exit 3`, "mrcode-check", first[1]}
	if p.SandboxImage != "" { // the container's own programs run it
		args = append([]string{"docker", "run", "--rm", "--pull=never", "--network=none", p.SandboxImage}, args...)
	} else if runtime.GOOS == "windows" {
		if powerShellWords.MatchString(first[1]) {
			return ""
		}
		args = []string{WindowsShell(), "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand",
			encodedScript("if (-not (Get-Command -Name '" + first[1] + "' -ErrorAction SilentlyContinue)) { exit 3 }")}
	}
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir, cmd.Env = p.Root, CommandEnv(os.Environ())
	if ended, ok := cmd.Run().(*exec.ExitError); !ok || ended.ExitCode() != 3 || ctx.Err() != nil {
		return ""
	}
	return first[1]
}
