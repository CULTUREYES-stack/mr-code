package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

// A check that keeps failing does not always mean wrong code: the check, the
// plan, the design or what the study found can be wrong. After the second
// failure Main names where the fault is, and that step is opened again.

const causeTool = "name_cause"

// failsBeforeCause is how many times a check fails, each time on other files,
// before more code needs a reason.
const failsBeforeCause = 2

// faultCause is where the fault behind a failed check is, and what showed it.
type faultCause struct {
	Task, Where, Line, Shown, At string

	Settled bool // the owner answered what it opened
}

// faultPlaces are the steps a fault can be in, with what comes next.
var faultPlaces = map[string]struct{ named, next string }{
	"code":   {"the code", ""},
	"check":  {"the check", "Correct only that check: propose_plan with changes."},
	"plan":   {"the plan", "Correct only the plan's wrong lines: propose_plan with changes."},
	"design": {"the design", "Correct only the design's wrong lines: propose_design with changes; the plan follows the owner's yes."},
	"study":  {"the study", "Correct only the study's wrong lines: propose_study with changes; the design and the plan follow the owner's yes."},
	"owner":  {"a decision for the owner", "Begin your reply with NEEDS_OWNER: and that one question."},
}

func (m *model) causesPath(planID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "causes")
}

// causes are the faults named in this plan's work, oldest first.
func (m *model) causes(planID string) []faultCause {
	var all []faultCause
	if data, err := os.ReadFile(m.causesPath(planID)); err == nil {
		_ = json.Unmarshal(data, &all)
	}
	return all
}

func (m *model) keepCause(planID string, cause faultCause) error {
	cause.At = time.Now().UTC().Format(time.RFC3339Nano)
	return m.saveCauses(planID, append(m.causes(planID), cause))
}

func (m *model) saveCauses(planID string, all []faultCause) error {
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return writeState(m.causesPath(planID), data, false)
}

// settleCauses ends what the named faults hold once the owner has answered,
// and keeps them in the record of the plan that goes on.
func (m *model) settleCauses(from, to string) error {
	all := m.causes(from)
	if len(all) == 0 {
		return nil
	}
	for i := range all {
		all[i].Settled = true
	}
	return m.saveCauses(to, all)
}

// openCause is the last fault named outside the code, until the owner answers
// what it opened or the same task shows another place. A question is answered by their next words, which begin a turn.
func (m *model) openCause(planID string, turnBegan time.Time) (faultCause, bool) {
	all := m.causes(planID)
	if len(all) == 0 {
		return faultCause{}, false
	}
	later := map[string]bool{}
	for i := len(all) - 1; i >= 0; i-- {
		last := all[i]
		if later[last.Task] {
			continue
		}
		later[last.Task] = true
		at, _ := time.Parse(time.RFC3339Nano, last.At)
		if !last.Settled && last.Where != "code" && (last.Where != "owner" || at.After(turnBegan)) {
			return last, true
		}
	}
	return faultCause{}, false
}

// failuresOf counts how often a task was not proven, each time on other files,
// since it last passed or its fault was last named.
func (m *model) failuresOf(planID string, task spec.Task) (int, error) {
	runs, err := m.taskReceipts(planID, task.ID)
	if err != nil {
		return 0, err
	}
	var since time.Time
	for _, cause := range m.causes(planID) {
		if cause.Task == task.ID {
			since, _ = time.Parse(time.RFC3339Nano, cause.At)
		}
	}
	on := map[string]bool{}
	for _, run := range runs { // newest first
		at, _ := time.Parse(time.RFC3339Nano, run.At)
		if run.Status == "passed" || at.Before(since) {
			break
		}
		if run.By != "owner" && (run.Status == "failed" || run.Status == "interrupted" || run.Status == "unverified" || run.Status == unprovenStatus) {
			on[run.Workspace] = true
		}
	}
	return len(on), nil
}

// withoutCause are the tasks that keep failing and have no fault named yet.
func (m *model) withoutCause(plan spec.Spec, ids []string) []string {
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool {
		task, _ := plan.Task(id)
		times, err := m.failuresOf(plan.ID, task)
		return err != nil || times < failsBeforeCause
	})
}

var wrongIf = regexp.MustCompile(`(?i)\bwrong if:\s*(.+)$`)

// causeDue is what has to be settled before these tasks are built further, or
// "". A fault named outside the code holds every task; a check that keeps
// failing holds its own.
func (m *model) causeDue(plan spec.Spec, tasks []string, turnBegan time.Time) (string, error) {
	if open, found := m.openCause(plan.ID, turnBegan); found {
		next := faultPlaces[open.Where].next
		if m.studyCorrected(open) {
			next = faultPlaces["plan"].next
			if m.beginText("design.md") == "" && m.beginText("design.kept.md") != "" {
				next = faultPlaces["design"].next
			}
			next = "The owner approved the corrected study. " + next
		}
		return fmt.Sprintf("Task %s showed that the fault is in %s: %s Nothing more is built on it. %s", open.Task, faultPlaces[open.Where].named, sentence(open.Shown), next), nil
	}
	for _, id := range tasks {
		task, found := plan.Task(id)
		if !found {
			continue
		}
		times, err := m.failuresOf(plan.ID, task)
		if err != nil {
			return "", err
		}
		if times < failsBeforeCause {
			continue
		}
		var out strings.Builder
		fmt.Fprintf(&out, "Task %s failed its proof %d times, each time on changed files. Say where the fault is with %s before it is built again: code, check, plan, design, study or owner. On record:", task.ID, times, causeTool)
		run, why := m.lastFailure(plan.ID, task)
		if why != "" {
			out.WriteString("\n- It last said: " + tail(why, 600))
		}
		if run.ExitCode != nil && *run.ExitCode == 0 {
			out.WriteString("\n- The command itself ended well; what was looked at beside it did not hold.")
		}
		for _, line := range m.wrongIfs(task.ID) {
			out.WriteString("\n- The design: " + line)
		}
		return out.String(), nil
	}
	return "", nil
}

// builtBy are the tasks a call builds: those it hands over, or the current one.
func builtBy(call provider.ToolCall, current string) []string {
	var args struct {
		ID       string `json:"task_id"`
		Handoffs []struct {
			ID string `json:"task_id"`
		}
	}
	switch call.Name {
	case "write_file", "edit_file":
		return []string{current}
	case "delegate_task", "delegate_tasks":
		_ = json.Unmarshal(call.Arguments, &args)
		ids := []string{args.ID}
		for _, handoff := range args.Handoffs {
			ids = append(ids, handoff.ID)
		}
		return ids
	}
	return nil
}

// heldForCause refuses a call that would build further on a fault nobody named
// or answered. Without the tool to name it, nothing is held.
func (m *model) heldForCause(offered *agent.ToolRegistry, plan spec.Spec, call provider.ToolCall, current string, turnBegan time.Time) error {
	ids := builtBy(call, current)
	if len(ids) == 0 || offered == nil || offered.Lookup(causeTool) == nil {
		return nil
	}
	due, err := m.causeDue(plan, ids, turnBegan)
	if err == nil && due != "" {
		err = errors.New(due)
	}
	return err
}

// studyCorrected reports a study the owner approved after the fault was found in it.
func (m *model) studyCorrected(cause faultCause) bool {
	at, _ := time.Parse(time.RFC3339Nano, cause.At)
	file, err := os.Stat(m.beginPath("study.md"))
	return cause.Where == "study" && err == nil && file.ModTime().After(at)
}

// sentence ends words with one full stop.
func sentence(text string) string { return strings.TrimRight(strings.TrimSpace(text), ". ") + "." }

// wrongIfs is what the approved design says would show its decisions wrong:
// those the task rests on, or all when it names none.
func (m *model) wrongIfs(taskID string) []string {
	names, body := designLines(m.designOfPlan())
	text, plan, _, _ := m.openPlan()
	on := restsOn(text, plan)[taskID]
	var mine, all []string
	for _, name := range names {
		found := wrongIf.FindStringSubmatch(body[name])
		if name[0] != 'D' || found == nil {
			continue
		}
		line := name + " is wrong if " + tail(found[1], 200)
		all = append(all, line)
		if slices.Contains(on, name) {
			mine = append(mine, line)
		}
	}
	if len(mine) > 0 {
		return mine
	}
	return all
}

// restsOn are the lines of the design each task says it rests on: in its own
// words, or in a condition its check shows and the fact behind it.
func restsOn(text string, plan spec.Spec) map[string][]string {
	on := map[string][]string{}
	for _, task := range plan.Tasks {
		on[task.ID] = designName.FindAllString(task.Name+"\n"+task.Scope+"\n"+task.Takes, -1)
	}
	for _, c := range spec.ReadBlueprint(text).Conditions() {
		for _, id := range c.Proof {
			on[id] = append(append(on[id], c.ID), designName.FindAllString(c.Because, -1)...)
		}
	}
	return on
}

// fallenDesign compares the design the open plan was made for with the one
// approved since: the finished tasks that rest on a changed line, each with
// that line, and the changed decisions no task names.
func (m *model) fallenDesign() (tasks map[string]string, unnamed []string) {
	if !m.planOutdated() {
		return nil, nil
	}
	names, was := designLines(m.beginText("design.kept.md"))
	_, now := designLines(m.beginText("design.md"))
	text, plan, _, _ := m.openPlan()
	on := restsOn(text, plan)
	tasks = map[string]string{}
	for _, name := range names {
		if sameWords(was[name], now[name]) {
			continue
		}
		found := false
		for _, task := range plan.Tasks {
			if slices.Contains(on[task.ID], name) {
				found = true
				if tasks[task.ID] == "" {
					tasks[task.ID] = name
				}
			}
		}
		if !found && name[0] == 'D' {
			unnamed = append(unnamed, name)
		}
	}
	return tasks, unnamed
}

// nameCauseTool is how Main says where the fault behind a failed check is.
func (m *model) nameCauseTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        causeTool,
			Description: "Say where the fault is: the earliest step that is wrong. It opens again; what does not rest on it stays finished.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"task_id":{"type":"string"},"fault":{"type":"string","enum":["code","check","plan","design","study","owner"],"description":"owner: only their decision settles it"},"line":{"type":"string","description":"For the design: the line that does not hold, such as D1"},"shown":{"type":"string","description":"What showed it, in one or two plain sentences the owner reads"}},"required":["task_id","fault","shown"],"additionalProperties":false}`),
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			refuse := func(why string) (agent.ToolResult, error) {
				return agent.ToolResult{Content: "Not recorded: " + why, IsError: true}, nil
			}
			var args struct {
				ID                 string `json:"task_id"`
				Fault, Line, Shown string
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return refuse("send {\"task_id\": \"1\", \"fault\": \"code\", \"shown\": \"...\"}.")
			}
			cause := faultCause{Task: strings.TrimSpace(args.ID), Where: strings.TrimSpace(args.Fault), Shown: strings.Join(strings.Fields(m.project.Hide(args.Shown)), " ")}
			plan := m.readSpec()
			task, found := plan.Task(cause.Task)
			place, known := faultPlaces[cause.Where]
			switch {
			case cause.Task == "":
				return refuse("name the task: task_id.")
			case !found:
				return refuse("the open plan has no task " + cause.Task + ".")
			case !known:
				return refuse("the fault is in one of: code, check, plan, design, study, owner.")
			case cause.Shown == "":
				return refuse("say in \"shown\" what showed it.")
			case cause.Where == "study" && m.beginText("study.md") == "":
				return refuse("no study of its own was approved for this plan; what was found is in the plan. Name the plan.")
			case cause.Where == "design":
				if m.beginText("design.md") == "" {
					return refuse("no design was approved for this plan; what was decided is in the plan. Name the plan.")
				}
				names, _ := designLines(m.beginText("design.md"))
				if cause.Line = strings.TrimSpace(args.Line); !slices.Contains(names, cause.Line) {
					return refuse("say in \"line\" which line of the approved design does not hold: " + strings.Join(names, ", ") + ".")
				}
			}
			times, err := m.failuresOf(plan.ID, task)
			if err != nil {
				return agent.ToolResult{}, err
			}
			if err := m.keepCause(plan.ID, cause); err != nil {
				return agent.ToolResult{}, err
			}
			said := "Task " + task.ID
			if times > 0 {
				said += fmt.Sprintf(" failed its proof %d×", times)
			}
			said += " · the fault is in " + place.named
			if cause.Line != "" {
				said += ", " + cause.Line
			}
			said += ": " + sentence(cause.Shown)
			if cause.Where == "code" {
				m.step(said)
				return agent.ToolResult{Content: "Recorded. The work goes on."}, nil
			}
			m.say(said)
			said += " " + m.staysAfter(ctx, plan, cause)
			m.writeRecord(said, "")
			return agent.ToolResult{Content: "Recorded, and the owner sees it. " + place.next}, nil
		},
	}
}

// staysAfter tells the owner what is opened again and what is not.
func (m *model) staysAfter(ctx context.Context, plan spec.Spec, cause faultCause) string {
	out := map[string]bool{cause.Task: true}
	if cause.Line != "" {
		text, _, _, _ := m.openPlan()
		for id, names := range restsOn(text, plan) {
			out[id] = out[id] || slices.Contains(names, cause.Line)
		}
	}
	for id, is := range out {
		if is {
			for _, on := range plan.Depending(id) {
				out[on] = true
			}
		}
	}
	board, err := m.evaluateSpec(ctx, plan)
	var stay []string
	for _, row := range board.Rows {
		if row.Passed && !out[row.ID] {
			stay = append(stay, row.ID)
		}
	}
	said := map[string]string{"check": "The plan is opened again.", "plan": "The plan is opened again.", "design": "The design is opened again.", "study": "The study is opened again.", "owner": "The work waits for you."}[cause.Where]
	if cause.Where != "owner" {
		said += " /plan cancel goes on with the plan as it is."
	}
	if err != nil {
		said += " What stays proven could not be read: " + err.Error()
	} else if len(stay) > 0 {
		said += " Not touched by it: " + strings.Join(stay, ", ") + "."
	}
	return said
}

// restudyTool lets the work send a corrected study once the fault was found
// there. Any other study belongs to the talk with the owner.
func (m *model) restudyTool() agent.Tool {
	send := m.proposeBeginTools(nil, func(string) {})[0]
	return agent.ToolFunc{ToolSpec: send.Spec(), Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		open, found := m.openCause(m.readSpec().ID, time.Time{})
		if !found || open.Where != "study" {
			return agent.ToolResult{Content: "The study was not saved: in the work it is corrected only when the fault is in it. Say so first with " + causeTool + ".", IsError: true}, nil
		}
		if m.beginText("size") == "" {
			// Judged before the plan was approved; the card shows it again.
			if judged, found := m.judgedChange(); found {
				if err := writeState(m.sizePath(), []byte(m.sizeText(judged)), false); err != nil {
					return agent.ToolResult{}, err
				}
			}
		}
		result, err := send.Call(ctx, raw)
		if err == nil && !result.IsError && !result.NotRun {
			err = errors.Join(writeState(m.beginPath(ownFile), []byte("work"), false),
				writeState(m.beginPath("study.why"), []byte("Task "+open.Task+" showed it: "+open.Shown), false))
		}
		return result, err
	}}
}
