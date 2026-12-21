package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// A long answer on a question card is shown whole, and a question longer
// than the card says there is more and how to read it.
func TestAQuestionCardShowsLongAnswersWholeAndSaysWhenThereIsMore(t *testing.T) {
	m := testModel()
	m.width, m.height = 84, 24
	long := "Keep the open plan and add the new screen as its own task at the end, after the live test"
	m.pending = &approvalMsg{prompt: strings.Repeat("A line of the question.\n", 30), reply: make(chan string, 1), options: []string{long, "No"}}
	view := ansi.Strip(m.approvalView(80))
	if strings.Contains(view, "…") || !strings.Contains(strings.Join(strings.Fields(view), " "), "after the live test") {
		t.Fatalf("a long answer was cut:\n%s", view)
	}
	if !strings.Contains(view, "lines 1–10 of 31 · PgUp/PgDn") {
		t.Fatalf("a long question does not say there is more:\n%s", view)
	}
}
