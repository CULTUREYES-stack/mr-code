package main

import tea "github.com/charmbracelet/bubbletea"

func (m *model) startHelper(modelID, task string) tea.Cmd {
	if m.client == nil || m.busy {
		m.addBlock("notice", "Helper", "Connect a provider and finish the current turn first.")
		return nil
	}
	m.busy = true
	m.status = "Waiting for model · Esc cancels"
	m.addBlock("user", "You", task)
	return m.runTurn(task, "helper", modelID)
}
