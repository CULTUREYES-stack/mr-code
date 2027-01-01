package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// checkNote tells Main what Mr. Code's own check is doing now: running, or
// standing still for how long and how to end it so the task is checked again.
func (m *model) checkNote() string {
	for _, l := range m.lanesActive() {
		if l.label != ownCheckLane {
			continue
		}
		l.mu.Lock()
		stuck := l.stuckAt
		l.mu.Unlock()
		if stuck.IsZero() {
			return "\nMr. Code's own check is running. Its result comes to you; until then no file changes."
		}
		return fmt.Sprintf("\nMr. Code's own check has done nothing for %d minutes and has not ended. stop_lane with \"%s\" ends it; the task is checked again after that.", max(1, int(time.Since(stuck).Minutes())), l.id)
	}
	return ""
}

// checkStuck records on the check's lane that it has stood still for quiet,
// or works again when quiet is zero.
func (m *model) checkStuck(quiet time.Duration) {
	var at time.Time
	if quiet > 0 {
		at = time.Now().Add(-quiet)
	}
	for _, l := range m.lanesActive() {
		if l.label == ownCheckLane {
			l.mu.Lock()
			l.stuckAt = at
			l.mu.Unlock()
		}
	}
}

// prepareProjectFlow gives every work route the same lock and the same proof
// gate: work turns, the owner's own commands and headless runs.
func (m *model) prepareProjectFlow(work *agent.Agent, j *job, history []provider.Message) ([]provider.Message, io.Closer, error) {
	guard, err := m.lockWork()
	if err != nil {
		return nil, nil, err
	}
	snapshot := m.readSpec()
	if (j == nil && snapshot.ID != "") || (j != nil && j.ID != snapshot.ID) {
		guard.Close()
		return nil, nil, errors.New("the approved plan changed while starting; try again")
	}
	if j != nil {
		m.drivePlan(work, j.Spec)
		if work.Lock = j.blueprint; !strings.Contains(work.Instructions, work.Lock) {
			work.Instructions += "\n\nLocked blueprint\n" + work.Lock
		}
	}
	return history, guard, nil
}

// labeled is one line of the card, or nothing when there is nothing to say.
func labeled(name string, items []string) string {
	if len(items) == 0 {
		return ""
	}
	return name + ": " + strings.Join(items, ", ") + "\n"
}

// addedFiles are the files a yes added to a task after the plan was approved.
func addedFiles(approved spec.Spec, task spec.Task) []string {
	was, _ := approved.Task(task.ID)
	return slices.DeleteFunc(slices.Clone(task.Touches), func(file string) bool { return slices.Contains(was.Touches, file) })
}

// drivePlan gives every kind of work (the screen, headless runs, the owner's
// own commands) the same proof gate and the same task scope.
func (m *model) drivePlan(work *agent.Agent, plan spec.Spec) {
	work.PlanID, work.Drive = plan.ID, true
	approved := plan // as the instructions hold it
	m.spend.follow(m.sessionPath, m.planSpendPath(plan.ID))
	var task spec.Task
	var checkBefore string
	var sumsBefore map[string]string
	outsidePath := m.outsidePath(plan.ID)
	stillOutside := func(ctx context.Context, sums map[string]string) ([]string, error) {
		return m.stillOutside(ctx, plan.ID, sums)
	}
	var reopened bool
	// keptOut holds what the owner answered no to, so it is asked once.
	keptOut := map[string]bool{}
	// refresh reads the board and sets the current task. It never runs a
	// check, so tool gates can call it freely.
	refresh := func(ctx context.Context) (taskBoard, error) {
		// The open plan can be mended while the work runs.
		if now := m.readSpec(); now.ID == plan.ID {
			plan = now
		}
		board, err := m.evaluateSpec(ctx, plan)
		task, _ = plan.Task(board.NextID)
		reopened = board.Reopened
		// A Coder building beside others: this step is for its own task.
		if own, ok := batchTask(ctx, plan); ok {
			task, reopened = own, false
		}
		m.rememberTestsAtStart(ctx, plan.ID, task.ID)
		m.rememberFilesAtStart(ctx, plan, task)
		if err == nil && m.showBoard != nil {
			// The task list on screen ticks the moment the proof changes.
			m.showBoard(board)
		}
		return board, err
	}
	began := time.Now()
	m.laneInit()
	// The end being prepared: what the advisors read, and the tries run again.
	var ending *bgLane
	endNote := ""
	users, usersFor := "", ""
	// justRan is the task whose check the next note already reports; ranAt is
	// how long the conversation was then.
	justRan, ranAt := "", 0
	now := "" // the current task, told whole
	heard := newOwnerHeard()
	dataRead := false
	work.Part = func() string { return task.ID }
	work.Progress = func(ctx context.Context, messages []provider.Message) (string, bool, error) {
		if !work.Drive {
			return "", false, nil
		}
		if ranAt == 0 {
			ranAt = len(messages)
		} else if ranAt != len(messages) {
			justRan = ""
		}
		if len(plan.Tasks) == 0 {
			return "", true, errors.New("the locked plan has no tasks; add tasks with acceptance checks and lock the revised plan")
		}
		// A revised plan or design waiting for the owner pauses the work:
		// nothing is built on what the owner is about to replace.
		if m.revisedPlanWaits() {
			return "", true, errRevisedPlan
		}
		if !dataRead {
			dataMu.Lock()
			m.dataNo = ""
			dataMu.Unlock()
		}
		if err := m.dataHeld(ctx, plan, !dataRead); err != nil {
			return "", true, err
		}
		dataRead = true
		board, err := refresh(ctx)
		if err != nil {
			return "", true, err
		}
		if board.Pending && m.checkLaneActive() {
			return "Recorded proof:\n" + board.Summary() + m.checkNote(), true, nil
		}
		if board.FinalDue && len(work.Steer) > 0 {
			return "Recorded proof:\n" + board.Summary(), true, nil // what waits for Main is read first
		}
		final := ""
		if board.FinalDue {
			// Every task is built or set aside: Mr. Code proves the whole
			// plan on one set of files.
			whole, ended := plan, false
			if final, ended, err = m.ownCheck(ctx, "", work.Steer, func(ctx context.Context) (string, error) { return m.finalProof(ctx, whole) }); !ended {
				return "Recorded proof:\n" + board.Summary() + m.checkNote(), true, nil
			}
			if final != "" {
				final = "\n" + final
			}
			if err != nil {
				return "Recorded proof:\n" + board.Summary() + "\n" + board.brief() + final, true, err
			}
			if board, err = refresh(ctx); err != nil {
				return "", true, err
			}
		}
		report := "Recorded proof:\n" + board.Summary() + "\n" + board.brief() + final + heard.note(messages)
		if board.Pending && task.ID == "" {
			return report, true, fmt.Errorf("the plan needs your decision before work can continue. %s", board.Summary())
		}
		m.weighRest(plan, board)
		if board.Pending {
			details := "Its scope and files: in the locked blueprint.\n" // every request holds it
			if reopened || len(addedFiles(approved, task)) > 0 || !strings.Contains(work.Lock, strings.TrimSpace(task.Scope)) {
				details = fmt.Sprintf("Scope: %s\nAllowed files: %s\n", task.Scope, strings.Join(allowedFiles(plan, task, reopened), ", "))
			}
			now = fmt.Sprintf("\nCurrent task %s: %s\n%s%s%s%sExact check: %s\n%s",
				task.ID, task.Name, details, labeled("Added since the approval", addedFiles(approved, task)), labeled("Upstream tasks", plan.Standing(task.ID)), labeled("Downstream tasks", plan.Depending(task.ID)), task.Check, seenBeside(task))
			if m.coderModel == "" {
				// Main builds it: told once a task, as a Coder is.
				if usersFor != task.ID {
					users, usersFor = m.usersOf(ctx, task), task.ID
				}
				now += users
			}
			report += now
			if run, why := m.lastFailure(plan.ID, task); run.Status == reopenedStatus {
				if run.Said != "" && final == "" {
					report += "What was found:\n" + run.Said + "\n"
				}
			} else if why != "" && justRan != task.ID {
				report += "Its last check did not prove it. It said: " + why + "\n"
			}
			if reopened {
				report += "This task passed before and is open again. Repair only what was found. Its upstream and downstream tasks' files may be changed for it.\n"
			}
			if work.Tools != nil && work.Tools.Lookup(causeTool) != nil {
				due, err := m.causeDue(plan, []string{task.ID}, began)
				if err != nil {
					return report, true, err
				}
				if due != "" {
					report += due + "\n"
				} else if unnamed := m.withoutCause(plan, board.Aside); len(unnamed) > 0 {
					report += "Set aside after failing: " + strings.Join(unnamed, ", ") + ". If the fault there is not in the code, say so now with " + causeTool + "; otherwise go on.\n"
				}
			}
			if m.coderLaneActive() {
				if more := m.canJoin(plan, board); len(more) > 0 {
					report += "Can be built beside the Coder at work (delegate_task): " + strings.Join(more, ", ") + "\n"
				}
			} else if beside := besideNow(plan, board, m.besideNowMost()); len(beside) > 0 {
				report += "Can be built beside it now, each by its own Coder (delegate_tasks): " + strings.Join(beside, ", ") + "\n"
			}
			if m.coderModel != "" {
				report += "- The Coder builds it: delegate_task.\n"
			}
			if still, err := stillOutside(ctx, nil); err != nil {
				return report, true, err
			} else if len(still) > 0 {
				report += "Files changed outside the task by a command and not restored: " + strings.Join(still, ", ") + ". Restore them; no check proves anything until then.\n"
			}
		}
		if !board.Pending && board.Open != "" {
			// The advisors read next, and the closing says what they said. The
			// owner's way on is not the model's.
			still := ""
			if review, _ := os.ReadFile(m.reviewPath(plan.ID, board.WorkspaceID)); len(m.judgeModels) == 0 || len(review) > 0 {
				still = "Still open: " + m.openGap(board.Open) + ".\n"
			}
			report = strings.Replace(report, "Still open: "+board.Open+"\n", still, 1)
		}
		return report, board.Pending, nil
	}
	work.Shorter = func(note string, messages []provider.Message) string {
		whole := strings.TrimSpace(now)
		// The last message can be the note this one replaces.
		if whole == "" || !slices.ContainsFunc(messages[:max(0, len(messages)-1)], func(message provider.Message) bool { return strings.Contains(message.Content, whole) }) {
			return note
		}
		return strings.Replace(note, whole, "Current task "+task.ID+", as told before.", 1)
	}
	work.BeforeTool = func(ctx context.Context, call provider.ToolCall) error {
		checkBefore, sumsBefore = "", nil
		if !work.Drive || !projectChange(call) {
			return nil
		}
		if err := checkGate(ctx, m, call); err != nil {
			return err
		}
		// Every gate reads the board itself; none relies on an earlier call.
		board, err := refresh(ctx)
		if err != nil {
			return err
		}
		if runs, _ := m.isCheckOf(task, call); runs {
			checkBefore = m.project.Workspace(ctx)
		}
		if tools.IsOwnerCommand(ctx) {
			// The owner's own command is theirs: no gate, no scope.
			return nil
		}
		if err := m.dataHeld(ctx, plan, false); err != nil {
			return err
		}
		// With no task open a command still runs: to read, to test, to keep the
		// app open. What it changes, the final proof sees.
		if (!board.Pending || task.ID == "") && call.Name != "write_file" && call.Name != "edit_file" {
			m.mending = m.mending || board.Pending // files changed: the proof runs again after it
			return nil
		}
		if !board.Pending {
			var a struct{ Path string }
			_ = json.Unmarshal(call.Arguments, &a)
			if opened, err := m.openForRepair(ctx, plan, "", filepath.ToSlash(filepath.Clean(m.project.ProjectPath(a.Path)))); err != nil {
				return err
			} else if opened {
				if board, err = refresh(ctx); err != nil {
					return err
				}
			}
		}
		if !board.Pending {
			return errors.New(noTaskOpen)
		} else if task.ID == "" {
			m.mending = true // also while the report is written: see Reopened
			return errors.New("files changed since the final proof, so it runs again now. Take this step again after it, if it is still needed")
		}
		// A task is built further only once a check that keeps failing has a cause. A
		// command may still run, to find it.
		if own, _ := ctx.Value(coderRunKey{}).(bool); !own {
			if err := m.heldForCause(work.Tools, plan, call, task.ID, began); err != nil {
				return err
			}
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
			if own, _ := ctx.Value(coderRunKey{}).(bool); !own && m.project != nil && m.project.Outside(a.Path) {
				// Another folder is not the plan's: the owner is asked for it.
				return nil
			}
			// A full path to a file in the project is that same file.
			if m.project != nil {
				a.Path = m.project.ProjectPath(a.Path)
			}
			path := filepath.ToSlash(filepath.Clean(a.Path))
			if path == ".mrcode" || strings.HasPrefix(path, ".mrcode/") {
				return fmt.Errorf("task %s cannot edit %s: Mr. Code keeps that folder", task.ID, path)
			}
			if m.keptData(plan.ID, path) {
				return fmt.Errorf("task %s cannot edit %s: it is approved data, and stays as it is. A new version goes in a file of its own", task.ID, path)
			}
			if !allowedNow(plan, task, reopened)(path) {
				if other := m.besideOwns(plan, task, path); other != "" {
					return fmt.Errorf("task %s cannot edit %s: task %s, built beside it, changes that file. Report it to Main", task.ID, path, other)
				}
				no := task.ID + "\x00" + path
				opened := false
				if !keptOut[no] {
					if opened, err = m.openForTask(ctx, plan, task, []string{path}); err != nil {
						return err
					}
				}
				if !opened {
					keptOut[no] = true
					wayIn := "propose_plan, with the file added"
					if own, _ := ctx.Value(coderRunKey{}).(bool); own {
						wayIn = reportToMain + " with needs_main: the file"
					}
					return fmt.Errorf("task %s cannot edit %s: it is not in the task's files. Finish with those. Where the work needs this file: %s", task.ID, path, wayIn)
				}
				if _, err := refresh(ctx); err != nil {
					return err
				}
			}
		default:
			if m.project != nil && len(allowedFiles(plan, task, reopened)) > 0 {
				sums, err := m.project.FileSums(ctx)
				if err != nil {
					return fmt.Errorf("could not read the project files before the command: %w", err)
				}
				sumsBefore = sums
			}
		}
		return nil
	}
	work.ToolContext = func(ctx context.Context, call provider.ToolCall) context.Context {
		if runs, alone := m.isCheckOf(task, call); work.Drive && runs {
			// The task's own check: one path, whoever runs it. Approved
			// with the plan, unless the owner's rules say otherwise.
			detail := fmt.Sprintf("Working directory: %s\nCommand: %s", m.root, task.Check)
			mark := tools.ProofCommand
			if rule, found := m.checkRule("run command", detail); (!found || rule == "allow") && !m.mendedCheck(plan.ID, task.Check) {
				mark = func(ctx context.Context) context.Context { return tools.PlanCheck(tools.ProofCommand(ctx)) }
			}
			if alone {
				return mark(ctx)
			}
			// Among others only the check is marked, and only it is in no box.
			return tools.CheckAmong(ctx, task.Check, func(ctx context.Context) context.Context { return mark(tools.KeepOut(ctx, nil)) })
		}
		return ctx
	}
	work.AfterTool = func(ctx context.Context, call provider.ToolCall, result *agent.ToolResult) error {
		if !work.Drive {
			return nil
		}
		before := sumsBefore
		sumsBefore = nil
		// A file of its own task a Coder writes whole is its work from then on,
		// whoever had written over it before.
		if own, _ := ctx.Value(coderRunKey{}).(bool); own && !result.IsError && call.Name == "write_file" {
			var a struct{ Path string }
			if json.Unmarshal(call.Arguments, &a) == nil && m.project != nil {
				path := filepath.ToSlash(filepath.Clean(m.project.ProjectPath(a.Path)))
				if err := forgetOutside(outsidePath, func(name string) bool { return name == path && task.AllowsPath(name) }); err != nil {
					return err
				}
			}
		}
		var after map[string]string
		if before != nil {
			sums, err := m.project.FileSums(ctx)
			if err != nil {
				return fmt.Errorf("could not read the project files after the command: %w", err)
			}
			after = sums
			m.noteScratch(plan.ID, task, before, after)
			// A file counts against the task only while it differs from how
			// it was before the first command that changed it; putting it
			// back is never reported as a change.
			recorded := map[string]string{}
			if data, err := os.ReadFile(outsidePath); err == nil {
				_ = json.Unmarshal(data, &recorded)
			}
			var outside, unsure []string
			// Main's own command: every task being built is someone else's.
			mine := task
			if ctx.Value(orchestraTaskKey{}) == nil && !tools.IsOwnerCommand(ctx) {
				mine = spec.Task{}
			}
			for _, name := range tools.ChangedFiles(before, after) {
				original, known := recorded[name]
				if !known {
					original = before[name]
				}
				// Beside another Coder, its own files are its work, and a file
				// of no task may be either one's.
				owner := m.besideOwns(plan, mine, name)
				if allowedNow(plan, task, reopened)(name) && (mine.ID != "" || owner == "") || after[name] == original {
					continue
				}
				its, command := m.lanes.together.ranBeside(ctx, owner)
				switch {
				case owner != "" && its:
				case owner == "" && command:
					unsure = append(unsure, name)
				default:
					outside = append(outside, name)
				}
			}
			if len(unsure) > 0 {
				if err := m.noteOutside(outsidePath, before, unsure); err != nil {
					return err
				}
				m.lanes.together.notSure(unsure)
				result.Content += "\nOutside the tasks, changed while this command and another Coder's ran: " + strings.Join(wholeFolders(unsure, before, after), ", ") + ". Put back what your command made and does not need; the owner is asked for the rest before the check."
			}
			if len(outside) > 0 {
				// Recorded before the card, so a stop there loses nothing; a
				// yes drops it again.
				if err := m.noteOutside(outsidePath, before, outside); err != nil {
					return err
				}
				outside = wholeFolders(outside, before, after)
				// A neighbour's file is never opened to this task.
				opened := false
				declined := func(name string) bool { return keptOut[task.ID+"\x00"+name] }
				if !slices.ContainsFunc(outside, func(name string) bool { return m.besideOwns(plan, mine, name) != "" }) && slices.ContainsFunc(outside, func(name string) bool { return !declined(name) }) {
					if opened, err = m.openForTask(ctx, plan, task, outside); err != nil {
						return err
					}
				}
				if !opened {
					for _, name := range outside {
						keptOut[task.ID+"\x00"+name] = true
					}
				}
				if opened {
					if _, err := refresh(ctx); err != nil {
						return err
					}
					outside = nil
				}
			}
			if _, err := stillOutside(ctx, after); err != nil {
				return err
			}
			if len(outside) > 0 {
				result.IsError = true
				result.Content += fmt.Sprintf("\nThis command changed files outside task %s: %s. Restore them.", task.ID, strings.Join(outside, ", "))
			}
		}
		run, judged := result.Execution, result
		if run != nil && run.Check != nil {
			run = run.Check
			judged = &agent.ToolResult{Execution: run}
		}
		if run != nil && strings.TrimSpace(run.Command) == task.Check {
			run.Task = task.ID
			if tools.IsOwnerCommand(ctx) {
				// The owner checking for themselves never spends a try.
				run.By = "owner"
			}
			if err := m.assessCheck(ctx, plan, task, judged, checkBefore, after, true, true); err != nil {
				return err
			}
			if judged != result {
				result.Content += judged.Content
				result.IsError = result.IsError || judged.IsError
			}
			if run.Status == "passed" {
				if own, _ := ctx.Value(coderRunKey{}).(bool); !own {
					report, err := m.checkNeighbours(ctx, plan, task)
					if err != nil {
						return err
					}
					if report = strings.TrimSpace(report + m.commitTask(ctx, plan, task, reopened)); report != "" {
						result.Content += "\n" + report
					}
					m.tipNow("proven")
				}
			}
		}
		if result.IsError && strings.HasPrefix(result.Content, tools.NobodyAllowed) {
			return fmt.Errorf("%w in task %s", errNobodyAllows, task.ID)
		}
		if result.IsError && strings.HasPrefix(result.Content, tools.OwnerDenied) && !tools.IsOwnerCommand(ctx) {
			return fmt.Errorf("%w in task %s", errDeclined, task.ID)
		}
		return nil
	}
	work.Ready = func(ctx context.Context) (string, bool, error) {
		if task.ID == "" || task.Unproved || m.project == nil {
			return "", false, nil
		}
		last, ran, err := m.lastCheck(plan.ID, task.ID)
		if err != nil {
			return "", false, err
		}
		if ran && last.Status == reopenedStatus && last.Workspace != "" && last.Workspace == m.project.Workspace(ctx) {
			return fmt.Sprintf("Task %s's own check passes. It was opened again for what was found, and nothing has changed since: fix that first.", task.ID), false, nil
		}
		// Weaker tests he was told of and stands by go to the owner: the check
		// runs again for that, with nothing changed.
		ownersTurn := !m.headless && strings.HasPrefix(m.testsTold, task.ID+"\n")
		if ran && !ownersTurn && strings.TrimSpace(last.Command) == task.Check && last.Status != "passed" && last.Workspace != "" && last.Workspace == m.project.Workspace(ctx) {
			if work.Tools != nil && work.Tools.Lookup(causeTool) != nil {
				// Nothing can change until the cause is named, so that is the step.
				if due, err := m.causeDue(plan, []string{task.ID}, began); err != nil || due != "" {
					return due, false, err
				}
			}
			return fmt.Sprintf("Task %s's check already failed on these same files; it runs again once something changes.", task.ID), false, nil
		}
		plan, task, reopened, passed := plan, task, reopened, false
		report, ended, err := m.ownCheck(ctx, task.ID, work.Steer, func(ctx context.Context) (string, error) {
			if m.lanes != nil {
				if err := m.settleShared(ctx, task); err != nil {
					return "", err
				}
			}
			good, output, err := m.checkTask(ctx, plan, task, "mrcode")
			if err != nil {
				return "", err
			}
			if good {
				passed = true
				report, err := m.checkNeighbours(ctx, plan, task)
				if err == nil {
					report += m.commitTask(ctx, plan, task, reopened)
				}
				return fmt.Sprintf("Mr. Code ran task %s's check: it passed.", task.ID) + m.slowCheck(plan.ID, task.ID) + report, err
			}
			verdict := "it failed"
			if last, ran, _ := m.lastCheck(plan.ID, task.ID); ran && last.Status == unprovenStatus {
				verdict = "it does not prove the task yet"
			}
			justRan, ranAt = task.ID, 0
			return fmt.Sprintf("Mr. Code ran task %s's check: %s.\n%s", task.ID, verdict, m.shorten(output, m.checkRoom(1))), nil
		})
		if !ended {
			return "", true, nil // the owner's words come first
		}
		if passed && err == nil {
			m.tipNow("proven")
		}
		return report, passed, err
	}
	m.mending = false
	work.Reopened = func() bool {
		was := m.mending
		m.mending = false
		return was
	}
	work.Closing = func(ctx context.Context) (string, bool) {
		if ending == nil {
			whole := plan
			ending = m.openLane(ctx, ownCheckLane, "", true, func(ctx context.Context) (agent.ToolResult, error) {
				endNote = m.closing(ctx, whole)
				return agent.ToolResult{}, nil
			})
		}
		if !ending.endsFirst(work.Steer) {
			return "Every check passed, and the finished work is being read. Answer the owner; the rest comes after.", true
		}
		m.lanes.drop(ending.id)
		ending = nil
		return endNote, false
	}
	m.mustTry = m.mustTry || work.Tools != nil && work.Tools.Lookup(tryTool) != nil
	reminded := 0
	work.Report = func(ctx context.Context) string {
		// A reminder can ask only for an action this turn can take. The
		// board still refuses closure if a comparison is unavailable.
		if work.Tools == nil || work.Tools.Lookup(tryTool) == nil || m.revisedPlanWaits() || reminded == 2 {
			return ""
		}
		gap, _ := m.reviewEvidence(plan, m.project.Workspace(ctx))
		if gap == "" {
			return ""
		}
		reminded++
		if len(m.judgeModels) > 0 {
			if review, _ := os.ReadFile(m.reviewPath(plan.ID, m.project.Workspace(ctx))); len(review) == 0 {
				m.mending = true // the program has them read it; Main has nothing to start
				return "Not taken as the closing report yet: the advisors have not read these files. They read them now; what they say comes to you."
			}
		}
		return "Not taken as the closing report yet: " + m.openGap(gap) + ". Run the whole once with try_to_break, repair what broke; then report."
	}
	work.RecordExecution = func(run provider.Execution) error {
		if !work.Drive || task.ID == "" || run.Task != task.ID || strings.TrimSpace(run.Command) != task.Check {
			return nil
		}
		return m.recordExecution(run)
	}
}

// allowedFiles are the files the current task may change: its own, and when
// it passed before and broke, its upstream and downstream tasks' files too,
// so the break can be mended wherever it is.
func allowedFiles(plan spec.Spec, task spec.Task, reopened bool) []string {
	files := append([]string(nil), task.Touches...)
	if !reopened {
		return files
	}
	for _, id := range append(plan.Standing(task.ID), plan.Depending(task.ID)...) {
		if t, ok := plan.Task(id); ok {
			files = append(files, t.Touches...)
		}
	}
	return files
}

// allowedNow is the one rule for which files the current task may change,
// used by the write gate and by the check of what a command changed.
func allowedNow(plan spec.Spec, task spec.Task, reopened bool) func(string) bool {
	area := task
	area.Touches = allowedFiles(plan, task, reopened)
	if task.ID == "" {
		return func(string) bool { return false }
	}
	return area.AllowsPath
}

// recheckSet is which tasks are looked at again while the work is built: those
// right before and after the one that passed. The final proof checks them all.
func recheckSet(plan spec.Spec, task spec.Task) (out []string) {
	for _, t := range plan.Tasks {
		if t.ID != task.ID && (slices.Contains(task.Needs, t.ID) || slices.Contains(t.Needs, task.ID)) {
			out = append(out, t.ID)
		}
	}
	return out
}

// checkNeighbours checks again the built tasks right before and after a task
// that just passed, so a break up or down the line shows early. A check that
// passed on these very files is not run again, whichever task it proved.
func (m *model) checkNeighbours(ctx context.Context, plan spec.Spec, task spec.Task) (string, error) {
	board, err := m.evaluateSpec(ctx, plan)
	if err != nil {
		return "", err
	}
	built := map[string]bool{}
	for _, row := range board.Rows {
		built[row.ID] = row.State == "built" || row.State == "proven"
	}
	now, held := m.project.Workspace(ctx), map[string]bool{}
	for _, t := range plan.Tasks {
		last, ran, err := m.lastCheck(plan.ID, t.ID)
		if err != nil {
			return "", err
		}
		if ran && last.Status == "passed" && now != "" && last.Workspace == now {
			held[strings.TrimSpace(last.Command)] = true
		}
	}
	var report strings.Builder
	for _, id := range recheckSet(plan, task) {
		t, ok := plan.Task(id)
		if !ok || !built[id] || t.Unproved || held[strings.TrimSpace(t.Check)] {
			continue
		}
		if last, ran, err := m.lastCheck(plan.ID, id); err == nil && ran && last.Status == "passed" && last.Seconds >= tools.SlowCommand {
			fmt.Fprintf(&report, "\nTask %s's check takes %s, so it is not run again now: the final proof runs it.", id, tookOf(last))
			continue
		}
		passed, output, err := m.checkTask(ctx, plan, t, "neighbour")
		if err != nil {
			return report.String(), err
		}
		held[strings.TrimSpace(t.Check)] = passed
		if !passed {
			fmt.Fprintf(&report, "\nTask %s (next to %s) broke and is open again:\n%s", id, task.ID, m.shorten(output, m.checkRoom(len(plan.Tasks))))
		}
	}
	return report.String(), nil
}

// What the final proof can find in what ships, beside the tasks' own checks.
const (
	shipsNoKeys   = "a release that does not build without your keys"
	shipsNotWhole = "what ships, built in a clean copy"
	shipsPrivate  = "something private in what ships"
)

var shipsBreaks = []string{shipsNoKeys, shipsNotWhole, shipsPrivate}

// finalProof runs every task's check, in order, on one set of files. All
// pass: the plan is proven. Some fail: they open again and a new round
// starts. The same failures on the same files as the last final proof mean
// nothing moved: the work pauses and shows the gap; it is never called done.
func (m *model) finalProof(ctx context.Context, plan spec.Spec) (string, error) {
	if err := m.dataHeld(ctx, plan, true); err != nil {
		return "", err
	}
	m.step("Final proof: every task's check on the current files.")
	before, was, unread := m.project.WorkspaceFiles(ctx)
	var failed []string
	var report strings.Builder
	found := "" // the first thing found that is no single task's check
	state, err := m.readPass(plan.ID)
	if err != nil {
		return "", err
	}
	shipped := func() error {
		leaks, err := m.privateShipped(ctx, plan)
		if err != nil {
			return err
		}
		if len(leaks) == 1 && strings.HasPrefix(leaks[0], needsRealKeys) {
			failed = append(failed, shipsNoKeys)
			found = "\n" + strings.SplitN(strings.SplitN(leaks[0], "\n", 2)[0], ". ", 2)[0]
			fmt.Fprintf(&report, "\nFinal proof: %s", leaks[0])
		} else if len(leaks) == 1 && strings.HasPrefix(leaks[0], notDelivered) {
			failed = append(failed, shipsNotWhole)
			found = "\n" + strings.SplitN(leaks[0], "\n", 2)[0]
			fmt.Fprintf(&report, "\nFinal proof: %s", leaks[0])
		} else if leaks = m.letStay(ctx, leaks, "leaks-left", shipPrivateAction, m.leaksWhy+"Ships: ", &m.leaksTold); len(leaks) > 0 {
			failed = append(failed, shipsPrivate)
			found = "\n" + strings.SplitN(strings.SplitN(leaks[0], "\n", 2)[0], ". ", 2)[0] + "\n" + strings.TrimSuffix(m.leaksWhy, "\n")
			fmt.Fprintf(&report, "\nFinal proof: what ships holds what never ships, or a way for it:\n- %s%s\n- Fix what makes the release, for every private file, not only these. It goes on without them.\n- No name comes off the 'Never ships' line to pass this. Only the owner takes one off, when they say people may have that file: then propose_plan with changes.", strings.Join(leaks, "\n- "), "\n"+strings.TrimSuffix(m.leaksWhy, "\n")+m.leaksSaid)
		}
		return nil
	}
	// What ships broke last time: that is looked at first, and alone while it
	// is still broken. The other checks wait for the end.
	again := state.LastFailed != nil && len(state.LastFailed.Failed) == 1 && slices.Contains(shipsBreaks, state.LastFailed.Failed[0])
	if again {
		if err := shipped(); err != nil {
			return report.String(), err
		}
	}
	// The very same command, asked by several tasks, runs once in this proof.
	same := map[string]string{}
	measures := func(t spec.Task) bool { return t.Measure != "" || len(t.Answers) > 0 }
	// One that also measures goes first: its run answers for the others.
	var tasks, answered []spec.Task
	for _, t := range plan.Tasks {
		if !measures(t) && slices.ContainsFunc(plan.Tasks, func(o spec.Task) bool {
			return measures(o) && !o.Unproved && strings.TrimSpace(o.Check) == strings.TrimSpace(t.Check)
		}) {
			answered = append(answered, t)
		} else {
			tasks = append(tasks, t)
		}
	}
	for _, t := range append(tasks, answered...) {
		if t.Unproved || again && len(failed) > 0 {
			continue
		}
		if first := same[strings.TrimSpace(t.Check)]; !measures(t) && first != "" {
			run, ran, err := m.lastCheck(plan.ID, first)
			if err != nil {
				return report.String(), err
			}
			if ran && run.Status == "passed" && run.By == "final" {
				run.Task = t.ID
				if err := m.recordExecution(run); err != nil {
					return report.String(), err
				}
				m.step("Task " + t.ID + "'s check is task " + first + "'s, and passed with it.")
				continue
			}
		}
		// Alone, what just passed on these very files is not run again.
		if m.coderModel == "" && !measures(t) {
			run, ran, err := m.lastCheck(plan.ID, t.ID)
			if err != nil {
				return report.String(), err
			}
			if ran && run.Status == "passed" && run.ProofVersion == currentProofVersion && before != "" && run.Workspace == before && strings.TrimSpace(run.Command) == strings.TrimSpace(t.Check) && (run.By != "neighbour" || t.Observed() == "") {
				run.By, run.At = "final", ""
				if err := m.recordExecution(run); err != nil {
					return report.String(), err
				}
				same[strings.TrimSpace(t.Check)] = t.ID
				m.step("Task " + t.ID + "'s check already passed on these files.")
				continue
			}
		}
		passed, output, err := m.checkTask(ctx, plan, t, "final")
		if err != nil {
			return report.String(), err
		}
		if passed {
			same[strings.TrimSpace(t.Check)] = t.ID
		}
		if !passed {
			failed = append(failed, t.ID)
			fmt.Fprintf(&report, "\nFinal proof: task %s failed:\n%s", t.ID, m.shorten(output, m.checkRoom(len(plan.Tasks))))
		}
	}
	after, is, err := m.project.WorkspaceFiles(ctx)
	if err := errors.Join(unread, err); err != nil {
		failed = append(failed, "the project's files could not be read")
		found = "\n" + err.Error()
		fmt.Fprintf(&report, "\nFinal proof: the project's files could not be read: %v", err)
	} else if after != before {
		changed := strings.Join(tools.ChangedFiles(was, is), ", ")
		failed = append(failed, "files changed during the final proof")
		found = "\n" + changed
		fmt.Fprintf(&report, "\nFinal proof: these files changed while it ran: %s.\nA check writes outside the project, or into a folder git ignores.", changed)
	}
	if stray := m.strayKeys(ctx); len(stray) > 0 {
		failed = append(failed, "a key in a file that is not for keys")
		found = "\n" + stray[0]
		fmt.Fprintf(&report, "\nFinal proof: a key can be read in %s.\nTake it out, and change what put it there. Code reads a key from the environment; a page holds none.", strings.Join(stray, ", "))
	}
	if len(failed) == 0 && !again {
		if err := shipped(); err != nil {
			return report.String(), err
		}
	}
	// The checks and the build above ran since the data was read.
	if len(failed) == 0 {
		if err := m.dataHeld(ctx, plan, true, true); err != nil {
			return report.String(), err
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	result := finalProof{Workspace: before, At: now, Failed: failed, ProofVersion: currentProofVersion}
	if len(failed) == 0 {
		state.Final = &result
		proven := provenLine(countChecks(plan.Tasks))
		m.step("Final proof passed: " + strings.TrimSuffix(strings.ToLower(proven[:1])+proven[1:], "."))
		return "\nFinal proof passed.", m.savePass(plan.ID, state)
	}
	if last := state.LastFailed; last != nil && last.Workspace == result.Workspace && slices.Equal(last.Failed, result.Failed) {
		result.Same = last.Same + 1
	}
	state.Final, state.LastFailed = nil, &result
	state.Round++
	state.RoundStarted = now
	if err := m.savePass(plan.ID, state); err != nil {
		return report.String(), err
	}
	m.say("Final proof found breaks in: " + strings.Join(failed, ", ") + "." + found)
	if result.Same == 1 {
		// Main is told first; the owner is asked when that changed nothing.
		report.WriteString("\nIt failed the same way on the same files as the last time: nothing was changed. Repair it now, another way than before. Only the owner can settle it: begin your reply with NEEDS_OWNER: and the question.")
	}
	if err := m.reopenForBreak(plan, failed, report.String(), before); err != nil {
		return report.String(), err
	}
	if result.Same > 1 {
		return report.String(), fmt.Errorf("%w: the final proof failed the same way on the same files as the last time (%s)%s", errNoProgress, strings.Join(failed, ", "), report.String())
	}
	return report.String(), nil
}

// reopenForBreak opens a task again for a break that is no single task's
// check, such as something private in what ships: the last one whose files the
// finding names, or the last one. With none open, nothing could be mended.
func (m *model) reopenForBreak(plan spec.Spec, failed []string, report, workspace string) error {
	var owner spec.Task
	for _, t := range plan.Tasks {
		if slices.Contains(failed, t.ID) {
			return nil
		}
		names := slices.ContainsFunc(t.Touches, func(path string) bool { return strings.Contains(report, path) })
		if !t.Unproved && (owner.ID == "" || names || !slices.ContainsFunc(owner.Touches, func(path string) bool { return strings.Contains(report, path) })) {
			owner = t
		}
	}
	if owner.ID == "" {
		return nil
	}
	return m.recordExecution(provider.Execution{Plan: plan.ID, Task: owner.ID, Command: owner.Check, Status: reopenedStatus, Said: report, Workspace: workspace, By: "final", ProofVersion: currentProofVersion})
}

// noTaskOpen is the way on once every check passed: a repair is no new plan.
const noTaskOpen = "every check has passed, so no task is open.\n- The code is wrong: show it with try_to_break, then repair it in its task. The plan stays as it is.\n- The plan lacks something: add its lines, propose_plan with changes"

// openForRepair opens a task again once a try broke the finished work, so the
// code is mended with no new plan: the task named, or the last one that has
// the file. With nothing shown to be broken on these files, none opens.
func (m *model) openForRepair(ctx context.Context, plan spec.Spec, id, path string) (bool, error) {
	now := m.project.Workspace(ctx)
	broke, points := "", m.advisorPoints(plan.ID, now)
	for _, try := range m.readTries(plan.ID) {
		// A test its author took back or corrected shows nothing broken.
		if advisorID.MatchString(try.For) && !slices.ContainsFunc(points, func(p advisorPoint) bool { return try.of(p) }) {
			continue
		}
		if !try.Held && now != "" && try.Workspace == now {
			broke += "\n" + try.What + " " + try.Command
		}
	}
	if broke == "" {
		return false, nil
	}
	for _, task := range slices.Backward(plan.Tasks) {
		if !task.Unproved && (task.ID == id || id == "" && task.AllowsPath(path)) {
			m.mending = true
			return true, m.recordExecution(provider.Execution{Plan: plan.ID, Task: task.ID, Command: task.Check, Status: reopenedStatus, Workspace: now, By: "final", ProofVersion: currentProofVersion})
		}
	}
	if id != "" {
		return false, nil
	}
	m.mending = true
	return true, m.reopenForBreak(plan, nil, broke, now)
}

// strayKeys are the keys the finished files hold, what was built included,
// that the owner has not let stay.
func (m *model) strayKeys(ctx context.Context) []string {
	return m.letStay(ctx, m.project.StrayKeys(time.Time{}), "keys-left", strayKeyAction, "Keys: ", &m.strayTold)
}

// strayKeyAction is the owner's to answer at every permission level.
const strayKeyAction = "Leave a key in a file"

// errNoProgress pauses the work with the gap shown, when nothing has moved.
var errNoProgress = errors.New("work paused: nothing changed since the last final proof")

// errOpenCheck ends a turn whose work is not finished: nothing failed.
var errOpenCheck = errors.New("a task is still open; /work (or saying continue) goes on from there")

// errDeclined pauses the work when the owner declines a step: the owner's no
// is a decision, so Mr. Code waits for what to do instead.
var errDeclined = errors.New("you declined a step")

// errNobodyAllows ends an unwatched run at a step that needs the owner's yes.
var errNobodyAllows = errors.New("a step needs the owner's yes, and nobody is here to give it")

// mendedPath lists the checks an earlier version of Mr. Code changed itself
// after the owner approved the plan, one a line. Now only the owner's yes on
// the plan card changes a check.
func (m *model) mendedPath(planID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "mended-checks")
}

// mendedCheck reports a check the owner never approved, so it runs like any command, by the owner's permission level.
func (m *model) mendedCheck(planID, check string) bool {
	data, err := os.ReadFile(m.mendedPath(planID))
	if err != nil {
		return !os.IsNotExist(err)
	}
	return slices.Contains(strings.Split(string(data), "\n"), strings.TrimSpace(check))
}

// outsidePath is where a plan keeps files changed outside their task.
func (m *model) outsidePath(planID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "outside.json")
}

// stillOutside lists files a command changed outside its task that are not
// back as they were. They are named to the model, and no check proves
// anything until they are restored or a revised plan covers them.
func (m *model) stillOutside(ctx context.Context, planID string, sums map[string]string) ([]string, error) {
	path := m.outsidePath(planID)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var before map[string]string
	if err := json.Unmarshal(data, &before); err != nil {
		return nil, err
	}
	if sums == nil && m.project != nil {
		if sums, err = m.project.FileSums(ctx); err != nil {
			return nil, err
		}
	}
	var still []string
	for name, sum := range before {
		if sums[name] != sum {
			still = append(still, name)
		}
	}
	sort.Strings(still)
	if len(still) == 0 {
		return nil, os.Remove(path)
	}
	if len(still) < len(before) {
		// What was put back is done with: its own task may change it later.
		return still, forgetOutside(path, func(name string) bool { return !slices.Contains(still, name) })
	}
	return still, nil
}

// assessCheck is the single acceptance path for a direct command, a delegated
// check, a neighbour and the final run. A Coder's observation is not sign-off.
func (m *model) assessCheck(ctx context.Context, plan spec.Spec, task spec.Task, result *agent.ToolResult, before string, after map[string]string, first, ask bool) error {
	run := result.Execution
	if run.Status != "passed" {
		if run.Workspace == "" {
			run.Workspace = before
		}
		return nil
	}
	still, err := m.stillOutside(ctx, plan.ID, after)
	if err != nil {
		return err
	}
	reason, status := "", "unverified"
	switch {
	case result.IsError || !completedCheck(run):
		reason = "The check has no clean exit record."
	case len(still) > 0:
		reason = "This check does not prove the task while files outside it are changed: " + strings.Join(still, ", ") + "."
	case before == "" || run.Workspace != before:
		reason = "This check did not prove the task because the project changed while it ran, or its state could not be verified. Inspect the changes and rerun the check on stable files."
	case first && !tools.IsOwnerCommand(ctx):
		reason = m.workMissing(ctx, plan, task)
		if reason != "" {
			status = unprovenStatus
		}
	}
	if own, _ := ctx.Value(coderRunKey{}).(bool); !own && reason == "" {
		if reason, err = m.watchTests(ctx, plan, task, ask); err != nil {
			return err
		}
	}
	// A neighbour is only looked over for breaks; the final proof sees it again.
	if own, _ := ctx.Value(coderRunKey{}).(bool); !own && reason == "" && run.By != "neighbour" {
		seen, err := m.observe(ctx, plan, task)
		if err != nil {
			return err
		}
		if len(seen.Facts) > 0 {
			result.Content += "\nSeen by Mr. Code:\n- " + strings.Join(seen.Facts, "\n- ")
		}
		if reason = seen.Why; seen.Unseen {
			reason, status = "This task is unproven: "+reason+onlyOwnerSettles, unprovenStatus
		}
	}
	if reason != "" {
		run.Status = status
		result.IsError = true
		if own, _ := ctx.Value(coderRunKey{}).(bool); own {
			reason = forTheCoder.Replace(reason)
		}
		result.Content += "\n" + reason
	} else {
		run.ProofVersion = currentProofVersion
	}
	return nil
}

// ruleStops holds a command the plan names to the owner's own rules: never is
// never, and one their rules are not sure about asks them.
func (m *model) ruleStops(ctx context.Context, detail string) (bool, error) {
	rule, found := m.checkRule("run command", detail)
	if !found || rule == "allow" {
		return false, nil
	}
	if rule != "ask" || m.project.ApproveCommand == nil {
		return true, nil
	}
	ok, err := m.project.ApproveCommand(ctx, "run command", detail)
	return !ok, err
}

// checkTask runs a task's exact check the way a proof is earned: on stable
// files, with nothing outside a task left changed, and leaves its receipt.
// startsCheck shows that one of Mr. Code's own checks runs, until it is called.
func (m *model) startsCheck(ctx context.Context) (ends func()) {
	_, leaves := m.starts(ctx, ownName, "")
	atomic.AddInt32(&m.ownChecks, 1)
	return func() {
		atomic.AddInt32(&m.ownChecks, -1)
		leaves()
	}
}

// The owner approved the check with the plan; their deny rules still apply.
func (m *model) checkTask(ctx context.Context, plan spec.Spec, t spec.Task, by string) (bool, string, error) {
	detail := fmt.Sprintf("Working directory: %s\nCommand: %s", m.root, t.Check)
	if stopped, err := m.ruleStops(ctx, detail); err != nil || stopped {
		return false, "The owner's rules stop this check from running. Ask the owner.", err
	}
	if err := m.dataHeld(ctx, plan, false); err != nil {
		return false, "", err
	}
	defer m.startsCheck(ctx)()
	m.step(checkingLine(t.ID, t.Check))
	before := m.project.Workspace(ctx)
	checkCtx := tools.ProofCommand(ctx)
	if !m.mendedCheck(plan.ID, t.Check) {
		checkCtx = tools.PlanCheck(checkCtx)
	}
	result, runErr := m.project.RunCommand(checkCtx, t.Check, 0)
	if ctx.Err() != nil {
		return false, "", ctx.Err()
	}
	run := result.Execution
	if run == nil {
		if runErr != nil {
			return false, runErr.Error(), nil
		}
		return false, m.project.Hide(result.Content), nil
	}
	run.Plan, run.Task, run.By = plan.ID, t.ID, by
	last, ran, err := m.lastCheck(plan.ID, t.ID)
	if err != nil {
		return false, "", err
	}
	first := by == "mrcode" || !ran || last.Status != "passed" || last.ProofVersion != currentProofVersion
	if err := m.assessCheck(ctx, plan, t, &result, before, nil, first, by == "mrcode"); err != nil {
		return false, "", err
	}
	run.Said = result.Content
	if err := m.recordExecution(*run); err != nil {
		return false, "", err
	}
	passed := run.Status == "passed"
	verdict := "passed"
	if !passed {
		verdict = "did not pass"
	}
	if run.Status == unprovenStatus {
		verdict = "passed on what was already there, so it does not prove the task yet"
		if seen, found := m.lastSighting(plan.ID, t); found && seen.Unseen && seen.Workspace == before {
			verdict = "passed, but the work could not be seen here, so the task is unproven"
		}
	}
	if run.Seconds >= tools.SlowCommand {
		verdict += ", after " + tookOf(*run)
	}
	m.step(fmt.Sprintf("Task %s's check %s.", t.ID, verdict))
	// What the check printed reaches the model: keys in it go by name.
	return passed, m.project.Hide(result.Content), nil
}

// tookOf is how long a check ran, in words.
func tookOf(run provider.Execution) string {
	return (time.Duration(run.Seconds) * time.Second).String()
}

// slowCheck tells Main of a check that takes long, so its cause can be found.
func (m *model) slowCheck(planID, taskID string) string {
	last, ran, err := m.lastCheck(planID, taskID)
	if err != nil || !ran || last.Seconds < tools.SlowCommand {
		return ""
	}
	return " It took " + tookOf(last) + ": if it waits on something it does not need, that is worth a repair."
}

// taskReceipts are a task's check receipts in this plan, newest first.
func (m *model) taskReceipts(planID, taskID string) ([]provider.Execution, error) {
	paths, err := m.evidenceFiles(planID)
	if err != nil {
		return nil, err
	}
	var runs []provider.Execution
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var run provider.Execution
		if json.Unmarshal(data, &run) == nil && run.Task == taskID {
			runs = append(runs, run)
		}
	}
	return runs, nil
}

// lastCheck is the newest receipt of a task's check in this plan.
func (m *model) lastCheck(planID, taskID string) (provider.Execution, bool, error) {
	runs, err := m.taskReceipts(planID, taskID)
	if err != nil || len(runs) == 0 {
		return provider.Execution{}, false, err
	}
	return runs[0], true, nil
}

// checkingLine says which check runs, as code, so the screen shows it
// exactly (__pycache__ stays __pycache__); a script keeps its lines.
func checkingLine(id, check string) string {
	if !strings.Contains(check, "\n") && !strings.Contains(check, "`") {
		return "Checking task " + id + ": `" + check + "`"
	}
	return "Checking task " + id + ":\n```sh\n" + check + "\n```"
}

// step tells a small step of Mr. Code's own work: it passes by in the status
// line and stays in the log.
func (m *model) step(text string) {
	if m.passing == nil {
		m.say(text)
		return
	}
	logEvent("step", m.project.Hide(text), nil)
	m.passing(text)
}

// say shows the owner one plain line that stays in the chat.
func (m *model) say(text string) {
	if m.notify != nil {
		m.notify(text)
	}
}

// checkRoom is how much of a failed check's output Main is shown, when as many
// as among may come together.
func (m *model) checkRoom(among int) int {
	room := agent.ResultRoom(agent.ForModel(context.Background(), m.contextBytes(m.modelName)), checkOutputKB)
	if checkOutputKB > 0 {
		return room
	}
	return min(16<<10, max(4<<10, room/max(1, among)))
}

// tail keeps the end of a long text, where a failure usually explains itself.
func tail(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return "[…]\n" + strings.ToValidUTF8(text[len(text)-limit:], "")
}

// shorten keeps the start and the end of a check's long output, and the whole
// of it in a file.
func (m *model) shorten(output string, limit int) string {
	return (&agent.Agent{Spill: m.spillArtifact}).Shorten(output, limit)
}

// noteOutside keeps, for each file a command changed outside its task, how it
// was before the first such change, so restoring it is recognised.
func (m *model) noteOutside(path string, before map[string]string, changed []string) error {
	kept := map[string]string{}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &kept); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, name := range changed {
		if _, seen := kept[name]; !seen {
			kept[name] = before[name]
		}
	}
	data, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	return writeState(path, data, false)
}

// wholeFolders names a folder once when every file in it changed together: a
// step that makes or removes a whole folder (a build, a cache, a scratch
// folder) adds one line to the task, never each file in it.
func wholeFolders(changed []string, before, after map[string]string) []string {
	moved := map[string]bool{}
	count := map[string]int{}
	for _, name := range changed {
		moved[name] = true
		for dir := pathpkg.Dir(name); dir != "." && dir != "/"; dir = pathpkg.Dir(dir) {
			count[dir]++
		}
	}
	// A folder that still holds an unchanged file is not changed whole.
	still := map[string]bool{}
	for _, files := range []map[string]string{before, after} {
		for name := range files {
			if moved[name] {
				continue
			}
			for dir := pathpkg.Dir(name); dir != "." && dir != "/"; dir = pathpkg.Dir(dir) {
				still[dir] = true
			}
		}
	}
	var out []string
	for _, name := range changed {
		pick := name
		parts := strings.Split(name, "/")
		for i := 1; i < len(parts); i++ {
			if dir := strings.Join(parts[:i], "/"); !still[dir] && count[dir] > 1 {
				pick = dir
				break
			}
		}
		if !slices.Contains(out, pick) {
			out = append(out, pick)
		}
	}
	return out
}

// forgetOutside drops files that have since been opened to a task.
func forgetOutside(path string, opened func(string) bool) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var kept map[string]string
	if err == nil {
		err = json.Unmarshal(data, &kept)
	}
	if err != nil {
		return err
	}
	maps.DeleteFunc(kept, func(name, _ string) bool { return opened(name) })
	if data, err = json.Marshal(kept); err != nil {
		return err
	}
	return writeState(path, data, false)
}

// finishPlan publishes the evaluator's final answer even on interruption. A
// plan proven at 100% is closed here: it no longer owns the project, and the
// next request starts a new plan.
func (m *model) finishPlan(ctx context.Context, j *job, turn *agent.Turn, runErr *error) (string, string) {
	if ctx.Err() != nil {
		return "", j.roadLabel()
	}
	now := m.readSpec()
	if now.ID == "" || now.ID != j.ID {
		*runErr = errors.Join(*runErr, errors.New("the approved plan changed before closing; resume the current plan"))
		return "", j.roadLabel()
	}
	j.Spec = now
	board, err := m.evaluateSpec(ctx, j.Spec)
	if err != nil {
		*runErr = errors.Join(*runErr, fmt.Errorf("could not check project proof: %w", err))
		return "", j.roadLabel()
	}
	if !board.Pending && !turn.NeedsOwner && !m.revisedPlanWaits() {
		if gap := board.Open; gap != "" {
			j.step, j.board = "close", board
			*runErr = errors.Join(*runErr, fmt.Errorf("%w: %s", errNotLookedAt, gap), m.saveJobStep(j))
			return board.Summary(), j.roadLabel()
		}
		if !turn.Reported {
			// No closing report: nobody has looked at the whole, so it is
			// not proven and the plan stays open.
			why := ""
			if *runErr != nil {
				why = " (" + friendlyError(*runErr) + ")"
			}
			logEvent("plan", "no closing report", *runErr)
			j.step, j.board = "close", board
			*runErr = errors.Join(fmt.Errorf("%w: the closing report could not be written%s, so nobody has looked at the finished work yet. %s goes on from there", errNotLookedAt, why, m.goesOnWith()), m.saveJobStep(j))
			return board.Summary(), j.roadLabel()
		}
	}
	switch {
	case m.revisedPlanWaits() && (!board.Pending || *runErr == nil):
		// The look at the end found something to mend: the plan stays open,
		// so what is proven stays proven under the plan that mends it. It
		// waits for the owner whatever else is open.
		j.step = "close"
		if board.Pending {
			j.step = "build"
		}
		*runErr = errors.Join(*runErr, errRevisedPlan)
	case !board.Pending && (turn.NeedsOwner || *runErr != nil || turn.Paused):
		// Paused before the report, such as by a spending limit, or the end
		// asks the owner something, such as whether to ship it: the plan
		// stays open, and /work goes on after their answer.
		j.step = "close"
	case !board.Pending && len(board.Judged) == 0:
		j.step = "close"
		// The look at the end ran more on it, and closing drops the copy.
		if err := m.dataHeld(ctx, j.Spec, true, true); err != nil {
			*runErr = errors.Join(*runErr, err)
		} else if err := m.closePlanFiles("proven"); err != nil {
			*runErr = errors.Join(*runErr, err)
		} else {
			board.Closed = true
			m.tipNow("closed")
		}
	case !board.Pending:
		j.step = "close"
	default:
		j.step = "build"
		if *runErr == nil && !turn.NeedsOwner {
			*runErr = errOpenCheck
		}
	}
	j.board = board
	if !board.Closed {
		*runErr = errors.Join(*runErr, m.saveJobStep(j))
	}
	return board.Summary(), j.roadLabel()
}

func (m *model) revisedPlanWaits() bool {
	if _, waiting := m.waitingPlan(); waiting || m.planOutdated() {
		return true
	}
	card, waiting := m.waitingBegin()
	return waiting && card.Kind == "design"
}

// closing is what the model gets once every check passed together: the
// advisors' reading of the whole, the notes kept along the way, and the
// request to look at the result and report before it is called finished.
func (m *model) closing(ctx context.Context, plan spec.Spec) string {
	dir := filepath.Join(m.stateDir, "jobs", plan.ID)
	note := "Every check passed, together, on the same files.\n- Before this is called finished, go over the whole as the owner would, against everything they asked for."
	if text, _, _, _ := m.openPlan(); len(spec.ReadBlueprint(text).Ships) == 0 {
		untried := "Not tried: how someone else gets it. The plan names nothing that ships."
		note += "\n- " + untried
		m.say("Not tried: how someone else gets it.")
	}
	if kept, _ := os.ReadFile(filepath.Join(dir, "notes")); len(kept) > 0 {
		note += "\n\nNotes kept for the end:\n" + string(kept)
	}
	if unknown, _ := os.ReadFile(m.shipsUnknownPath(plan.ID)); len(unknown) > 0 {
		note += "\n\nNot known about what people get. For each: try it now (try_to_break), or say in the report that it is not known.\n" + strings.TrimSpace(string(unknown))
	}
	note += m.unknownThen(plan.ID)
	workspace := m.project.Workspace(ctx)
	if workspace == "" {
		return ""
	}
	reviewed := m.reviewPath(plan.ID, workspace)
	review, _ := os.ReadFile(reviewed)
	if ask, ok := ctx.Value(wholeReviewKey{}).(func(context.Context, string, string) agent.Reading); ok && len(review) == 0 {
		_, files, err := m.project.WorkspaceFiles(ctx)
		if err != nil {
			return ""
		}
		what, body := finishedWork, "The approved plan is in your instructions."
		earlier, changed := m.readBefore(plan.ID, files)
		closed := earlier != "" && m.readings(plan.ID) >= roundsMost
		switch {
		case closed:
			m.say(fmt.Sprintf("The advisors read the finished work %d times. The last repair goes without another reading; the tests made so far run on it again.", roundsMost))
		case earlier != "":
			what, body = repairedWork, changed
		}
		kept, missing := m.heardBefore(plan.ID, workspace, what)
		switch {
		case closed || len(kept) > 0 && len(missing) == 0:
		case len(kept) > 0:
			m.step("Every check passed. Still to read the finished work: " + strings.Join(missing, ", ") + ".")
		case what == repairedWork:
			m.step("Every check passed. The advisors now read what the repair changed.")
		default:
			m.step("Every check passed. The advisors now read the finished work as a whole.")
		}
		reading := agent.Reading{Read: 1, Said: "Their talk is closed. They did not read the last repair: say so in the report."}
		if !closed {
			reading = agent.Reading{}
			if len(kept) == 0 || len(missing) > 0 {
				reading = ask(context.WithValue(ctx, missingKey{}, missing), what, body+m.ownerDecided(plan.ID)+m.unknownThen(plan.ID))
			}
			if len(reading.Unread) > 0 {
				m.keepHeard(plan.ID, workspace, what, kept, reading.By)
			}
			for _, id := range slices.Sorted(maps.Keys(kept)) {
				reading.Said = strings.TrimSpace(kept[id] + "\n" + reading.Said)
				reading.Read++
			}
		}
		if ctx.Err() != nil {
			return ""
		}
		m.noteUnread(filepath.Join(dir, "unread"), reading.Unread)
		if len(reading.Unread) > 0 {
			var names []string
			for _, one := range reading.Unread {
				name, _, _ := strings.Cut(one, " (")
				names = append(names, name)
			}
			m.say("The finished work was not read by " + strings.Join(names, ", ") + ".")
		}
		if reading.Read == 0 || len(reading.Unread) > 0 || workspace != m.project.Workspace(ctx) {
			// The plan stays open: see notLookedAt.
			return ""
		}
		if review = []byte(earlier + reading.Said); earlier == "" {
			review = []byte(withViews(reading.Said, m.viewPoints()))
		}
		if err := m.keepReading(plan.ID, workspace, string(review), earlier != "", files); err != nil {
			m.say("Could not save the final review: " + err.Error())
			return ""
		}
	}
	if len(review) > 0 {
		note += "\n\nWhat the advisors said about the whole finished work\n- Verify what they say before you repeat it.\n\n" + string(review)
	}
	if again := m.tryAgain(ctx, plan); again != "" {
		note += "\n\nEarlier tries, run again on these files\n- They count: only what is new, or broke, needs a try." + again
	}
	if ctx.Err() != nil {
		return ""
	}
	if open := m.suggestedTests(ctx, plan); open != "" {
		note += "\n\nWhat the advisors would test, yours to decide (try_to_break)" +
			"\n- Nothing of it ran. The ones you want go in points, in the same run as yours; each other one is left out with leave and why. Until then the plan stays open." +
			"\n- What broke is repaired; the plan stays as it is." + open
	}
	live := ""
	if m.beginText("design.md") != "" {
		live = ", through the design's live test as a user"
	}
	stays := ""
	if text, _, _, _ := m.openPlan(); spec.ReadBlueprint(text).IsFix() {
		for _, held := range mustHold(text) {
			stays += "\n- In it too, still working as before: " + held.Text
		}
	}
	return note + "\n\nTry to break it: one run of the whole (try_to_break)" +
		"\n- One script, start to end, every requirement in it: the way people use it, wrong or empty input, the second use, what must not happen. Leave out what the checks proved." + stays +
		"\n- Something private must stay out of what ships: one new example, through the real build, in that same script." +
		"\n- It broke: repair everything it showed, together. The program runs it again by itself." +
		"\n- The plan closes only when the whole run held on these files." +
		"\n\nSee it as the owner will" +
		"\n- Live, the way a person gets it" + live + ". Screens: look_at_app, one walk through all that changed, with a picture step at each, at the size they use." +
		"\n\nMissing, broken or different from the owner's words or the approved plan" +
		"\n- Broken in the code: try_to_break shows it, then repair only that, in the task it belongs to. The plan stays as it is." +
		"\n- Missing from the plan: add its lines (propose_plan with changes), each task with its check." +
		"\n- It is fixed, not only reported." +
		"\n- What would stop, mislead or cost someone, or keep it from being published, belongs in it too. Say which tasks go beyond the approved plan. After a fix it is only suggested, in the closing report." +
		"\n- \"Not in this plan\" is agreed. A choice of yours there that breaks one of their wishes is theirs to settle." +
		"\n\nNothing missing: the closing report, short, in the owner's language" +
		"\n- What they have and how to open it, what you saw yourself, and what waits for them." +
		"\n- What you skipped, what nobody tried, and what you found and did not repair, each with why." +
		"\n- No file changes now." + toLive
}

// keepNoteTool keeps a warning that belongs to no task now, so it is not lost
// before the end.
var notesMu sync.Mutex

func (m *model) keepNoteTool() agent.Tool {
	return orchestraTool("keep_note", "Keep a point.\n- note: one outside the current task, for the closing report.\n- way_to_live: where the project stands on the way to live, in one line: what is done, what is next, what they put off. It replaces the last one and is read in every conversation here.", []string{"note?", "way_to_live?"}, func(_ context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		var args struct {
			Note      string
			WayToLive string `json:"way_to_live"`
		}
		if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.Note+args.WayToLive) == "" {
			return agent.ToolResult{Content: "Send the note in one or two sentences.", IsError: true}, nil
		}
		if strings.TrimSpace(args.WayToLive) != "" {
			if err := m.saveRecord("", liveNote+args.WayToLive); err != nil {
				return agent.ToolResult{Content: "Not kept: MRCODE.md could not be written: " + err.Error(), IsError: true}, nil
			}
			if strings.TrimSpace(args.Note) == "" {
				return agent.ToolResult{Content: "Kept with the project."}, nil
			}
		}
		plan := m.readSpec()
		if plan.ID == "" {
			return agent.ToolResult{Content: "No plan is open. Tell the owner in your reply instead.", IsError: true}, nil
		}
		notesMu.Lock() // Two notes in one step would lose one.
		defer notesMu.Unlock()
		path := filepath.Join(m.stateDir, "jobs", plan.ID, "notes")
		kept, _ := os.ReadFile(path)
		if err := writeState(path, append(kept, []byte("- "+strings.Join(strings.Fields(m.project.Hide(args.Note)), " ")+"\n")...), false); err != nil {
			return agent.ToolResult{}, err
		}
		return agent.ToolResult{Content: "Kept for the closing report."}, nil
	})
}

// errRevisedPlan ends work while a revised plan waits for the owner: nothing
// is built on a plan the owner is about to replace.
var errRevisedPlan = errors.New("a change to the plan or its design is waiting for your approval")

// ownerHeard is when the owner last read words from a model at work. Past
// update_minutes, the model is told so, as a fact: it decides what to say.
type ownerHeard struct {
	spoke time.Time
	seen  int
}

func newOwnerHeard() *ownerHeard { return &ownerHeard{spoke: time.Now()} }

// note looks at the conversation since the last step and returns the
// reminder, or "" while the owner heard from the model recently.
func (h *ownerHeard) note(messages []provider.Message) string {
	if h.seen > len(messages) {
		h.seen = 0 // the conversation was folded
	}
	for _, msg := range messages[h.seen:] {
		if msg.Role == "assistant" && strings.TrimSpace(msg.Content) != "" {
			h.spoke = time.Now()
		}
	}
	h.seen = len(messages)
	if updateMinutes <= 0 || time.Since(h.spoke) < time.Duration(updateMinutes)*time.Minute {
		return ""
	}
	minutes := int(time.Since(h.spoke).Round(time.Minute) / time.Minute)
	gone := fmt.Sprintf("%dm", minutes)
	if minutes >= 60 {
		gone = fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
	}
	h.spoke = time.Now()
	return "\nThe owner last heard from you " + gone + " ago."
}
