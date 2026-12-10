package main

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// TestDragThroughUpdate covers the real event path: press, motion and release as
// the terminal sends them, ending with the lines on the clipboard.
func TestDragThroughUpdate(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 30
	m.blocks = []transcriptBlock{
		{kind: "assistant", title: "Mr. Code", body: "alpha line", at: time.Now()},
		{kind: "assistant", title: "Mr. Code", body: "beta line", at: time.Now()},
	}
	m.refreshTranscript()
	lines := strings.Split(m.transcript, "\n")
	from, to := -1, -1
	for i, l := range lines {
		if strings.Contains(l, "alpha") {
			from = i
		}
		if strings.Contains(l, "beta") {
			to = i
		}
	}
	if from < 0 || to < 0 {
		t.Fatalf("the transcript does not contain the lines:\n%s", m.transcript)
	}
	base := m.headerRows()
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, Y: base + from})
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion, Y: base + to})
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease, Y: base + to})
	if !strings.Contains(m.status, "Copied") {
		t.Fatalf("a drag did not copy: status=%q\n%s", m.status, m.transcript)
	}
}
