package tools

import (
	"context"
	"runtime"
	"testing"
	"time"
)

// A command the model asked for may run longer than the default, without
// loosening the limit for every later command.
func TestPerCallTimeout(t *testing.T) {
	p := &Project{Root: t.TempDir(), CommandTimeout: 20 * time.Millisecond, ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	if _, err := p.RunCommand(context.Background(), "sleep 1", 20*time.Second); err != nil {
		t.Fatalf("a command within its own timeout was stopped: %v", err)
	}
	if p.CommandTimeout != 20*time.Millisecond {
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

// A check runs the way CI runs it: every step must succeed, a pipeline fails
// when any step fails, and an expected failure is written with "!".
func TestCheckRunsLikeCI(t *testing.T) {
	p := &Project{Root: t.TempDir()}
	ctx := OwnerCommand(context.Background())
	expected := "! git hash-object missing && echo ok"
	if runtime.GOOS == "windows" {
		expected = "try { git hash-object missing } catch {}; $global:LASTEXITCODE = 0; echo ok"
	}
	for command, pass := range map[string]bool{"git hash-object missing; echo finished": false, "git hash-object missing | git hash-object --stdin": false, expected: true} {
		r, err := p.RunCommand(ProofCommand(ctx), command, 0)
		if passed := err == nil && !r.IsError; passed != pass {
			t.Fatalf("%q: passed=%v, want %v (%+v %v)", command, passed, pass, r, err)
		}
	}
}

// The limit counts the command alone: a copy for undo that takes longer than
// it stops nothing.
func TestTheLimitCountsTheCommandAlone(t *testing.T) {
	p := gitProject(t, map[string]string{"a.txt": "a\n"})
	release, err := p.holdHistory()
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(700*time.Millisecond, release)
	if result, err := p.RunCommand(t.Context(), "echo done", 500*time.Millisecond); err != nil || result.Execution.Status != "passed" {
		t.Fatalf("%v %+v", err, result)
	}
}
