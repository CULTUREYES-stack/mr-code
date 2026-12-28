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
	m.refreshTranscript()
	if shown := ansi.Strip(m.transcript); !strings.Contains(shown, "1h") {
		t.Fatalf("how long it runs is not shown:\n%s", shown)
	}
}

// A check that is quiet for long is told to the owner: which one, for how long,
// and that nothing is asked of them.
func TestAQuietCheckIsToldInWords(t *testing.T) {
	for card, idle := range map[bool]string{false: "no processor used", true: "no graphics card used"} {
		if got := quietCheck("go test ./...", 12*time.Minute, card); !strings.Contains(got, "`go test ./...` · 12 min · ") || !strings.Contains(got, idle) || !strings.Contains(got, "nothing is needed from you") {
			t.Errorf("%t: %s", card, got)
		}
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
