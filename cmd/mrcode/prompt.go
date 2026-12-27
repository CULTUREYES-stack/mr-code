package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

func (m *model) queueEnter(text string) tea.Cmd {
	if m.busy {
		m.input.Reset()
		// A message typed during a turn reaches the model at its next step,
		// as in other coding agents. Commands wait for the turn to end.
		// A message with an image waits its turn: a step takes only words.
		if !strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "!") && len(m.imagesIn(text)) == 0 {
			// The status line keeps showing what the turn is doing.
			if m.passOn(text) {
				return nil
			}
		}
		m.queued = append(m.queued, text)
		return nil
	}
	m.ownerAnswers()
	return m.sendMessage(text)
}

func (m *model) sendQueued() tea.Cmd {
	// A command that starts nothing and opens nothing leaves the turn to the
	// next in line.
	for len(m.queued) > 0 && !m.busy && !m.working && m.menu == nil && m.modelPickerStage == 0 && m.connectionStep == 0 {
		next := m.queued[0]
		m.queued = m.queued[1:]
		// A command held for its turn runs as a command, never as words to the model.
		if strings.HasPrefix(next, "/") {
			if handled, cmd := m.runCommand(next); handled != nil {
				if cmd != nil {
					return cmd
				}
				continue
			}
		}
		m.ownerAnswers()
		if cmd := m.sendMessage(next); cmd != nil {
			return cmd
		}
	}
	return nil
}

// giveBack puts a message that was not sent back in the box, and returns what
// to tell the owner: a message being typed there is never replaced.
func (m *model) giveBack(text string) string {
	if draft := m.input.Value(); draft != "" && draft != text {
		return "It was not sent:\n" + text
	}
	m.input.SetValue(text)
	return "It is back in the box."
}

func (m *model) sendMessage(text string) tea.Cmd {
	if strings.HasPrefix(text, "!") {
		return m.runShell(text)
	}
	text = m.attachRefs(text)
	if len(m.imagesIn(text)) > 0 && !m.modelReadsImages() {
		m.addBlock("notice", "Images", m.modelName+" cannot read images. Choose a model that can, or remove the image from the message. "+m.giveBack(text))
		return m.enterPicker(1)
	}
	ok, added := m.messageHook(text)
	if !ok {
		m.addBlock("notice", "Message hook", "Your message hook stopped this message. "+m.giveBack(text)+"\n"+added)
		return nil
	}
	if added != "" {
		added = "\n\n[The project's message hook added]\n" + added
	}
	m.busy, m.selfTurns = true, 0
	m.status = "Waiting for model · Esc cancels"
	m.addBlock("user", "You", text)
	// A plain request carries no label. The model reads everything the owner
	// said and decides whether to discuss, investigate, or build. Labelling it
	// here would make one word decide the work.
	return m.runTurn(m.expandPastes(text) + added)
}

func (m *model) runShell(cmdText string) tea.Cmd {
	command := strings.TrimSpace(strings.TrimPrefix(cmdText, "!"))
	if command == "" {
		m.addBlock("notice", "Shell", "Type ! followed by a shell command.")
		return nil
	}
	if m.launch {
		m.addBlock("notice", "Shell", "No project is open: this is the home folder, where Mr. Code starts. Open the project first (/project <folder>, or ask Mr. Code to open it), then run commands there.")
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelTurn = cancel
	m.turnStarted = time.Now()
	m.busy = true
	m.status = "Running shell · Esc cancels"
	args, _ := json.Marshal(map[string]string{"command": command})
	call := provider.ToolCall{ID: "owner-shell", Name: "run_command", Arguments: args}
	m.addBlock("user", "You · Shell", cmdText)
	m.blocks = append(m.blocks, transcriptBlock{kind: "tool", title: command, toolID: call.ID, toolState: "Running", at: m.turnStarted, started: m.turnStarted, open: true})
	m.refreshTranscript()
	history := append([]provider.Message(nil), m.messages...)
	return func() tea.Msg {
		defer cancel()
		finish := turnDoneMsg{shell: true}
		defer func() { m.streamQueue <- finish }()
		job, err := m.loadJob()
		if err != nil {
			finish.err = err
			return nil
		}
		registry, err := agent.NewToolRegistry(m.project.Tools()...)
		if err != nil {
			finish.err = err
			return nil
		}
		work := agent.Agent{Tools: registry, Checkpoint: func(messages []provider.Message) error { return m.saveSession(messages) }}
		saved, guard, err := m.prepareProjectFlow(&work, job, history)
		if err != nil {
			finish.err = err
			return nil
		}
		defer guard.Close()
		if work.Drive {
			// Reading the board only: the owner's command never runs checks.
			if board, err := m.evaluateSpec(ctx, job.Spec); err != nil {
				finish.err = err
				return nil
			} else if !board.Pending {
				// An owner can still use the shell after the plan is proven.
				// Keep those later commands separate from its proof.
				work.Drive = false
			}
		}
		// The owner's own command: not put to the owner for approval, and
		// outside the task gate. A task's exact check still earns proof.
		result, err := work.RunTool(tools.OwnerCommand(ctx), call)
		body := result.Content
		if err != nil {
			body = "ERROR: " + err.Error() + "\n" + body
		} else if result.IsError {
			err = errors.New(body)
			body = "ERROR: " + body
		}
		m.streamQueue <- streamMsg{kind: "result", text: body, call: call}
		finish.err = err
		saved = append(saved, provider.Message{Role: "user", Content: "Command run by the owner: " + command + "\n" + headAndTail(body, 8<<10), Execution: result.Execution})
		finish.err = errors.Join(finish.err, work.Checkpoint(saved))
		finish.turn = agent.Turn{Messages: saved}
		if work.Drive {
			// A manual command is one action. Report the remaining work without
			// automatically asking the model to continue.
			manual := agent.Turn{NeedsOwner: true}
			finish.taskStatus, finish.jobStep = m.finishPlan(ctx, job, &manual, &finish.err)
			finish.board = job.board
		}
		return nil
	}
}

// Prompt history belongs to the project, as in a shell or other agents: Up
// recalls what was typed here before, across conversations and restarts.
func (m *model) historyPath() string {
	if m.stateDir == "" {
		return ""
	}
	return filepath.Join(m.stateDir, "prompts.jsonl")
}

func (m *model) loadHistory() {
	if m.historyFrom == m.stateDir {
		return
	}
	m.historyFrom, m.history, m.historyPos = m.stateDir, nil, 0
	data, err := os.ReadFile(m.historyPath())
	if err != nil {
		return
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		var text string
		if json.Unmarshal(line, &text) == nil && text != "" {
			m.history = append(m.history, text)
		}
	}
}

func (m *model) promptHistory(up bool) {
	m.loadHistory()
	if !up && m.historyPos == 0 {
		return // nothing newer: what is typed stays
	}
	if up && m.historyPos < len(m.history) {
		if m.historyPos == 0 {
			m.draft = m.input.Value()
		}
		m.historyPos++
	} else if !up && m.historyPos > 0 {
		m.historyPos--
	}
	if m.historyPos > 0 && m.historyPos <= len(m.history) {
		m.input.SetValue(m.history[len(m.history)-m.historyPos])
		m.input.CursorEnd()
	} else if m.historyPos == 0 {
		m.input.SetValue(m.draft)
	}
}

func (m *model) saveHistory(text string) {
	m.loadHistory()
	m.historyPos = 0
	if len(m.history) > 0 && m.history[len(m.history)-1] == text {
		return
	}
	m.history = append(m.history, text)
	if path := m.historyPath(); path != "" {
		line, _ := json.Marshal(m.project.Hide(text))
		file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err == nil {
			_, err = file.Write(append(line, '\n'))
			err = errors.Join(err, file.Close())
		}
		if err != nil {
			logEvent("state", "your message was not added to the prompt history", err)
		}
	}
}

func (m *model) copyLastResponse() {
	for i := len(m.blocks) - 1; i >= 0; i-- {
		if m.blocks[i].kind == "assistant" && m.blocks[i].body != "" {
			m.copyText(m.blocks[i].body)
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

// headAndTail keeps the start of a long output and more of its end, where the
// error is.
func headAndTail(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	part := func(s string) string { return strings.ToValidUTF8(s, "") }
	return part(text[:limit/4]) + fmt.Sprintf("\n[%d bytes in the middle are left out]\n", len(text)-limit) + part(text[len(text)-limit*3/4:])
}
