package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	tea "github.com/charmbracelet/bubbletea"
)

const contextBudgetBytes = 96 << 10

func (m *model) runTurn(text string, action ...string) tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelTurn = cancel
	m.turnStarted = time.Now()
	act := ""
	if len(action) > 0 {
		act = action[0]
	}
	logEvent("turn", fmt.Sprintf("start model=%s action=%s", m.modelName, act), nil)
	m.steer = make(chan string, 16)
	history, steer, review := m.messages, m.steer, m.reviewing
	activeSkill := m.activeSkill
	// A plain request is the normal path. The model reads the whole message and
	// says what it is: a discussion, research, or permission to build. Nothing
	// here greps for a keyword, and no mode decides for the owner.
	draft, side, build := act == "plan", act == "btw", act == "work" || act == "worker"
	discuss := draft || act == "discuss" || side
	var toolset []agent.Tool
	if !review && !discuss {
		toolset = m.mcpFilteredTools()
	}
	m.resetReading()
	return func() tea.Msg {
		defer cancel()
		work := *m.agent
		work.Steer = steer
		work.OnUsage = func(usage provider.Usage) { m.streamQueue <- usage }
		work.Checkpoint = func(msgs []provider.Message) error { return m.saveSession(msgs) }
		if side {
			work.Checkpoint = nil
		}
		if discuss {
			work.Tools = m.reviewTools
		}
		if review {
			if m.reviewModel != "" {
				work.Model = m.reviewModel
			}
			work.Tools = m.reviewTools
			diff, err := m.projectDiff(ctx)
			if err != nil {
				m.streamQueue <- turnDoneMsg{err: err}
				return nil
			}
			text += "\n\nProject diff (including unignored new files):\n" + diff
		} else if len(toolset) > 0 {
			registry, err := agent.NewToolRegistry(toolset...)
			if err != nil {
				m.streamQueue <- turnDoneMsg{err: err}
				return nil
			}
			work.Tools = registry
		}
		if build {
			guard, err := m.lockWork()
			if err != nil {
				m.streamQueue <- turnDoneMsg{err: err}
				return nil
			}
			defer guard.Close()
		}
		var turn agent.Turn
		instructions, j, err := m.turnInstructions(ctx, activeSkill)
		var taskStatus, step string
		if err == nil && build && j != nil && len(j.Tasks) == 0 {
			err = errors.New("add acceptance checks to the blueprint and use /lock before starting /work")
		}
		if err == nil && build && j == nil {
			err = errors.New("use /plan and /lock draft before building a job")
		}
		if err == nil && build && j != nil {
			path := filepath.Join(m.stateDir, "jobs", j.ID, "objective")
			objective, readErr := os.ReadFile(path)
			if errors.Is(readErr, os.ErrNotExist) && act == "work" && text != "" {
				readErr = writeState(path, []byte(text), true)
				if readErr == nil || errors.Is(readErr, os.ErrExist) {
					objective, readErr = os.ReadFile(path)
				}
			}
			if errors.Is(readErr, os.ErrNotExist) {
				readErr = errors.New("use /work <objective> to start the job")
			}
			if readErr == nil && act == "work" && text != "" && text != string(objective) {
				readErr = errors.New("a job already has a locked objective; use /work to resume it or /unlock and /lock to agree a revised blueprint")
			}
			err = readErr
			if err == nil {
				session := filepath.Join(m.stateDir, "session-job-"+j.ID+".json")
				if data, loadErr := os.ReadFile(session); loadErr == nil {
					err = json.Unmarshal(data, &history)
				} else if !errors.Is(loadErr, os.ErrNotExist) {
					err = loadErr
				}
				work.Checkpoint = func(messages []provider.Message) error { return m.saveSession(messages, session) }
				j.objective = string(objective)
				if act == "work" {
					text = "Continue the locked objective from the next open acceptance check. Inspect current files before editing, especially after interruption."
				}
				text += "\n\nLocked objective: " + j.objective
			}
		}
		if err == nil {
			work.Instructions = instructions
			work.RecordExecution = m.recordExecution
			// Explicit job execution can loop on missing proof. Chat and review
			// see the same evidence without being treated as work requests.
			work.Drive = build && j != nil && len(j.Tasks) > 0
			if j != nil {
				work.PlanID = j.ID
			}
			if discuss {
				work.Instructions += "\n\nDiscuss the owner's intent and investigate using read-only tools. Explain tradeoffs or ask a focused question if the answer would change what gets built."
			}
			if act == "" {
				// No command was typed, so the message itself carries the intent.
				// Read all of it before acting: what the owner wants, what they
				// already decided, and whether this is a discussion or permission
				// to change files. Open with one short line saying which you read
				// it as, so the owner can correct it before any work is done.
				work.Instructions += "\n\nRead the whole message before choosing a step. Answer greetings and straightforward questions directly; avoid recapping project state unless relevant. Before starting work on a change, begin with one short line prefixed Understanding: that states the intended outcome. If two readings would produce different work, ask one short question."
			}
			if draft {
				work.Instructions += "\n\nPlan this together with the owner. First read the project with the read-only tools: what language and build it uses, what already exists. Use project-relative paths and use . for the project root. Propose in the language the project already uses, never a different one. Then write the spec in plain text with three parts and nothing else:\n1. The objective, in two or three lines.\n2. The decisions taken, so nothing is guessed later.\n3. The tasks, in order, each as:\n- [ ] **1** short name\n      needs — (or the task numbers it stands on)\n      touches the files it may change\n      scope: what to get right here\n      check: the exact command that proves it\nWrite only the spec, without Markdown code fences. Do not ask whether to proceed; the owner answers by approving the card. Every task needs a `check:` line holding one command that can run as written, with no prose around it. Do not write code."
			}
			if j != nil && len(j.Tasks) > 0 && !draft {
				work.Progress = func(ctx context.Context, messages []provider.Message) (string, bool, error) {
					// The one evaluator: the same answer the cards and /proof read.
					board, err := m.evaluateSpec(ctx, j.Spec)
					if err != nil {
						return "", true, err
					}
					if work.Drive && board.Pending {
						task, found := j.Spec.Task(board.NextID)
						if !found || task.Unproved {
							return "", true, fmt.Errorf("the locked plan needs an owner decision before proof can continue\n%s", strings.TrimSpace(board.Details))
						}
					}
					return "\n\nProof from actual results:\n" + board.Summary() + "\n" + board.Details, board.Pending, nil
				}
			}
			// Context budget: apply to every turn so overflow can't wedge the session.
			work.ContextBytes = contextBudgetBytes
			if limit := m.contextLimits[work.Model]; limit > 0 {
				work.ContextBytes = min(work.ContextBytes, limit*2)
			}
			if work.Drive {
				work.Instructions += "\nChoose implementation steps within the original plan. Run each locked check as its own run_command with the exact command string. A compound command or extra flag won't count as proof, even if the test passes. Keep working from the recorded results. For a decision that changes the locked plan, start your reply with NEEDS_OWNER: and state the evidence and choice."
			}
			if build && len(m.judgeModels) > 0 && m.client != nil {
				team := &agent.Team{Worker: &work, Stop: cancel, OnJudgeEvent: func(e agent.JudgeEvent) {
					m.streamQueue <- judgeEventMsg{e}
				}}
				for _, judgeID := range m.judgeModels {
					judge := &agent.Agent{
						Provider:        m.client,
						Model:           judgeID,
						Tools:           m.reviewTools,
						Instructions:    instructions + "\nYou are a judge. Use list_files, read_file, search_files, and project_map to verify claims. NEVER edit or run commands.",
						PlanID:          work.PlanID,
						RecordExecution: m.recordExecution,
						ContextBytes:    48 << 10,
					}
					if limit := m.contextLimits[judgeID]; limit > 0 {
						judge.ContextBytes = min(judge.ContextBytes, limit*2)
					}
					team.Judges = append(team.Judges, judge)
				}
				turn, err = agent.RunTeam(ctx, team, history, text)
			} else {
				turn, err = work.RunTurn(ctx, history, text)
			}
			if draft && err == nil && len(turn.Messages) > 0 {
				body, parsed := spec.Draft(turn.Messages[len(turn.Messages)-1].Content)
				if len(parsed.Tasks) != 0 {
					err = writeState(filepath.Join(m.stateDir, "blueprint-draft.md"), []byte(body), false)
					if err == nil {
						checked := len(parsed.Commands)
						taskStatus = fmt.Sprintf("Plan drafted · %d task(s), %d with a command. Review the card, then approve.", len(parsed.Tasks), checked)
					}
				} else {
					taskStatus = "No plan was saved: no task list could be read from the reply."
				}
			}
			if work.Drive && !errors.Is(err, context.Canceled) {
				board, proofErr := m.evaluateSpec(context.Background(), j.Spec)
				if proofErr == nil {
					taskStatus = board.Summary()
				} else if err == nil {
					err = proofErr
				}
			}
		}
		if draft && taskStatus != "" {
			logEvent("plan", taskStatus, nil)
		}
		if err != nil {
			logEvent("turn", "error", err)
		} else {
			logEvent("turn", fmt.Sprintf("done tools=%d status=%s", turn.ToolCalls, taskStatus), nil)
		}
		if side {
			turn.Messages = nil
		}
		m.streamQueue <- turnDoneMsg{turn: turn, err: err, taskStatus: taskStatus, jobStep: step}
		return nil
	}
}

// resetReading clears what the model said it understood, so a new turn starts
// with no stale reading in the header.
func (m *model) resetReading() {
	m.reading, m.readingBuffer = "", ""
	m.readingCaptured = false
}
