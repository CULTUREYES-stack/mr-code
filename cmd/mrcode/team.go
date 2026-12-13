package main

import (
	"context"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// runWithTeam keeps one worker responsible for the plan and gives configured
// advisors read-only access when a tool fails.
func (m *model) runWithTeam(ctx context.Context, work *agent.Agent, history []provider.Message, text string, events func(agent.JudgeEvent)) (agent.Turn, error) {
	if m.client != nil || m.coderModel != "" || len(m.specialists) != 0 {
		return m.runOrchestra(ctx, work, history, text, events)
	}
	team := agent.Team{Worker: work, OnJudgeEvent: events}
	for _, id := range m.judgeModels {
		if id == work.Model {
			continue
		}
		budget := contextBudgetBytes
		if limit := m.contextLimits[id]; limit > 0 {
			budget = min(budget, limit*2)
		}
		team.Judges = append(team.Judges, &agent.Agent{
			Provider: work.Provider, Model: id, Tools: m.reviewTools,
			Instructions: work.Instructions + "\nYou are an independent advisor. Only investigate with the provided read-only tools. Do not claim proof or change files.",
			ContextBytes: budget,
		})
	}
	if len(team.Judges) == 0 {
		return work.RunTurn(ctx, history, text)
	}
	previous := work.OnToolResult
	defer func() { work.OnToolResult = previous }()
	var needsAdvice bool
	work.OnToolResult = func(call provider.ToolCall, result agent.ToolResult, err error) {
		if previous != nil {
			previous(call, result, err)
		}
		needsAdvice = needsAdvice || work.Drive && (err != nil || result.IsError)
	}
	team.ShouldAdvise = func() bool {
		review := needsAdvice
		needsAdvice = false
		return review
	}
	return agent.RunTeam(ctx, &team, history, text)
}
