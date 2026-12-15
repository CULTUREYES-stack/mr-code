package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	tea "github.com/charmbracelet/bubbletea"
)

// startWork runs a work turn on the project's open plan. It is the one way in:
// the owner approving the plan card, typing /work, or asking in plain words
// and Mr. Code starting the work all come here. The turn runs until the whole
// plan is proven or the owner is needed; the owner can keep typing, and what
// they send reaches Mr. Code at its next step.
func (m *model) startWork(text string) tea.Cmd {
	if !m.blueprintLocked {
		m.addBlock("notice", "Work", "No plan is approved yet. Describe what you want built; Mr. Code drafts the plan for you to approve.")
		return nil
	}
	if m.client == nil || m.modelName == "" {
		m.addBlock("notice", "Work", "Connect a model first with /connect.")
		return nil
	}
	if m.busy {
		m.status = "Mr. Code is already working · Esc stops"
		return nil
	}
	if text == "" {
		text = agent.NotePrefix + "The owner asked for the work on the approved plan. Continue from the proof board."
	}
	m.working, m.workStarted = true, time.Now()
	m.busy = true
	m.status = "Working · Esc stops"
	return m.runTurn(text, "work")
}

// workSummary is the line the header shows while work runs, so the owner
// always knows whether it is moving and on what. Every value comes from the
// evaluator or the clock, never from a cached string.
func (m *model) workSummary() string {
	if !m.working {
		return ""
	}
	task := m.board.NextID
	if task == "" {
		task = m.workTask
	}
	if task == "" {
		task = "starting"
	} else {
		task = "task " + task
	}
	return fmt.Sprintf("working %s · %s · %s",
		time.Since(m.workStarted).Truncate(time.Second), task, m.board.Count())
}

// startWorkTool lets the model start the work when the owner asks for it in
// plain words. It ends the turn; the work turn starts right after, the same
// as the owner approving the plan card or typing /work. When a drafted plan is
// waiting, it opens the plan card instead: approving stays the owner's own key.
func (m *model) startWorkTool(ready, review func()) agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "start_work",
			Description: "Start (or continue) the work on the approved plan. Call it only when the owner asks for the work, in any words. Mr. Code then works through the plan's tasks and proves the whole plan. When a drafted plan is waiting for approval, it opens the plan card, where the owner approves it.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
		},
		Run: func(ctx context.Context, _ json.RawMessage) (agent.ToolResult, error) {
			if _, waiting := m.waitingDraft(); waiting {
				review()
				return agent.ToolResult{Content: "The drafted plan waits for the owner, who approves it in the plan card; the work then starts.", EndTurn: true}, nil
			}
			plan := m.readSpec()
			if plan.ID == "" || len(plan.Tasks) == 0 {
				return agent.ToolResult{Content: "No approved plan is open. Propose one for the owner to approve.", IsError: true}, nil
			}
			board, err := m.evaluateSpec(ctx, plan)
			if err != nil {
				return agent.ToolResult{Content: "Could not read the plan's proof: " + err.Error(), IsError: true}, nil
			}
			if !board.Pending {
				return agent.ToolResult{Content: "The approved plan is already proven: " + board.Summary() + " For more work, propose a new plan.", IsError: true}, nil
			}
			ready()
			return agent.ToolResult{Content: "Starting the work on the approved plan.", EndTurn: true}, nil
		},
	}
}

// proposePlanTool is how the model hands the owner a plan: explicitly, never
// read out of an ordinary reply. A plan that cannot be followed comes back to
// the model with the reason; a good one is saved for the owner's card.
func (m *model) proposePlanTool(proposed func(tasks int)) agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "propose_plan",
			Description: "Send a plan (or a revised plan) for the owner to review and approve in the plan card. Write it in the plan format from the instructions.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"plan":{"type":"string","description":"The whole plan, in the plan format"}},"required":["plan"]}`),
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct{ Plan string }
			if err := json.Unmarshal(raw, &args); err != nil {
				return agent.ToolResult{Content: "Send the plan as {\"plan\": \"...\"}.", IsError: true}, nil
			}
			body, tasks, err := m.proposedBlueprint(args.Plan, true)
			if err != nil {
				return agent.ToolResult{Content: "The plan was not saved: " + err.Error(), IsError: true}, nil
			}
			if m.sessionPath == "" {
				return agent.ToolResult{Content: "The plan was not saved: this conversation has no saved session yet.", IsError: true}, nil
			}
			if err := writeState(m.sessionPath+".draft.md", []byte(body), false); err != nil {
				return agent.ToolResult{Content: "The plan was not saved: " + err.Error(), IsError: true}, nil
			}
			proposed(tasks)
			if m.blueprintLocked {
				return agent.ToolResult{Content: fmt.Sprintf("Revised plan saved with %s. The owner reviews and approves it in the plan card, which shows it replaces the open plan. Tell them in a sentence or two what changed; during work, end your reply with NEEDS_OWNER: and that sentence.", tasksWord(tasks))}, nil
			}
			return agent.ToolResult{Content: fmt.Sprintf("Plan saved with %s. It waits for the owner, who approves it in the plan card; nothing is handed to a Coder before that, and the work then starts by itself. End this reply now with a sentence or two on what the plan does.", tasksWord(tasks))}, nil
		},
	}
}

// tasksWord counts tasks in plain English: "1 task", "3 tasks".
func tasksWord(n int) string {
	if n == 1 {
		return "1 task"
	}
	return fmt.Sprintf("%d tasks", n)
}

func provenLine(n int) string {
	if n == 1 {
		return "The check passed again on the final files."
	}
	return fmt.Sprintf("All %d checks passed together on the same files.", n)
}
