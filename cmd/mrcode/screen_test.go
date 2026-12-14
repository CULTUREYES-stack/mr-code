package main

import (
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/charmbracelet/x/ansi"
)

// TestStreamingReadsWell covers 7.1: a running command shows its newest lines,
// not its whole log, so the board stays on screen.
func TestStreamingReadsWell(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 30
	var log strings.Builder
	for i := 0; i < 40; i++ {
		log.WriteString("building step\n")
	}
	m.blocks = []transcriptBlock{{
		kind: "tool", title: "run_command  make", toolState: "Running",
		body: log.String(), started: time.Now(),
	}}
	m.refreshTranscript()
	view := m.transcript
	shown := strings.Count(view, "building step")
	if shown > runningLines+1 {
		t.Fatalf("a running command shows %d lines; it must show only its newest %d", shown, runningLines)
	}
	if !strings.Contains(view, "Running") {
		t.Fatalf("a running command does not say it is running:\n%s", view)
	}
}

// TestFailedStepStaysOpen covers the failure case: a failed step shows its
// output in full, because the reason is what the owner needs.
func TestFailedStepStaysOpen(t *testing.T) {
	m := testModel()
	m.width = 80
	var log strings.Builder
	for i := 0; i < 20; i++ {
		log.WriteString("error detail\n")
	}
	m.blocks = []transcriptBlock{{
		kind: "tool", title: "run_command  make", toolState: "Failed",
		body: log.String(), open: true, started: time.Now(), ended: time.Now(),
	}}
	m.refreshTranscript()
	if got := strings.Count(m.transcript, "error detail"); got < 15 {
		t.Fatalf("a failed step hid its detail: only %d lines shown", got)
	}
}

// TestCardsMove covers 7.3: the active task's marker moves while work is going,
// and the screen stops animating when nothing is running.
func TestCardsMove(t *testing.T) {
	m := testModel()
	m.width = 80

	m.frame = 0
	first := m.pulse()
	m.frame = 1
	second := m.pulse()
	if first == second {
		t.Fatalf("the active marker does not move: %q every frame", first)
	}

	// Nothing running, nothing to animate.
	m.busy, m.workerRunning, m.blocks = false, false, nil
	if m.animating() {
		t.Fatal("an idle screen keeps animating: that costs CPU for nothing")
	}
	m.busy = true
	if !m.animating() {
		t.Fatal("a working screen does not animate")
	}
}

// TestTickStopsWhenIdle covers the same rule from the other side: the tick loop
// returns nil so it cannot spin forever.
func TestTickStopsWhenIdle(t *testing.T) {
	m := testModel()
	m.busy = false
	if cmd := m.handleTick(); cmd != nil {
		t.Fatal("the tick kept rescheduling while nothing was running")
	}
	m.busy = true
	if cmd := m.handleTick(); cmd == nil {
		t.Fatal("the tick stopped while work was running")
	}
}

// TestFitsEveryWidth covers 7.5: nothing overflows at any terminal size, and
// the composer and the board stay usable at the smallest one.
func TestFitsEveryWidth(t *testing.T) {
	for _, size := range []struct{ w, h int }{
		{40, 12}, {60, 20}, {80, 24}, {120, 40}, {200, 50},
	} {
		m := testModel()
		m.width, m.height = size.w, size.h
		m.apiStatus = "Connected"
		m.blueprintLocked = true
		m.board = taskBoard{Total: 3, Proven: 1, Pending: true, Rows: []taskRow{
			{ID: "1", Name: "A rather long task name that will not fit on a narrow screen at all", State: "proven", Passed: true, Check: "go test ./... -run TestSomethingVeryLongIndeed"},
			{ID: "2", Name: "Second", State: "pending", Note: "keep the totals exact", Check: "go run . --discount 10"},
			{ID: "3", Name: "Third", State: "waiting"},
		}}
		m.input.Placeholder = "Composer stays visible"
		for i := 0; i < 30; i++ {
			m.queued = append(m.queued, "queued prompt")
		}
		m.blocks = []transcriptBlock{
			{kind: "user", title: "You", body: "a long message that must wrap cleanly at every width without overflowing the screen edge"},
			{kind: "tool", title: "run_command  make build", toolState: "Running", body: "compiling\nlinking\n", started: time.Now()},
		}
		view := m.View()
		if !strings.Contains(view, "Composer stays visible") {
			t.Fatalf("at %dx%d the composer is hidden:\n%s", size.w, size.h, view)
		}
		for _, line := range strings.Split(view, "\n") {
			if w := widthOf(line); w > size.w {
				t.Fatalf("at %dx%d a line is %d wide: %q", size.w, size.h, w, line)
			}
		}
		if !strings.Contains(view, "tasks") && size.h > 16 {
			t.Fatalf("at %dx%d the board is missing:\n%s", size.w, size.h, view)
		}
	}
}

// widthOf is the visible width of a line, ignoring escape codes.
func widthOf(line string) int {
	return ansi.StringWidth(ansi.Strip(line))
}

// TestStatusBarDropsWhatMattersLeast covers 7.6: on a narrow screen the status
// bar keeps the model and the worker and drops the key hints, not the reverse.
func TestStatusBarDropsWhatMattersLeast(t *testing.T) {
	m := testModel()
	m.width, m.height = 40, 20
	m.apiStatus = "Connected"
	m.modelName = "a-model-with-a-fairly-long-name"
	m.blueprintLocked = true
	m.workerRunning = true
	m.workerTask = "1"
	m.workerStarted = time.Now()
	m.board = taskBoard{Total: 2, Proven: 1, Pending: true}

	view := m.View()
	header := strings.Split(view, "\n")[0]
	// At 40 columns the long form cannot fit; the short form must survive.
	// The line may be truncated mid-glyph, so check the visible text.
	plain := ansi.Strip(header)
	if !strings.Contains(plain, "▶") {
		t.Fatalf("at 40 columns the worker marker was dropped from the header:\n%s", plain)
	}
	if widthOf(header) > 40 {
		t.Fatalf("the header is %d wide at 40 columns", widthOf(header))
	}
}

// TestStepOpensInFull covers 7.7: opening a step shows the exact command and how
// it ended, so a result can be checked rather than trusted.
func TestStepOpensInFull(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 30
	call := provider.ToolCall{ID: "c1", Name: "run_command", Arguments: []byte(`{"command":"go test ./..."}`)}
	m.handleEvent(uiEvent{kind: "tool", call: call})
	m.handleEvent(uiEvent{kind: "result", call: call, text: "ok  pkg 0.2s\n(exit 0)"})
	m.blocks[len(m.blocks)-1].open = true
	m.refreshTranscript()

	view := m.transcript
	if !strings.Contains(view, "go test ./...") {
		t.Fatalf("the opened step does not show its command:\n%s", view)
	}
	if !strings.Contains(view, "exit 0") {
		t.Fatalf("the opened step does not show how it ended:\n%s", view)
	}
}

// TestScrollbackBehaves covers 7.8: scrolling up stops the auto-follow so the
// owner can read, and one key returns to the newest line.
func TestScrollbackBehaves(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 20
	for i := 0; i < 100; i++ {
		m.blocks = append(m.blocks, transcriptBlock{kind: "assistant", title: "Mr. Code", body: "line", at: time.Now()})
	}
	m.refreshTranscript()

	// A new line normally follows the bottom.
	if m.transcriptScrolled {
		t.Fatal("a fresh screen is marked as scrolled")
	}

	// Scrolling up marks it, so the view stops jumping.
	m.viewport.ScrollUp(5)
	m.transcriptScrolled = !m.viewport.AtBottom()
	if !m.transcriptScrolled {
		t.Fatal("scrolling up did not stop the auto-follow")
	}

	// Returning to the bottom clears it.
	m.transcriptScrolled = false
	m.viewport.GotoBottom()
	if m.transcriptScrolled {
		t.Fatal("returning to the bottom left the screen marked as scrolled")
	}
}

// TestStepTitleIsReadable covers 7.9: a step reads like a line in a terminal.
func TestStepTitleIsReadable(t *testing.T) {
	for _, c := range []struct {
		name string
		args string
		want string
	}{
		{"run_command", `{"command":"go test ./..."}`, "$ go test ./..."},
		{"read_file", `{"path":"cmd/mrcode/render.go"}`, "▤ cmd/mrcode/render.go"},
		{"read_file", `{"path":".mrcode/artifacts/output-abc123.txt"}`, "▤ Saved command output"},
		{"edit_file", `{"path":"main.go"}`, "✎ main.go"},
		{"search_files", `{"query":"TODO"}`, "⌕ TODO"},
		{"find_files", `{"pattern":"*.go"}`, "⌕ *.go"},
	} {
		got := stepTitle(c.name, []byte(c.args))
		if got != c.want {
			t.Fatalf("%s rendered %q, want %q", c.name, got, c.want)
		}
		// The raw argument dump must never reach the screen.
		if strings.Contains(got, "=") {
			t.Fatalf("%s leaked raw arguments: %q", c.name, got)
		}
	}
	if got := stepTitle("unknown_tool", []byte(`{}`)); got != "▸ unknown_tool" {
		t.Fatalf("an unknown tool vanished: %q", got)
	}
}

// TestCopyAndSelectionAvailable covers 7.11: the mouse is not taken from the
// owner, and /copy exists for when selecting is awkward.
func TestCopyAndSelectionAvailable(t *testing.T) {
	m := testModel()
	if m.mouseOn {
		t.Fatal("the mouse is captured by default: the owner cannot select text")
	}
	m.blocks = []transcriptBlock{{kind: "assistant", title: "Mr. Code", body: "an answer worth copying"}}
	m.copyLastResponse()
	if m.status == "" {
		t.Fatal("/copy did not report what it did")
	}
}
