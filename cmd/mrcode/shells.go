package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

// shellEndMsg says a command in the background ended.
type shellEndMsg struct{ view tools.ShellView }

// shellEnded tells the owner, and the model, which reads its end at its next
// step, or in a turn of its own when nothing else runs.
func (m *model) shellEnded(v tools.ShellView) tea.Cmd {
	m.addBlock("notice", fmt.Sprintf("Shell %d %s", v.ID, v.Ending()), v.Command)
	note := shellNews(v)
	if v.Origin != "" && v.Origin != m.sessionPath {
		// Another conversation started it: that one reads it at its next turn.
		if m.chatNotes == nil {
			m.chatNotes = map[string][]string{}
		}
		m.chatNotes[v.Origin] = append(m.chatNotes[v.Origin], note)
		m.blocks[len(m.blocks)-1].body += " · started in another chat"
		return nil
	}
	if m.lanes.tellCoder(v.Task, note) {
		return nil // the Coder that started it reads it
	}
	if v.Asked && v.Task != "" {
		return nil // it ended with the Coder that started it, whose report says so
	}
	if v.Asked && !m.busy {
		m.shellNotes = append(m.shellNotes, note)
		return nil // the owner stopped it: Main reads it with their next words
	}
	if m.busy && m.steer != nil {
		select {
		case m.steer <- note:
			return nil
		default:
		}
	}
	if m.busy || m.working || m.planReviewOpen() || m.pending != nil || m.client == nil || m.modelName == "" || selfTurns > 0 && m.selfTurns >= selfTurns {
		m.shellNotes = append(m.shellNotes, note)
		if selfTurns > 0 && m.selfTurns == selfTurns && !m.busy && !m.working && m.pending == nil && !m.planReviewOpen() {
			m.selfTurns++ // Said once.
			m.addBlock("notice", "Background work", "Another command ended. Mr. Code reads it with your next message.")
		}
		return nil
	}
	// Turns Mr. Code starts by himself are counted until the owner writes,
	// so a command that keeps ending cannot keep him going alone.
	m.selfTurns++
	m.busy = true
	m.status = "Waiting for model · Esc cancels"
	return m.runTurn(note)
}

// shellNews is what the model that started a shell reads when it ends.
func shellNews(v tools.ShellView) string {
	output := v.Output
	if len(output) > 2000 {
		output = "…" + output[len(output)-2000:]
	}
	return agent.NotePrefix + fmt.Sprintf("Shell %d (%s) %s. Its last output:\n%s\nshell_output reads all of it.", v.ID, v.Command, v.Ending(), strings.ToValidUTF8(output, ""))
}

// shellsMenu lists the commands in the background: read one, or stop it.
func (m *model) shellsMenu() {
	var views []tools.ShellView
	if m.project != nil {
		views = m.project.Shells()
	}
	if len(views) == 0 {
		m.addBlock("notice", "Shells", "No command runs in the background. While a command runs, Ctrl+B moves it there, and the conversation goes on.")
		return
	}
	var items []menuItem
	for i := len(views) - 1; i >= 0; i-- {
		v := views[i]
		state, group := "", "Ended"
		if v.Running {
			state, group = "connected", "Running"
		}
		items = append(items, menuItem{label: fmt.Sprintf("Shell %d · %s", v.ID, oneLine(v.Command)), detail: v.Ending(), group: group, state: state, pick: func(m *model) tea.Cmd {
			now, _ := m.project.Shell(v.ID)
			output := strings.TrimSpace(now.Output)
			if output == "" {
				output = "(nothing written yet)"
			}
			m.addBlock("notice", fmt.Sprintf("Shell %d · %s", now.ID, now.Ending()), now.Command+"\n\n"+output)
			if now.Running {
				rows := []menuItem{
					{label: "Stop it", detail: "it and everything it started", pick: func(m *model) tea.Cmd {
						m.project.StopShell(now.ID)
						return nil
					}},
					{label: "Type a line into it", detail: "an answer to a question it asks", pick: func(m *model) tea.Cmd {
						m.input.SetValue(fmt.Sprintf("/shells %d ", now.ID))
						m.input.CursorEnd()
						return nil
					}},
					{label: "Leave it running", pick: func(*model) tea.Cmd { return nil }},
				}
				if !now.Input {
					rows = slices.Delete(rows, 1, 2) // it takes no typing
				}
				m.openMenu(fmt.Sprintf("Shell %d", now.ID), rows)
			}
			return nil
		}})
	}
	m.openMenu("Shells", items)
}

// typeIntoShell sends the owner's line to a shell in the background.
func (m *model) typeIntoShell(id, text string) {
	n, err := strconv.Atoi(id)
	if err != nil || m.project == nil {
		m.addBlock("notice", "Shells", "Write it as /shells <number> <text>, for example /shells 2 y")
		return
	}
	if err := m.project.SendShell(n, text); err != nil {
		m.addBlock("notice", "Shells", err.Error())
		return
	}
	m.addBlock("notice", fmt.Sprintf("Shell %d", n), "Typed: "+text)
}

// endShellsOf stops what a task's Coder left running, and says what it was.
func (m *model) endShellsOf(task string) string {
	if m.project == nil {
		return ""
	}
	var left []string
	for _, v := range m.project.Shells() {
		if v.Running && v.Task == task && m.project.StopShell(v.ID) {
			left = append(left, v.Command)
		}
	}
	if len(left) == 0 {
		return ""
	}
	return "\nIt left these running, and they were stopped: " + strings.Join(left, "; ")
}
