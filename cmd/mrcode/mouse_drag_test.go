package main

import (
	"context"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestTerminalInputKeepsSplitMouseReportTogether(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	prefix := strings.Repeat("x", 248)
	report := "\x1b[<64;39;17M"
	if _, err := w.WriteString(prefix + report + "typed"); err != nil {
		w.Close()
		t.Fatal(err)
	}
	w.Close()
	input := &terminalInput{File: r}
	buf := make([]byte, 256)
	n, err := input.Read(buf)
	if err != nil || string(buf[:n]) != prefix {
		t.Fatalf("first read split a mouse report: %q, %v", buf[:n], err)
	}
	n, err = input.Read(buf)
	if err != nil || string(buf[:n]) != report+"typed" {
		t.Fatalf("second read lost terminal input: %q, %v", buf[:n], err)
	}
	if _, err := input.Read(buf); err != io.EOF {
		t.Fatalf("expected EOF, got %v", err)
	}
}

// TestDragThroughUpdate covers the real event path: press, motion and release as
// the terminal sends them, ending with the lines on the clipboard.
func TestDragThroughUpdate(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 30
	copied := ""
	m.clipboardWrite = func(text string) error { copied = text; return nil }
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
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion, X: 60, Y: base + to})
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease, X: 60, Y: base + to})
	if !strings.Contains(m.status, "Copied") || !strings.Contains(copied, "alpha") || !strings.Contains(copied, "beta") {
		t.Fatalf("a drag copied %q: status=%q\n%s", copied, m.status, m.transcript)
	}
}

func TestMouseCopiesFromPlanApprovalAndDraft(t *testing.T) {
	m := testModel()
	// Tall enough for the plan's task row under the two-row header and footer.
	m.height = 30
	var copied string
	m.clipboardWrite = func(text string) error { copied = text; return nil }
	for _, from := range []string{"plan", "approval", "draft"} {
		const phrase = "receipt discount"
		m.draftReady = from == "plan"
		m.specReview = m.draftReady
		if m.draftReady {
			m.specCard = &specCard{Tasks: []spec.Task{{ID: "1", Name: phrase}}}
		}
		if from == "approval" {
			m.pending = &approvalMsg{tool: "run command", prompt: "Command\n" + phrase}
		} else {
			m.pending = nil
		}
		if from == "draft" {
			m.input.SetValue("the " + phrase + " check")
		}
		copied = ""
		for y, row := range strings.Split(m.View(), "\n") {
			if before, _, found := strings.Cut(ansi.Strip(row), phrase); found {
				x := ansi.StringWidth(before)
				m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: x, Y: y})
				m.Update(tea.MouseMsg{Action: tea.MouseActionRelease, X: x + len(phrase), Y: y})
				break
			}
		}
		if copied != phrase {
			t.Fatalf("%s copied %q", from, copied)
		}
	}
}

func TestMouseCopiesOnlySelectedWordsOnOneLine(t *testing.T) {
	m := testModel()
	m.blocks = []transcriptBlock{{kind: "user", body: "keep this phrase please"}}
	var copied string
	m.clipboardWrite = func(text string) error { copied = text; return nil }
	m.refreshTranscript()
	m.View()
	y := m.headerRows() + 1
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 9, Y: y})
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion, X: 20, Y: y})
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease, X: 20, Y: y})
	if copied != "this phrase" {
		t.Fatalf("copied %q", copied)
	}
}

func TestMouseOpensSecondActivityRow(t *testing.T) {
	m := testModel()
	m.blocks = []transcriptBlock{
		{kind: "assistant", body: "Checking the project."},
		{kind: "tool", title: "Read cart.go", toolState: "Done"},
		{kind: "tool", title: "Run receipt check", toolState: "Done",
			body: "first output line\n" + strings.Repeat("more output\n", 30) + "last output line"},
	}
	m.refreshTranscript()
	click := func(want string) {
		for y, row := range strings.Split(m.View(), "\n") {
			if strings.Contains(ansi.Strip(row), want) {
				m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 4, Y: y})
				m.Update(tea.MouseMsg{Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft, X: 4, Y: y})
				return
			}
		}
		t.Fatalf("could not find %q in chat", want)
	}
	click("Activity ·")
	click("Run receipt check")
	if m.blocks[1].open || !m.blocks[2].open {
		t.Fatal("click should open only the second tool")
	}
	if !strings.Contains(m.transcript, "last output line") || !strings.Contains(m.View(), "first output line") ||
		!strings.Contains(m.View(), "Run receipt check") {
		t.Fatal("the opened tool should retain its full output and keep its header and opening lines in view")
	}
}

func TestMouseMovesCursorAndPasteEditsDraft(t *testing.T) {
	m := testModel()
	m.input.SetValue("alpha omega\nsecond line")
	m.View()
	y := m.height - m.input.Height() - 1 - footerRows
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 10, Y: y})
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease, X: 10, Y: y})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("and "), Paste: true})
	if got := m.input.Value(); got != "alpha and omega\nsecond line" {
		t.Fatalf("paste did not land at the clicked cursor: %q", got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlJ})
	if got := m.input.Value(); got != "alpha and \nomega\nsecond line" {
		t.Fatalf("Ctrl+J did not add a draft line: %q", got)
	}
}

// A plan waiting for the owner and the commands in the background show first
// in the footer, and a click opens them, also with a team.
func TestFooterLinksOpenThePlanAndTheShells(t *testing.T) {
	m := testModel()
	m.coderModel = "team/coder"
	project, err := tools.NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer project.CloseShells()
	m.project = project
	m.specCard, m.draftReady = &specCard{Tasks: []spec.Task{{ID: "1", Name: "receipts"}}}, true
	if _, err := project.RunCommand(tools.Background(context.Background()), "sleep 30", 0); err != nil {
		t.Fatal(err)
	}
	click := func(x, y int) {
		m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: x, Y: y})
		m.Update(tea.MouseMsg{Action: tea.MouseActionRelease, X: x, Y: y})
	}
	rows := strings.Split(m.View(), "\n")
	footer := ansi.Strip(rows[len(rows)-footerRows])
	if len(rows) != m.height || !strings.HasPrefix(footer, "Plan ready · 1 shell running") {
		t.Fatalf("%d rows of %d, footer %q", len(rows), m.height, footer)
	}
	click(len("Plan ready · ")+2, m.height-footerRows)
	if m.menu == nil {
		t.Fatal("the shells did not open")
	}
	m.menu = nil
	if at := slices.IndexFunc(rows, func(row string) bool { return strings.Contains(ansi.Strip(row), "/plan review or click") }); at < 0 || at != m.planLineRow() {
		t.Fatalf("the plan line is on row %d, a click looks on %d", at, m.planLineRow())
	}
	click(2, m.height-footerRows)
	if !m.planReviewOpen() {
		t.Fatal("the plan did not open")
	}
}
