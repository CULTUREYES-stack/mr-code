package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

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
		j, _ := m.loadJob()
		instructions := "You are a helper agent. Complete the assigned task and report results. Read files before editing. Do not plan or discuss — just execute."
		if j != nil {
			instructions += "\n\nLocked job objective: " + j.objective
		}
		helper := &agent.Agent{
			Provider:      m.client,
			Model:         modelID,
			Instructions:  instructions,
			RecordExecution: m.recordExecution,
		}
		if j != nil {
			helper.PlanID = j.id
		}
		helper.Progress = func(ctx context.Context, msgs []provider.Message) (string, bool, error) {
			return "", false, nil
		}
		tools := m.project.Tools()
		helper.Tools, _ = agent.NewToolRegistry(tools...)
		session := filepath.Join(m.stateDir, "session-"+id+".json")
		helper.Checkpoint = func(msgs []provider.Message) error {
			data, err := json.Marshal(msgs)
			if err != nil {
				return err
			}
			return os.WriteFile(session, data, 0600)
		}
		turn, runErr := helper.RunTurn(context.Background(), nil, task)
		if runErr != nil {
			return helperMsg{id: id, model: modelID, err: runErr}
		}
		return helperMsg{id: id, model: modelID, result: turn.AssistantText}
	}
}
