package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	tea "github.com/charmbracelet/bubbletea"
)

func (m *model) queueEnter(text string) tea.Cmd {
	if m.busy {
		m.queued = append(m.queued, text)
		m.input.Reset()
		m.status = fmt.Sprintf("%d queued · Esc cancels", len(m.queued))
		return nil
	}
	return m.sendMessage(text)
}

func (m *model) sendQueued() tea.Cmd {
	if len(m.queued) == 0 {
		return nil
	}
	next := m.queued[0]
	m.queued = m.queued[1:]
	return m.sendMessage(next)
}

func (m *model) sendMessage(text string) tea.Cmd {
	if strings.HasPrefix(text, "!") {
		return m.runShell(text)
	}
	m.busy = true
	m.status = "Waiting for model · Esc cancels"
	m.addBlock("user", "You", text)
	// A plain request carries no label. The model reads everything the owner
	// said and decides whether to discuss, investigate, or build. Labelling it
	// here would make one word decide the work.
	return m.runTurn(text)
}

func (m *model) runShell(cmdText string) tea.Cmd {
	command := strings.TrimSpace(strings.TrimPrefix(cmdText, "!"))
	if command == "" {
		m.addBlock("notice", "Shell", "Type ! followed by a shell command.")
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelTurn = cancel
	m.turnStarted = time.Now()
	m.busy = true
	m.status = "Running shell · Esc cancels"
	call := provider.ToolCall{ID: "owner-shell", Name: "run_command"}
	m.addBlock("user", "You · Shell", cmdText)
	m.blocks = append(m.blocks, transcriptBlock{kind: "tool", title: command, toolID: call.ID, toolState: "Running", at: m.turnStarted, started: m.turnStarted, open: true})
	m.refreshTranscript()
	history := append([]provider.Message(nil), m.messages...)
	return func() tea.Msg {
		defer cancel()
		finish := turnDoneMsg{shell: true}
		defer func() { m.streamQueue <- finish }()
		guard, err := m.lockWork()
		if err != nil {
			finish.err = err
			return nil
		}
		defer guard.Close()
		job, err := m.loadJob()
		if err != nil {
			finish.err = err
			return nil
		}
		result, err := m.project.RunCommand(ctx, command, 0)
		body := result.Content
		if err != nil {
			body = "ERROR: " + err.Error() + "\n" + body
		} else if result.IsError {
			err = errors.New(body)
			body = "ERROR: " + body
		}
		m.streamQueue <- streamMsg{kind: "result", text: body, call: call}
		finish.err = err
		if result.Execution != nil {
			if job != nil {
				result.Execution.Plan = job.id
				finish.err = errors.Join(err, m.recordExecution(*result.Execution))
			}
			history = append(history, provider.Message{Role: "user", Content: "Command run by the owner: " + command, Execution: result.Execution})
			finish.err = errors.Join(finish.err, m.saveSession(history))
			finish.turn = agent.Turn{Messages: history}
		}
		return nil
	}
}

func (m *model) promptHistory(up bool) {
	if up && m.historyPos < len(m.history) {
		m.historyPos++
	} else if !up && m.historyPos > 0 {
		m.historyPos--
	}
	if m.historyPos > 0 && m.historyPos <= len(m.history) {
		m.input.SetValue(m.history[len(m.history)-m.historyPos])
		m.input.CursorEnd()
	} else if m.historyPos == 0 {
		m.input.Reset()
	}
}

func (m *model) saveHistory(text string) {
	if len(m.history) == 0 || m.history[len(m.history)-1] != text {
		m.history = append(m.history, text)
		if len(m.history) > 100 {
			m.history = m.history[len(m.history)-100:]
		}
	}
	m.historyPos = 0
}

func (m *model) copyLastResponse() {
	for i := len(m.blocks) - 1; i >= 0; i-- {
		if m.blocks[i].kind == "assistant" && m.blocks[i].body != "" {
			osc52Copy(strings.ReplaceAll(m.blocks[i].body, "│ ", ""))
			m.status = "Copied last response"
			return
		}
	}
	m.status = "No response to copy"
}

func (m *model) cycleModel(next bool) tea.Cmd {
	if len(m.modelCatalog) == 0 {
		return nil
	}
	idx := -1
	for i, entry := range m.modelCatalog {
		if entry.ID == m.modelName {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil
	}
	if next {
		idx = (idx + 1) % len(m.modelCatalog)
	} else {
		idx = (idx - 1 + len(m.modelCatalog)) % len(m.modelCatalog)
	}
	m.selectModel(m.modelCatalog[idx].ID)
	return nil
}
