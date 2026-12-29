package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

type handoff struct {
	Version   int                `json:"version"`
	Workspace string             `json:"workspace,omitempty"`
	Blueprint string             `json:"blueprint,omitempty"`
	Diff      string             `json:"tracked_diff,omitempty"`
	Messages  []provider.Message `json:"session"`
}

const handoffLimit = 32 << 20

func (m *model) exportHandoff() (string, error) {
	if len(m.messages) == 0 {
		return "", errors.New("there is no conversation to export")
	}
	var data []byte
	var err error
	if text, plan, _, ok := m.openPlan(); ok && m.sessionPlan != "" && m.sessionPlan == plan.ID {
		data = []byte(text)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	diff, err := m.projectDiff(ctx)
	if err != nil {
		diff = "(Git diff unavailable at export.)"
	}
	record := handoff{Version: 1, Blueprint: string(data), Messages: m.messages, Workspace: m.project.Workspace(ctx), Diff: diff}
	payload, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return "", err
	}
	if len(payload) > handoffLimit {
		return "", errors.New("session is too large to export (32 MiB maximum)")
	}
	path := filepath.Join(m.stateDir, "handoff-"+time.Now().UTC().Format("20060102T150405.000000000")+".json")
	if err := writeState(path, payload, true); err != nil {
		return "", err
	}
	return "Saved " + path + "\nContains conversation, tool output, and code changes. Review before sharing.", nil
}

func (m *model) importHandoff(path string) (string, error) {
	if path == "" {
		return "", errors.New("use /import <path to a handoff file>")
	}
	path = m.typedPath(path)
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > handoffLimit {
		return "", errors.New("handoff must be a regular file no larger than 32 MiB")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	payload, err := io.ReadAll(io.LimitReader(file, handoffLimit+1))
	if err != nil {
		return "", err
	}
	var record handoff
	if len(payload) > handoffLimit || json.Unmarshal(payload, &record) != nil || record.Version != 1 || len(record.Messages) == 0 || len(record.Blueprint) > 128<<10 {
		return "", errors.New("invalid Mr. Code handoff")
	}
	for i, msg := range record.Messages {
		switch msg.Role {
		case "user", "assistant", "tool":
		default:
			return "", fmt.Errorf("unsupported role in imported session: %q", msg.Role)
		}
		if msg.Execution != nil {
			record.Messages[i].Execution.Plan = ""
		}
	}
	locked, _, _, open := m.openPlan()
	if record.Blueprint != "" && open && record.Blueprint != locked {
		return "", errors.New("the imported plan differs from this project's open plan; finish or /unlock the open plan first")
	}
	if record.Blueprint != "" && !open {
		if _, err := m.lockPlan([]byte(record.Blueprint), ""); err != nil {
			return "", err
		}
	}
	match := "The workspace differs or could not be verified. Imported checks are historical. No code changes were applied."
	if record.Workspace != "" && record.Workspace == m.project.Workspace(context.Background()) {
		match = "Tracked and unignored files match the export. No code changes were applied."
	}
	if record.Blueprint != "" && !open {
		match += " Its approved plan is now this project's open plan; /unlock files it."
	}
	history := append(record.Messages, provider.Message{Role: "user", Note: true, Content: agent.NotePrefix + "Session imported from a Mr. Code handoff. " + match})
	previous, previousPlan := m.sessionPath, m.sessionPlan
	m.sessionPath, m.sessionPlan = "", ""
	if record.Blueprint != "" {
		m.sessionPlan = m.readSpec().ID
	}
	if err := m.saveSession(history); err != nil {
		m.sessionPath, m.sessionPlan = previous, previousPlan
		return "", err
	}
	m.messages = history
	m.blueprintLocked = record.Blueprint != "" || open
	m.restoreTranscript()
	return match, nil
}
