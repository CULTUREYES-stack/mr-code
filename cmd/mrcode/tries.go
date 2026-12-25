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

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// Passing checks prove what they look for. Before a plan is called proven the
// model tries to break the finished work, and each try is run and recorded by
// Mr. Code, never told by the model.

const tryTool = "try_to_break"

// putBack is how the work goes on after a try left files behind. Main puts
// them back: Mr. Code cannot tell a leftover from what the owner just saved.
const putBack = "The proof is of the files as they were, permissions included. Put them back first: send try_to_break with only the command that does, such as rm for a file the try made. That run is no try; the tries go on after it."

// errNotLookedAt keeps a plan open after its checks passed.
var errNotLookedAt = errors.New("every check passed, but the plan stays open")

type breakTry struct {
	What, Command, Workspace string
	// For is the requirement the try goes against.
	For  string `json:",omitempty"`
	Held bool
}

func (m *model) triesPath(planID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "tries.json")
}

func (m *model) readTries(planID string) []breakTry {
	var tries []breakTry
	if data, err := os.ReadFile(m.triesPath(planID)); err == nil && json.Unmarshal(data, &tries) != nil {
		logEvent("plan", "the tries to break it cannot be read", nil)
	}
	return tries
}

func (m *model) tryToBreakTool() agent.Tool {
	return orchestraTool(tryTool, "Once every check has passed, try to show that the finished work is still wrong.\n- mistake: the one way it could be wrong, in plain words the owner reads.\n- requirement: the one this try goes against, such as R2, or the advisors' open point it answers, such as A1. Each needs a try of its own that held.\n- command: looks for that mistake and exits with an error when it is there, or when the work is not there at all. Leave the project's files as they are: try in a copy under the temp folder. Never a task's own check: that one passed already.\n- The same mistake tried again replaces the earlier try.", []string{"mistake", "requirement", "command"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		refuse := func(why string) (agent.ToolResult, error) { return agent.ToolResult{Content: why, IsError: true}, nil }
		var args struct{ Mistake, Requirement, Command string }
		if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.Mistake) == "" || strings.TrimSpace(args.Command) == "" {
			return refuse("Send the mistake to look for and the command that finds it.")
		}
		plan := m.readSpec()
		board, err := m.evaluateSpec(ctx, plan)
		if err != nil {
			return agent.ToolResult{}, err
		}
		var left []string // what an earlier try left changed
		// A task opens again when a try took its file away; what counts is
		// that every check had passed together before.
		if pass, _ := m.readPass(plan.ID); board.Pending && pass.Final != nil {
			if left, err = m.stillOutside(ctx, plan.ID, nil); err != nil {
				return agent.ToolResult{}, err
			}
		}
		if len(plan.Tasks) == 0 || board.Pending && len(left) == 0 {
			return refuse("Every check passes first; then try to break the whole.")
		}
		against, refused := m.triedFor(plan, args.Requirement, args.Command)
		if refused != "" {
			return refuse(refused)
		}
		if m.headless && m.decide("Run command", "Working directory: "+m.root+"\nCommand: "+args.Command) != "allow" {
			return refuse("Nobody is here to allow this command, so nothing was tried.")
		}
		before, err := m.project.FileSums(ctx)
		if err != nil {
			return agent.ToolResult{}, err
		}
		try := breakTry{What: strings.Join(strings.Fields(m.project.Hide(args.Mistake)), " "), Command: m.project.Hide(args.Command), Workspace: m.project.Workspace(ctx), For: against}
		result, runErr := m.project.RunCommand(tools.ProofCommand(ctx), args.Command, 0)
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if runErr != nil {
			result.Content += "\n" + runErr.Error()
		}
		result.Content = m.project.Hide(result.Content)
		if after, err := m.project.FileSums(ctx); err != nil {
			return agent.ToolResult{}, err
		} else if changed := tools.ChangedFiles(before, after); len(changed) > 0 {
			if err := m.noteOutside(m.outsidePath(plan.ID), before, changed); err != nil {
				return agent.ToolResult{}, err
			}
			if len(left) == 0 {
				result.Content += "\nThis try changed files of the project: " + strings.Join(wholeFolders(changed, before, after), ", ") + ". " + putBack
			}
		}
		if len(left) > 0 {
			if left, err = m.stillOutside(ctx, plan.ID, nil); err != nil {
				return agent.ToolResult{}, err
			}
			if len(left) > 0 {
				return refuse(result.Content + "\nNothing was tried. Not as they were when every check passed: " + strings.Join(left, ", ") + ". " + putBack)
			}
			result.Content += "\nThe files are as they were when every check passed. This run put them back and is no try: go on with the tries."
			return result, nil
		}
		run := result.Execution
		ran := run != nil && run.ExitCode != nil && (run.Status == "passed" || run.Status == "failed") && *run.ExitCode >= 0 && *run.ExitCode != 126 && *run.ExitCode != 127
		if !ran {
			result.IsError = true
			result.Content += "\nThis command did not run to its end, so nothing was tried."
			return result, nil
		}
		try.Held = run.Status == "passed"
		if try.Held && m.looksAtNothing(ctx, args.Command) {
			return refuse("Nothing was tried: this command also passes in an empty folder, so it cannot tell a right work from a wrong one. Make it read or run the finished work, and fail when that is not there.")
		}
		tries := append(slices.DeleteFunc(m.readTries(plan.ID), func(t breakTry) bool { return t.What == try.What }), try)
		data, err := json.Marshal(tries)
		if err != nil {
			return agent.ToolResult{}, err
		}
		if err := writeState(m.triesPath(plan.ID), data, false); err != nil {
			return agent.ToolResult{}, err
		}
		said := "It held."
		if !try.Held {
			said = "It broke."
		}
		m.say("Tried to break it: " + try.What + " " + said)
		result.Content += "\n" + said
		return result, nil
	})
}

// elsewhere names what a command can look at from any folder: an address, or a
// path that is not under the current one.
var elsewhere = regexp.MustCompile(`://|localhost|127\.0\.0\.1|\[::1\]|(^|[\s"'=(])(~|\$HOME|\$PWD|[A-Za-z]:\\)`)

// looksAtNothing reports a passing try that passes in an empty folder too.
func (m *model) looksAtNothing(ctx context.Context, command string) bool {
	if elsewhere.MatchString(command) || strings.Contains(command, m.root) {
		return false
	}
	empty, err := os.MkdirTemp("", "mrcode-empty-")
	if err != nil {
		return false
	}
	defer os.RemoveAll(empty)
	result, _ := m.project.RunInCopy(ctx, empty, command)
	return result.Execution != nil && result.Execution.Status == "passed"
}

// triesGap says what the tries to break the finished work still lack.
func (m *model) triesGap(ctx context.Context, planID string) string {
	if !m.mustTry || m.project == nil {
		return ""
	}
	now, made, held := m.project.Workspace(ctx), 0, map[string]bool{}
	var broke []string
	for _, try := range m.readTries(planID) {
		switch {
		case try.Workspace != now:
		case try.Held:
			made++
			held[try.For] = true
		default:
			broke = append(broke, try.What)
		}
	}
	switch {
	case len(broke) > 0:
		return "a try to break it did: " + strings.Join(broke, "; ")
	case made == 0:
		return "nobody has tried to break it"
	}
	if left := slices.DeleteFunc(m.requirements(), func(id string) bool { return held[id] }); len(left) > 0 {
		return "nobody has tried to break " + strings.Join(left, ", ")
	}
	ids, points := m.advisorPoints(planID)
	if left := slices.DeleteFunc(ids, func(id string) bool { return held[id] }); len(left) > 0 {
		for i, id := range left {
			left[i] = id + " (" + points[id] + ")"
		}
		return "what the advisors left open has no proof yet: " + strings.Join(left, "; ")
	}
	return ""
}

// openLine is one thing an advisor found missing, wrong or untested. The first
// line of an answer has the advisor's name before it.
var openLine = regexp.MustCompile(`(?im)^(?:\S+: )?[\s>*_#\d.)-]*OPEN:[\s*_]*(\S.*)$`)

func openPoints(review string) (points []string) {
	for _, found := range openLine.FindAllStringSubmatch(review, -1) {
		points = append(points, strings.TrimSpace(found[1]))
	}
	return points
}

// advisorPoints are what the advisors left open on the finished work, by id.
func (m *model) advisorPoints(planID string) (ids []string, points map[string]string) {
	review, _ := os.ReadFile(filepath.Join(m.stateDir, "jobs", planID, "review"))
	points = map[string]string{}
	for i, point := range openPoints(string(review)) {
		id := fmt.Sprintf("A%d", i+1)
		ids, points[id] = append(ids, id), point
	}
	return ids, points
}

// requirements are the ids of what the open plan has to make true.
func (m *model) requirements() []string {
	text, _, _, _ := m.openPlan()
	var ids []string
	for _, r := range spec.ReadBlueprint(text).Requirements {
		ids = append(ids, r.ID)
	}
	return ids
}

// requirementLines say, for each requirement, what shows it is true on the
// files as they are now, and what is still missing.
func (m *model) requirementLines(ctx context.Context, plan spec.Spec) string {
	text, _, _, _ := m.openPlan()
	now, tried := m.project.Workspace(ctx), map[string][]string{}
	for _, try := range m.readTries(plan.ID) {
		if try.Workspace != now {
			continue
		}
		said := "held: "
		if !try.Held {
			said = "broke: "
		}
		tried[try.For] = append(tried[try.For], said+try.What)
	}
	var out strings.Builder
	line := func(id, what string, shown []string) {
		if len(tried[id]) == 0 {
			shown = append(shown, "not tried yet")
		}
		fmt.Fprintf(&out, "%s %s · %s\n", id, what, strings.Join(append(shown, tried[id]...), " · "))
	}
	for _, r := range spec.ReadBlueprint(text).Requirements {
		var shown []string
		for _, task := range plan.Tasks {
			switch {
			case !slices.Contains(task.Serves, r.ID):
			case task.Unproved:
				shown = append(shown, "task "+task.ID+": you judge")
			case m.failedWithoutWork(plan.ID, task):
				shown = append(shown, "task "+task.ID+"'s check passed")
			default:
				shown = append(shown, "task "+task.ID+"'s check passed, never seen to fail without the work")
			}
		}
		line(r.ID, r.Text, shown)
	}
	ids, points := m.advisorPoints(plan.ID)
	for _, id := range ids {
		line(id, points[id], nil)
	}
	return out.String()
}

// failedWithoutWork reports a check seen to fail while its task's work was not
// there: before it was built, or in a copy with it taken away.
func (m *model) failedWithoutWork(planID string, task spec.Task) bool {
	runs, _ := m.taskReceipts(planID, task.ID)
	if slices.ContainsFunc(runs, func(run provider.Execution) bool {
		return strings.TrimSpace(run.Command) == strings.TrimSpace(task.Check) && (run.Status == "failed" || run.Status == unprovenStatus)
	}) {
		return true
	}
	var last withoutWork
	data, err := os.ReadFile(m.withoutWorkPath(planID, task.ID))
	return err == nil && json.Unmarshal(data, &last) == nil && last.Check == task.Check && !last.Passes
}

// triedFor says which requirement a try goes against, or why it is no try.
func (m *model) triedFor(plan spec.Spec, named, command string) (against, refused string) {
	same := func(a, b string) bool {
		return strings.Join(strings.Fields(a), " ") == strings.Join(strings.Fields(b), " ")
	}
	for _, task := range plan.Tasks {
		if same(task.Check, command) {
			return "", "That is task " + task.ID + "'s own check, and it passed already. A try looks for what no check covers."
		}
	}
	against = strings.ToUpper(strings.TrimSpace(named))
	ids := m.requirements()
	points, _ := m.advisorPoints(plan.ID)
	if len(ids) == 0 && !slices.Contains(points, against) {
		return "", ""
	}
	ids = append(ids, points...)
	if against == "" && len(ids) == 1 {
		against = ids[0]
	}
	if !slices.Contains(ids, against) {
		return "", "Name the requirement this try goes against: " + strings.Join(ids, ", ") + "."
	}
	for _, try := range m.readTries(plan.ID) {
		if try.For != against && same(try.Command, m.project.Hide(command)) {
			return "", "The same command was tried for " + try.For + ". What could still be wrong with " + against + " needs a try of its own."
		}
	}
	return against, ""
}

// goesOnWith is how the owner goes on with a plan that stays open.
func (m *model) goesOnWith() string {
	if m.headless {
		return "running it again with -c"
	}
	return "/work"
}

// notLookedAt says why a plan whose checks all pass is not proven yet: the
// advisors the owner set have not read it, or nobody tried to break it.
func (m *model) notLookedAt(ctx context.Context, planID string) string {
	again := m.goesOnWith()
	dir := filepath.Join(m.stateDir, "jobs", planID)
	if review, _ := os.ReadFile(filepath.Join(dir, "review")); len(review) == 0 && len(m.judgeModels) > 0 {
		if unread, _ := os.ReadFile(filepath.Join(dir, "unread")); len(unread) > 0 {
			return fmt.Sprintf("no advisor could read the finished work: %s. %s asks them again; /team changes or removes one", strings.ReplaceAll(string(unread), "\n", "; "), again)
		}
	}
	if gap := m.triesGap(ctx, planID); gap != "" {
		return gap + ". " + again + " goes on from there"
	}
	return ""
}
