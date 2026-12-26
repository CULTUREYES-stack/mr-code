package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// Red first: a task's check proves the task only once the task's own work is
// there. A check that never failed for its task is run again in a copy where
// that work is taken away: passing there too, it tests something that was
// already true.

// unprovenStatus marks such a run: neither a pass nor a try.
const unprovenStatus = "unproven"

// reopenedStatus marks a task the final proof opened again for a break its own
// check does not see. No check ran, and none failed.
const reopenedStatus = "reopened"

type filesAtStart struct {
	Late  bool              `json:"late,omitempty"` // taken after the task had already run its check
	Files map[string]string `json:"files"`
	// Kept names the stored content of these files, for taking the work away.
	Kept string `json:"kept,omitempty"`
}

func (m *model) filesAtStartPath(planID, taskID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "files-at-start-"+taskID+".json")
}

// redFirstApplies leaves out the live test, whose work is to run and look, and
// a task that lists no files of its own.
func redFirstApplies(task spec.Task) bool {
	return task.ID != "" && len(task.Touches) > 0 && task.AsUser == "" && !task.Unproved && !task.Done
}

// ownSums keeps the files a task may change, without Mr. Code's own record.
func ownSums(task spec.Task, sums map[string]string) map[string]string {
	kept := map[string]string{}
	for name, sum := range sums {
		if name == "MRCODE.md" || name == ".mrcode" || strings.HasPrefix(name, ".mrcode/") || !task.AllowsPath(name) {
			continue
		}
		kept[name] = sum
	}
	return kept
}

// rememberFilesAtStart notes the task's files the first time the task opens.
func (m *model) rememberFilesAtStart(ctx context.Context, plan spec.Spec, task spec.Task) {
	if !redFirstApplies(task) && task.AsUser == "" || len(task.Touches) == 0 || m.stateDir == "" || m.project == nil {
		return
	}
	path := m.filesAtStartPath(plan.ID, task.ID)
	if _, err := os.Stat(path); err == nil {
		return
	}
	sums, err := m.project.FileSums(ctx)
	if err != nil {
		return
	}
	start := filesAtStart{Files: ownSums(task, sums), Late: m.startedBefore(plan.ID, task.ID), Kept: m.project.KeepFiles(ctx)}
	if data, err := json.Marshal(start); err == nil {
		_ = writeState(path, data, false)
	}
}

// startedBefore tells a task whose work may already be in its files: it has
// checks recorded, or its plan ran before tasks' files were noted at all.
func (m *model) startedBefore(planID, taskID string) bool {
	if runs, _ := m.taskReceipts(planID, taskID); len(runs) > 0 {
		return true
	}
	if noted, _ := filepath.Glob(filepath.Join(m.stateDir, "jobs", planID, "files-at-start-*.json")); len(noted) > 0 {
		return false
	}
	runs, _ := m.evidenceFiles(planID)
	return len(runs) > 0
}

// carryStarts keeps each task's starting files when a new plan replaces the
// open one, so work done under the old plan still counts as the task's work.
// A finished task that is asked for something else starts from here.
func (m *model) carryStarts(old, plan spec.Spec) {
	for _, task := range plan.Tasks {
		if m.startsWithout(old, plan, task) {
			continue
		}
		if was, found := old.Task(task.ID); found && !staysFinished(task, was) && was.Check != "" && !sameWords(task.Scope, was.Scope) {
			if run, ran, _ := m.lastCheck(old.ID, was.ID); ran && run.Status == "passed" && m.project != nil {
				if sums, err := m.project.FileSums(context.Background()); err == nil {
					fresh, _ := json.Marshal(filesAtStart{Files: ownSums(task, sums), Kept: m.project.KeepFiles(context.Background())})
					_ = writeState(m.filesAtStartPath(plan.ID, task.ID), fresh, false)
					continue
				}
			}
		}
		if data, err := os.ReadFile(m.filesAtStartPath(old.ID, task.ID)); err == nil {
			_ = writeState(m.filesAtStartPath(plan.ID, task.ID), data, false)
		} else if runs, _ := m.taskReceipts(old.ID, task.ID); len(runs) > 0 {
			late, _ := json.Marshal(filesAtStart{Late: true})
			_ = writeState(m.filesAtStartPath(plan.ID, task.ID), late, false)
		}
	}
}

// startsWithout begins an open task from here when a file it started with has
// been taken away since: made again, even the same, it is the task's work.
func (m *model) startsWithout(old, plan spec.Spec, task spec.Task) bool {
	data, err := os.ReadFile(m.filesAtStartPath(old.ID, task.ID))
	var start filesAtStart
	if err != nil || json.Unmarshal(data, &start) != nil || start.Late || task.Done || m.project == nil {
		return false
	}
	sums, err := m.project.FileSums(context.Background())
	if err != nil {
		return false
	}
	now := ownSums(task, sums)
	for rel := range start.Files {
		if _, there := now[rel]; !there && task.AllowsPath(rel) {
			fresh, _ := json.Marshal(filesAtStart{Files: now, Kept: m.project.KeepFiles(context.Background())})
			return writeState(m.filesAtStartPath(plan.ID, task.ID), fresh, false) == nil
		}
	}
	return false
}

// carryFilesAtStart keeps the open task's starting files under a revised plan.
func (m *model) carryFilesAtStart(oldPlan, oldTask, plan, task string) {
	if oldTask == "" || task == "" || oldPlan == plan {
		return
	}
	if _, err := os.Stat(m.filesAtStartPath(plan, task)); err == nil {
		return // carryStarts said where it starts
	}
	if data, err := os.ReadFile(m.filesAtStartPath(oldPlan, oldTask)); err == nil {
		_ = writeState(m.filesAtStartPath(plan, task), data, false)
	}
}

func (m *model) scratchPath(planID, taskID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "scratch-"+taskID+".json")
}

func (m *model) scratchFiles(planID, taskID string) (names []string) {
	if data, err := os.ReadFile(m.scratchPath(planID, taskID)); err == nil {
		_ = json.Unmarshal(data, &names)
	}
	return names
}

// noteScratch keeps the names of files a task made and then took away: they
// served it, and nothing is missing without them.
func (m *model) noteScratch(planID string, task spec.Task, before, after map[string]string) {
	var start filesAtStart
	data, err := os.ReadFile(m.filesAtStartPath(planID, task.ID))
	if err != nil || json.Unmarshal(data, &start) != nil || start.Late {
		return
	}
	names := m.scratchFiles(planID, task.ID)
	had := len(names)
	for name := range before {
		_, stays := after[name]
		_, there := start.Files[name]
		if !stays && !there && task.AllowsPath(name) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) == had {
		return
	}
	if data, err := json.Marshal(names); err == nil {
		_ = writeState(m.scratchPath(planID, task.ID), data, false)
	}
}

// workMissing says why a passing check does not prove its task yet, or "".
func (m *model) workMissing(ctx context.Context, plan spec.Spec, task spec.Task) string {
	if !redFirstApplies(task) && task.AsUser == "" || m.project == nil {
		return ""
	}
	data, err := os.ReadFile(m.filesAtStartPath(plan.ID, task.ID))
	if err != nil {
		return ""
	}
	var start filesAtStart
	if json.Unmarshal(data, &start) != nil || start.Late {
		return ""
	}

	sums, err := m.project.FileSums(ctx)
	if err != nil {
		return "Cannot compare the task's files with their starting state: " + err.Error()
	}
	work := tools.ChangedFiles(start.Files, ownSums(task, sums))
	if task.AsUser != "" {
		// A live test may have nothing to change. One that lists a file nobody
		// made also builds something, and that is not there yet.
		scratch := m.scratchFiles(plan.ID, task.ID)
		missing := slices.IndexFunc(task.Touches, func(path string) bool {
			if slices.Contains(scratch, filepath.ToSlash(filepath.Clean(path))) {
				return false
			}
			_, err := os.Lstat(filepath.Join(m.root, filepath.FromSlash(path)))
			return errors.Is(err, os.ErrNotExist)
		})
		if len(work) > 0 || missing < 0 {
			return ""
		}
		return fmt.Sprintf("Task %s is not proven: %s, which it lists, does not exist, and none of its other files changed.\nBuild it, with a check that fails without it.", task.ID, task.Touches[missing])
	}
	if len(work) > 0 {
		// The command actually passed. Preserve the receipt, but the shared
		// board holds the plan open until there is a usable comparison.
		if start.Kept == "" {
			return ""
		}
		// A check deferred until a later consumer exists can cover the join.
		// Only consider exact output operands of a built, declared descendant,
		// and never count this as evidence of an isolated contribution.
		var joined []string
		if prior, ran, _ := m.lastCheck(plan.ID, task.ID); ran && prior.Status == "failed" && completedCheck(&prior) && strings.TrimSpace(prior.Command) == task.Check {
			for _, id := range plan.Depending(task.ID) {
				consumer, _ := plan.Task(id)
				check, ok, _ := m.lastCheck(plan.ID, id)
				if !ok || check.Status != "passed" || check.ProofVersion != currentProofVersion || !completedCheck(&check) {
					continue
				}
				for _, word := range strings.Fields(task.Check) {
					name := strings.TrimPrefix(filepath.ToSlash(strings.Trim(word, "\"'")), "./")
					if !filepath.IsLocal(name) || !slices.Contains(consumer.Touches, name) || task.AllowsPath(name) || testFile(name) || sums[name] == "" || slices.Contains(joined, name) {
						continue
					}
					var before filesAtStart
					data, err := os.ReadFile(m.filesAtStartPath(plan.ID, id))
					if err == nil && json.Unmarshal(data, &before) == nil && !before.Late && before.Files != nil && before.Files[name] != sums[name] {
						joined = append(joined, name)
					}
				}
			}
		}
		if len(joined) > 0 {
			m.say("Task " + task.ID + " checks a join with " + strings.Join(joined, ", ") + ", not that task alone.")
		}
		return m.passesWithoutWork(ctx, plan, task, start.Kept, work, joined...)
	}
	return fmt.Sprintf("Task %s is not proven: its check passed, and none of its own files (%s) changed.\n- Build it."+checkCannotTell, task.ID, strings.Join(task.Touches, ", "))
}

// What Main does about a check that proves nothing.
const (
	checkCannotTell = "\n- The check cannot tell: send the plan again with only this check corrected.\n- No file needs a change: begin your reply with NEEDS_OWNER: and why."
	checkTooWeak    = "\n- Send the plan again with only this check corrected, so it fails without the work.\n- Nothing can tell the difference: begin your reply with NEEDS_OWNER: and why."
	askFirst        = "Ask the owner before relying on this check."
)

// forTheCoder is the same verdict for a Coder, who has no plan to send and no
// owner to ask.
var forTheCoder = strings.NewReplacer(
	checkCannotTell, "\n- The check cannot tell, or no file needs a change: end with NEEDS_MAIN: and why.",
	checkTooWeak, "\n- The check is too weak, not the work: end with NEEDS_MAIN: and this reason.",
	askFirst, "Tell Main.",
	onlyOwnerSettles, " Nothing here proves it, and nothing says it is wrong. Do not work around it: end with NEEDS_MAIN: and what would let it be seen.",
)

// withoutWork is what a task's check said in a copy without the task's work.
type withoutWork struct {
	Workspace, Check, Baseline string
	Joined                     []string `json:",omitempty"`
	Passes                     bool
	ExitCode                   *int
}

func (m *model) withoutWorkPath(planID, taskID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "without-work-"+taskID+".json")
}

// passesWithoutWork runs a task's check in a copy of the project where the
// task's work is taken away, its new tests left in, and says so when the
// check passes there too. A copy where nothing could be run says nothing.
func (m *model) passesWithoutWork(ctx context.Context, plan spec.Spec, task spec.Task, kept string, work []string, joined ...string) string {
	work = slices.DeleteFunc(work, testFile)
	if len(work) == 0 {
		return ""
	}
	missing := "Task " + task.ID + " is unverified: "
	if kept == "" {
		return missing + "no baseline was saved for comparison. " + askFirst
	}
	told := m.withoutWorkPath(plan.ID, task.ID)
	now := withoutWork{Workspace: m.project.Workspace(ctx), Check: task.Check, Baseline: kept, Joined: joined}
	if now.Workspace == "" {
		return missing + "cannot identify the workspace."
	}
	var last withoutWork
	if data, err := os.ReadFile(told); err == nil && json.Unmarshal(data, &last) == nil && last.Workspace == now.Workspace && last.Check == now.Check && last.Baseline == kept && slices.Equal(last.Joined, joined) && last.ExitCode != nil {
		now.Passes = last.Passes
	} else {
		dir, done, err := m.project.Copy(ctx)
		if err != nil {
			return missing + "cannot make a comparison copy: " + err.Error()
		}
		defer done()
		if err := m.project.PutBack(ctx, dir, kept, append(work, joined...)); err != nil {
			return missing + "cannot restore the starting files in a copy: " + err.Error()
		}
		m.say(fmt.Sprintf("Task %s's check passed. Running it in a copy without the task's work: it must fail there.", task.ID))
		result, _ := m.project.RunInCopy(ctx, dir, task.Check)
		run := result.Execution
		if ctx.Err() != nil || !completedCheck(run) {
			return missing + "the comparison did not execute to completion. " + tail(result.Content, 400)
		}
		now.Passes, now.ExitCode = run.Status == "passed", run.ExitCode
		data, err := json.Marshal(now)
		if err == nil {
			err = writeState(told, data, false)
		}
		if err != nil {
			return missing + "cannot preserve comparison evidence: " + err.Error()
		}
	}
	if !now.Passes {
		return ""
	}
	return fmt.Sprintf("Task %s is not proven: its check passes without its work too (%s)."+checkTooWeak, task.ID, strings.Join(work, ", "))
}
