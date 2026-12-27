package tools

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestSilentSuccessSaysSo covers the failure seen in a real run: a command that
// succeeded with no output left the model to fill the silence, and it invented
// an error that never happened.
func TestSilentSuccessSaysSo(t *testing.T) {
	p := &Project{Root: t.TempDir(), ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	r, err := p.RunCommand(context.Background(), "cd .", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, rest, _ := strings.Cut(r.Content, "\n"); strings.TrimSpace(rest) == "" {
		t.Fatalf("a silent success gave the model nothing to read: %q", r.Content)
	}
	if !strings.Contains(r.Content, "(exit 0)") && !strings.Contains(r.Content, "succeeded") {
		t.Fatalf("the result does not say it succeeded: %q", r.Content)
	}
}

// TestQuietFailureSaysSo covers the other side: a command with no output that
// fails must not look like a success.
func TestQuietFailureSaysSo(t *testing.T) {
	p := &Project{Root: t.TempDir(), ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	r, err := p.RunCommand(context.Background(), "exit 1", 10*time.Second)
	if err == nil || !strings.Contains(r.Content+err.Error(), "exit") {
		t.Fatalf("a failing command does not say how it ended: %q %v", r.Content, err)
	}
}
