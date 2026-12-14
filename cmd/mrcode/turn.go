package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	tea "github.com/charmbracelet/bubbletea"
)

// fileRefRe matches @path or @path#start or @path#start-end references.
var fileRefRe = regexp.MustCompile(`@([^\s#]+)(?:#(\d+)(?:-(\d+))?)?`)

// imageRefRe matches @image path references for attaching images.
var imageRefRe = regexp.MustCompile(`@image\s+([^\s]+)`)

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
	activeSkills := m.activeSkills
	// A plain request is the normal path. The model reads the whole message and
	// says what it is: a discussion, research, or permission to build. Nothing
	// here greps for a keyword, and no mode decides for the owner.
	draft, side, build := act == "plan", act == "btw", act == "work" || act == "worker"
	discuss := draft || act == "discuss" || side
	changeable := !review && !discuss
	var toolset []agent.Tool
	if changeable {
		toolset = m.mcpFilteredTools()
		if m.project != nil {
			toolset = append(toolset, conversationSearchTool(func() []provider.Message { return m.messages }, m.stateDir, func() string { return m.sessionPath }))
		}
	}
	m.resetReading()
	return func() tea.Msg {
		defer cancel()
		// Expand @file#lines references so the model can see the referenced
		// content. Only files inside the project are readable.
		text = m.expandFileRefs(text)
		text = m.expandImageRefs(text)
		work := *m.agent
		sessionID := strings.TrimSuffix(filepath.Base(m.sessionPath), ".json")
		work.SessionID = func() string { return sessionID }
		if act == "helper" && len(action) > 1 {
			work.Model = action[1]
		}
		work.Steer = steer
		work.OnUsage = func(usage provider.Usage) { m.streamQueue <- usage }
		attach := build && m.sessionPlan == ""
		work.Checkpoint = func(msgs []provider.Message) error {
			if err := m.saveSession(msgs); err != nil {
				return err
			}
			sessionID = strings.TrimSuffix(filepath.Base(m.sessionPath), ".json")
			if attach && work.PlanID != "" {
				attach = false
				return writeState(m.sessionPath+".plan", []byte(work.PlanID), false)
			}
			return nil
		}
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
		var turn agent.Turn
		instructions, j, err := m.turnInstructions(ctx, activeSkills, build || review)
		canPropose := !build && !discuss && !review && j == nil
		if canPropose {
			work.Tools = m.reviewTools
			if work.Tools == nil {
				work.Tools, _ = agent.NewToolRegistry()
			}
		}
		var taskStatus, step string
		var board taskBoard
		work.Instructions = instructions
		if err == nil && changeable && !canPropose {
			var guard io.Closer
			history, guard, err = m.prepareProjectFlow(&work, j, history, !build)
			if guard != nil {
				defer guard.Close()
			}
		}
		if err == nil && build && j == nil {
			err = errors.New("use /plan and /lock draft before building a job")
		}
		if err == nil && build && m.sessionPlan != "" && j.ID != m.sessionPlan {
			err = errors.New("the approved plan changed in another session; review the project before continuing")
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
				readErr = nil
				summary, _, _ := readSpecSections(j.blueprint)
				objective = []byte(summary)
			}
			if readErr == nil && act == "work" && len(objective) > 0 && text != "" && text != string(objective) {
				readErr = errors.New("a job already has a locked objective; use /work to resume it or /unlock and /lock to agree a revised blueprint")
			}
			err = readErr
			if err == nil {
				j.objective = string(objective)
				if act == "work" {
					text = "Continue the locked objective from the next open acceptance check. Inspect current files before editing, especially after interruption."
				}
				text += "\n\nLocked objective: " + j.objective
			}
		}
		if err == nil {
			if discuss {
				work.Instructions += "\n\nDiscuss the owner's intent and investigate using read-only tools. Explain tradeoffs or ask a focused question if the answer would change what gets built."
			}
			if act == "" && !canPropose {
				// No command was typed, so the message itself carries the intent.
				// Read all of it before acting: what the owner wants, what they
				// already decided, and whether this is a discussion or permission
				// to change files. Open with one short line saying which you read
				// it as, so the owner can correct it before any work is done.
				work.Instructions += "\n\nRead the whole message before choosing a step. Answer greetings and straightforward questions directly; avoid recapping project state unless relevant. If the owner asks for review only or says no changes, use read-only file and search tools. Before starting work on a change, begin with one short line prefixed Understanding: that states the intended outcome. If two readings would produce different work, ask one short question."
			}
			if draft || canPropose {
				work.CheckResponse = func(text string) error {
					_, _, err := proposedBlueprint(text, draft)
					return err
				}
				if canPropose {
					work.Instructions += "\n\nAnswer greetings directly. Never treat a greeting as a request to work or use tools. In ordinary chat, answer questions and keep discussing while the owner is exploring. If the intent is ambiguous, ask a focused question or ask whether they want a blueprint. When the owner asks for a change and the goal is clear, propose the blueprint in the format below. The owner can revise or approve it before work starts."
				}
				work.Instructions += "\n\nFor a blueprint, read the project with the read-only tools and use project-relative paths. Write it in plain text with three parts:\n1. The objective\n2. The decisions taken\n3. The tasks\n- [ ] **1** short name\n      needs: — (or comma-separated task numbers)\n      touches: comma-separated project paths\n      scope: what to get right here\n      check: the exact command that proves it\nUse one task when implementation and testing belong together. For larger work, include an integrated acceptance check. Each check must cover its task, use only the files already available at that step, and leave project files unchanged. Put build artifacts outside the project folder. Drafting uses read-only tools. The owner approves the blueprint in the card."
			}
			if review && j != nil && len(j.Tasks) > 0 {
				work.Progress = func(ctx context.Context, _ []provider.Message) (string, bool, error) {
					board, err := m.evaluateSpec(ctx, j.Spec)
					return "\n\nRecorded proof:\n" + board.Summary() + "\n" + board.Details, board.Pending, err
				}
			}
			// Context budget: apply to every turn so overflow can't wedge the session.
			work.ContextBytes = contextBudgetBytes
			if limit := m.contextLimits[work.Model]; limit > 0 {
				work.ContextBytes = min(work.ContextBytes, limit*2)
			}

			if review {
				turn, err = work.RunTurn(ctx, history, text)
			} else {
				turn, err = m.runWithTeam(ctx, &work, history, text, func(event agent.JudgeEvent) {
					m.streamQueue <- judgeEventMsg{event}
				})
			}
			if err == nil && (draft || canPropose) {
				body, tasks, validationErr := proposedBlueprint(turn.AssistantText, draft)
				if validationErr != nil {
					err = validationErr
				} else if tasks > 0 {
					err = writeState(m.sessionPath+".draft.md", []byte(body), false)
					if err == nil {
						taskStatus = fmt.Sprintf("Plan drafted · %d task(s). Review and approve to start.", tasks)
					}
				}
			}
			if work.Drive {
				taskStatus, step = m.finishPlan(ctx, j, &turn, &err)
				board = j.board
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
		m.streamQueue <- turnDoneMsg{turn: turn, err: err, taskStatus: taskStatus, jobStep: step, board: board}
		return nil
	}
}

func proposedBlueprint(reply string, required bool) (string, int, error) {
	body, plan := spec.Draft(reply)
	objective, _, _ := readSpecSections(body)
	if !required && (len(plan.Tasks) == 0 || objective == "") {
		return "", 0, nil
	}
	if len(plan.Tasks) == 0 || objective == "" {
		return "", 0, errors.New("return a complete blueprint with an objective and a task list")
	}
	if err := plan.Validate(); err != nil {
		return "", 0, err
	}
	for _, task := range plan.Tasks {
		if task.Scope == "" || len(task.Touches) == 0 || task.Check == "" {
			return "", 0, fmt.Errorf("task %s needs a scope, allowed files, and an exact check", task.ID)
		}
	}
	return body, len(plan.Tasks), nil
}

// resetReading clears what the model said it understood, so a new turn starts
// with no stale reading in the header.
func (m *model) resetReading() {
	m.reading, m.readingBuffer = "", ""
	m.readingCaptured = false
}

// expandFileRefs replaces @path and @path#start-end references in the owner's
// message with the referenced file content, so the model can read the actual
// lines. Only files inside the project are readable; anything else is left as-is.
func (m *model) expandFileRefs(text string) string {
	return fileRefRe.ReplaceAllStringFunc(text, func(match string) string {
		groups := fileRefRe.FindStringSubmatch(match)
		if len(groups) < 2 {
			return match
		}
		path := groups[1]
		if filepath.IsAbs(path) || strings.HasPrefix(path, "..") {
			return match // refuse to read outside the project
		}
		full := filepath.Join(m.root, path)
		data, err := os.ReadFile(full)
		if err != nil {
			return match
		}
		body := string(data)
		if groups[2] != "" {
			start, _ := strconv.Atoi(groups[2])
			end := len(lines(body))
			if groups[3] != "" {
				end, _ = strconv.Atoi(groups[3])
			}
			ls := lines(body)
			if start < 1 {
				start = 1
			}
			if end > len(ls) {
				end = len(ls)
			}
			if start > end || start > len(ls) {
				return match
			}
			var sel []string
			for i := start - 1; i < end; i++ {
				sel = append(sel, ls[i])
			}
			body = strings.Join(sel, "\n")
		}
		return fmt.Sprintf("\n[File: %s]\n%s\n[/File]\n", path, body)
	})
}

func lines(s string) []string {
	return strings.Split(s, "\n")
}

// expandImageRefs replaces @image path references with a visible placeholder so
// the owner knows an image is attached and vision-capable models can see it.
// Only files inside the project are readable.
func (m *model) expandImageRefs(text string) string {
	return imageRefRe.ReplaceAllStringFunc(text, func(match string) string {
		groups := imageRefRe.FindStringSubmatch(match)
		if len(groups) < 2 {
			return match
		}
		path := groups[1]
		if filepath.IsAbs(path) || strings.HasPrefix(path, "..") {
			return match
		}
		full := filepath.Join(m.root, path)
		info, err := os.Stat(full)
		if err != nil {
			return match
		}
		return fmt.Sprintf("\n[Image: %s · %d bytes]\n[/Image]\n", path, info.Size())
	})
}
