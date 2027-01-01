package main

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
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

// A check Mr. Code runs itself that stands still is told to Main as standing
// still, with how to end it, in every note until it ends; when it works again
// the note says running, and after it is ended the task is checked again.
func TestACheckThatStandsStillIsToldSoToMain(t *testing.T) {
	m := testModel()
	m.laneInit()
	start := func() *bgLane {
		return m.openLane(context.Background(), ownCheckLane, "1", true, func(ctx context.Context) (agent.ToolResult, error) {
			<-ctx.Done()
			return agent.ToolResult{}, ctx.Err()
		})
	}
	l := start()
	if got := m.checkNote(); !strings.Contains(got, "own check is running") || strings.Contains(got, "done nothing") {
		t.Fatalf("a running check is noted as %q", got)
	}
	m.checkStuck(4 * time.Minute)
	for i := 0; i < 3; i++ {
		got := m.checkNote()
		if !strings.Contains(got, "done nothing for 4 minutes") || !strings.Contains(got, `stop_lane with "`+l.id+`"`) || strings.Contains(got, "is running") {
			t.Fatalf("note %d to Main about a standing check: %q", i+1, got)
		}
	}
	m.checkStuck(0)
	if got := m.checkNote(); !strings.Contains(got, "is running") {
		t.Fatalf("a check working again is noted as %q", got)
	}
	l.stop()
	<-l.doneCh
	m.lanes.drop(l.id)
	if got := m.checkNote(); got != "" {
		t.Fatalf("after the check ended the note is %q", got)
	}
	// The task is still open, so its check runs again: the new one is noted
	// as running.
	l = start()
	if got := m.checkNote(); !strings.Contains(got, "is running") {
		t.Fatalf("the check run again is noted as %q", got)
	}
	l.stop()
	<-l.doneCh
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
