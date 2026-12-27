package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func mouse(m *model, action tea.MouseAction, x, y int) tea.Cmd {
	_, cmd := m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: action, X: x, Y: y})
	return cmd
}

func longChat(t *testing.T) (*model, *string) {
	t.Helper()
	fresh := testModel()
	m := &fresh
	m.width, m.height = 90, 24
	copied := new(string)
	m.clipboardWrite = func(text string) error { *copied = text; return nil }
	var lines []string
	for i := range 80 {
		lines = append(lines, fmt.Sprintf("- row %02d here", i))
	}
	m.blocks = []transcriptBlock{{kind: "assistant", title: "Mr. Code", body: strings.Join(lines, "\n")}}
	m.refreshTranscript()
	m.View()
	return m, copied
}

func screenRow(t *testing.T, m *model, want string) (int, int) {
	t.Helper()
	for y, row := range strings.Split(m.View(), "\n") {
		if before, _, ok := strings.Cut(ansi.Strip(row), want); ok {
			return ansi.StringWidth(before), y
		}
	}
	t.Fatalf("%q is not on the screen:\n%s", want, ansi.Strip(m.View()))
	return 0, 0
}

// The wheel turned during a drag: the selection runs from where it began, off
// the screen by now, to the pointer, and stays marked while the chat scrolls.
func TestTheWheelDuringADragGoesOnSelecting(t *testing.T) {
	m, copied := longChat(t)
	x, y := screenRow(t, m, "row 75")
	mouse(m, tea.MouseActionPress, x+6, y)
	mouse(m, tea.MouseActionMotion, x, y-1)
	for range 10 {
		m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp, X: x, Y: y})
	}
	mouse(m, tea.MouseActionRelease, x, y)
	if !strings.HasPrefix(*copied, "row 45") || !strings.HasSuffix(*copied, "row 75") || strings.Count(*copied, "\n") != 30 {
		t.Fatalf("copied %q", *copied)
	}
	marked := func() bool {
		_, y := screenRow(t, m, "row 46")
		row := m.chatLines()[m.transcriptViewport(m.panel()).YOffset+y-m.headerRows()]
		left, right, ok := m.sel.span(m.transcriptViewport(m.panel()).YOffset+y-m.headerRows(), 80)
		return strings.Contains(row, "row 46") && ok && left < right
	}
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp, X: x, Y: y})
	if !marked() {
		t.Fatal("the mark left its words when the chat scrolled")
	}
}

// Held past the chat's edge, the drag scrolls by itself until it is let go.
func TestADragHeldPastTheEdgeKeepsScrolling(t *testing.T) {
	m, copied := longChat(t)
	x, y := screenRow(t, m, "row 78")
	mouse(m, tea.MouseActionPress, x+6, y)
	if cmd := mouse(m, tea.MouseActionMotion, x, 0); cmd == nil {
		t.Fatal("nothing keeps the chat scrolling")
	}
	for range 40 {
		if _, cmd := m.Update(dragScrollMsg{}); cmd == nil {
			t.Fatal("the scrolling stopped while the drag was held")
		}
	}
	// Let go outside the window, the end of the drag never arrives.
	for i := 0; ; i++ {
		if _, cmd := m.Update(dragScrollMsg{}); cmd == nil {
			break
		} else if i > 200 {
			t.Fatal("the scrolling never stops at the top")
		}
	}
	mouse(m, tea.MouseActionRelease, x, 0)
	if _, cmd := m.Update(dragScrollMsg{}); cmd != nil {
		t.Fatal("the scrolling went on after the drag")
	}
	if n := strings.Count(*copied, "\n"); n < 45 || !strings.HasSuffix(*copied, "row 78") {
		t.Fatalf("%d lines: %q", n, *copied)
	}
}

// With a tall plan card open, a drag in the chat above it copies the words
// under the pointer.
func TestADragAboveATallCardCopiesWhatItCovers(t *testing.T) {
	for height := 14; height <= 40; height++ {
		tasks := 1 + height%7
		m, copied := longChat(t)
		m.height = height
		m.draftReady, m.specReview, m.specCard = true, true, &specCard{}
		for i := range tasks {
			m.specCard.Tasks = append(m.specCard.Tasks, spec.Task{ID: fmt.Sprint(i + 1), Name: "a task"})
		}
		m.refreshTranscript()
		y, want := -1, ""
		for i, row := range strings.Split(m.View(), "\n") {
			if _, after, ok := strings.Cut(ansi.Strip(row), "• row "); ok {
				y, want = i, "row "+after[:2]
				break
			}
		}
		if y < 0 {
			t.Fatalf("%d rows: no chat above the card", height)
		}
		x, _ := screenRow(t, m, want)
		mouse(m, tea.MouseActionPress, x, y)
		mouse(m, tea.MouseActionMotion, x+6, y)
		mouse(m, tea.MouseActionRelease, x+6, y)
		if *copied != want {
			t.Fatalf("%d rows: copied %q, not %q", height, *copied, want)
		}
	}
}

func TestASelectionInTheMessageBoxIsDeletedAtOnce(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("alpha beta ", 40))
	for name, c := range map[string]struct {
		text, from, to string
		key            tea.KeyMsg
		want           string
	}{
		"backspace":      {"one two three", "two", " three", tea.KeyMsg{Type: tea.KeyBackspace}, "one  three"},
		"backwards":      {"one two three", " three", "two", tea.KeyMsg{Type: tea.KeyDelete}, "one  three"},
		"typed over":     {"one two three", "two", " three", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")}, "one 2 three"},
		"pasted over":    {"one two three", "two", " three", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a b"), Paste: true}, "one a b three"},
		"across lines":   {"first\nsecond\nthird", "rst", "ird", tea.KeyMsg{Type: tea.KeyBackspace}, "fiird"},
		"wide letters":   {"日本 two 語", "two", " 語", tea.KeyMsg{Type: tea.KeyBackspace}, "日本  語"},
		"cut":            {"one two three", "two", " three", tea.KeyMsg{Type: tea.KeyCtrlX}, "one  three"},
		"a wrapped line": {long + " END", "END", "", tea.KeyMsg{Type: tea.KeyBackspace}, long + " "},
	} {
		t.Run(name, func(t *testing.T) {
			fresh := testModel()
			m := &fresh
			m.width, m.height = 60, 40
			m.clipboardWrite = func(string) error { return nil }
			m.input.SetValue(c.text)
			m.View()
			x, y := screenRow(t, m, c.from)
			tx, ty := x+len(c.from), y
			if c.to != "" {
				tx, ty = screenRow(t, m, c.to)
			}
			mouse(m, tea.MouseActionPress, x, y)
			mouse(m, tea.MouseActionMotion, tx, ty)
			if _, _, ok := m.inputSelected(); !ok {
				t.Fatal("nothing is selected")
			}
			mouse(m, tea.MouseActionRelease, tx, ty)
			m.Update(c.key)
			if got := m.input.Value(); got != c.want {
				t.Fatalf("%q, not %q", got, c.want)
			}
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("X")})
			if got := m.input.Value(); len(got) != len(c.want)+1 {
				t.Fatalf("the selection outlived its delete: %q", got)
			}
		})
	}
}

func TestTheWholeMessageAndAWordAreChosenAtOnce(t *testing.T) {
	fresh := testModel()
	m := &fresh
	m.clipboardWrite = func(string) error { return nil }
	text := "امسح هذه الرسالة\nand this line"
	back := tea.KeyMsg{Type: tea.KeyBackspace}
	click := func(x, y, times int) {
		for range times {
			mouse(m, tea.MouseActionPress, x, y)
			mouse(m, tea.MouseActionRelease, x, y)
		}
	}
	m.input.SetValue(text)
	x, y := screenRow(t, m, "this")
	click(x+1, y, 2)
	if m.Update(back); m.input.Value() != "امسح هذه الرسالة\nand  line" {
		t.Fatalf("a double click and Backspace left %q", m.input.Value())
	}
	m.input.SetValue(text)
	m.inputSel = inputSelection{}
	click(x+1, y, 3)
	if m.Update(back); m.input.Value() != "" {
		t.Fatalf("a triple click and Backspace left %q", m.input.Value())
	}
	// Ctrl+A goes to the start of the line, as before, and then takes it all.
	m.input.SetValue(text)
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	if _, _, ok := m.inputSelected(); ok || m.input.LineInfo().ColumnOffset != 0 {
		t.Fatal("the first Ctrl+A is not the start of the line")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	if !strings.Contains(ansi.Strip(m.View()), "and this line") {
		t.Fatal("the marked message is not shown whole")
	}
	if m.Update(back); m.input.Value() != "" {
		t.Fatalf("Ctrl+A twice and Backspace left %q", m.input.Value())
	}
	// An arrow lets the selection go and deletes nothing.
	m.input.SetValue("keep me")
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	m.Update(tea.KeyMsg{Type: tea.KeyRight})
	if m.Update(back); m.input.Value() != "eep me" {
		t.Fatalf("after an arrow Backspace left %q", m.input.Value())
	}
}

// A message longer than the box scrolls under the drag, and a click in it does
// not move what the box shows.
func TestALongMessageScrollsUnderTheDrag(t *testing.T) {
	fresh := testModel()
	m := &fresh
	m.width, m.height = 60, 30
	m.clipboardWrite = func(string) error { return nil }
	var lines []string
	for i := range 30 {
		lines = append(lines, fmt.Sprintf("line %02d", i))
	}
	m.input.SetValue(strings.Join(lines, "\n"))
	m.View()
	m.setInputCursor(len(m.input.Value()))
	x, y := screenRow(t, m, "line 28")
	mouse(m, tea.MouseActionPress, x, y)
	if _, again := screenRow(t, m, "line 28"); again != y {
		t.Fatalf("the press moved the text from row %d to %d", y, again)
	}
	for range 40 {
		mouse(m, tea.MouseActionMotion, x, 2)
		m.View()
	}
	mouse(m, tea.MouseActionRelease, x, 2)
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if got := m.input.Value(); got != "line 28\nline 29" {
		t.Fatalf("left %q", got)
	}
}

// The arrows move through a message of several lines; past its first line they
// bring older messages, and coming back what was typed is still there.
func TestTheArrowsNeverLoseWhatIsTyped(t *testing.T) {
	fresh := testModel()
	m := &fresh
	m.width, m.height = 60, 30
	m.historyFrom, m.history = m.stateDir, []string{"older"}
	m.input.Focus()
	m.input.SetValue("one\ntwo\nthree")
	m.View()
	press := func(k tea.KeyType) { m.Update(tea.KeyMsg{Type: k}) }
	press(tea.KeyDown)
	if got := m.input.Value(); got != "one\ntwo\nthree" {
		t.Fatalf("down left %q", got)
	}
	press(tea.KeyUp)
	press(tea.KeyUp)
	if m.input.Line() != 0 || m.input.Value() != "one\ntwo\nthree" {
		t.Fatalf("up: line %d of %q", m.input.Line(), m.input.Value())
	}
	press(tea.KeyUp)
	if got := m.input.Value(); got != "older" {
		t.Fatalf("past the first line: %q", got)
	}
	press(tea.KeyDown)
	if got := m.input.Value(); got != "one\ntwo\nthree" {
		t.Fatalf("what was typed did not come back: %q", got)
	}
}

// The wheel over a long message scrolls it, and typing goes on where it was.
func TestTheWheelScrollsALongMessage(t *testing.T) {
	fresh := testModel()
	m := &fresh
	m.width, m.height = 60, 30
	var lines []string
	for i := range 30 {
		lines = append(lines, fmt.Sprintf("line %02d", i))
	}
	text := strings.Join(lines, "\n")
	m.input.SetValue(text)
	m.View()
	m.setInputCursor(len(text))
	x, y := screenRow(t, m, "line 28")
	for range 12 {
		m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelUp})
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "line 00") || strings.Contains(view, "line 28") {
		t.Fatalf("the message did not scroll:\n%s", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("!")})
	if got := m.input.Value(); got != text+"!" {
		t.Fatalf("typed in the wrong place: %q", got)
	}
}

// A drag over the whole message, from its frame and with a card open above it,
// selects the message, and one key deletes it.
func TestTheWholeBoxIsDeletedWithACardOpen(t *testing.T) {
	for _, card := range []bool{false, true} {
		fresh := testModel()
		m := &fresh
		m.width, m.height = 60, 40
		m.clipboardWrite = func(string) error { return nil }
		m.input.SetValue("first\nsecond\nthird")
		if card {
			m.openInfo(0)
		}
		m.View()
		_, top := screenRow(t, m, "first")
		_, end := screenRow(t, m, "third")
		mouse(m, tea.MouseActionPress, 0, top-1)
		mouse(m, tea.MouseActionMotion, 50, end)
		mouse(m, tea.MouseActionRelease, 50, end)
		m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
		if got := m.input.Value(); got != "" {
			t.Errorf("card open %v: left %q", card, got)
		}
	}
}
