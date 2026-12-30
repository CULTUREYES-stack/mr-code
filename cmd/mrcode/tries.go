package main

import (
	"cmp"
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
const putBack = "The proof is of the files as they were, permissions included.\nSend try_to_break with only the command that puts them back. That run is no try."

// errNotLookedAt keeps a plan open after its checks passed.
var errNotLookedAt = errors.New("every check passed, but the plan stays open")

type breakTry struct {
	What, Command, Workspace string
	// For is the requirement the try goes against.
	For  string `json:",omitempty"`
	Held bool
	// Cut says a key was taken out of Command: it cannot be run again.
	Cut bool `json:",omitempty"`
	// Before is what an advisor's test that held says of the files as they
	// were before the work: "failed", "passed", or "" when not compared.
	Before string `json:",omitempty"`
	// Instead is the command that broke on these files before this one took
	// its place.
	Instead string `json:",omitempty"`
	// replaces says Main named this try as the corrected one.
	replaces bool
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
	return orchestraTool(tryTool, "Run the whole finished work once, and see everything that breaks.\n- command: one script that goes through all of it from start to end, as people use it and as it can go wrong. It goes on past a failure, names what broke, and fails at the end if anything did. It fails when the work is not there, leaves the project's files as they are, and is no task's own check.\n- mistake: what it goes through and would catch, in one line.\n- replaces: when an earlier try broke because its own script was wrong, the mistake it went by, as recorded; command is the corrected script. It holds: the earlier one is settled.\n- points: the advisors' tests to run in the same go, such as A1, A3, as they wrote them.\n- requirement: one advisor's point to settle by itself, such as A1, with one of: command, yours in its place; objection, why their test is wrong, and that advisor answers; leave, why it needs no test. The owner sees it; one that broke is theirs to leave.", []string{"command?", "mistake?", "replaces?", "points?", "requirement?", "objection?", "leave?"}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		refuse := func(why string) (agent.ToolResult, error) { return agent.ToolResult{Content: why, IsError: true}, nil }
		var args struct{ Mistake, Requirement, Command, Replaces, Points, Objection, Leave string }
		err := json.Unmarshal(raw, &args)
		plan := m.readSpec()
		several := advisorIDs.FindAllString(strings.ToUpper(args.Points), -1)
		if ids := advisorIDs.FindAllString(strings.ToUpper(args.Requirement), -1); len(ids) > 1 {
			several, args.Requirement = append(several, ids...), ""
		}
		if len(several) > 0 && strings.TrimSpace(args.Command) == "" {
			return m.runPoints(ctx, plan, several)
		}
		if strings.TrimSpace(args.Replaces) != "" {
			earlier, why := m.brokenTry(plan.ID, m.project.Workspace(ctx), args.Replaces)
			if why != "" {
				return refuse(why)
			}
			args.Mistake = earlier
		}
		var point advisorPoint
		var theirs bool
		if advisorID.MatchString(strings.ToUpper(strings.TrimSpace(args.Requirement))) {
			point, theirs = m.advisorTest(plan.ID, m.project.Workspace(ctx), args.Requirement)
		}
		if err == nil && !theirs && advisorID.MatchString(strings.ToUpper(strings.TrimSpace(args.Requirement))) {
			known := "the advisors left no test on these files"
			var ids []string
			for _, p := range m.advisorPoints(plan.ID, m.project.Workspace(ctx)) {
				ids = append(ids, p.ID)
			}
			if len(ids) > 0 {
				known = "the advisors' points on these files: " + strings.Join(ids, ", ")
			}
			return refuse(args.Requirement + " has no test to run; " + known + ".")
		}
		if err != nil || !theirs && (strings.TrimSpace(args.Mistake) == "" || strings.TrimSpace(args.Command) == "") {
			missing := []string{}
			for _, part := range [][2]string{{"mistake", args.Mistake}, {"command", args.Command}} {
				if err != nil || strings.TrimSpace(part[1]) == "" {
					missing = append(missing, part[0])
				}
			}
			return refuse("Not run. Missing: " + strings.Join(missing, " and ") + ".")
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
			if board.FinalDue {
				m.mending = true
				return refuse("Files changed since the final proof, so it runs again now. Then try to break the whole.")
			}
			return refuse("Every check passes first; then try to break the whole.")
		}
		if theirs && len(left) == 0 {
			switch {
			case strings.TrimSpace(args.Leave) != "":
				return m.leavePoint(ctx, plan, point, args.Leave)
			case strings.TrimSpace(args.Objection) != "":
				return m.objectTo(ctx, plan, point, args.Objection)
			}
			return m.runPoint(ctx, plan, point, strings.TrimSpace(args.Command))
		}
		if strings.TrimSpace(args.Command) == "" {
			return refuse(putBack)
		}
		against := args.Requirement
		now := m.project.Workspace(ctx)
		result, err := m.runTry(ctx, plan, breakTry{What: strings.Join(strings.Fields(m.project.Hide(args.Mistake)), " "), For: against, replaces: strings.TrimSpace(args.Replaces) != ""}, args.Command, left)
		if err != nil || len(several) == 0 || len(left) > 0 {
			return result, err
		}
		if m.project.Workspace(ctx) != now {
			result.Content += "\n" + strings.Join(several, ", ") + " did not run."
			return result, nil
		}
		theirTests, err := m.runPoints(ctx, plan, several)
		theirTests.Content, theirTests.IsError = result.Content+"\n\n"+theirTests.Content, result.IsError || theirTests.IsError
		return theirTests, err
	})
}

// advisorIDs finds the advisors' points a try names.
var advisorIDs = regexp.MustCompile(`\bA\d+\b`)

// runPoints runs the advisors' tests Main names, one after another.
func (m *model) runPoints(ctx context.Context, plan spec.Spec, ids []string) (agent.ToolResult, error) {
	var out []string
	now, bad := m.project.Workspace(ctx), false
	for _, id := range ids {
		raw, _ := json.Marshal(map[string]string{"requirement": id})
		result, err := m.tryToBreakTool().Call(ctx, raw)
		if err != nil {
			return result, err
		}
		if out, bad = append(out, result.Content), bad || result.IsError; m.project.Workspace(ctx) != now {
			break
		}
	}
	return agent.ToolResult{Content: strings.Join(out, "\n\n"), IsError: bad}, nil
}

// runTry runs one try and records what it showed. left names the files an
// earlier try left changed: then this run only puts them back.
func (m *model) runTry(ctx context.Context, plan spec.Spec, try breakTry, command string, left []string) (agent.ToolResult, error) {
	result, _, err := m.tryCommand(ctx, plan, try, command, left)
	return result, err
}

// nobodyAllows reports a command that needs the owner's yes in a run nobody
// watches.
func (m *model) nobodyAllows(command string) bool {
	return m.headless && m.decide("Run command", "Working directory: "+m.root+"\nCommand: "+command) != "allow"
}

func (m *model) tryCommand(ctx context.Context, plan spec.Spec, try breakTry, command string, left []string) (agent.ToolResult, string, error) {
	refuse := func(why string) (agent.ToolResult, string, error) {
		return agent.ToolResult{Content: why, IsError: true}, "", nil
	}
	unfit := func(why, told string) (agent.ToolResult, string, error) {
		return agent.ToolResult{Content: told, IsError: true}, why, nil
	}
	if m.nobodyAllows(command) {
		return refuse("Nobody is here to allow this command, so nothing was tried.")
	}
	before, err := m.project.FileSums(ctx)
	if err != nil {
		return agent.ToolResult{}, "", err
	}
	try.Command, try.Workspace = m.project.Hide(command), m.project.Workspace(ctx)
	try.Cut = try.Command != command
	if try.Workspace == "" {
		return refuse("The current files could not be identified. No try was run.")
	}
	if len(left) == 0 {
		id, why := m.triedFor(plan, try, command)
		if why != "" {
			return unfit(why, why)
		}
		try.For = id
		if why := m.project.Unreadable(ctx, command); why != "" {
			why = "the shell cannot read it: " + m.project.Hide(tail(why, 400))
			return unfit(why, "Nothing was run: "+why)
		}
	}
	result, runErr := m.project.RunCommand(tools.ProofCommand(ctx), command, 0)
	if ctx.Err() != nil {
		return result, "", ctx.Err()
	}
	if runErr != nil {
		result.Content += "\n" + runErr.Error()
	}
	result.Content = m.project.Hide(result.Content)
	if after, err := m.project.FileSums(ctx); err != nil {
		return agent.ToolResult{}, "", err
	} else if changed := tools.ChangedFiles(before, after); len(changed) > 0 {
		if err := m.noteOutside(m.outsidePath(plan.ID), before, changed); err != nil {
			return agent.ToolResult{}, "", err
		}
		if len(left) == 0 {
			result.Content += "\nThis try changed files of the project: " + strings.Join(wholeFolders(changed, before, after), ", ") + ". " + putBack
		}
	}
	if len(left) > 0 {
		if left, err = m.stillOutside(ctx, plan.ID, nil); err != nil {
			return agent.ToolResult{}, "", err
		}
		if len(left) > 0 {
			return refuse(result.Content + "\nNothing was tried. Not as they were when every check passed: " + strings.Join(left, ", ") + ". " + putBack)
		}
		result.Content += "\nThe files are as they were when every check passed. This run put them back and is no try: go on with the tries."
		return result, "", nil
	}
	run := result.Execution
	if !completedCheck(run) {
		result.IsError = true
		why := "it did not run to its end: " + tail(strings.TrimSpace(result.Content), 400)
		result.Content += "\nThis command did not run to its end, so nothing was tried."
		return result, why, nil
	}
	try.Held = run.Status == "passed"
	if try.Held && m.looksAtNothing(ctx, command) {
		return unfit("it also passes in an empty folder", "Nothing was tried: this command also passes in an empty folder, so it cannot tell a right work from a wrong one. Make it read or run the finished work, and fail when that is not there.")
	}
	if try.Held && advisorID.MatchString(try.For) {
		if try.Before = m.beforeTheWork(ctx, plan, command); ctx.Err() != nil {
			return result, "", ctx.Err()
		}
	}
	for _, earlier := range m.readTries(plan.ID) {
		if earlier.What == try.What && earlier.For == try.For {
			if try.Instead = earlier.Instead; !earlier.Held {
				try.Instead = earlier.Command
			}
		}
	}
	if try.Instead == try.Command {
		try.Instead = "" // the one that broke holds now
	}
	if err := m.recordTry(plan.ID, try); err != nil {
		return agent.ToolResult{}, "", err
	}
	said := "It " + try.verdict() + "."
	if try.Held && try.Instead != "" {
		m.say("Tried to break it: " + try.What + " " + said)
		result.Content += "\n" + said + " When the first one found a fault of the work, repair the work. When it was wrong itself, the closing report says so."
		return result, "", nil
	}
	if tell := "Tried to break it: " + try.What + " " + said; try.Held {
		m.step(tell)
	} else {
		m.say(tell)
	}
	result.Content += "\n" + said
	return result, "", nil
}

// tryAgain runs the tries Main made earlier on the files as they are now: a repair is
// judged by what the work does, and no try is made anew for it.
func (m *model) tryAgain(ctx context.Context, plan spec.Spec) string {
	if m.project == nil || !m.mustTry {
		return ""
	}
	now, tries := m.project.Workspace(ctx), m.readTries(plan.ID)
	points := m.advisorPoints(plan.ID, now)
	var out strings.Builder
	for i, try := range tries {
		same := func(t breakTry) bool { return t.What == try.What && t.For == try.For }
		if theirs := func(p advisorPoint) bool { return try.of(p) && p.Decided == "" }; advisorID.MatchString(try.For) && !slices.ContainsFunc(points, theirs) {
			continue
		}
		if try.Cut || try.Workspace == now || slices.ContainsFunc(tries[i+1:], same) || slices.ContainsFunc(tries, func(t breakTry) bool { return same(t) && t.Workspace == now }) {
			continue
		}
		result, _, err := m.tryCommand(ctx, plan, breakTry{What: try.What, For: try.For}, try.Command, nil)
		if ctx.Err() != nil {
			return ""
		}
		if err != nil || !slices.ContainsFunc(m.readTries(plan.ID), func(t breakTry) bool { return same(t) && t.Workspace == now }) {
			continue // it no longer serves: Main makes another
		}
		fmt.Fprintf(&out, "\n- %s: %s\n  %s", cmp.Or(try.For, "the whole work"), try.What, strings.ReplaceAll(m.shorten(strings.TrimSpace(result.Content), 1<<10), "\n", "\n  "))
		if m.project.Workspace(ctx) != now {
			break
		}
	}
	return out.String()
}

func (t breakTry) verdict() string {
	switch {
	case !t.Held:
		return "broke"
	case t.Instead != "":
		return "held with another command; this one broke before: " + cutWords(firstLineOf(t.Instead))
	case t.Before == "failed":
		return "held, and it fails on the files as they were before the work"
	case t.Before == "passed":
		return "held, but it passes on the files before the work too, so it shows only that this still works"
	}
	return "held"
}

// brokenTry finds the try of the whole work that broke on these files, by its
// words or the start of them.
func (m *model) brokenTry(planID, now, words string) (what, refused string) {
	words = strings.ToLower(strings.Join(strings.Fields(m.project.Hide(words)), " "))
	var all, found []string
	for _, try := range m.readTries(planID) {
		if try.Held || try.Workspace != now || try.For != "" {
			continue
		}
		all = append(all, try.What)
		if strings.EqualFold(try.What, words) {
			return try.What, ""
		}
		if strings.HasPrefix(strings.ToLower(try.What), words) {
			found = append(found, try.What)
		}
	}
	if len(found) == 1 {
		return found[0], ""
	}
	return "", "Not run: replaces names one try that broke on these files. They are:\n- " + cmp.Or(strings.Join(all, "\n- "), "none")
}

// forgetTries drops what was tried for a point whose test its author replaced.
func (m *model) forgetTries(planID string, point advisorPoint) error {
	data, err := json.Marshal(slices.DeleteFunc(m.readTries(planID), func(t breakTry) bool { return t.of(point) }))
	if err != nil {
		return err
	}
	return writeState(m.triesPath(planID), data, false)
}

func (m *model) recordTry(planID string, try breakTry) error {
	data, err := json.Marshal(append(slices.DeleteFunc(m.readTries(planID), func(t breakTry) bool {
		return t.What == try.What && t.For == try.For && t.Workspace == try.Workspace
	}), try))
	if err != nil {
		return err
	}
	return writeState(m.triesPath(planID), data, false)
}

// beforeTheWork runs a test that held in a copy with every task's files as
// they were when it opened. "" says it could not be compared.
func (m *model) beforeTheWork(ctx context.Context, plan spec.Spec, command string) string {
	if elsewhere.MatchString(command) || strings.Contains(command, m.root) {
		return ""
	}
	var all []string
	for _, task := range plan.Tasks {
		all = append(all, task.ID)
	}
	work, kept := m.startingFiles(ctx, plan, all)
	if !kept {
		return ""
	}
	if len(work) == 0 {
		return ""
	}
	dir, done, err := m.project.Copy(ctx)
	if err != nil {
		return ""
	}
	defer done()
	for name, was := range work {
		if m.project.PutBack(ctx, dir, was.kept, []string{name}) != nil {
			return ""
		}
	}
	result, _ := m.project.RunInCopy(tools.NetworkClosed(ctx), dir, command)
	if ctx.Err() != nil || !completedCheck(result.Execution) {
		return ""
	}
	return result.Execution.Status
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
	result, _ := m.project.RunInCopy(tools.NetworkClosed(ctx), empty, command)
	return result.Execution != nil && result.Execution.Status == "passed"
}

// An absent, interrupted or unlaunchable command is not a negative result.
func completedCheck(run *provider.Execution) bool {
	if run == nil || run.ExitCode == nil {
		return false
	}
	code := *run.ExitCode
	return run.Status == "passed" && code == 0 || run.Status == "failed" && code > 0 && code != 126 && code != 127
}

// mustHold is what the finished work is tried for: the requirements, and in a
// fix what has to stay as it is.
func mustHold(text string) []spec.Requirement {
	b := spec.ReadBlueprint(text)
	needed := b.Requirements
	if b.IsFix() {
		for i, stays := range b.Stays {
			needed = append(needed, spec.Requirement{ID: fmt.Sprintf("Stays %d", i+1), Text: stays})
		}
	}
	return needed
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

// Read the same evidence once for the board, the closing report and the stop decision.
func (m *model) reviewEvidence(plan spec.Spec, now string) (gap, details string) {
	text, _, _, _ := m.openPlan()
	tried, held := map[string][]string{}, map[string]bool{}
	var broke, missing, open []string
	points := m.advisorPoints(plan.ID, now)
	needed := mustHold(text)
	for _, try := range m.readTries(plan.ID) {
		if try.Workspace != now || now == "" {
			continue
		}
		if try.For == "" { // the whole work was run
			for _, r := range needed {
				tried[r.ID] = append(tried[r.ID], "the whole run "+try.verdict())
				held[r.ID] = held[r.ID] || try.Held
			}
		}
		i := slices.IndexFunc(points, func(p advisorPoint) bool { return p.ID == try.For })
		if advisorID.MatchString(try.For) && (i < 0 || !try.of(points[i]) || points[i].Decided != "") {
			continue
		}
		verdict := try.verdict()
		if !try.Held {
			broke = append(broke, try.What)
		} else {
			held[try.For] = true
		}
		if i >= 0 {
			for _, id := range requirementIn.FindAllString(points[i].Text, -1) {
				tried[id] = append(tried[id], verdict+": "+try.For+", an advisor's test")
				if try.Held {
					held[id] = true
				}
			}
			tried[try.For] = append(tried[try.For], verdict)
		} else {
			tried[try.For] = append(tried[try.For], verdict+": "+try.What)
		}
		for _, point := range points {
			if point.ID != try.For && !held[point.ID] && m.settles(try, point) && !m.brokeLast(plan.ID, point) {
				held[point.ID] = true
				tried[point.ID] = append(tried[point.ID], verdict)
			}
		}
	}
	var out strings.Builder
	line := func(id, what string, shown []string) {
		if len(tried[id]) == 0 {
			shown = append(shown, "not tried yet")
		}
		fmt.Fprintf(&out, "%s %s · %s\n", id, what, strings.Join(append(shown, tried[id]...), " · "))
	}
	if len(tried[""]) > 0 {
		fmt.Fprintf(&out, "The whole work · %s\n", strings.Join(tried[""], " · "))
	}
	for _, r := range needed {
		if !held[r.ID] {
			missing = append(missing, r.ID)
		}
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
		if point.Decided != "" {
			fmt.Fprintf(&out, "%s %s · %s\n", point.ID, point.Text, point.Decided)
			continue
		}
		var state []string
		if len(tried[point.ID]) == 0 && point.Unfit != "" {
			state = []string{"their test cannot be used: " + point.Unfit}
		}
		line(point.ID, point.Text, state)
		if !held[point.ID] {
			open = append(open, point.ID+" ("+strings.Join(append([]string{point.Text}, state...), "; ")+")")
		}
	}
	details = out.String()
	for _, task := range plan.Tasks {
		if !redFirstApplies(task) {
			continue
		}
		var start filesAtStart
		data, err := os.ReadFile(m.filesAtStartPath(plan.ID, task.ID))
		if errors.Is(err, os.ErrNotExist) {
			continue
		} // older plans predate start records
		if err != nil || json.Unmarshal(data, &start) != nil || start.Late || start.Kept == "" {
			return "task " + task.ID + ": its command passed but its baseline is unavailable; keep the plan open for an independent comparison", details
		}
	}
	if len(m.judgeModels) > 0 {
		if review, _ := os.ReadFile(m.reviewPath(plan.ID, now)); len(review) == 0 {
			if unread, _ := os.ReadFile(filepath.Join(m.stateDir, "jobs", plan.ID, "unread")); len(unread) > 0 {
				return fmt.Sprintf("not every advisor read the finished work: %s. %s asks them again; /team changes or removes one", strings.ReplaceAll(string(unread), "\n", "; "), m.goesOnWith()), details
			}
			return "the advisors have not reviewed these files; " + m.goesOnWith() + " asks them", details
		}
	}
	if !m.mustTry {
		return "", details
	}
	switch {
	case len(broke) > 0:
		gap = "a try to break it did: " + strings.Join(broke, "; ")
	case len(open) > 0:
		gap = "what the advisors left open is not settled: " + strings.Join(open, "; ")
	case len(held) == 0:
		gap = "nobody has tried to break it"
	case len(missing) > 0:
		gap = "nobody has tried to break " + strings.Join(missing, ", ")
	}
	if gap != "" {
		gap += ". " + m.goesOnWith() + " goes on from there"
	}
	return gap, details
}

// failedWithoutWork is whether this task's check was seen to fail in a copy
// without its work. Later tasks change other files; what was seen stays seen.
func (m *model) failedWithoutWork(planID string, task spec.Task) bool {
	var last withoutWork
	data, err := os.ReadFile(m.withoutWorkPath(planID, task.ID))
	return err == nil && json.Unmarshal(data, &last) == nil && len(last.Joined) == 0 && last.Baseline != "" && last.Check == task.Check && last.ExitCode != nil && *last.ExitCode > 0 && !last.Passes
}

// triedFor says what a try goes against, "" for the whole work, or why it is no
// try.
func (m *model) triedFor(plan spec.Spec, now breakTry, command string) (against, refused string) {
	named, workspace := now.For, now.Workspace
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
	n := len(ids)
	for _, point := range m.advisorPoints(plan.ID, workspace) {
		ids = append(ids, point.ID)
	}
	if n == 0 && !slices.Contains(ids, against) {
		against = ""
	} else if against == "" && n == 1 {
		against = ids[0]
	}
	if against != "" && !slices.Contains(ids, against) {
		return "", "Leave requirement out to run the whole work, or name one of these this try goes against: " + strings.Join(ids, ", ") + "."
	}
	for _, try := range m.readTries(plan.ID) {
		if try.Workspace != workspace || !same(try.Command, m.project.Hide(command)) {
			continue
		}
		if now.replaces && try.What != now.What {
			continue // it ran under other words; now it settles the one named
		}
		if try.For == against {
			return "", "This command was already tried on these files. Use a different observation or fix the work."
		}
		if advisorID.MatchString(against) {
			continue // an advisor may write what another or Main tried
		}
		return "", "The same command was already tried for " + cmp.Or(try.For, "the whole work") + ". Another way it could be wrong needs its own command."
	}
	return against, ""
}

// goesOnWith is how the owner goes on with a plan that stays open.
// openGap is what is still open, without the owner's way on.
func (m *model) openGap(gap string) string {
	return strings.TrimSuffix(gap, ". "+m.goesOnWith()+" goes on from there")
}

func (m *model) goesOnWith() string {
	if m.headless {
		return "running it again with -c"
	}
	return "/work"
}
