package main

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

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
	input.CharLimit = 0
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

// inputSelection is the part of the message chosen with the mouse or Ctrl+A,
// in runes of its text.
type inputSelection struct {
	dragging      bool
	anchor, focus int
	text          string // the message it was made in; another text has no selection
	at, clicks    int    // where the last press was, and how many came at once
	clicked       time.Time
}

// boxOpen says that the message box is what the owner is typing in.
func (m *model) boxOpen() bool {
	return m.pending == nil && m.modelPickerStage == 0 && m.connectionStep == 0 && m.menu == nil && !m.planReviewOpen()
}

// inputTop is the screen row of the message box's first line.
func (m *model) inputTop() (int, bool) {
	panel := m.panel()
	top := m.headerRows()
	if !(m.inline && !m.busy && len(m.blocks) > 0) {
		top += m.transcriptViewport(panel).Height
	}
	// The box is the last frame: an open card has its own above it.
	for i, line := range slices.Backward(strings.Split(panel, "\n")) {
		if strings.HasPrefix(ansi.Strip(line), "╭") {
			return top + i + 1, true
		}
	}
	return 0, false
}

// inputRow is one row of the message as the box wraps it: where it starts in
// the message, and its text.
type inputRow struct {
	at   int
	text []rune
}

// inputRows are all the rows of the message, and the first one the box shows.
func (m *model) inputRows() (rows []inputRow, first int) {
	probe := m.input
	for probe.Line() > 0 {
		probe.SetCursor(0)
		probe.CursorUp()
	}
	at := 0
	for i, text := range strings.Split(m.input.Value(), "\n") {
		if i > 0 {
			probe.CursorDown()
		}
		line := []rune(text)
		for col := 0; ; {
			probe.SetCursor(col)
			info := probe.LineInfo()
			end := min(len(line), col+info.Width)
			rows = append(rows, inputRow{at + col, line[col:end]})
			if info.RowOffset+1 >= info.Height || end == col {
				break
			}
			col = end
		}
		at += len(line) + 1
	}
	// Two cells of row labels on a copy show how far the box has scrolled.
	labels := m.input
	labels.SetPromptFunc(2, func(line int) string { return strconv.FormatInt(int64(line), 36) })
	if label := ansi.Strip(labels.View()); len(label) >= 2 {
		if n, err := strconv.ParseInt(strings.TrimSpace(label[:2]), 36, 32); err == nil {
			first = int(n)
		}
	}
	return rows, first
}

// inputAt is the place in the message nearest to a point on the screen, and
// whether the point is in the box. Past the box's edge it is one row further,
// so a drag held there scrolls a long message.
func (m *model) inputAt(x, y int) (int, bool) {
	top, ok := m.inputTop()
	if !ok {
		return 0, false
	}
	row := y - top
	// Its frame counts too: a drag over the whole message starts there.
	inside := row >= -1 && row <= m.input.Height()
	rows, first := m.inputRows()
	at := rows[min(max(0, first+min(max(-1, row), m.input.Height())), len(rows)-1)]
	target, col := x-2-lipgloss.Width(m.input.Prompt), 0
	for col < len(at.text) && ansi.StringWidth(string(at.text[:col+1])) <= target {
		col++
	}
	return at.at + col, inside
}

func (m *model) setInputCursor(at int) {
	line := 0
	for _, text := range strings.Split(m.input.Value(), "\n") {
		if n := len([]rune(text)); at > n {
			at -= n + 1
			line++
			continue
		}
		break
	}
	for m.input.Line() > line {
		m.input.CursorUp()
	}
	for m.input.Line() < line {
		m.input.CursorDown()
	}
	m.input.SetCursor(at)
	m.input.Focus()
	m.input, _ = m.input.Update(nil) // brings the cursor's row into the box
}

// inputEdge says that the cursor is on the message's first row, or its last:
// only from there do the arrows leave the message for an older or newer one.
func (m *model) inputEdge(up bool) bool {
	info := m.input.LineInfo()
	if up {
		return m.input.Line() == 0 && info.RowOffset == 0
	}
	return m.input.Line() == m.input.LineCount()-1 && info.RowOffset+1 >= info.Height
}

// wheeledInput is where the cursor was before the wheel moved a long message,
// and in which text: typing goes on there.
type wheeledInput struct {
	at   int
	text string
}

// wheelInput scrolls a message longer than its box when the wheel turns over
// it; it reports whether the box took the wheel.
func (m *model) wheelInput(x, y int, up bool) bool {
	if _, inside := m.inputAt(x, y); !inside {
		return false
	}
	rows, first := m.inputRows()
	if len(rows) <= m.input.Height() {
		return false
	}
	if text := m.input.Value(); m.wheeled == nil || m.wheeled.text != text {
		at, info := 0, m.input.LineInfo()
		for _, line := range strings.Split(text, "\n")[:m.input.Line()] {
			at += len([]rune(line)) + 1
		}
		m.wheeled = &wheeledInput{at + info.StartColumn + info.ColumnOffset, text}
	}
	row := first - 3
	if !up {
		row = first + m.input.Height() + 2
	}
	m.setInputCursor(rows[min(max(0, row), len(rows)-1)].at)
	return true
}

// pressInput starts a selection in the message: a second press at once takes
// the word, a third the whole message.
func (m *model) pressInput(at int) {
	was, text := m.inputSel, m.input.Value()
	clicks := 1
	if was.text == text && was.at == at && time.Since(was.clicked) < 400*time.Millisecond {
		clicks = was.clicks + 1
	}
	m.wheeled = nil
	m.inputSel = inputSelection{dragging: true, anchor: at, focus: at, at: at, text: text, clicks: clicks, clicked: time.Now()}
	m.setInputCursor(at)
}

func (m *model) dragInput(x, y int) {
	at, _ := m.inputAt(x, y)
	m.inputSel.focus = at
	m.setInputCursor(at)
}

func (m *model) releaseInput(x, y int) {
	m.dragInput(x, y)
	s := &m.inputSel
	s.dragging = false
	if s.anchor != s.focus {
		start, end, _ := m.inputSelected()
		m.copyText(string([]rune(s.text)[start:end]))
		return
	}
	switch text := []rune(s.text); {
	case s.clicks == 2:
		word := func(i int) bool { return i >= 0 && i < len(text) && !unicode.IsSpace(text[i]) }
		for word(s.anchor - 1) {
			s.anchor--
		}
		end := s.focus
		for word(end) {
			end++
		}
		s.focus = end
	case s.clicks > 2:
		s.anchor, s.focus = 0, len(text)
	}
}

// inputSelected is what is selected in the message, first to last.
func (m *model) inputSelected() (int, int, bool) {
	s := m.inputSel
	return min(s.anchor, s.focus), max(s.anchor, s.focus), s.anchor != s.focus && s.text == m.input.Value()
}

// selectionKeys gives the keys their usual meaning on a selected part of the
// message. True means the key is spent.
func (m *model) selectionKeys(msg tea.KeyMsg) bool {
	if !m.boxOpen() {
		return false
	}
	start, end, ok := m.inputSelected()
	if back := m.wheeled; back != nil {
		m.wheeled = nil
		switch msg.Type {
		case tea.KeyRunes, tea.KeySpace, tea.KeyBackspace, tea.KeyDelete, tea.KeyCtrlJ, tea.KeyCtrlV:
			if !ok && !m.vimNormal && back.text == m.input.Value() {
				m.setInputCursor(back.at)
			}
		}
	}
	text := []rune(m.input.Value())
	if !ok {
		info := m.input.LineInfo()
		if msg.Type == tea.KeyCtrlA && len(text) > 0 && info.StartColumn+info.ColumnOffset == 0 {
			// At the start of the line already: the whole message.
			m.inputSel = inputSelection{focus: len(text), text: string(text)}
			return true
		}
		return false
	}
	remove := func() {
		m.input.SetValue(string(text[:start]) + string(text[end:]))
		m.fitInput()
		m.setInputCursor(start)
		m.updateCommandPicker()
	}
	m.inputSel = inputSelection{}
	switch {
	case msg.Type == tea.KeyBackspace, msg.Type == tea.KeyDelete, m.vimNormal && (msg.String() == "x" || msg.String() == "d"):
		remove()
		return true
	case msg.Type == tea.KeyCtrlX:
		m.copyText(string(text[start:end]))
		remove()
		return true
	case msg.Type == tea.KeyCtrlC && !m.busy:
		m.copyText(string(text[start:end]))
		return true
	case msg.Type == tea.KeyEsc && !m.busy:
		return true
	case (msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace) && !msg.Alt && !m.vimNormal, msg.Type == tea.KeyCtrlJ, msg.Type == tea.KeyCtrlV:
		remove() // what is typed or pasted takes its place
	}
	return false
}

// markInput hands the screen cells of the selected text to mark, row by row.
func (m *model) markInput(mark func(y, left, right int)) {
	start, end, ok := m.inputSelected()
	if !ok || !m.boxOpen() {
		return
	}
	top, ok := m.inputTop()
	if !ok {
		return
	}
	rows, first := m.inputRows()
	for i := first; i < min(len(rows), first+m.input.Height()); i++ {
		row := rows[i]
		a, b := min(max(0, start-row.at), len(row.text)), min(max(0, end-row.at), len(row.text))
		left := 2 + lipgloss.Width(m.input.Prompt)
		mark(top+i-first, left+ansi.StringWidth(string(row.text[:a])), left+ansi.StringWidth(string(row.text[:b])))
	}
}
