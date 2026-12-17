package main

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// A command that does not end is told to the owner once, and never while it is
// the owner who is waited for.
func TestALongCommandIsToldOnce(t *testing.T) {
	const told = "Still running after 5 minutes"
	m := testModel()
	m.busy, m.width, m.height = true, 100, 40
	m.blocks = []transcriptBlock{{kind: "tool", title: "Run node --test", toolName: "run_command", toolState: "Running", started: time.Now().Add(-time.Minute)}}
	m.handleTick()
	if len(m.blocks) != 1 {
		t.Fatal("a command of one minute was called slow")
	}
	m.blocks[0].started = time.Now().Add(-slowAfter)
	m.pending = &approvalMsg{}
	m.handleTick()
	if len(m.blocks) != 1 {
		t.Fatal("told while the owner's answer was waited for")
	}
	m.pending = nil
	m.handleTick()
	m.handleTick()
	if shown := ansi.Strip(m.transcript); strings.Count(shown, told) != 1 || !strings.Contains(shown, "Run node --test") || !strings.Contains(shown, "Esc") {
		t.Fatalf("the owner was not told once:\n%s", shown)
	}
	// Mr. Code's own check has no step on screen.
	m.blocks = nil
	atomic.StoreInt64(&m.ownCheckAt, time.Now().Add(-slowAfter).UnixNano())
	atomic.StoreInt32(&m.ownChecks, 1)
	m.handleTick()
	if shown := ansi.Strip(m.transcript); !strings.Contains(shown, told) || !strings.Contains(shown, "Mr. Code's check") {
		t.Fatalf("a long check was not told:\n%s", shown)
	}
}

// Work that ends with a task open did not fail, and is not called a failure.
func TestAnOpenTaskIsNotAFailure(t *testing.T) {
	m := testModel()
	m.working, m.busy, m.width, m.height = true, true, 100, 40
	m.Update(turnDoneMsg{err: errors.Join(errOpenCheck)})
	if shown := ansi.Strip(m.transcript); !strings.Contains(shown, "Nothing failed.") || strings.Contains(shown, "The step failed") {
		t.Fatalf("an open task reads as a failure:\n%s", shown)
	}
}
