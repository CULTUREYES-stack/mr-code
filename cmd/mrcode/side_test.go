package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// A message typed during a turn is shown as waiting until the model reads it,
// and one the turn never read is sent next, not left behind.
func TestATypedMessageWaitsInSight(t *testing.T) {
	m := testModel()
	m.width, m.height = 110, 34
	m.busy, m.steer, m.orchestraRole = true, make(chan string, 4), "Coder"
	m.queueEnter("use the blue button")
	m.queueEnter("and a bigger one")
	m.refreshTranscript()
	view := ansi.Strip(m.View())
	if !strings.Contains(view, waitingTitle) || !strings.Contains(view, "2 messages wait · read after the Coder's task · Tab") {
		t.Fatal(view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if atomic.LoadInt32(&m.hurry) != 1 || !strings.Contains(ansi.Strip(m.View()), "as soon as the Coder's step ends") {
		t.Fatal("Tab did not let the message in sooner")
	}
	m.handleEvent(uiEvent{kind: "read"})
	if m.blocks[0].title != "You" || m.blocks[1].title != waitingTitle || len(m.waiting) != 1 {
		t.Fatalf("%+v", m.blocks)
	}
	if left := m.takeWaiting(); len(left) != 1 || left[0] != "and a bigger one" || len(m.blocks) != 1 || len(m.steer) != 0 {
		t.Fatalf("%v %+v", left, m.blocks)
	}
}

// The Coder stops between two steps for the owner's message: the step that
// runs is finished, the next one is not started.
func TestTheCoderLetsAMessageInBetweenSteps(t *testing.T) {
	var ran []string
	var hurry bool
	registry, _ := agent.NewToolRegistry(agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "install"}, Run: func(_ context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		ran = append(ran, string(raw))
		hurry = true
		return agent.ToolResult{Content: "installed"}, nil
	}})
	first, second := 0, 1
	script := orchestraScript(func(provider.Request) (provider.Stream, error) {
		return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{
			{Index: &first, ID: "a", Name: "install", Arguments: json.RawMessage(`{"n":1}`)},
			{Index: &second, ID: "b", Name: "install", Arguments: json.RawMessage(`{"n":2}`)},
		}}}}, nil
	})
	coder := agent.Agent{Provider: script, Model: "coder", Tools: registry, Yield: func() bool { return hurry }}
	turn, err := coder.RunTurn(context.Background(), nil, "build it")
	if err != nil || !turn.Yielded || len(ran) != 1 {
		t.Fatalf("%v yielded=%v ran=%v", err, turn.Yielded, ran)
	}
}

// The side chat answers beside the work: it reads, changes nothing, leaves
// the work's conversation alone, and reaches the work only when sent.
func TestTheSideChatRunsBesideTheWork(t *testing.T) {
	m := testModel()
	m.width, m.height = 110, 40
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	m.client, m.modelName, m.baseURL = &openai.Client{}, "m", "http://localhost"
	m.messages = []provider.Message{{Role: "user", Content: "build the shop"}}
	registry, _ := agent.NewToolRegistry(agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "read_file"}}, agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "ask_owner"}})
	m.reviewTools = registry
	var asked []provider.Request
	m.agent = &agent.Agent{Model: "m", Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
		asked = append(asked, r)
		return &scriptStream{events: []provider.Event{{TextDelta: "The cart is next."}, {FinishReason: "stop"}}}, nil
	})}
	m.busy, m.steer = true, make(chan string, 4)
	say := func(text string) {
		m.input.SetValue(text)
		_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		for m.side != nil && m.side.running {
			_, cmd = m.Update(cmd())
		}
	}
	say("/btw what comes next?")
	say("and after it?")
	view := ansi.Strip(m.View())
	if len(asked) != 2 || !strings.Contains(view, "Side chat") || !strings.Contains(view, "The cart is next.") || !strings.Contains(view, "Ctrl+S sends this to the work") {
		t.Fatalf("asked %d\n%s", len(asked), view)
	}
	last := asked[1]
	var told strings.Builder
	for _, message := range last.Messages {
		told.WriteString(message.Content + "\n")
	}
	if len(last.Tools) != 1 || last.Tools[0].Name != "read_file" || !strings.Contains(told.String(), "build the shop") || !strings.Contains(told.String(), "what comes next?") {
		t.Fatalf("tools %v told %s", last.Tools, told.String())
	}
	if len(m.messages) != 1 || !m.busy || len(m.steer) != 0 {
		t.Fatal("the side chat touched the work")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if m.side != nil || len(m.steer) != 1 {
		t.Fatal("the side chat was not sent to the work")
	}
	if sent := <-m.steer; !strings.Contains(sent, "I said: and after it?") || !strings.Contains(sent, "You answered: The cart is next.") {
		t.Fatal(sent)
	}
	say("/btw one more")
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.side != nil || !m.busy || m.cancelRequested {
		t.Fatal("closing the card stopped the work")
	}
}

// A card that opens in the middle of a message takes none of its letters as
// an answer: the words stay in the box until the typing stops.
func TestACardNeverAnswersFromAMessageBeingTyped(t *testing.T) {
	m := testModel()
	m.width, m.height = 100, 30
	m.input.Focus()
	answer := make(chan bool, 1)
	m.input.SetValue("is ")
	m.input.CursorEnd()
	m.pending = &approvalMsg{prompt: "run command\nCommand: rm x", answer: answer, tool: "run command", rules: []string{"rm x"}, opened: time.Now()}
	for _, letter := range "Salma any" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{letter}})
		if m.pending == nil {
			t.Fatalf("%q answered the card", letter)
		}
		m.pending.opened = m.pending.opened.Add(-cardGrace * 2 / 3)
	}
	if len(answer) != 0 || len(m.sessionRules) != 0 || m.input.Value() != "is Salma any" {
		t.Fatalf("%d %v %q", len(answer), m.sessionRules, m.input.Value())
	}
	m.pending.opened = m.pending.opened.Add(-cardGrace)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if m.pending != nil || !<-answer {
		t.Fatal("the answer after the typing was not taken")
	}
}
