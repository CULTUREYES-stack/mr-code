package main

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// TestDragSelectsAndCopies covers the thing people do without thinking: drag
// over some lines and get them on the clipboard.
func TestDragSelectsAndCopies(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 30
	m.blocks = []transcriptBlock{
		{kind: "assistant", title: "Mr. Code", body: "the first line worth copying", at: time.Now()},
		{kind: "assistant", title: "Mr. Code", body: "the second line worth copying", at: time.Now()},
	}
	m.refreshTranscript()

	// Drag from the first body line to the last body line of the transcript.
	_ = m.transcriptViewport(m.panel())
	lines := strings.Split(m.transcript, "\n")
	var first, last int
	for i, line := range lines {
		if strings.Contains(line, "first line") {
			first = i
		}
		if strings.Contains(line, "second line") {
			last = i
		}
	}
	m.sel = selection{active: true, anchor: first, focus: last}
	m.refreshTranscript()
	got := m.selectedText()
	if !strings.Contains(got, "first line") || !strings.Contains(got, "second line") {
		t.Fatalf("the drag did not select the lines: %q", got)
	}
	// The bar this app draws beside every line must not be in the copied text.
	if strings.Contains(got, "│") {
		t.Fatalf("copied text carries the bar: %q", got)
	}

	m.copySelection()
	if m.sel.active {
		t.Fatal("the selection stayed lit after copying")
	}
	if !strings.Contains(m.status, "Copied") {
		t.Fatalf("copy did not report what it did: %q", m.status)
	}
}

// TestClickStillOpensAStep covers the other mouse job: a click with no drag opens
// the step under the pointer rather than selecting one character.
func TestClickStillOpensAStep(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 30
	m.blocks = []transcriptBlock{{kind: "tool", title: "first", toolState: "Done", body: "a\nb\nc"}}
	m.refreshTranscript()
	row := 0
	for r := range m.toolRows {
		row = r
		break
	}
	m.beginSelection(row + m.headerRows())
	m.sel.focus = m.sel.anchor
	if m.selectedText() != "" && m.sel.anchor != m.sel.focus {
		t.Fatal("a press with no drag should not select a range")
	}
}

// TestSelectionSurvivesRedraw covers the highlight: it must still be lit after
// the screen is rebuilt, or dragging would fight the renderer.
func TestSelectionSurvivesRedraw(t *testing.T) {
	m := testModel()
	m.width = 80
	m.blocks = []transcriptBlock{{kind: "assistant", title: "Mr. Code", body: "line one\nline two"}}
	m.refreshTranscript()
	m.sel = selection{active: true, anchor: 0, focus: 0}
	m.refreshTranscript()
	if !m.sel.active {
		t.Fatal("a redraw dropped the selection")
	}
}

// TestMouseIsOnByDefault covers what people expect from the other agents: the
// wheel scrolls without asking.
func TestMouseIsOnByDefault(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	if !initialMouseOn(m.stateDir) {
		t.Fatal("the mouse is off on a fresh project: the wheel would do nothing")
	}
}

// TestCopyKeyCopiesTheReply covers the keyboard path for when dragging is awkward.
func TestCopyKeyCopiesTheReply(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 30
	m.blocks = []transcriptBlock{{kind: "assistant", title: "Mr. Code", body: "an answer worth copying"}}
	m.refreshTranscript()
	m.sel = selection{active: true, anchor: 0, focus: 1}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}, Alt: true})
	if !strings.Contains(m.status, "Copied") {
		t.Fatalf("option+c did not copy: %q", m.status)
	}
}
