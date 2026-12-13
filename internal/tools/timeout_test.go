package tools

import (
	"context"
	"testing"
	"time"
)

// A command the model asked for may run longer than the default, without
// loosening the limit for every later command.
func TestPerCallTimeout(t *testing.T) {
	p := &Project{Root: t.TempDir(), ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	if _, err := p.RunCommand(context.Background(), "sleep 1", 5*time.Second); err != nil {
		t.Fatalf("a command within its own timeout was stopped: %v", err)
	}
	if p.CommandTimeout != 0 {
		t.Fatalf("the one-off timeout leaked into the project: %v", p.CommandTimeout)
	}
}

func TestLockedCheckWaitsForTheCommandInsteadOfTheDefaultTimeout(t *testing.T) {
	p := &Project{Root: t.TempDir(), CommandTimeout: 20 * time.Millisecond,
		ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result, err := p.RunCommand(ProofCommand(ctx), "sleep 0.15", 0)
	if err != nil || result.Execution == nil || result.Execution.Status != "passed" {
		t.Fatalf("default timeout interrupted the locked check: %+v, %v", result, err)
	}
}
