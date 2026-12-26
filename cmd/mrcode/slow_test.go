package main

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// How long a step runs is shown beside it; nobody is told it may be stuck.
func TestALongCommandIsNotCalledStuck(t *testing.T) {
	m := testModel()
	m.busy, m.width, m.height = true, 100, 40
	m.blocks = []transcriptBlock{{kind: "tool", title: "Run node --test", toolName: "run_command", toolState: "Running", started: time.Now().Add(-time.Hour)}}
	atomic.StoreInt32(&m.ownChecks, 1)
	m.handleTick()
	if len(m.blocks) != 1 {
		t.Fatalf("a running command brought a notice: %+v", m.blocks[1:])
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
