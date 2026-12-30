package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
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
	if !strings.Contains(view, waitingTitle) || !strings.Contains(view, "2 messages wait · read after this step, nothing is stopped") {
		t.Fatal(view)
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

// A waiting message can be taken back to change it, or sent now: the step
// that holds it stops and the message starts the next turn.
func TestAWaitingMessageCanBeChangedOrSentNow(t *testing.T) {
	m := testModel()
	cancelled := false
	m.busy, m.steer, m.cancelTurn = true, make(chan string, 4), func() { cancelled = true }
	m.history = []string{"an older message"}
	m.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "test-model"})
	m.input.SetValue("use the blue button")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.waiting) != 1 {
		t.Fatal("Enter did not send it to wait")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if m.input.Value() != "use the blue button" || len(m.waiting) != 0 || len(m.steer) != 0 || len(m.blocks) != 0 {
		t.Fatalf("not taken back: %q %v %d", m.input.Value(), m.waiting, len(m.steer))
	}
	m.input.Reset()
	m.queueEnter("use the green button")
	m.working = true
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if cancelled {
		t.Fatal("Tab stopped the work")
	}
	m.working = false
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if !cancelled || !m.sendNow {
		t.Fatal("Tab did not stop the step")
	}
	m.agent = &agent.Agent{Tools: &agent.ToolRegistry{}, Provider: &scriptProvider{responses: [][]provider.Event{{{TextDelta: "green it is"}}}}}
	_, cmd := m.Update(turnDoneMsg{err: context.Canceled})
	if cmd == nil || !m.busy || m.sendNow || len(m.queued) != 0 || m.input.Value() != "" {
		t.Fatalf("the message did not go now: busy=%t queued=%v input=%q", m.busy, m.queued, m.input.Value())
	}
}

// When a command in the background ends, the owner sees it and the model reads
// it: at its next step, or in a turn of its own when nothing else runs.
func TestTheModelIsToldWhenAShellEnds(t *testing.T) {
	ownSettings(t)
	m := testModel()
	ended := tools.ShellView{ID: 4, Command: "npm run deploy", Started: time.Now().Add(-time.Minute), Ended: time.Now(), Output: "deployed to production"}
	m.busy, m.steer = true, make(chan string, 4)
	m.shellEnded(ended)
	if len(m.steer) != 1 || len(m.blocks) != 1 || !strings.Contains(m.blocks[0].title, "Shell 4 ended with exit 0") {
		t.Fatalf("not told during the turn: %d %+v", len(m.steer), m.blocks)
	}
	if left := m.takeWaiting(); len(left) != 0 || len(m.shellNotes) != 1 {
		t.Fatal("a note the turn did not read was lost")
	}
	m.busy = false
	m.agent = &agent.Agent{Tools: &agent.ToolRegistry{}, Provider: &scriptProvider{responses: [][]provider.Event{{{TextDelta: "deploy is live"}}}}}
	m.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "test-model"})
	if cmd := m.shellEnded(ended); cmd == nil || !m.busy || len(m.shellNotes) != 0 || len(m.steer) != 1 {
		t.Fatalf("no turn of its own: busy=%t notes=%d steer=%d", m.busy, len(m.shellNotes), len(m.steer))
	}
	// One the owner stopped starts no turn: Main reads it with their next words.
	stopped := ended
	stopped.Asked = true
	m.busy = false
	if cmd := m.shellEnded(stopped); cmd != nil || m.busy || len(m.shellNotes) != 1 {
		t.Fatalf("stopping a shell started a turn: busy=%t notes=%d", m.busy, len(m.shellNotes))
	}
	// One started in another chat waits for that chat, and this one is only
	// shown it.
	m.busy, m.sessionPath = false, "/chats/b.json"
	ended.Origin = "/chats/a.json"
	m.shellNotes = nil
	if cmd := m.shellEnded(ended); cmd != nil || len(m.shellNotes) != 0 || len(m.chatNotes["/chats/a.json"]) != 1 {
		t.Fatal("another chat's shell was given to this one, or lost")
	}
	// Back in that chat, its next turn reads it.
	m.sessionPath = "/chats/a.json"
	m.runTurn("what happened?")
	if len(m.steer) != 1 || len(m.chatNotes["/chats/a.json"]) != 0 {
		t.Fatalf("the chat that started it did not get it: steer=%d waiting=%d", len(m.steer), len(m.chatNotes["/chats/a.json"]))
	}
	// A note waiting in one chat stays with it when another chat opens.
	m.busy, m.shellNotes = false, []string{"shell 2 ended"}
	m.newConversation()
	if len(m.shellNotes) != 0 || len(m.chatNotes["/chats/a.json"]) != 1 {
		t.Fatal("a waiting note went along to the new chat")
	}
}

// Nothing the owner wrote is lost: not what waits behind a command that starts
// nothing, not a message half written, not the notes that do not fit.
func TestWhatTheOwnerWroteIsNeverLost(t *testing.T) {
	m, _ := workerModel(t, "")
	m.queued = []string{"/copy", "then do this"}
	if m.sendQueued() == nil || len(m.queued) != 0 {
		t.Errorf("the message behind a command still waits: %q", m.queued)
	}
	m.cancelTurn()

	m, _ = workerModel(t, "")
	before := shortcuts
	defer func() { shortcuts = before }()
	shortcuts = map[string]string{"ctrl+t": "/copy"}
	m.input.SetValue("half a sentence")
	if _, taken := m.ownKeys(tea.KeyMsg{Type: tea.KeyCtrlT}); !taken || m.input.Value() != "half a sentence" {
		t.Errorf("a shortcut took the draft: %q", m.input.Value())
	}
	if said := m.giveBack("the first one"); m.input.Value() != "half a sentence" || !strings.Contains(said, "the first one") {
		t.Errorf("giving back replaced the draft: %q, %q", m.input.Value(), said)
	}
	m.runCommand("/shells 1\nyes") // It once ended the program.

	for i := range 20 {
		m.shellNotes = append(m.shellNotes, fmt.Sprint(agent.NotePrefix, i))
	}
	m.runTurn("go on")
	if got := len(m.steer) + len(m.shellNotes); got != 20 {
		t.Errorf("%d of 20 notes are left", got)
	}
	m.cancelTurn()
	if got := m.expandFileRefs("npm i @types/node, thanks @nobody"); got != "npm i @types/node, thanks @nobody" {
		t.Errorf("a name was read as a file: %s", got)
	}
}

// Words of the side chat that came together are drawn together, in order, and
// its end is kept.
func TestTheSideChatDrawsManyWordsAtOnce(t *testing.T) {
	chat := &sideChat{events: make(chan sideMsg, 8)}
	for _, word := range []string{"one ", "two ", "three"} {
		chat.events <- sideMsg{chat: chat, text: word}
	}
	chat.events <- sideMsg{chat: chat, done: true}
	if got, _ := waitSide(chat)().(sideMsg); got.text != "one two three" || !got.done || got.chat != chat {
		t.Fatalf("%+v", got)
	}
}
