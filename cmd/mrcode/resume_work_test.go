package main

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// A chat that moves with a request goes on by itself, inside the work when it
// has an open plan. A chat the owner resumes waits: the brief, then a question
// about its open plan, answered here or on the phone.
func TestAResumedChatWaitsForTheOwner(t *testing.T) {
	t.Setenv("MRCODE_NO_UPDATE", "1")
	opened := func(onPlan bool) *model {
		m, _ := workerModel(t, workerBlueprint)
		m.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "test-model"})
		m.approvalQueue = make(chan approvalMsg, 2)
		if !onPlan {
			m.sessionPlan = ""
		}
		return m
	}
	for _, onPlan := range []bool{true, false} {
		m := opened(onPlan)
		m.continueOpened, m.goOnDue = true, true
		m.Init()
		if !m.busy || m.working != onPlan || m.goOnDue {
			t.Errorf("onPlan=%v: a request that moved did not go on: busy %v, working %v", onPlan, m.busy, m.working)
		}
	}
	for answer, starts := range map[string]bool{goOnYes: true, "Not now": false, "Do task 2 first.": true} {
		for _, phone := range []bool{false, true} {
			m := opened(true)
			m.nextStep()
			ask := m.askToGoOn()
			if m.busy || m.working || ask == nil || m.askToGoOn() != nil {
				t.Fatalf("%q: it began before the owner answered, or was asked twice", answer)
			}
			ask()
			m.Update(<-m.approvalQueue)
			if m.pending == nil || m.pending.options[0] != goOnYes {
				t.Fatalf("no question after the brief: %+v", m.pending)
			}
			m.pending.opened = time.Now().Add(-time.Second)
			if phone {
				m.remote = &remote{askFor: m.pending, askID: "a"}
				m.remoteApplyAnswer(remoteAnswerMsg{id: "a", text: answer})
			} else {
				m.questionInput.SetValue(answer)
				m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			}
			if m.pending != nil || m.busy != starts || m.working != (answer == goOnYes) {
				t.Errorf("%q, phone %v: busy %v, working %v", answer, phone, m.busy, m.working)
			}
		}
	}
	// Which plan still waits: that is the one card, and an answer given while
	// work runs joins it, never a second turn beside it.
	for _, busy := range []bool{false, true} {
		m := opened(true)
		if err := writeState(m.beginPath(chooseQuestionFile), []byte(`{"question":"Which plan?","options":["Full plan","Fix","Open"]}`), false); err != nil {
			t.Fatal(err)
		}
		m.goOnDue = true
		ask := m.askToGoOn()
		if ask == nil {
			t.Fatal("nothing was asked")
		}
		ask()
		card := <-m.approvalQueue
		if !strings.HasSuffix(card.prompt, "Which plan?") || m.askToGoOn() != nil {
			t.Fatalf("asked %q", card.prompt)
		}
		m.steer = make(chan string, 1)
		m.input.SetValue("half a thought")
		m.busy = busy
		if cmd := card.then(m, "Do task 2 first."); (cmd == nil) != busy || len(m.steer) != map[bool]int{true: 1}[busy] || m.input.Value() != "half a thought" {
			t.Errorf("busy %v: a second turn began, or the words were lost: %d, %q", busy, len(m.steer), m.input.Value())
		}
	}
	// Without an open plan there is nothing to go on with, and nothing is asked.
	m := opened(true)
	if err := m.closePlan("test"); err != nil {
		t.Fatal(err)
	}
	if m.nextStep(); m.askToGoOn() != nil {
		t.Error("asked about work that is not there")
	}
}
