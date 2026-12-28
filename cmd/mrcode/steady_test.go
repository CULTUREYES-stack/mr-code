package main

import (
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// TestTheScreenHoldsStill: in every state, at every size, a frame fills the
// screen exactly, no line is wider than it, and the header and footer stay on
// their own rows. A frame one line too tall scrolls the terminal, which is
// what shows as shaking.
func TestTheScreenHoldsStill(t *testing.T) {
	states := map[string]func(m *model){
		"start": func(m *model) { m.transcript = m.welcome(); m.viewport.SetContent(m.transcript) },
		"working": func(m *model) {
			m.busy, m.status = true, "Working"
			m.blocks = []transcriptBlock{
				{kind: "user", title: "You", body: "build it"},
				{kind: "tool", title: "run_command  go test ./...", toolState: "Running", body: strings.Repeat("ok line\n", 60), started: time.Now()},
			}
			m.refreshTranscript()
		},
		"status card": func(m *model) { m.openInfo(0) },
		"usage card":  func(m *model) { m.openInfo(1) },
		"state card":  func(m *model) { m.openInfo(2) },
		"notice":      func(m *model) { m.status = "Saved the plan to the project" },
	}
	for name, set := range states {
		for _, size := range []struct{ w, h int }{{40, 12}, {60, 20}, {80, 24}, {120, 40}} {
			m := testModel()
			m.width, m.height = size.w, size.h
			m.apiStatus = "Connected"
			m.contextLimits = map[string]int{"test-model": 200000}
			m.lastPromptTokens = 150000
			set(&m)
			first := m.View()
			lines := strings.Split(first, "\n")
			if len(lines) != size.h {
				t.Fatalf("%s at %dx%d: the frame has %d rows, not %d:\n%s", name, size.w, size.h, len(lines), size.h, first)
			}
			if !strings.Contains(ansi.Strip(lines[0]+lines[1]), "Mr. Code") {
				t.Fatalf("%s at %dx%d: the header is not at the top:\n%s", name, size.w, size.h, first)
			}
			for _, line := range lines {
				if w := widthOf(line); w > size.w {
					t.Fatalf("%s at %dx%d: a line is %d wide: %q", name, size.w, size.h, w, line)
				}
			}
			again := strings.Split(m.View(), "\n")
			if again[0] != lines[0] || again[len(again)-1] != lines[len(lines)-1] {
				t.Fatalf("%s at %dx%d: the header or footer moved between two frames of the same state", name, size.w, size.h)
			}
		}
	}
}

// TestAResizeDrawsTheWholeScreenAgain: after the window changes size the
// terminal has cut or shifted rows, so the next drawing is whole, header too.
func TestAResizeDrawsTheWholeScreenAgain(t *testing.T) {
	m := testModel()
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 70, Height: 20})
	if cmd == nil || fmt.Sprint(cmd()) != fmt.Sprint(tea.ClearScreen()) {
		t.Fatal("a smaller window did not draw the whole screen again")
	}
	if _, cmd := m.Update(tea.WindowSizeMsg{Width: 70, Height: 20}); cmd != nil {
		t.Fatal("the same size drew the whole screen again")
	}
	if lines := strings.Split(m.View(), "\n"); len(lines) != 20 {
		t.Fatalf("after the resize the frame has %d rows, not 20", len(lines))
	}
}
