package main

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// selection marks a run of transcript lines the owner dragged over. It is held
// as line numbers in the transcript, not in the rendered string, so a redraw
// keeps it.
type selection struct {
	active    bool
	anchor    int
	focus     int
	scrolling bool
}

// beginSelection starts a drag at a screen row.
func (m *model) beginSelection(row int) {
	line := m.transcriptLineAt(row)
	if line < 0 {
		return
	}
	m.sel = selection{active: true, anchor: line, focus: line}
	m.refreshTranscript()
}

// extendSelection moves the moving end of the drag.
func (m *model) extendSelection(row int) {
	if !m.sel.active {
		return
	}
	line := m.transcriptLineAt(row)
	if line < 0 {
		return
	}
	m.sel.focus = line
	m.refreshTranscript()
}

// transcriptLineAt turns a screen row into a transcript line number, or -1 when
// the row is outside the transcript.
func (m *model) transcriptLineAt(row int) int {
	view := m.transcriptViewport(m.panel())
	local := row - m.headerRows()
	if local < 0 || local >= view.Height {
		return -1
	}
	line := view.YOffset + local
	if line < 0 {
		return -1
	}
	total := strings.Count(m.transcript, "\n")
	if line > total {
		return total
	}
	return line
}

// selectedText returns what the owner dragged over, without the decoration this
// app adds: the bar, the status marks and the strike-through.
func (m *model) selectedText() string {
	if !m.sel.active {
		return ""
	}
	lo, hi := m.sel.anchor, m.sel.focus
	if lo > hi {
		lo, hi = hi, lo
	}
	lines := strings.Split(m.transcript, "\n")
	if lo >= len(lines) {
		return ""
	}
	if hi >= len(lines) {
		hi = len(lines) - 1
	}
	var out []string
	for _, line := range lines[lo : hi+1] {
		plain := ansi.Strip(line)
		// Remove this app's own decoration: the leading indent and the bar that
		// marks a block. What is left is the text the owner meant to copy.
		plain = strings.TrimPrefix(plain, "    ")
		plain = strings.TrimPrefix(plain, "  ")
		plain = strings.TrimPrefix(plain, "│ ")
		plain = strings.TrimPrefix(plain, "│")
		out = append(out, strings.Map(func(r rune) rune {
			if r == '\u0336' { // strike-through combining mark
				return -1
			}
			return r
		}, plain))
	}
	return strings.TrimRight(strings.Join(out, "\n"), " \n")
}

// copySelection puts the dragged text where the terminal's clipboard goes, and
// clears the highlight so the owner sees it worked.
func (m *model) copySelection() {
	text := m.selectedText()
	if text == "" {
		return
	}
	osc52Copy(text)
	m.sel = selection{}
	m.refreshTranscript()
	m.status = "Copied the selected lines"
}

// highlight applies the selection to one rendered transcript line.
func (m *model) highlight(line int, text string) string {
	if !m.sel.active {
		return text
	}
	lo, hi := m.sel.anchor, m.sel.focus
	if lo > hi {
		lo, hi = hi, lo
	}
	if line < lo || line > hi {
		return text
	}
	return reversedStyle.Render(ansi.Strip(text))
}
