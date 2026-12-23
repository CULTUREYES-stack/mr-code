package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	tea "github.com/charmbracelet/bubbletea"
)

// waitingTitle marks a message typed during a turn until the model reads it.
const waitingTitle = "You · waiting"

// passOn hands a message typed during a turn to the model, which reads it
// between two steps: nothing that runs is stopped for it.
func (m *model) passOn(text string) bool {
	if len(m.steer) == cap(m.steer) {
		// It waits its turn, and its hook runs when it is sent.
		return false
	}
	ok, added := m.messageHook(text)
	if !ok {
		if m.input.Value() == "" {
			m.input.SetValue(text)
			m.addBlock("notice", "Message hook", "Your message hook stopped this message; it is back in the box.\n"+added)
		} else {
			m.addBlock("notice", "Message hook", "Your message hook stopped this message:\n"+text+"\n\n"+added)
		}
		return true
	}
	if added != "" {
		added = "\n\n[The project's message hook added]\n" + added
	}
	select {
	case m.steer <- m.project.Hide(m.expandPastes(text) + added):
		m.waiting = append(m.waiting, text)
		m.addBlock("user", waitingTitle, text)
		return true
	default:
		return false
	}
}

// takeBack returns the newest message still waiting, so the owner can change
// it; the model never reads it.
func (m *model) takeBack() (string, bool) {
	if len(m.waiting) == 0 {
		return "", false
	}
	var kept []string
	for taking := true; taking; {
		select {
		case text := <-m.steer:
			kept = append(kept, text)
		default:
			taking = false
		}
	}
	dropped := false
	for i := len(kept) - 1; i >= 0 && !dropped; i-- {
		if !strings.HasPrefix(kept[i], agent.NotePrefix) {
			kept, dropped = append(kept[:i], kept[i+1:]...), true
		}
	}
	for _, text := range kept {
		m.steer <- text
	}
	if !dropped {
		// The model read it a moment ago.
		return "", false
	}
	last := m.waiting[len(m.waiting)-1]
	m.waiting = m.waiting[:len(m.waiting)-1]
	for i := len(m.blocks) - 1; i >= 0; i-- {
		if m.blocks[i].title == waitingTitle {
			m.blocks = append(m.blocks[:i], m.blocks[i+1:]...)
			break
		}
	}
	return last, true
}

// messageRead is the moment the model took a waiting message.
func (m *model) messageRead() {
	if len(m.waiting) > 0 {
		m.waiting = m.waiting[1:]
	}
	for i := range m.blocks {
		if m.blocks[i].title == waitingTitle {
			m.blocks[i].title, m.blocks[i].cacheOK = "You", false
			return
		}
	}
}

// takeWaiting returns the messages the turn ended without reading, and takes
// them off the screen: they are sent next, or go back to the prompt.
func (m *model) takeWaiting() []string {
	for len(m.steer) > 0 {
		// Mr. Code's own notes wait for the next turn.
		if text := <-m.steer; strings.HasPrefix(text, agent.NotePrefix) {
			m.shellNotes = append(m.shellNotes, text)
		}
	}
	waiting := m.waiting
	m.waiting = nil
	kept := m.blocks[:0]
	for _, b := range m.blocks {
		if b.title != waitingTitle {
			kept = append(kept, b)
		}
	}
	m.blocks = kept
	return waiting
}

// waitingLine says when the model reads what the owner just wrote, and how to
// have it read sooner.
func (m *model) waitingLine() string {
	if len(m.waiting) == 0 {
		return ""
	}
	line := "  Your message waits"
	if len(m.waiting) > 1 {
		line = fmt.Sprintf("  Your %d messages wait", len(m.waiting))
	}
	switch {
	case m.working && m.orchestraRole != "Coder":
		return line + " · read after this step, nothing is stopped · ↑: change it"
	case m.orchestraRole != "Coder":
		return line + " · read after this step · Tab: stop the step and send it now · ↑: change it"
	case atomic.LoadInt32(&m.hurry) == 1:
		return line + " · read as soon as the Coder's step ends · ↑: change it"
	default:
		return line + " · read after the Coder's task · Tab: after this step · ↑: change it"
	}
}

// The side chat is a second, read-only conversation beside the work, in its
// own card. The work never stops for it, and nothing of it enters the work's
// conversation unless the owner sends it there.
type sideChat struct {
	said    []sideLine
	running bool
	cancel  context.CancelFunc
	events  chan sideMsg
	// up is how many lines the owner scrolled back from the newest.
	up int
}

type sideLine struct{ who, text string }

type sideMsg struct {
	chat *sideChat
	text string
	done bool
	err  error
}

const sideRule = "\n\nThis is a side chat" +
	"\n- The owner talks with you while the work goes on by itself beside it. The conversation above is the work's, up to this moment." +
	"\n- Here you only read and talk: you change nothing, start nothing and stop nothing." +
	"\n- Answer the owner's words directly and briefly. Never say that you did or will do something in the work." +
	"\n- When what was said here should change the work, say so in one sentence: the owner sends this chat to the work with Ctrl+S."

func waitSide(chat *sideChat) tea.Cmd { return func() tea.Msg { return <-chat.events } }

// askSide sends the owner's words to the side chat.
func (m *model) askSide(text string) tea.Cmd {
	if m.side == nil {
		m.side = &sideChat{events: make(chan sideMsg, 256)}
	}
	chat := m.side
	if text == "" {
		return nil
	}
	if chat.running {
		m.input.SetValue(text)
		m.input.CursorEnd()
		m.status = "The side chat is still answering · Enter sends when it is done"
		return nil
	}
	before := append([]sideLine(nil), chat.said...)
	chat.said = append(chat.said, sideLine{"You", text}, sideLine{"Mr. Code", ""})
	ctx, cancel := context.WithCancel(context.Background())
	chat.running, chat.cancel, chat.up = true, cancel, 0
	messages, path, skills := m.messages, m.sessionPath, m.activeSkills
	side := *m.agent
	side.Tools = withoutTools(m.reviewTools, "ask_owner", "ask_secret")
	side.Connected, side.Checkpoint, side.Steer, side.Progress, side.Drive = nil, nil, nil, nil, false
	offScreen(&side)
	side.OnToolCall, side.OnToolResult, side.OnRecovery, side.OnRetry, side.OnHeard = nil, nil, nil, nil, nil
	side.SessionID = nil
	side.SpendOK = m.spendOK
	side.ContextBytes = m.contextBytes(side.Model)
	side.OnText = func(s string) { chat.events <- sideMsg{chat: chat, text: s} }
	ask := m.expandPastes(text)
	go func() {
		defer cancel()
		// The work saves every step: its file is newer than the screen's copy.
		if data, err := os.ReadFile(path); path != "" && err == nil {
			if saved, err := readSession(data); err == nil {
				messages = saved
			}
		}
		history := append([]provider.Message(nil), messages...)
		for _, line := range before {
			role := "assistant"
			if line.who == "You" {
				role = "user"
			}
			history = append(history, provider.Message{Role: role, Content: line.text})
		}
		instructions, _, err := m.turnInstructions(ctx, skills, false)
		if err == nil {
			side.Instructions = instructions + sideRule
			_, err = side.RunTurn(ctx, history, m.expandFileRefs(ask))
		}
		chat.events <- sideMsg{chat: chat, done: true, err: err}
	}()
	return waitSide(chat)
}

func withoutTools(registry *agent.ToolRegistry, names ...string) *agent.ToolRegistry {
	if registry == nil {
		empty, _ := agent.NewToolRegistry()
		return empty
	}
	var kept []agent.Tool
next:
	for _, spec := range registry.Specs() {
		for _, name := range names {
			if spec.Name == name {
				continue next
			}
		}
		kept = append(kept, registry.Lookup(spec.Name))
	}
	out, _ := agent.NewToolRegistry(kept...)
	return out
}

func (m *model) handleSide(msg sideMsg) tea.Cmd {
	chat := msg.chat
	last := &chat.said[len(chat.said)-1]
	last.text += plainText(msg.text)
	if !msg.done {
		return waitSide(chat)
	}
	chat.running = false
	if msg.err != nil {
		last.text = strings.TrimSpace(last.text + "\n" + friendlyError(msg.err))
	} else if strings.TrimSpace(last.text) == "" {
		last.text = "No answer came. Ask again, or say it another way."
	}
	return nil
}

// closeSide closes the card; a half answer stops with it.
func (m *model) closeSide() {
	if m.side != nil && m.side.running {
		m.side.cancel()
	}
	m.side = nil
}

// sendSide gives the side chat to the work, in the owner's name: read between
// two steps while work runs, sent as a message when nothing does.
func (m *model) sendSide() tea.Cmd {
	chat := m.side
	if chat == nil || chat.running || len(chat.said) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("From our side chat. Take it into the work:")
	for _, line := range chat.said {
		who := "I said"
		if line.who != "You" {
			who = "You answered"
		}
		b.WriteString("\n\n" + who + ": " + strings.TrimSpace(line.text))
	}
	m.closeSide()
	return m.queueEnter(b.String())
}

// sideKey takes the keys that belong to the side chat's card.
func (m *model) sideKey(key string) (tea.Cmd, bool) {
	page := max(1, m.height/2-5)
	switch key {
	case "esc":
		m.closeSide()
	case "ctrl+s":
		return m.sendSide(), true
	case "pgup":
		m.side.up += page
	case "pgdown":
		m.side.up = max(0, m.side.up-page)
	default:
		return nil, false
	}
	return nil, true
}

func (m *model) sideView(width int) []string {
	chat := m.side
	inner := max(1, width-6)
	var lines []string
	for _, line := range chat.said {
		who := accentBold.Render(line.who)
		if line.who == "You" {
			who = userStyle.Render("You")
		}
		lines = append(lines, who)
		text := strings.TrimSpace(line.text)
		if text == "" {
			text = dimStyle.Render("reading…")
		} else if line.who != "You" {
			text = renderMarkdown(text, inner)
		}
		lines = append(lines, strings.Split(wrapANSI(text, inner), "\n")...)
	}
	if len(lines) == 0 {
		lines = []string{dimStyle.Render("Ask anything about the work. It goes on beside this.")}
	}
	room := max(3, m.height/2-5)
	chat.up = min(chat.up, max(0, len(lines)-room))
	end := len(lines) - chat.up
	foot := "Type to go on here · Ctrl+S sends this to the work · Esc closes"
	if chat.running {
		foot = "Answering · the work goes on · Esc closes"
	}
	if len(lines) > room {
		foot += " · PgUp/PgDn"
	}
	body := append([]string{accentBold.Render("Side chat")}, lines[max(0, end-room):end]...)
	body = append(body, dimStyle.Render(foot))
	return strings.Split(screenBox(strings.Join(body, "\n"), width, colAccent), "\n")
}

// scrollCard moves the open card's text by n lines; it reports whether a card
// was there to move.
func (m *model) scrollCard(up bool, n int) bool {
	switch {
	case m.side != nil:
		if up {
			m.side.up += n
		} else {
			m.side.up = max(0, m.side.up-n)
		}
	case m.infoCard != nil:
		if up {
			m.infoCard.offset = max(0, m.infoCard.offset-n)
		} else {
			m.infoCard.offset += n
		}
	default:
		return false
	}
	return true
}
