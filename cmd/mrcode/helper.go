package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	tea "github.com/charmbracelet/bubbletea"
)

type helperMsg struct {
	id     string
	model  string
	result string
	err    error
}

func (m *model) startHelper(modelID, task string) tea.Cmd {
	if m.client == nil || m.busy {
		m.addBlock("notice", "Helper", "Connect a provider and finish the current turn first.")
		return nil
	}
	h := sha256.Sum256([]byte(task))
	id := fmt.Sprintf("helper-%x", h[:4])
	return func() tea.Msg {
		ctx := context.Background()
		instructions, j, err := m.turnInstructions(ctx, "")
		if err != nil {
			return helperMsg{id: id, model: modelID, err: err}
		}
		instructions += "\n\nComplete the assigned task and report the actual results. Read files before editing."
		helper := &agent.Agent{
			Provider:        m.client,
			Model:           modelID,
			Instructions:    instructions,
			RecordExecution: m.recordExecution,
			ContextBytes:    contextBudgetBytes,
		}
		if j != nil {
			helper.PlanID = j.ID
		}
		tools := m.project.Tools()
		helper.Tools, _ = agent.NewToolRegistry(tools...)
		session := filepath.Join(m.stateDir, fmt.Sprintf("session-%s-%d.json", id, time.Now().UnixNano()))
		helper.Checkpoint = func(messages []provider.Message) error { return m.saveSession(messages, session) }
		turn, runErr := helper.RunTurn(ctx, nil, task)
		if runErr != nil {
			return helperMsg{id: id, model: modelID, err: runErr}
		}
		return helperMsg{id: id, model: modelID, result: turn.AssistantText}
	}
}
