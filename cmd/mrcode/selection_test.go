package main

import (
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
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
	m.clipboardWrite = func(string) error { return nil }

	lines := strings.Split(m.View(), "\n")
	var first, last int
	for i, line := range lines {
		if strings.Contains(line, "first line") {
			first = i
		}
		if strings.Contains(line, "second line") {
			last = i
		}
	}
	m.beginSelection(first, 0)
	m.extendSelection(last, m.width)
	got := m.selectedText()
	if !strings.Contains(got, "first line") || !strings.Contains(got, "second line") {
		t.Fatalf("the drag did not select the lines: %q", got)
	}
	// The bar this app draws beside every line must not be in the copied text.
	if strings.Contains(got, "│") {
		t.Fatalf("copied text carries the bar: %q", got)
	}

	m.copySelection()
	if m.sel.active || !m.sel.completed {
		t.Fatal("the selection was not retained after copying")
	}
	if !strings.Contains(m.status, "Copied") {
		t.Fatalf("copy did not report what it did: %q", m.status)
	}
}

func TestSelectionRemainsWhileTheConversationUpdates(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 30
	m.blocks = []transcriptBlock{{kind: "assistant", title: "Mr. Code", body: "copy this line"}}
	m.refreshTranscript()
	m.clipboardWrite = func(string) error { return nil }
	m.View()
	m.beginSelection(m.headerRows()+1, 0)
	m.extendSelection(m.headerRows()+1, 8)
	m.copySelection()
	m.addBlock("assistant", "Mr. Code", "new streamed reply")
	frame := m.View()
	if !m.sel.completed || !strings.Contains(frame, "new streamed reply") {
		t.Fatalf("the retained selection froze the chat: %s", frame)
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
	m.View()
	y := row + m.headerRows()
	m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, Y: y})
	m.Update(tea.MouseMsg{Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft, Y: y})
	if !m.blocks[0].open || m.sel.active {
		t.Fatal("click should open the tool and clear the selection")
	}
}

// TestSelectionSurvivesRedraw covers the highlight: it must still be lit after
// the screen is rebuilt, or dragging would fight the renderer.
func TestSelectionSurvivesRedraw(t *testing.T) {
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(before)
	m := testModel()
	m.width = 80
	m.blocks = []transcriptBlock{{kind: "assistant", title: "Mr. Code", body: "line one\nline two"}}
	m.refreshTranscript()
	frame := m.View()
	m.beginSelection(m.headerRows()+1, 4)
	m.extendSelection(m.headerRows()+1, 9)
	m.refreshTranscript()
	if again := m.View(); !m.sel.active || again == frame || ansi.Strip(again) != ansi.Strip(frame) {
		t.Fatal("a redraw dropped the selection, or it is not marked")
	}
}

// TestMouseIsOnByDefault covers what people expect from the other agents: the
// wheel scrolls without asking.
func TestMouseIsOnByDefault(t *testing.T) {
	ownSettings(t)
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
	m.clipboardWrite = func(string) error { return nil }
	m.View()
	m.beginSelection(m.headerRows()+1, 4)
	m.extendSelection(m.headerRows()+1, 13)
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}, Alt: true})
	if !strings.Contains(m.status, "Copied") {
		t.Fatalf("option+c did not copy: %q", m.status)
	}
}
