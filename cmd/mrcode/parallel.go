package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

// parallelTasks: how many tasks Coders may build at once, when the tasks need
// nothing from each other and change different files. Each is still checked
// alone, on files no one is changing. 1 builds one task at a time.
var parallelTasks = 3

// parallelBatchKey carries the tasks being built side by side.
type parallelBatchKey struct{}

// batchTask is the task a Coder building beside others is on, when this step
// is one of its steps.
func batchTask(ctx context.Context, plan spec.Spec) (spec.Task, bool) {
	batch, _ := ctx.Value(parallelBatchKey{}).([]string)
	id, _ := ctx.Value(orchestraTaskKey{}).(string)
	if id == "" || !slices.Contains(batch, id) {
		return spec.Task{}, false
	}
	return plan.Task(id)
}

// besideOwns names the task built beside this one that may change path, or
// "": a file of a neighbour's is never opened to this task mid-batch.
func besideOwns(ctx context.Context, plan spec.Spec, task spec.Task, path string) string {
	batch, _ := ctx.Value(parallelBatchKey{}).([]string)
	for _, id := range batch {
		if other, ok := plan.Task(id); ok && id != task.ID && other.AllowsPath(path) {
			return id
		}
	}
	return ""
}

// besideNow names the open tasks that can be built beside the current one, in
// plan order, as many as may be built at once; none when there are none.
func besideNow(plan spec.Spec, board taskBoard, most atOnce) []string {
	if most.most < 2 || len(board.Ready) < 2 {
		return nil
	}
	batch := []string{board.NextID}
	for _, id := range board.Ready[1:] {
		if len(batch) == most.most {
			break
		}
		if sideBySide(plan, board, append(slices.Clone(batch), id), most) == "" {
			batch = append(batch, id)
		}
	}
	return batch[1:]
}

// sideBySide says why these tasks cannot be built at once, or "" when they
// can: the current task first, each open with its upstream tasks done, each
// with files of its own that no other one shares.
func sideBySide(plan spec.Spec, board taskBoard, ids []string, most atOnce) string {
	limit := most.most
	switch {
	case most.why != "":
		return most.why + ", so tasks are built one at a time; hand over one task with delegate_task"
	case limit < 2:
		return "building tasks at once is off (parallel_tasks in /settings); hand over one task with delegate_task"
	case len(ids) < 2:
		return "hand over two tasks or more, or one with delegate_task"
	case len(ids) > limit:
		return fmt.Sprintf("at most %d tasks at once (parallel_tasks in /settings)", limit)
	case board.Reopened:
		return "task " + board.NextID + " passed before and broke: it is mended alone first"
	case ids[0] != board.NextID:
		return "start with the current task, " + board.NextID
	}
	var tasks []spec.Task
	for i, id := range ids {
		if slices.Index(ids, id) != i {
			return "task " + id + " is named twice"
		}
		if !slices.Contains(board.Ready, id) {
			return "task " + id + " is not open with its upstream tasks done"
		}
		for _, need := range plan.Standing(id) {
			if !slices.ContainsFunc(board.Rows, func(r taskRow) bool { return r.ID == need && r.Passed }) {
				return "task " + id + " waits for upstream task " + need
			}
		}
		t, _ := plan.Task(id)
		if t.AsUser != "" || t.Unproved || strings.TrimSpace(t.Check) == "" || t.Observed() != "" {
			return "task " + id + " is checked alone"
		}
		if len(t.Touches) == 0 {
			return "task " + id + " lists no files of its own"
		}
		for _, f := range t.Touches {
			if f == "." || f == "./" || strings.ContainsAny(f, "*?[") {
				return "task " + id + " may change " + f + ", too wide to share the folder"
			}
		}
		for _, o := range tasks {
			if slices.ContainsFunc(t.Touches, o.AllowsPath) || slices.ContainsFunc(o.Touches, t.AllowsPath) {
				return "tasks " + o.ID + " and " + t.ID + " change the same files"
			}
		}
		tasks = append(tasks, t)
	}
	return ""
}
