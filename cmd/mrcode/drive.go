package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// prepareProjectFlow gives every write-capable route the same lock, job
// history, and tool guard. Chat enters driven work on its first write request.
func (m *model) prepareProjectFlow(work *agent.Agent, j *job, history []provider.Message, auto bool) ([]provider.Message, io.Closer, error) {
	guard, err := m.lockWork()
	if err != nil {
		return nil, nil, err
	}
	snapshot := m.readSpec()
	if (j == nil && snapshot.ID != "") || (j != nil && j.ID != snapshot.ID) {
		guard.Close()
		return nil, nil, errors.New("the locked plan changed while starting; try again")
	}
	if j == nil {
		return history, guard, nil
	}
	if !auto && len(j.Tasks) > 0 && work.Checkpoint == nil {
		history, err = m.resumePlan(work, j.ID, history)
		if err != nil {
			guard.Close()
			return nil, nil, err
		}
	}
	m.drivePlan(work, j.Spec)
	if auto {
		work.Drive = false
		work.StartWork = projectChange
	}
	return history, guard, nil
}

func projectChange(call provider.ToolCall) bool {
	switch call.Name {
	case "read_file", "batch_read", "list_files", "search_files", "find_files", "project_map", "go_navigation", "search_conversation", "ask_owner", "todo_list", "fresh_start", "web_fetch", "consult_specialist", "find_team_models":
		return false
	default:
		return true
	}
}

// drivePlan gives interactive work, background work, and headless work the
// same proof gate and the same task scope.
func (m *model) drivePlan(work *agent.Agent, plan spec.Spec) {
	work.PlanID, work.Drive = plan.ID, true
	work.Instructions += "\nOnly when the owner requests work, work through the locked blueprint in order. Inspect what each task depends on and what depends on it. Follow the current scope. Only an actual passing check for every task on the current project state completes the work. Run each exact check by itself. Ask the owner only for decisions or permissions you cannot supply."
	var task spec.Task
	var scopeBefore, checkBefore string
	scopePath := filepath.Join(m.stateDir, "jobs", plan.ID, "scope-pending")
	work.Progress = func(ctx context.Context, _ []provider.Message) (string, bool, error) {
		if !work.Drive {
			return "", false, nil
		}
		if len(plan.Tasks) == 0 {
			return "", true, errors.New("the locked plan has no tasks; add tasks with acceptance checks and lock the revised plan")
		}
		if data, err := os.ReadFile(scopePath); err == nil {
			id, fingerprint, found := strings.Cut(string(data), "\n")
			previous, valid := plan.Task(id)
			if !found || !valid || fingerprint == "" || m.project == nil {
				return "", true, errors.New("the last command's scope could not be verified")
			}
			actual, err := m.project.ScopeSnapshot(ctx, previous.AllowsPath)
			if err != nil {
				return "", true, err
			}
			if actual != fingerprint {
				return "", true, fmt.Errorf("files outside task %s changed; restore those files or agree on a revised plan before continuing", id)
			}
			if err := os.Remove(scopePath); err != nil {
				return "", true, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", true, err
		}
		board, err := m.evaluateSpec(ctx, plan)
		if err != nil {
			return "", true, err
		}
		report := "\n\nRecorded proof:\n" + board.Summary() + "\n" + board.Details + "\nProject state for these results: " + board.WorkspaceID
		task, _ = plan.Task(board.NextID)
		if board.Pending && board.WorkspaceID == "" {
			return report, true, errors.New("could not verify the current project files; check workspace access before continuing")
		}
		if board.Pending && (task.ID == "" || task.Unproved) {
			return report, true, fmt.Errorf("the locked plan needs your decision before work can continue. %s", board.Summary())
		}
		if board.Pending {
			report += fmt.Sprintf("\nCurrent task %s: %s\nScope: %s\nAllowed files: %s\nUpstream tasks: %s\nDownstream tasks: %s\nExact check: %s\n",
				task.ID, task.Name, task.Scope, strings.Join(task.Touches, ", "), strings.Join(plan.Standing(task.ID), ", "), strings.Join(plan.Depending(task.ID), ", "), task.Check)
		}
		return report, board.Pending, nil
	}
	work.BeforeTool = func(ctx context.Context, call provider.ToolCall) error {
		scopeBefore, checkBefore = "", ""
		if !work.Drive || !projectChange(call) {
			return nil
		}
		if _, pending, err := work.Progress(ctx, nil); err != nil {
			return err
		} else if !pending {
			return errors.New("all tasks are already proven; agree on a revised plan before changing more files")
		}
		if assigned, _ := ctx.Value(orchestraTaskKey{}).(string); assigned != "" && assigned != task.ID {
			return fmt.Errorf("%w: task %s must be checked before continuing task %s", errOrchestraTaskChanged, task.ID, assigned)
		}
		switch call.Name {
		case "write_file", "edit_file":
			var a struct{ Path string }
			if err := json.Unmarshal(call.Arguments, &a); err != nil {
				return err
			}
			path := filepath.ToSlash(filepath.Clean(a.Path))
			if !task.AllowsPath(path) || path == ".mrcode" || strings.HasPrefix(path, ".mrcode/") {
				return fmt.Errorf("task %s cannot edit %s; use its approved files or ask for a scope change", task.ID, path)
			}
		default:
			if command, ok := commandFromArgs(call.Arguments); call.Name == "run_command" && ok && strings.TrimSpace(command) == task.Check && m.project != nil {
				checkBefore = m.project.Workspace(ctx)
			}
			if m.project != nil && len(task.Touches) > 0 {
				var err error
				scopeBefore, err = m.project.ScopeSnapshot(ctx, task.AllowsPath)
				if err != nil {
					scopeBefore = ""
					return fmt.Errorf("could not verify task %s file scope before the command: %w", task.ID, err)
				}
				if err := writeState(scopePath, []byte(task.ID+"\n"+scopeBefore), true); err != nil {
					scopeBefore = ""
					return fmt.Errorf("save command scope: %w", err)
				}
			}
		}
		return nil
	}
	work.ToolContext = func(ctx context.Context, call provider.ToolCall) context.Context {
		if command, ok := commandFromArgs(call.Arguments); work.Drive && call.Name == "run_command" && ok && strings.TrimSpace(command) == task.Check {
			return tools.ProofCommand(ctx)
		}
		return ctx
	}
	work.AfterTool = func(ctx context.Context, _ provider.ToolCall, result *agent.ToolResult) error {
		if !work.Drive {
			return nil
		}
		if run := result.Execution; run != nil && strings.TrimSpace(run.Command) == task.Check {
			run.Task = task.ID
			if run.Status == "passed" {
				if checkBefore == "" || run.Workspace == "" || checkBefore != run.Workspace {
					run.Status = "unverified"
					result.IsError = true
					result.Content += "\nThis check did not prove the task because the project changed while it ran, or its state could not be verified. Inspect the changes and rerun the check on stable files."
				} else {
					run.ProofVersion = currentProofVersion
				}
			}
		}
		var denied error
		if result.IsError && strings.HasPrefix(result.Content, "Owner denied ") {
			denied = fmt.Errorf("permission declined on task %s; use /work when you want to continue", task.ID)
		}
		if scopeBefore == "" {
			return denied
		}
		after, err := m.project.ScopeSnapshot(ctx, task.AllowsPath)
		before := scopeBefore
		scopeBefore = ""
		if err != nil {
			return fmt.Errorf("could not verify file scope after the command for task %s: %w", task.ID, err)
		}
		if after != "" && after != before {
			return fmt.Errorf("files outside task %s changed during the command; inspect and restore them before resuming", task.ID)
		}
		return errors.Join(os.Remove(scopePath), denied)
	}
	work.RecordExecution = func(run provider.Execution) error {
		if !work.Drive || task.ID == "" || run.Task != task.ID || strings.TrimSpace(run.Command) != task.Check {
			return nil
		}
		return m.recordExecution(run)
	}
}

// finishPlan publishes the evaluator's final answer even on interruption.
func (m *model) finishPlan(ctx context.Context, j *job, turn *agent.Turn, runErr *error) (string, string) {
	if ctx.Err() != nil {
		return "", j.roadLabel()
	}
	board, err := m.evaluateSpec(ctx, j.Spec)
	if err != nil {
		*runErr = errors.Join(*runErr, fmt.Errorf("could not check project proof: %w", err))
		return "", j.roadLabel()
	}
	j.board = board
	if !board.Pending {
		j.step = "close"
	} else {
		j.step = "build"
		if *runErr == nil && !turn.NeedsOwner {
			*runErr = errors.New("work paused with an open check; use /work to continue")
		}
	}
	*runErr = errors.Join(*runErr, m.saveJobStep(j))
	return board.Summary(), j.roadLabel()
}

// Headless jobs have no interactive session. Keep their existing history by plan ID.
func (m *model) resumePlan(work *agent.Agent, planID string, history []provider.Message) ([]provider.Message, error) {
	session := filepath.Join(m.stateDir, "session-job-"+planID+".json")
	data, err := os.ReadFile(session)
	if err == nil {
		var saved []provider.Message
		if err = json.Unmarshal(data, &saved); err != nil {
			return nil, fmt.Errorf("read saved job: %w", err)
		}
		history = saved
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	work.Checkpoint = func(messages []provider.Message) error {
		return m.saveSession(messages, session)
	}
	return history, nil
}
