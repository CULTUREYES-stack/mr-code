package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The question to an advisor is not the owner's to read; the header says it works.
// Its answer keeps a few lines on screen, opens in place, and folds again.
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
		if asked := shown(); strings.Contains(asked, "background line") || strings.Contains(asked, "Does it give the owner") || strings.Contains(asked, "provider/advisor") {
			t.Fatalf("the chat shows the question between Mr. Code and the advisor:\n%s", asked)
		}
		m.Update(judgeEventMsg{agent.JudgeEvent{Role: role, Model: "provider/advisor", Kind: "say", Text: plan.String()}})
		if answer := shown(); !strings.Contains(answer, toMain) || strings.Contains(answer, "background line") {
			t.Fatalf("an advisor's words stand in the owner's chat before Main spoke:\n%s", answer)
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
		if failed := shown(); !strings.Contains(failed, "Could not answer: background line 1") || strings.Contains(failed, "background line 60") {
			t.Fatalf("an advisor's error is not one line:\n%s", failed)
		}
	}
}

// The phone gets the same: no question, and one line for an answer.
func TestThePhoneFoldsAdvisorMessagesToo(t *testing.T) {
	m := testModel()
	m.busy, m.streamQueue, m.blocks = true, make(chan tea.Msg, 1), nil
	long := strings.Repeat("a line of background\n", 900) // more than the phone gets of a body
	send := func(kind, text string) remoteBlock {
		m.Update(judgeEventMsg{agent.JudgeEvent{Role: "Advisor", Model: "provider/advisor", Kind: kind, Text: text}})
		blocks := m.remoteBlocksPayload().Blocks
		if len(blocks) == 0 {
			return remoteBlock{}
		}
		return blocks[len(blocks)-1]
	}
	if asked := send("start", long+askedLine+"Is this safe?"); asked.Body != "" {
		t.Fatalf("the phone shows the question: %.80q", asked.Body)
	}
	if asked := send("start", "You object to this test. Is it right?"); asked.Body != "" {
		t.Fatalf("a question of Main's stands under the advisor's name: %q", asked.Body)
	}
	if said := send("say", long); said.Fold != toMain || len(said.Body) < 1000 {
		t.Fatalf("the answer folds to %q", said.Fold)
	}
	if short := send("say", "Fix it now."); short.Fold != toMain {
		t.Fatalf("a short answer speaks to the owner: %q", short.Fold)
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
