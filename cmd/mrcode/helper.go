package main

import tea "github.com/charmbracelet/bubbletea"

func (m *model) startHelper(modelID, task string) tea.Cmd {
	m.busy = true
	m.status = "Waiting for model · Esc cancels"
	m.addBlock("user", "You", task)
	return m.runTurn(task, "helper", modelID)
}
