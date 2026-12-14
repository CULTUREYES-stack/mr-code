package main

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type selection struct {
	active, completed   bool
	anchor, focus       int
	anchorCol, focusCol int
	rows                []string
}

func (m *model) beginSelection(row, col int) {
	if m.screen == "" {
		m.View()
	}
	rows := strings.Split(m.screen, "\n")
	if row >= 0 && row < len(rows) {
		m.sel = selection{active: true, anchor: row, focus: row, anchorCol: col, focusCol: col, rows: rows}
	}
}

func (m *model) extendSelection(row, col int) {
	m.sel.focus, m.sel.focusCol = min(max(0, row), len(m.sel.rows)-1), col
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

func (s selection) highlight() string {
	return s.highlightRows(s.rows)
}

func (s selection) highlightFrame(frame string) string {
	return s.highlightRows(strings.Split(frame, "\n"))
}

func (s selection) highlightRows(source []string) string {
	rows := append([]string(nil), source...)
	for i, text := range rows {
		width := ansi.StringWidth(text)
		left, right, ok := s.span(i, width)
		if ok && left != right {
			rows[i] = ansi.Cut(text, 0, left) +
				reversedStyle.Render(ansi.Strip(ansi.Cut(text, left, right))) +
				ansi.Cut(text, right, width)
		}
	}
	return strings.Join(rows, "\n")
}
