package main

import (
	"context"
	"errors"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// compact summarizes the conversation when the owner asks, following their
// words, with the same running summary Mr. Code writes when a conversation
// outgrows the model.
func (m *model) compact(words string) tea.Cmd {
	if m.agent == nil || m.client == nil || m.modelName == "" {
		m.addBlock("notice", "Not summarized", "Choose a model first: /model")
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.busy, m.cancelTurn, m.turnStarted = true, cancel, time.Now()
	m.status = "Summarizing · Esc cancels"
	work := *m.agent
	work.Provider, work.Model = m.provider(), m.modelName
	work.ContextBytes = m.contextBytes(m.modelName)
	work.OnSummary = nil
	work.Checkpoint = func([]provider.Message) error { return nil } // Main's talk: saved below, and searched.
	if m.sessionPath != "" {
		plan := ""
		if m.sessionPlan != "" {
			plan = m.planSpendPath(m.sessionPlan)
		}
		m.spend.follow(m.sessionPath, plan)
	}
	work.SpendOK = func() error {
		if which, reason := m.spend.reached(); which != "" {
			return errors.New(reason + ". Raise it in /settings to summarize.")
		}
		return nil
	}
	messages := m.messages
	return func() tea.Msg {
		defer cancel()
		out, covered, err := work.Compact(ctx, messages, words)
		if err == nil {
			m.summaryHook(covered)
		}
		return compactMsg{out, covered, err}
	}
}
