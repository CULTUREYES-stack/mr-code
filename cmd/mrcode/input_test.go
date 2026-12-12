package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestInputGrowsWithTheText covers the complaint that the box hides what you
// wrote: a long message must be readable in the box before it is sent.
func TestInputGrowsWithTheText(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 30
	m.input.MaxHeight = 14

	m.input.SetValue("")
	m.fitInput()
	if m.input.Height() != 1 {
		t.Fatalf("an empty box is %d rows, want 1", m.input.Height())
	}

	m.input.SetValue("one short line")
	m.fitInput()
	if m.input.Height() != 1 {
		t.Fatalf("a short message grew the box to %d rows", m.input.Height())
	}

	// A message that wraps several times must be visible, not scrolled away.
	m.input.SetValue(strings.Repeat("word ", 60))
	m.fitInput()
	if m.input.Height() < 4 {
		t.Fatalf("a long message stayed at %d rows: it cannot be read", m.input.Height())
	}
	if m.input.Height() > m.input.MaxHeight {
		t.Fatalf("the box grew past its maximum: %d", m.input.Height())
	}

	// Newlines count too.
	m.input.SetValue("a\nb\nc\nd\ne")
	m.fitInput()
	if m.input.Height() < 5 {
		t.Fatalf("five typed lines showed in %d rows", m.input.Height())
	}
}

// TestInputStaysWithinTheScreen covers the other side: the box never eats the
// transcript.
func TestInputStaysWithinTheScreen(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 20
	m.input.MaxHeight = 14
	m.input.SetValue(strings.Repeat("line\n", 40))
	m.fitInput()
	if m.input.Height() > m.input.MaxHeight {
		t.Fatalf("the box is %d rows with a maximum of %d", m.input.Height(), m.input.MaxHeight)
	}
}

func TestOversizeBracketedPasteKeepsDraft(t *testing.T) {
	m := testModel()
	m.input.Focus()
	m.input.CharLimit = 12
	m.input.SetValue("keep this")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("another sentence"), Paste: true})
	if m.input.Value() != "keep this" || m.status != "Paste too long" {
		t.Fatalf("oversize paste was silently changed: %q (%s)", m.input.Value(), m.status)
	}
}
