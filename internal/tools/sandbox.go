package tools

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// SandboxMode says what protection a command actually had. It is reported to the
// owner rather than guessed at: "we have a sandbox" is worthless if nobody can
// say which kind is running.
type SandboxMode string

const (
	SandboxNone       SandboxMode = "none"
	SandboxSeatbelt   SandboxMode = "seatbelt"
	SandboxBubblewrap SandboxMode = "bubblewrap"
	SandboxContainer  SandboxMode = "container"
)

// sandbox wraps an approved command in the strongest protection this machine can
// give, and reports which one ran. One function, one decision: what is actually
// available here, used on what actually ran.
//
// On by default. An approved command should not be able to rewrite the home
// folder or reach the network merely because the owner pressed Y on something
// else. `MRCODE_SANDBOX=off` is the owner's explicit way out, and the note then
// says so plainly instead of implying protection that is not there.
func sandbox(cmd *exec.Cmd, projectRoot, image string) (SandboxMode, string) {
	if cmd == nil {
		return SandboxNone, ""
	}
	if os.Getenv("MRCODE_SANDBOX") == "off" {
		return SandboxNone, ""
	}
	// A container is the only isolation that behaves the same everywhere, so it
	// is preferred whenever the owner named an image.
	if image != "" {
		if _, err := exec.LookPath("docker"); err == nil && os.Getuid() > 0 &&
			!strings.Contains(projectRoot, ":") && !strings.HasPrefix(image, "-") {
			name := fmt.Sprintf("mrcode-%d-%d", os.Getpid(), time.Now().UnixNano())
			args := []string{"run", "--rm", "--name", name, "--pull=never", "--network=none", "--read-only",
				"--cap-drop=ALL", "--security-opt=no-new-privileges",
				"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
				"--tmpfs", "/tmp:rw,nosuid,nodev", "--env", "HOME=/tmp",
				"--volume", projectRoot + ":/workspace:rw", "--workdir", "/workspace",
				image, "/bin/sh", "-c", strings.Join(cmd.Args[2:], " ")}
			cmd.Path, cmd.Args = "docker", append([]string{"docker"}, args...)
			return SandboxContainer, name
		}
	}
	// Otherwise the platform's own tool, if it is installed.
	return wrapNative(cmd, projectRoot), ""
}

// sandboxNote is the sentence shown beside a command, so the owner always knows
// what ran and what it could reach.
func sandboxNote(mode SandboxMode) string {
	switch mode {
	case SandboxSeatbelt:
		return "sandboxed: writes limited to the project and temp folders, network closed"
	case SandboxBubblewrap:
		return "sandboxed: project writable, the rest read-only, network closed"
	case SandboxContainer:
		return "in a container: no network, only the project mounted"
	}
	return "not sandboxed: this ran with your account's full access"
}
