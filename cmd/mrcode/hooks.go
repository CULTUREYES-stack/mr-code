package main

import (
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// startSaidMsg carries what the start hook printed.
type startSaidMsg struct{ said string }

// startHook runs the project's start hook when Mr. Code opens the project.
func (m *model) startHook() tea.Cmd {
	if !m.projectTrusted || m.launch || m.root == "" {
		return nil
	}
	return func() tea.Msg {
		_, said := m.runHook("start", "open project", m.root, "")
		return startSaidMsg{strings.TrimSpace(said)}
	}
}

// summaryHook runs when the conversation was summarized.
func (m *model) summaryHook(covered int) {
	m.runHook("summary", "summarize conversation", strconv.Itoa(covered)+" earlier messages became one summary", "")
}

// messageHook runs before an owner's message is sent. It stops the message
// when it exits non-zero; what it prints on success goes with the message.
func (m *model) messageHook(text string) (bool, string) {
	ok, said := m.runHook("message", "message", m.expandPastes(text), "")
	return ok, strings.TrimSpace(said)
}

// stopHook runs when a turn ends, with how it ended and the last reply.
func (m *model) stopHook(status string) tea.Cmd {
	if !m.projectTrusted || m.launch {
		return nil
	}
	reply := ""
	for i := len(m.blocks) - 1; i >= 0; i-- {
		if m.blocks[i].kind == "assistant" {
			reply = m.blocks[i].body
			break
		}
	}
	return func() tea.Msg {
		m.runHook("stop", "turn ended", status, reply)
		return nil
	}
}
