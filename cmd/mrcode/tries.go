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
	return orchestraTool(tryTool, "Once every check has passed, try to show that the finished work is still wrong.\n- mistake: the one way it could be wrong, in plain words the owner reads.\n- requirement: the one this try goes against, such as R2, or an advisor's test to run again, such as A1. Each needs one that held.\n- objection: only for an advisor's test that is itself wrong or cannot run: why. The advisor who wrote it answers.\n- command: not for an advisor's test, which runs as they wrote it. It looks for that mistake and exits with an error when it is there, or when the work is not there at all. Leave the project's files as they are: try in a copy under the temp folder. Never a task's own check: that one passed already.\n- The same mistake tried again replaces the earlier try.", []string{"mistake", "requirement"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		refuse := func(why string) (agent.ToolResult, error) { return agent.ToolResult{Content: why, IsError: true}, nil }
		var args struct{ Mistake, Requirement, Command, Objection string }
		err := json.Unmarshal(raw, &args)
		plan := m.readSpec()
		point, theirs := m.advisorTest(plan.ID, args.Requirement)
		if err != nil || !theirs && (strings.TrimSpace(args.Mistake) == "" || strings.TrimSpace(args.Command) == "") {
			return refuse("Send the mistake to look for and the command that finds it.")
		}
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
		if theirs && len(left) == 0 {
			if strings.TrimSpace(args.Objection) != "" {
				return m.objectTo(ctx, plan, point, args.Objection)
			}
			if point.Test == "" {
				return refuse(point.Author + " wrote no test for " + point.ID + ". Send it again with an objection that says so, and they write one.")
			}
			return m.runTry(ctx, plan, breakTry{What: point.Text, For: point.ID}, point.Test, nil)
		}
		if strings.TrimSpace(args.Command) == "" {
			return refuse(putBack)
		}
		against, refused := "", ""
		if !theirs {
			against, refused = m.triedFor(plan, args.Requirement, args.Command)
		}
		if refused != "" {
			return refuse(refused)
		}
		return m.runTry(ctx, plan, breakTry{What: strings.Join(strings.Fields(m.project.Hide(args.Mistake)), " "), For: against}, args.Command, left)
	})
}

// runTry runs one try and records what it showed. left names the files an
// earlier try left changed: then this run only puts them back.
func (m *model) runTry(ctx context.Context, plan spec.Spec, try breakTry, command string, left []string) (agent.ToolResult, error) {
	refuse := func(why string) (agent.ToolResult, error) { return agent.ToolResult{Content: why, IsError: true}, nil }
	if m.headless && m.decide("Run command", "Working directory: "+m.root+"\nCommand: "+command) != "allow" {
		return refuse("Nobody is here to allow this command, so nothing was tried.")
	}
	before, err := m.project.FileSums(ctx)
	if err != nil {
		return agent.ToolResult{}, err
	}
	try.Command, try.Workspace = m.project.Hide(command), m.project.Workspace(ctx)
	result, runErr := m.project.RunCommand(tools.ProofCommand(ctx), command, 0)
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
	if try.Held && m.looksAtNothing(ctx, command) {
		return refuse("Nothing was tried: this command also passes in an empty folder, so it cannot tell a right work from a wrong one. Make it read or run the finished work, and fail when that is not there.")
	}
	tries := append(slices.DeleteFunc(m.readTries(plan.ID), func(t breakTry) bool {
		return t.What == try.What && (t.For == try.For || !advisorID.MatchString(try.For))
	}), try)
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
	points := m.advisorPoints(planID)
	for _, try := range m.readTries(planID) {
		i := slices.IndexFunc(points, func(p advisorPoint) bool { return p.ID == try.For })
		switch {
		case try.Workspace != now:
		case advisorID.MatchString(try.For) && (i < 0 || !m.ranAs(try, points[i])):
			// Dropped, or its test has been rewritten since.
		case try.Held:
			made++
			held[try.For] = true
			if i >= 0 {
				for _, id := range requirementIn.FindAllString(points[i].Text, -1) {
					held[id] = true
				}
			}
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
	var left []string
	for _, point := range points {
		if !held[point.ID] {
			left = append(left, point.ID+" ("+point.Text+")")
		}
	}
	if len(left) > 0 {
		return "the advisors' tests have not all held: " + strings.Join(left, "; ")
	}
	return ""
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
	points := m.advisorPoints(plan.ID)
	for _, try := range m.readTries(plan.ID) {
		i := slices.IndexFunc(points, func(p advisorPoint) bool { return p.ID == try.For })
		if try.Workspace != now || advisorID.MatchString(try.For) && (i < 0 || !m.ranAs(try, points[i])) {
			continue
		}
		said := "held: "
		if !try.Held {
			said = "broke: "
		}
		if i >= 0 {
			for _, id := range requirementIn.FindAllString(try.What, -1) {
				tried[id] = append(tried[id], said+try.For+", an advisor's test")
			}
			said = strings.TrimSuffix(said, ": ")
			tried[try.For] = append(tried[try.For], said)
			continue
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
	for _, point := range points {
		line(point.ID, point.Text, nil)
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
	for _, point := range m.advisorPoints(plan.ID) {
		ids = append(ids, point.ID)
	}
	if len(ids) == 0 || len(m.requirements()) == 0 && !slices.Contains(ids, against) {
		return "", ""
	}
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
