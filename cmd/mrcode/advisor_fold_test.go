package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The question sent to an advisor carries a whole plan. It keeps a few lines
// on screen, opens in place, and folds again. So does the answer.
func TestLongMessagesToAndFromAnAdvisorFold(t *testing.T) {
	var plan strings.Builder
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&plan, "background line %d\n", i)
	}
	question := wholeReview("plan", plan.String(), "- build it")
	for _, role := range []string{"Advisor", ""} {
		m := testModel()
		m.busy, m.streamQueue = true, make(chan tea.Msg, 1)
		m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
		m.blocks = nil
		m.Update(judgeEventMsg{agent.JudgeEvent{Role: role, Model: "provider/advisor", Kind: "start", Text: question}})
		shown := func() string { return ansi.Strip(m.transcript) }
		folded := shown()
		if strings.Contains(folded, "background line") || !strings.Contains(folded, "Will following this plan") || !strings.Contains(folded, "Ctrl+O to open") {
			t.Fatalf("the question is not folded to what is asked:\n%s", folded)
		}
		if lines := strings.Count(folded, "\n") + 1; lines > foldedLines+2 {
			t.Fatalf("a folded question takes %d lines:\n%s", lines, folded)
		}
		// The row that opens it is the row the owner sees and clicks.
		for row, i := range m.toolRows {
			if !strings.Contains(strings.Split(folded, "\n")[row], "Ctrl+O to open") || i != 0 {
				t.Fatalf("row %d opens block %d:\n%s", row, i, folded)
			}
		}
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})
		if open := shown(); !strings.Contains(open, "background line 1\n") || !strings.Contains(open, "background line 60") {
			t.Fatalf("Ctrl+O did not open the whole question:\n%s", open)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if again := shown(); strings.Contains(again, "background line") || m.cancelRequested {
			t.Fatalf("Esc did not fold it again, or stopped the work:\n%s", again)
		}
		m.Update(judgeEventMsg{agent.JudgeEvent{Role: role, Model: "provider/advisor", Kind: "say", Text: plan.String()}})
		if answer := shown(); !strings.Contains(answer, "background line 1") || strings.Contains(answer, "background line 60") {
			t.Fatalf("the advisor's answer is not folded to its first lines:\n%s", answer)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})
		if !strings.Contains(shown(), "background line 60") {
			t.Fatal("Ctrl+O did not open the whole answer")
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if strings.Contains(shown(), "background line 60") || m.cancelRequested {
			t.Fatal("Esc did not fold the answer again, or stopped the work")
		}
		m.Update(judgeEventMsg{agent.JudgeEvent{Role: role, Model: "provider/advisor", Kind: "error", Text: plan.String()}})
		if !strings.Contains(shown(), "background line 60") {
			t.Fatal("an advisor's error was folded")
		}
	}
}

// The phone gets the same fold: the question alone, or an answer's start.
func TestThePhoneFoldsAdvisorMessagesToo(t *testing.T) {
	m := testModel()
	m.busy, m.streamQueue, m.blocks = true, make(chan tea.Msg, 1), nil
	long := strings.Repeat("a line of background\n", 900) // more than the phone gets of a body
	send := func(kind, text string) remoteBlock {
		m.Update(judgeEventMsg{agent.JudgeEvent{Role: "Advisor", Model: "provider/advisor", Kind: kind, Text: text}})
		blocks := m.remoteBlocksPayload().Blocks
		return blocks[len(blocks)-1]
	}
	if asked := send("start", long+askedLine+"Is this safe?"); asked.Fold != "Is this safe?" {
		t.Fatalf("the question folds to %q", asked.Fold)
	}
	if said := send("say", long); !strings.HasPrefix(said.Fold, "a line of background") || len(said.Fold) > 310 || len(said.Body) < 1000 {
		t.Fatalf("the answer folds to %q", said.Fold)
	}
	if short := send("say", "Nothing to change."); short.Fold != "" {
		t.Fatalf("a short answer is folded: %q", short.Fold)
	}
	if failed := send("error", long); failed.Fold != "" {
		t.Fatal("an advisor's error is folded")
	}
}

// A short hand-off, such as a Coder's task, has nothing to fold.
func TestAShortHandOffIsNotFolded(t *testing.T) {
	m := testModel()
	m.Update(judgeEventMsg{agent.JudgeEvent{Role: "Coder", Model: "provider/coder", Kind: "start", Text: "Task 1: the door opens"}})
	if text := ansi.Strip(m.transcript); !strings.Contains(text, "Task 1: the door opens") || strings.Contains(text, "to open") {
		t.Fatalf("a short hand-off was folded:\n%s", text)
	}
}
