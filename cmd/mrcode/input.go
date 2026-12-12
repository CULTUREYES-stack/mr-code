package main

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/charmbracelet/x/ansi"
)

func newComposer() textarea.Model {
	input := textarea.New()
	input.Placeholder = "Ask for a change, or type / for commands…"
	input.Prompt = "› "
	input.ShowLineNumbers = false
	input.SetHeight(1)
	input.MaxHeight = 14
	input.CharLimit = 10000
	input.FocusedStyle.CursorLine = lipgloss.NewStyle()
	input.BlurredStyle.CursorLine = lipgloss.NewStyle()
	input.FocusedStyle.Placeholder = lipgloss.NewStyle()
	input.BlurredStyle.Placeholder = lipgloss.NewStyle()
	input.Focus()
	input.KeyMap.InsertNewline.SetEnabled(false)
	return input
}

// fitInput grows the message box to the text, up to its maximum. A box fixed at
// three rows hides what you wrote as soon as the message is longer than the box,
// and then you cannot check your own words before sending them.
func (m *model) fitInput() {
	// The box must be as wide as the screen it sits in, on the first frame as
	// well as after a resize; otherwise the placeholder is cut in half.
	outerWidth := max(1, m.width-4)
	if outerWidth != m.input.Width()+ansi.StringWidth(m.input.Prompt) {
		m.input.SetWidth(outerWidth)
	}
	width := m.input.Width()
	rows := 0
	for _, line := range strings.Split(m.input.Value(), "\n") {
		// A line wider than the box wraps; count every row it occupies.
		rows += max(1, (ansi.StringWidth(line)+width)/width)
	}
	height := min(m.input.MaxHeight, max(1, m.height/3), max(1, rows))
	if height != m.input.Height() {
		m.input.SetHeight(height)
	}
}

// placeInputCursor maps the click through the textarea's actual visible wrapping.
func (m *model) placeInputCursor(x, y int) bool {
	if x < 1 || x >= m.width-1 {
		return false
	}
	panel := m.panel()
	panelTop := m.headerRows()
	if !(m.inline && !m.busy && len(m.blocks) > 0) {
		panelTop += m.transcriptViewport(panel).Height
	}
	top := 0
	for i, line := range strings.Split(panel, "\n") {
		if strings.HasPrefix(ansi.Strip(line), "╭") {
			top = i + 1
			break
		}
	}
	row := y - panelTop - top
	if top == 0 || row < 0 || row >= m.input.Height() {
		return false
	}
	if m.input.Value() == "" {
		return true
	}

	// Use two cells of row labels on a copy to observe the component's viewport offset.
	probe := m.input
	probe.SetPromptFunc(2, func(line int) string { return strconv.FormatInt(int64(line), 36) })
	rows := strings.Split(ansi.Strip(probe.View()), "\n")
	if row >= len(rows) || len(rows[row]) < 2 {
		return false
	}
	index, err := strconv.ParseInt(strings.TrimSpace(rows[row][:2]), 36, 32)
	if err != nil {
		return false
	}
	m.input.Focus()
	m.input, _ = m.input.Update(tea.KeyMsg{Type: tea.KeyCtrlHome})
	for range int(index) {
		info := m.input.LineInfo()
		if m.input.Line()+1 >= m.input.LineCount() && info.RowOffset+1 >= info.Height {
			m.input.CursorEnd()
			return true
		}
		m.input.CursorDown()
	}
	info := m.input.LineInfo()
	line := []rune(strings.Split(m.input.Value(), "\n")[m.input.Line()])
	end := min(len(line), info.StartColumn+info.Width)
	target := max(0, x-2-lipgloss.Width(m.input.Prompt))
	col := info.StartColumn
	for col < end && ansi.StringWidth(string(line[info.StartColumn:col+1])) <= target {
		col++
	}
	m.input.SetCursor(col)
	return true
}
