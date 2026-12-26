package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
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
	if _, waiting := m.waitingDraft(); !waiting && m.planOutdated() {
		m.addBlock("notice", "The plan comes first", "The design changed, and the plan does not follow it yet. Mr. Code writes the revised plan now; the work goes on after your yes. To keep the plan as it is, type /plan cancel.")
		return m.goOn(followDesign)
	}
	if text == "" {
		text = agent.NotePrefix + "The owner asked for the work on the approved plan. Continue from the proof board."
	}
	plan := m.readSpec()
	if runs, _ := m.evidenceFiles(plan.ID); len(runs) > 0 {
		if words, err := os.ReadFile(m.progressPath(plan.ID)); err == nil {
			m.addBlock("notice", "Where the work stands", string(words))
		}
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
	if task == "" && m.board.SpecID != "" && !m.board.Pending {
		task = "looking over the whole"
	} else if task == "" {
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
			Description: "Start (or continue) the work on the approved plan.\n- Call it only when the owner asks for the work, in any words.\n- Mr. Code then works through the plan's tasks and proves the whole plan.\n- When a drafted plan is waiting for approval, it opens the plan card, where the owner approves it.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
		},
		Run: func(ctx context.Context, _ json.RawMessage) (agent.ToolResult, error) {
			if card, waiting := m.waitingDraft(); waiting {
				review()
				then := "the work then starts"
				if card.Kind != "" {
					then = "nothing is built before that and a plan"
				}
				return agent.ToolResult{Content: card.waits() + " waits for the owner, who approves it in its card, now open; " + then + ".", EndTurn: true}, nil
			}
			plan := m.readSpec()
			if plan.ID == "" || len(plan.Tasks) == 0 {
				return agent.ToolResult{Content: "No approved plan is open. Propose one for the owner to approve.", IsError: true}, nil
			}
			if m.planOutdated() {
				return agent.ToolResult{Content: "Not started. " + followDesign, IsError: true}, nil
			}
			board, err := m.evaluateSpec(ctx, plan)
			if err != nil {
				return agent.ToolResult{Content: "Could not read the plan's proof: " + err.Error(), IsError: true}, nil
			}
			if !board.Pending && len(board.Judged) > 0 {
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
			Parameters:  json.RawMessage(`{"type":"object","properties":{"plan":{"type":"string","description":"The whole plan, in the plan format"},"why":{"type":"string","description":"For a changed plan: at most two plain lines for the owner, why, and what is different for them"},"straight":{"type":"string","description":"Only without an approved study and design: one plain line, which it is: a small change to something that exists, or the owner told you to go straight to the plan"},` + saidFields + `},"required":["plan","unknown","can_undo","undo"]}`),
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct {
				Plan, Why, Straight string
				saidOfChange
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return agent.ToolResult{Content: "Send the plan as {\"plan\": \"...\", \"unknown\": [], \"can_undo\": true, \"undo\": \"...\"}.", IsError: true}, nil
			}
			body, tasks, err := m.proposedBlueprint(args.Plan, true)
			if err != nil {
				return agent.ToolResult{Content: "The plan was not saved: " + err.Error(), IsError: true}, nil
			}
			if m.sessionPath == "" {
				return agent.ToolResult{Content: "The plan was not saved: this conversation has no saved session yet.", IsError: true}, nil
			}
			_, old, _, revising := m.openPlan()
			if revising {
				if strings.TrimSpace(args.Why) == "" {
					return agent.ToolResult{Content: "The plan was not saved: the owner has an open plan, so say in \"why\", in at most two plain lines, why it changes and what is different for them. Their card opens with it.", IsError: true}, nil
				}
			}
			unstudied := m.beginStage() != ""
			judged := m.judgeChange(ctx, planAreas(spec.Parse(body)), args.saidOfChange)
			if fault, err := m.wayToPlan(ctx, strings.TrimSpace(args.Straight), spec.Parse(body), body, judged); err != nil {
				return agent.ToolResult{}, err
			} else if fault != "" {
				return agent.ToolResult{Content: "The plan was not saved: " + fault + ".", IsError: true}, nil
			}
			if before, found := m.judgedChange(); found {
				judged.Tried, judged.Faster = before.Tried, judged.Faster || before.Faster
			}
			if fault := m.observedFault(body, spec.Parse(body), judged); fault != "" {
				return agent.ToolResult{Content: "The plan was not saved: " + fault + ".", IsError: true}, nil
			}
			data, fault, err := m.dataFault(ctx, body, spec.Parse(body), judged)
			if err != nil {
				return agent.ToolResult{Content: "The plan was not saved: its approved data could not be read: " + err.Error(), IsError: true}, nil
			} else if fault != "" {
				return agent.ToolResult{Content: "The plan was not saved: " + fault + ".", IsError: true}, nil
			}
			if fault := usersFault(spec.ReadBlueprint(body), judged); fault != "" {
				return agent.ToolResult{Content: "The plan was not saved: " + fault + ".", IsError: true}, nil
			}
			if fault := m.planGap(body); fault != "" {
				return agent.ToolResult{Content: "The plan was not saved: " + fault + ".", IsError: true}, nil
			}
			// Advisors read each plan before the owner does, so one whose tasks
			// changed since the owner saw it is read again.
			if seen, waiting := m.waitingPlan(); waiting && !reflect.DeepEqual(spec.Parse(string(seen.blueprint)).Tasks, spec.Parse(body).Tasks) && !m.advised("plan-changed") {
				m.forgetAdvised("plan")
				m.markAdvised("plan-changed")
			}
			if said := m.adviseOnce(ctx, "plan", body); said != "" {
				return agent.ToolResult{Content: "Not shown to the owner yet. Their advisors read the whole plan first:\n" + said + "\n\n- Verify what they say, then send the whole plan again with propose_plan: take in what is right, and list every piece of advice you leave out, with the reason, under \"Not in this plan\", so the owner sees it.\n- The owner reads that version.", NotRun: true}, nil
			}
			if err := writeState(m.sessionPath+".draft.md", []byte(body), false); err != nil {
				return agent.ToolResult{Content: "The plan was not saved: " + err.Error(), IsError: true}, nil
			}
			// The card says it when nobody studied this; an owner who already
			// chose that is not asked twice.
			straight := m.beginPath("straight")
			if unstudied && m.beginText("skipped") == "" {
				err = writeState(straight, []byte(strings.TrimSpace(args.Straight)), false)
			} else if err = os.Remove(straight); errors.Is(err, os.ErrNotExist) {
				err = nil
			}
			if err != nil {
				return agent.ToolResult{Content: "The plan was not saved: " + err.Error(), IsError: true}, nil
			}
			dataLines, err := m.showData(ctx, body, old.ID, data)
			if err != nil {
				return agent.ToolResult{Content: "The plan was not saved: " + err.Error(), IsError: true}, nil
			}
			change, err := json.Marshal(judged)
			if err == nil {
				err = errors.Join(writeState(m.sizePath(), []byte(judged.card()+dataLines), false), writeState(m.planChangePath(), change, false))
			}
			if err != nil {
				return agent.ToolResult{Content: "The plan was not saved: " + err.Error(), IsError: true}, nil
			}
			if err := writeState(m.whyPath(), []byte(strings.TrimSpace(args.Why)), false); err != nil {
				return agent.ToolResult{Content: "The plan was not saved: " + err.Error(), IsError: true}, nil
			}
			m.forgetAdvised("plan-changed")
			proposed(tasks)
			hints := m.planHints(spec.Parse(body))
			if revising {
				return agent.ToolResult{Content: fmt.Sprintf("Revised plan saved with %s (%s). The owner reviews and approves it in the plan card, which opens with your reason. Tell them in a sentence or two what changed; during work, end your reply with NEEDS_OWNER: and that sentence.", tasksWord(tasks), m.planChanges(old, spec.Parse(body))) + planDetails(old, spec.Parse(body)) + hints}, nil
			}
			return agent.ToolResult{Content: fmt.Sprintf("Plan saved with %s. It waits for the owner, who approves it in the plan card; nothing is handed to a Coder before that, and the work then starts by itself. End this reply now with a sentence or two on what the plan does.", tasksWord(tasks)) + hints}, nil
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
