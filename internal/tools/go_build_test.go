package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestBuildsRunInsideTheSandbox is the check that matters: a sandbox that stops
// a real build is worse than none, because the owner's work fails and the reason
// looks like a broken project. Compilers write to temp and to a cache; both must
// be open while the network stays closed.
func TestBuildsRunInsideTheSandbox(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example\n\ngo 1.21\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not installed")
	}
	p := &Project{Root: dir, ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	if SandboxAvailable() == SandboxNone {
		t.Skip("no sandbox on this system")
	}
	r, err := p.RunCommand(context.Background(), "go build ./...", 90*time.Second)
	if err != nil || !strings.HasPrefix(r.Content, "sandboxed") || !strings.Contains(r.Content, "network closed") || !strings.Contains(r.Content, "(exit 0)") {
		t.Fatalf("a build failed inside the sandbox:\n%s\n%v", r.Content, err)
	}
}
