package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

// saidMax is how much of a failed check's last words its receipt keeps.
const saidMax = 600

func (m *model) progressPath(planID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "progress.md")
}

// noteProgress keeps the open plan's progress in plain words beside its proof.
// It is written from the recorded checks, never by a model, and only when its
// words changed.
func (m *model) noteProgress() {
	plan := m.readSpec()
	if plan.ID == "" || m.stateDir == "" {
		return
	}
	board, err := m.evaluateSpec(context.Background(), plan)
	if err != nil {
		return
	}
	text := m.progressWords(plan, board, true)
	if old, err := os.ReadFile(m.progressPath(plan.ID)); err == nil && string(old) == text {
		return
	}
	if err := writeState(m.progressPath(plan.ID), []byte(text), false); err != nil {
		logEvent("plan", "progress not saved", err)
	}
}

// progressWords says in a few plain sentences what is done, what failed and
// why, what is proven, what is open and what comes next. quote adds what a
// failed check printed, which never goes into a model's instructions.
func (m *model) progressWords(plan spec.Spec, board taskBoard, quote bool) string {
	var done, open, aside, judged []string
	var failed strings.Builder
	for i, row := range board.Rows {
		task := row.ID + " (" + row.Name + ")"
		switch row.State {
		case "built", "proven":
			done = append(done, task)
			continue
		case "judged":
			judged = append(judged, task)
			continue
		case "aside":
			aside = append(aside, fmt.Sprintf("%s after %d tries", task, row.Tries))
		default:
			open = append(open, task)
		}
		if i < len(plan.Tasks) {
			if run, why := m.lastFailure(plan.ID, plan.Tasks[i]); why != "" {
				if run.Status == reopenedStatus {
					fmt.Fprintf(&failed, " Task %s was opened again%s.", row.ID, whenRun(run))
					continue
				}
				fmt.Fprintf(&failed, " Task %s did not pass its check%s.", row.ID, whenRun(run))
				if quote && strings.TrimSpace(run.Said) != "" {
					failed.WriteString(" It said: " + strings.TrimRight(why, ". ") + ".")
				}
			}
		}
	}
	var out strings.Builder
	switch {
	case len(done) == 0:
		out.WriteString("Nothing is built yet.")
	case len(open)+len(aside) == 0:
		out.WriteString("Every task is built: " + strings.Join(done, ", ") + ".")
	default:
		fmt.Fprintf(&out, "Done, %d of %d: %s.", len(done), board.Total-len(judged), strings.Join(done, ", "))
	}
	out.WriteString(failed.String())
	if len(aside) > 0 {
		out.WriteString(" Set aside for now: " + strings.Join(aside, ", ") + ".")
	}
	switch {
	case board.Proven > 0 && !board.Pending && board.Open == "":
		out.WriteString(" Everything passed together on the same files, so it is proven.")
	case len(done) > 0:
		out.WriteString(" Each finished task passed its own check; the whole is not proven together yet.")
	}
	if board.Open != "" {
		out.WriteString(" Still open: " + strings.TrimRight(m.openGap(board.Open), ". ") + ".")
	}
	if len(open) > 0 {
		out.WriteString(" Still to do: " + strings.Join(open, ", ") + ".")
	}
	if len(judged) > 0 {
		who := "The owner judges"
		if quote {
			who = "You judge"
		}
		out.WriteString(" " + who + ": " + strings.Join(judged, ", ") + ", with /close when satisfied.")
	}
	switch {
	case board.NextID != "":
		out.WriteString(" Next: task " + board.NextID + " (" + board.NextName + ").")
	case board.FinalDue:
		out.WriteString(" Next: the final proof, every check once more and together.")
	}
	return out.String()
}

func whenRun(run provider.Execution) string {
	if at, err := time.Parse(time.RFC3339Nano, run.At); err == nil {
		return " on " + at.Local().Format("2 January at 15:04")
	}
	return ""
}

// lastFailure is a task's newest check when it did not pass, and the end of
// what it said, on one line.
func (m *model) lastFailure(planID string, task spec.Task) (provider.Execution, string) {
	run, ran, err := m.lastCheck(planID, task.ID)
	if err != nil || !ran || run.Status == "passed" || strings.TrimSpace(run.Command) != strings.TrimSpace(task.Check) {
		return run, ""
	}
	if said := strings.Join(strings.Fields(run.Said), " "); said != "" {
		return run, said
	}
	if run.Status == reopenedStatus {
		return run, "opened again, not run since"
	}
	return run, "nothing (" + run.Status + ")"
}

// taskBrief is what one Coder needs for one task, from the plan and its
// recorded checks: the plan itself rides whole in its instructions.
func (m *model) taskBrief(plan spec.Spec, board taskBoard, task spec.Task) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Your task now, from the locked plan\nTask %s: %s\nScope: %s\nFiles: %s\nExact check: %s\n%s",
		task.ID, task.Name, task.Scope, strings.Join(allowedFiles(plan, task, board.Reopened && task.ID == board.NextID), ", "), task.Check, seenBeside(task))
	if line := strings.TrimPrefix(m.projectLine(), "\n- "); line != "" {
		b.WriteString(line + "\n")
	}
	blueprint, _, _, _ := m.openPlan()
	for _, c := range spec.ReadBlueprint(blueprint).Conditions() {
		if slices.Contains(c.Proof, task.ID) {
			fmt.Fprintf(&b, "Its check shows %s: %s", c.ID, c.Text)
			if c.Because != "" {
				b.WriteString(" (because " + strings.TrimRight(c.Because, ". ") + ")")
			}
			b.WriteString("\n")
		}
	}
	if task.Takes != "" {
		b.WriteString("It takes: " + task.Takes + "\n")
	}
	for _, row := range board.Rows {
		if !slices.Contains(task.Needs, row.ID) {
			continue
		}
		fmt.Fprintf(&b, "It builds on task %s (%s), which is %s", row.ID, row.Name, row.State)
		if made := m.madeFiles(plan.ID, row.ID); len(made) > 0 {
			b.WriteString(": " + strings.Join(made[:min(len(made), 20)], ", "))
			if len(made) > 20 {
				fmt.Fprintf(&b, " and %d more", len(made)-20)
			}
		}
		b.WriteString("\n")
	}
	if board.Reopened && task.ID == board.NextID {
		b.WriteString("It passed before and is open again. Repair only what was found. The files of the tasks before and after it may be changed for it.\n")
	}
	failed := ""
	if run, _, _ := m.lastCheck(plan.ID, task.ID); run.Said != "" && run.Status != "passed" {
		failed = lastSaid(run.Said)
		told := "Its last check did not pass. The end of what it printed:\n"
		if run.Status == reopenedStatus {
			failed, told = "", "What was found:\n"
		}
		b.WriteString(told + forTheCoder.Replace(run.Said) + "\n")
	}
	b.WriteString(m.learnedFor(task.Touches, failed, false))
	return b.String()
}
