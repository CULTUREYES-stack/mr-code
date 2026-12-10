package tools

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestSandboxIsOnByDefault covers the rule the owner set: safety is not an option
// the owner has to know to switch on. An approved command has no network unless
// the owner says so, on every system that can provide it.
func TestSandboxIsOnByDefault(t *testing.T) {
	p := &Project{Root: t.TempDir(), ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	got, err := p.RunCommand(context.Background(), "true", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.Content, "not sandboxed") {
		t.Skip("this system has no sandbox tool installed; the note says so, which is the honest answer")
	}
	if !strings.Contains(got.Content, "sandboxed") && !strings.Contains(got.Content, "container") {
		t.Fatalf("a command ran with no protection and did not say so: %q", got.Content)
	}
}

// TestSandboxClosesTheNetwork covers the part that matters: an approved build
// cannot quietly send the project somewhere.
func TestSandboxClosesTheNetwork(t *testing.T) {
	if sandboxAvailableForTest() == SandboxNone {
		t.Skip("no sandbox on this system")
	}
	p := &Project{Root: t.TempDir(), ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	got, err := p.RunCommand(context.Background(), "curl -s --max-time 3 https://example.com >/dev/null && echo REACHED || echo BLOCKED", 15*time.Second)
	if err != nil {
		t.Skip("curl is not installed here")
	}
	if !strings.Contains(got.Content, "BLOCKED") {
		t.Fatalf("the network was reachable from a sandboxed command: %q", got.Content)
	}
}

// TestSandboxCanBeTurnedOff covers the owner's explicit way out.
func TestSandboxCanBeTurnedOff(t *testing.T) {
	t.Setenv("MRCODE_SANDBOX", "off")
	if got := sandboxAvailableForTest(); got != SandboxNone {
		t.Fatalf("turning the sandbox off gave %q", got)
	}
}

// sandboxAvailableForTest asks the same decision the runner uses, without
// running anything.
func sandboxAvailableForTest() SandboxMode {
	cmd := exec.Command("/bin/sh", "-c", "true")
	mode, _ := sandbox(cmd, "", "")
	return mode
}
