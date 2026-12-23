package main

import (
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// selection is what the mouse dragged over. In the chat its rows are the
// chat's own lines, so it stays on the words while the chat scrolls; anywhere
// else they are the rows of the screen.
type selection struct {
	active, completed   bool
	chat                bool
	anchor, focus       int
	anchorCol, focusCol int
	rows                []string
}

func (m *model) beginSelection(row, col int) {
	if m.screen == "" {
		m.View()
	}
	if view, ok := m.chatView(); ok && row >= m.headerRows() && row < m.headerRows()+view.Height {
		rows, line := m.chatLines(), view.YOffset+row-m.headerRows()
		if line < len(rows) {
			m.viewport = view
			m.sel = selection{active: true, chat: true, anchor: line, focus: line, anchorCol: col, focusCol: col, rows: rows}
			return
		}
	}
	rows := strings.Split(m.screen, "\n")
	if row >= 0 && row < len(rows) {
		m.sel = selection{active: true, anchor: row, focus: row, anchorCol: col, focusCol: col, rows: rows}
	}
}

// chatView is the part of the chat on the screen, when the chat is shown.
func (m *model) chatView() (viewport.Model, bool) {
	_, view, ok := m.chatAndPanel()
	return view, ok
}

func (m *model) chatLines() []string { return strings.Split(controls.Replace(m.transcript), "\n") }

// extendSelection moves the end of the drag. Past the chat's first or last
// row on the screen, the chat scrolls and the selection goes on with it.
func (m *model) extendSelection(row, col int) {
	if view, ok := m.chatView(); m.sel.chat && ok {
		row -= m.headerRows()
		switch {
		case row < 0:
			view.ScrollUp(1)
			row, col = 0, 0
		case row >= view.Height:
			view.ScrollDown(1)
			row, col = view.Height-1, m.width
		}
		if view.YOffset != m.viewport.YOffset {
			m.transcriptScrolled = true
		}
		m.viewport = view
		m.sel.rows = m.chatLines()
		row += view.YOffset
	}
	m.sel.focus, m.sel.focusCol = min(max(0, row), len(m.sel.rows)-1), col
}

type dragScrollMsg struct{}

// dragOn keeps the chat scrolling while the drag is held past its edge, where
// the terminal reports no movement.
func (m *model) dragOn(x, y int) tea.Cmd {
	m.dragX, m.dragY = x, y
	view, ok := m.chatView()
	past := y < m.headerRows() && !view.AtTop() || y >= m.headerRows()+view.Height && !view.AtBottom()
	if !ok || !m.sel.active || !m.sel.chat || !past || m.dragging {
		return nil
	}
	m.dragging = true
	return tea.Tick(50*time.Millisecond, func(time.Time) tea.Msg { return dragScrollMsg{} })
}

func (s selection) span(line, width int) (int, int, bool) {
	first, last := s.anchor, s.focus
	start, end := s.anchorCol, s.focusCol
	if first > last || (first == last && start > end) {
		first, last, start, end = last, first, end, start
	}
	if (!s.active && !s.completed) || line < first || line > last {
		return 0, 0, false
	}
	left, right := 0, width
	if line == first {
		left = min(max(0, start), width)
	}
	if line == last {
		right = min(max(0, end), width)
	}
	return left, max(left, right), true
}

func (m *model) selectedText() string {
	var out []string
	for i, line := range m.sel.rows {
		plain := ansi.Strip(line)
		left, right, ok := m.sel.span(i, ansi.StringWidth(plain))
		if !ok {
			continue
		}
		text := ansi.Cut(plain, left, right)
		if left == 0 {
			text = strings.TrimPrefix(strings.TrimPrefix(text, "  "), "  ")
			text = strings.TrimPrefix(text, "│ ")
		}
		out = append(out, strings.ReplaceAll(text, "\u0336", ""))
	}
	return strings.TrimRight(strings.Join(out, "\n"), " \n")
}

func (m *model) copySelection() {
	text := m.selectedText()
	m.sel.active, m.sel.completed = false, true
	if text != "" {
		m.copyText(text)
	}
}

// highlightSelection marks what is selected, in the chat and in the message box.
func (m *model) highlightSelection(frame string) string {
	rows := strings.Split(frame, "\n")
	mark := func(i, left, right int) {
		if text := rows[i]; left < right {
			rows[i] = ansi.Cut(text, 0, left) +
				reversedStyle.Render(ansi.Strip(ansi.Cut(text, left, right))) +
				ansi.Cut(text, right, ansi.StringWidth(text))
		}
	}
	if m.sel.active || m.sel.completed {
		first, last, from := 0, len(rows), 0
		if m.sel.chat {
			view, ok := m.chatView()
			first, from = m.headerRows(), view.YOffset
			last = min(last, first+view.Height)
			if !ok {
				last = first
			}
		}
		for i := first; i < last; i++ {
			if left, right, ok := m.sel.span(from+i-first, ansi.StringWidth(rows[i])); ok {
				mark(i, left, right)
			}
		}
	}
	m.markInput(func(y, left, right int) {
		if y >= 0 && y < len(rows) {
			mark(y, left, right)
		}
	})
	return strings.Join(rows, "\n")
}
