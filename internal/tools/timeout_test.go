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
