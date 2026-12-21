package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

// Red first: a task's check proves the task only once the task's own work is
// there. A check that passes while none of the task's files changed since the
// task opened, and never failed for it, tests something that was already true.

// unprovenStatus marks such a run: neither a pass nor a try.
const unprovenStatus = "unproven"

type filesAtStart struct {
	Late  bool              `json:"late,omitempty"` // taken after the task had already run its check
	Files map[string]string `json:"files"`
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
	if !redFirstApplies(task) || m.stateDir == "" || m.project == nil {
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
	start := filesAtStart{Files: ownSums(task, sums), Late: m.startedBefore(plan.ID, task.ID)}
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
func (m *model) carryStarts(old, plan spec.Spec) {
	for _, task := range plan.Tasks {
		if data, err := os.ReadFile(m.filesAtStartPath(old.ID, task.ID)); err == nil {
			_ = writeState(m.filesAtStartPath(plan.ID, task.ID), data, false)
		} else if runs, _ := m.taskReceipts(old.ID, task.ID); len(runs) > 0 {
			late, _ := json.Marshal(filesAtStart{Late: true})
			_ = writeState(m.filesAtStartPath(plan.ID, task.ID), late, false)
		}
	}
}

// carryFilesAtStart keeps the open task's starting files under a revised plan.
func (m *model) carryFilesAtStart(oldPlan, oldTask, plan, task string) {
	if oldTask == "" || task == "" || oldPlan == plan {
		return
	}
	if data, err := os.ReadFile(m.filesAtStartPath(oldPlan, oldTask)); err == nil {
		_ = writeState(m.filesAtStartPath(plan, task), data, false)
	}
}

// workMissing says why a passing check does not prove its task yet, or "".
func (m *model) workMissing(ctx context.Context, plan spec.Spec, task spec.Task) string {
	if !redFirstApplies(task) || m.project == nil {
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
	runs, _ := m.taskReceipts(plan.ID, task.ID)
	for _, run := range runs {
		if strings.TrimSpace(run.Command) == strings.TrimSpace(task.Check) && run.Status == "failed" {
			return "" // it was red for this task before
		}
	}
	sums, err := m.project.FileSums(ctx)
	if err != nil {
		return ""
	}
	now := ownSums(task, sums)
	if len(now) != len(start.Files) {
		return ""
	}
	for name, sum := range now {
		if start.Files[name] != sum {
			return ""
		}
	}
	return fmt.Sprintf("Task %s's check passed, but none of the task's own files (%s) changed since the task opened, so it does not prove this task: it passed on what was already there. A check fails until its task's work exists. Build the task; or, when the check itself cannot tell, send the plan again with only this check corrected so it fails now and passes once the work is done. If the task truly needs no change to its files, tell the owner with NEEDS_OWNER.", task.ID, strings.Join(task.Touches, ", "))
}
