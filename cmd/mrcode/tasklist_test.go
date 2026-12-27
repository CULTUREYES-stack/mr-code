package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// The plan's tasks stay on screen while a plan is open, ticked as they are
// built, the way coding agents show their to-do list.
func TestTaskListStaysOnScreen(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 40
	m.blueprintLocked = true
	m.board = taskBoard{Total: 7, Built: 3, Pending: true, Judged: []string{"7"}, Aside: []string{"5"}, NextID: "4", Next: "4 Wire the screen", Rows: []taskRow{
		{ID: "1", Name: "Read the cart", State: "built", Passed: true},
		{ID: "2", Name: "Total the lines", State: "built", Passed: true},
		{ID: "3", Name: "Apply the discount", State: "built", Passed: true},
		{ID: "4", Name: "Wire the screen", State: "open", Tries: 1},
		{ID: "5", Name: "Show the receipt", State: "aside", Tries: 2},
		{ID: "6", Name: "Print it", State: "waiting"},
		{ID: "7", Name: "Owner reads the copy", State: "judged"},
	}}
	view := ansi.Strip(m.View())
	t.Log("\n" + view)
	for _, want := range []string{"tasks · 3/6 built", "✓ 3 built", "4. Wire the screen · failed once", "5. Show the receipt · open · failed 2 times", "6. Print it", "7. Owner reads the copy · you judge"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q", want)
		}
	}
}
