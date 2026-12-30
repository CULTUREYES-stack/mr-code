package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// A plan is tried against the rules its work runs under before the owner
// sees it, and a plan that only needs mending is mended without them.

// taskFault says why a task as written can never run or be proven.
func (m *model) taskFault(plan spec.Spec, task spec.Task) error {
	if ref, blocked := tools.BlockedCommand(m.root, task.Check); blocked {
		return fmt.Errorf("task %s's check names %q, which could be a protected file, so it can never run. Use full names, or a small test script", task.ID, ref)
	}
	if m.stateDir != "" {
		if rule, found := m.checkRule("run command", fmt.Sprintf("Working directory: %s\nCommand: %s", m.root, task.Check)); found && rule == "deny" {
			return fmt.Errorf("task %s's check can never run: the owner's rules never allow that command", task.ID)
		}
	}
	for name, command := range map[string]string{"runs": task.Runs, "measure": task.Measure} {
		if ref, blocked := tools.BlockedCommand(m.root, command); blocked {
			return fmt.Errorf("task %s's %s: can never run: Mr. Code refuses a command that names a protected file, and %q could be one", task.ID, name, ref)
		}
		if m.stateDir != "" && command != "" {
			if rule, found := m.checkRule("run command", fmt.Sprintf("Working directory: %s\nCommand: %s", m.root, command)); found && rule == "deny" {
				return fmt.Errorf("task %s's %s: can never run: the owner's rules never allow that command", task.ID, name)
			}
		}
	}
	for _, line := range task.Answers {
		if address, _, err := spec.ReadAnswer(line); err == nil && address != "" && !tools.OnThisComputer(address) {
			return fmt.Errorf("task %s's answers: %s is not on this computer. Mr. Code starts the program here and asks it here", task.ID, address)
		}
	}
	if want, err := spec.ReadResult(task.Result); err == nil && want.Of != "" {
		if why := pathFault(want.Of); why != "" {
			return fmt.Errorf("task %s's reference %q %s", task.ID, want.Of, why)
		}
		if _, err := os.Stat(filepath.Join(m.root, filepath.FromSlash(want.Of))); err != nil && !slices.ContainsFunc(plan.Standing(task.ID), func(id string) bool { t, _ := plan.Task(id); return t.AllowsPath(want.Of) }) {
			return fmt.Errorf("task %s's reference %s is not there, and no task before it makes it", task.ID, want.Of)
		}
	}
	for _, path := range task.Touches {
		if why := pathFault(path); why != "" {
			return fmt.Errorf("task %s's touches: %q %s. Write project paths, separated by commas, and nothing else on the line", task.ID, path, why)
		}
	}
	return nil
}

// pathFault says why an entry in a task's file list can never match a file.
func pathFault(path string) string {
	slashed := filepath.ToSlash(path)
	last := slashed[strings.LastIndex(slashed, "/")+1:]
	switch {
	case path == ".":
		return ""
	case strings.ContainsAny(path, "*?<>|"):
		return "is a pattern; name the files, or the folder that holds them"
	case filepath.IsAbs(path) || strings.HasPrefix(slashed, "~") || slices.Contains(strings.Split(slashed, "/"), ".."):
		return "is outside the project"
	case len(strings.Fields(last)) > 2 || strings.Contains(path, " ") && strings.ContainsAny(path, "();:") || strings.Contains(path, ". "):
		return "is a sentence, not a path"
	case len(strings.Fields(path)) > 1 && !slices.ContainsFunc(strings.Fields(path), func(word string) bool { return !strings.ContainsAny(word, "./") }):
		return "is more than one path"
	}
	for _, part := range strings.Split(slashed, "/") {
		if part == ".git" || part == ".mrcode" {
			return "is kept by git or by Mr. Code and no task may change it"
		}
	}
	if tools.ProtectedName(path) {
		return "is a protected file that no task may open"
	}
	return ""
}

// planHints names what looks forgotten in a plan. They are only hints: the
// model knows why a file is named.
func (m *model) planHints(plan spec.Spec, body string) string {
	hints := m.unlistedData(plan, body)
	made := func(path string) bool {
		return slices.ContainsFunc(plan.Tasks, func(t spec.Task) bool { return t.AllowsPath(path) })
	}
	there := func(path string) bool {
		_, err := os.Stat(filepath.Join(m.root, filepath.FromSlash(path)))
		return err == nil || made(path)
	}
	// The folders the plan works in: a project of several apps runs an app's
	// check inside that app's folder, and names its files from there.
	var folders []string
	for _, task := range plan.Tasks {
		for _, touched := range task.Touches {
			for dir := pathpkg.Dir(filepath.ToSlash(touched)); dir != "." && dir != "/"; dir = pathpkg.Dir(dir) {
				if !slices.Contains(folders, dir) {
					folders = append(folders, dir)
				}
			}
		}
	}
	for _, task := range plan.Tasks {
		if m.project != nil {
			if isSentence(task.Check) {
				hints = append(hints, "task "+task.ID+"'s check reads as a sentence: the line is only the command, as it is typed")
			} else if word := m.project.NoProgram(context.Background(), task.Check); word != "" {
				hints = append(hints, fmt.Sprintf("task %s's check begins with %q, and this computer has no such program: the line is only the command, as it is typed. Right only when an earlier task installs it", task.ID, word))
			}
		}
		for _, path := range namedFiles(task.Check) {
			inside := func(dir string) bool {
				return strings.Contains(task.Check, pathpkg.Base(dir)) && there(dir+"/"+path)
			}
			if !there(path) && !slices.ContainsFunc(folders, inside) {
				hints = append(hints, fmt.Sprintf("task %s's check uses %s, which is not in the project root and no task creates", task.ID, path))
			}
		}
		for _, path := range namedFiles(task.Scope) {
			inside := func(touched string) bool { return strings.HasSuffix(filepath.ToSlash(touched), "/"+path) }
			if !task.AllowsPath(path) && !slices.ContainsFunc(task.Touches, inside) {
				hints = append(hints, fmt.Sprintf("task %s's scope names %s, which its touches leave out: right only when the task does not change it", task.ID, path))
			}
		}
	}
	if len(hints) == 0 {
		return ""
	}
	return "\nLook again at these. One is a mistake: correct only that, propose_plan with changes:\n- " + strings.Join(hints, "\n- ")
}

// dataNames finds the names of files that hold data, not work.
var dataNames = regexp.MustCompile(`(?i)[\w./-]*\w\.(?:csv|tsv|jsonl?|parquet|feather|arrow|xlsx?|sqlite3?|db|npy|npz|h5|hdf5|pkl|pt|safetensors)\b`)

// unlistedData names the data files a plan's commands read, themselves or in
// a script of the project they start, that "Approved data" leaves out.
func (m *model) unlistedData(plan spec.Spec, body string) []string {
	b := spec.ReadBlueprint(body)
	if kind := observedKinds[m.projectKind()]; !b.SaysData && kind != "measure" && kind != "either" {
		return nil
	}
	var hints, seen []string
	made := func(path string) bool {
		return slices.ContainsFunc(plan.Tasks, func(t spec.Task) bool { return t.AllowsPath(path) })
	}
	for _, task := range plan.Tasks {
		text := task.Check + "\n" + task.Runs + "\n" + task.Measure
		for _, word := range strings.Fields(text) {
			script := filepath.Join(m.root, filepath.FromSlash(strings.Trim(word, "\"'`;")))
			if info, err := os.Stat(script); err == nil && info.Mode().IsRegular() && info.Size() < 256<<10 && !dataNames.MatchString(script) && inside(m.root, script) {
				if data, err := os.ReadFile(script); err == nil {
					text += "\n" + string(data)
				}
			}
		}
		for _, path := range dataNames.FindAllString(text, -1) {
			path = pathpkg.Clean(path)
			info, err := os.Stat(filepath.Join(m.root, filepath.FromSlash(path)))
			if err != nil || !info.Mode().IsRegular() || !inside(m.root, filepath.Join(m.root, filepath.FromSlash(path))) || made(path) || slices.Contains(seen, path) || tools.ProtectedName(path) ||
				buildNames[strings.ToLower(filepath.Base(path))] != "" || tools.NamedBy(b.Data, path) {
				continue
			}
			seen = append(seen, path)
			hints = append(hints, fmt.Sprintf("task %s reads %s, which Approved data does not name: a change in it would not be noticed", task.ID, path))
		}
	}
	return hints
}

// namedFiles are the words in a text that read as a file in a folder.
func namedFiles(text string) []string {
	var files []string
	for _, word := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(" \t\n|&;()<>,\"'`=", r) }) {
		word = strings.TrimPrefix(strings.TrimRight(word, ".:"), "./")
		if !strings.Contains(word, "/") || filepath.Ext(word) == "" || strings.HasPrefix(word, "-") || strings.ContainsAny(word, "*?$@:{}[]\\") || !filepath.IsLocal(filepath.FromSlash(word)) || tools.GeneratedPath(word) {
			continue
		}
		if !slices.Contains(files, word) {
			files = append(files, word)
		}
	}
	return files
}

// scopeAction is a change to a project file the current task does not list.
// Below trusted, only the owner's yes opens it: their yes adds the file
// to the task, so the lock holds the model and never the owner's own answer.
const scopeAction = "Change a file outside the task"

// anyProjectFile is what "this session" and "always" allow on that card.
const anyProjectFile = "any project file a task does not list"

// openForTask asks the owner to let the task change these files, and adds
// them to the task in the open plan. It reports whether they are open now.
func (m *model) openForTask(ctx context.Context, plan spec.Spec, task spec.Task, files []string, why ...string) (bool, error) {
	for _, file := range files {
		if pathFault(file) != "" || strings.Contains(file, ",") {
			return false, nil
		}
	}
	if m.project == nil || m.project.ApproveCommand == nil {
		return false, nil
	}
	names := strings.Join(files, ", ")
	detail := "Path: " + names + "\nTask " + task.ID + " (" + task.Name + ") does not list this in the approved plan. A yes adds it." + strings.Join(why, "")
	looking, stop := context.WithTimeout(ctx, usersWait)
	reach, _, _ := strings.Cut(strings.TrimSpace(m.usersOf(looking, spec.Task{Touches: files})), "\nEach of them")
	stop()
	if lines := strings.Split(reach, "\n"); reach != "" {
		if more := len(lines) - 4; more > 0 {
			lines = append(lines[:4], fmt.Sprintf("- and %d more", more))
		}
		detail += "\n" + strings.Join(lines, "\n")
	}
	if own, _ := ctx.Value(coderRunKey{}).(bool); (own || m.headless) && m.decide(scopeAction, detail) != "allow" {
		// A Coder opens no card: it names the file to Main, who asks the owner
		// or finds another way.
		return false, nil
	}
	answered := asking(ctx)
	ok, err := m.project.ApproveCommand(ctx, scopeAction, detail)
	answered()
	if err != nil || !ok {
		return false, err
	}
	text, open, _, found := m.openPlan()
	revised := spec.AddTouches(text, task.ID, files)
	now, _ := spec.Parse(revised).Task(task.ID)
	if !found || open.ID != plan.ID || slices.ContainsFunc(files, func(file string) bool { return !now.AllowsPath(file) }) {
		return false, fmt.Errorf("the owner allowed %s, but it could not be added to task %s in the plan", names, task.ID)
	}
	inside := func(file string) bool {
		return slices.ContainsFunc(files, func(opened string) bool { return file == opened || strings.HasPrefix(file, opened+"/") })
	}
	if err := forgetOutside(m.outsidePath(plan.ID), inside); err != nil {
		return false, err
	}
	said := fmt.Sprintf("Task %s may also change %s.", task.ID, names)
	return true, m.rewritePlan(revised, said, "The owner allowed it: "+said)
}

// rewritePlan saves the open plan's new text, tells the owner, and keeps a
// note of it with the plan.
func (m *model) rewritePlan(revised, said, note string) error {
	// The plan's record goes first: it holds the id its proof is kept under.
	_, _, record, _ := m.openPlan()
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	if err := writeState(m.planPath(), data, false); err != nil {
		return err
	}
	if err := writeState(m.blueprintPath(), []byte(revised), false); err != nil {
		return err
	}
	m.say(said)
	m.writeRecord("Plan changed: "+note, "")
	path := filepath.Join(m.stateDir, "jobs", m.readSpec().ID, "notes")
	kept, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeState(path, append(kept, []byte("- "+strings.Join(strings.Fields(note), " ")+"\n")...), false)
}

// carryProof brings the receipt of a finished task to a revised plan when the
// task or its check is the same. The final proof still runs every check. ships
// says what is handed over changed: a task opened for that alone stays finished.
func (m *model) carryProof(old, plan spec.Spec, fallen map[string]string, ships ...bool) {
	if old.ID == "" {
		return
	}
	if err := m.settleCauses(old.ID, plan.ID); err != nil {
		logEvent("plan", "named faults not carried", err)
	}
	if old.ID == plan.ID {
		// The same words under a changed design: what rests on it is proven again.
		for _, task := range plan.Tasks {
			if run, ran, _ := m.lastCheck(plan.ID, task.ID); ran && run.Status == "passed" && whyAgain(old, plan, task, fallen) != "" {
				if err := m.recordExecution(provider.Execution{Plan: plan.ID, Task: task.ID, Command: task.Check, Status: reopenedStatus, By: "design", ProofVersion: currentProofVersion}); err != nil {
					logEvent("plan", "task not opened again", err)
				}
			}
		}
		return
	}
	m.carryStarts(old, plan)
	// A plan's limit covers the job, however often its plan is revised.
	if spent, to := readSpend(m.planSpendPath(old.ID)), m.planSpendPath(plan.ID); spent > readSpend(to) {
		addSpend(to, spent-readSpend(to))
	}
	for _, task := range plan.Tasks {
		if whyAgain(old, plan, task, fallen) != "" {
			continue
		}
		runs, err := m.taskReceipts(old.ID, task.ID)
		for slices.Contains(ships, true) && len(runs) > 0 && runs[0].Status == reopenedStatus && runs[0].By == "final" {
			runs = runs[1:]
		}
		if err != nil || len(runs) == 0 {
			continue
		}
		run := runs[0]
		if run.Status != "passed" || run.ProofVersion != currentProofVersion || run.ExitCode == nil || *run.ExitCode != 0 {
			continue
		}
		run.Plan = plan.ID
		if err := m.recordExecution(run); err != nil {
			logEvent("plan", "proof not carried", err)
		}
		if seen, err := os.ReadFile(m.withoutWorkPath(old.ID, task.ID)); err == nil {
			_ = writeState(m.withoutWorkPath(plan.ID, task.ID), seen, false)
		}
	}
	if notes, err := os.ReadFile(filepath.Join(m.stateDir, "jobs", old.ID, "notes")); err == nil {
		_ = writeState(filepath.Join(m.stateDir, "jobs", plan.ID, "notes"), notes, false)
	}
	// What the owner already answered, about a limit or an advisor's point, is
	// not asked again.
	for _, name := range []string{"weighed", "decided"} {
		if said, err := os.ReadFile(filepath.Join(m.stateDir, "jobs", old.ID, name)); err == nil {
			_ = writeState(filepath.Join(m.stateDir, "jobs", plan.ID, name), said, false)
		}
	}
	m.learnedMoves(old.ID, plan)
}

// staysFinished reports a finished task the new plan asks no more work of:
// its check and its words are as they were. A task with a new scope or a new
// file is work to do again, whatever its box says.
func staysFinished(task, was spec.Task) bool {
	if task.ID != was.ID || task.Check == "" || task.Check != was.Check || task.Obligation != was.Obligation || task.AsUser != was.AsUser || task.Observed() != was.Observed() || !sameWords(task.Takes, was.Takes) || !sameFiles(task.Needs, was.Needs) || !sameFiles(task.Serves, was.Serves) {
		return false
	}
	gained := slices.ContainsFunc(task.Touches, func(path string) bool { return !slices.Contains(was.Touches, path) })
	return sameTask(task, was) || task.Done && !gained && sameWords(task.Scope, was.Scope)
}

// whyAgain says why a task does not stay finished under a new plan, or "". The
// approval card and the evidence transfer use the same transitive boundary.
// fallen are the tasks that rest on a changed line of the design.
func whyAgain(old, plan spec.Spec, task spec.Task, fallen map[string]string) string {
	for _, id := range append([]string{task.ID}, plan.Standing(task.ID)...) {
		was, found := old.Task(id)
		current, ok := plan.Task(id)
		why := ""
		switch {
		case !ok || !found:
			why = "is new"
		case !sameWords(current.Takes, was.Takes):
			why = "takes something else from the tasks before it"
		case !staysFinished(current, was):
			why = "changed"
		case fallen[id] != "":
			why = "rests on " + fallen[id] + ", which changed"
		default:
			continue
		}
		if id != task.ID {
			return "stands on " + id + ", which " + why
		}
		return why
	}
	return ""
}

// sameWords compares two texts by their words alone.
func sameWords(a, b string) bool {
	return wordsOnly(a) == wordsOnly(b)
}

// wordsOnly are the words alone, without case or signs.
func wordsOnly(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), " ")
}

// tickedWrongly are the tasks a new plan ticks as finished that the open one
// did not finish as they stand, with what is different.
func (m *model) tickedWrongly(old, plan spec.Spec) map[string]string {
	wrong := map[string]string{}
	if old.ID == plan.ID {
		return wrong
	}
	fallen, _ := m.fallenDesign()
	for _, task := range plan.Tasks {
		if !task.Done || task.Check == "" {
			continue
		}
		was, found := old.Task(task.ID)
		if old.ID == "" || !found {
			wrong[task.ID] = "there is no approved earlier task with this number"
			continue
		}
		run, ran, _ := m.lastCheck(old.ID, was.ID)
		switch {
		case was.Check != task.Check:
			wrong[task.ID] = "its check is not the one it passed"
		case was.Observed() != task.Observed():
			wrong[task.ID] = "how it is seen working is not what it passed"
		case whyAgain(old, plan, task, fallen) != "" && staysFinished(task, was):
			wrong[task.ID] = "it " + whyAgain(old, plan, task, fallen)
		case whyAgain(old, plan, task, fallen) != "":
			wrong[task.ID] = "its scope or its files, or what it takes, needs, serves or must do, are not the ones it was built to"
		case !ran || !completedCheck(&run) || run.Status != "passed" || run.ProofVersion != currentProofVersion:
			wrong[task.ID] = "its check has not passed"
		}
	}
	return wrong
}

var tickedBox = regexp.MustCompile(`(?m)^(\s*-\s*\[)[xX](\]\s*\*\*\s*(\d+(?:\.\d+)*))`)

// openTicked opens the boxes of tasks that are not finished as they stand.
func openTicked(text string, wrong map[string]string) string {
	return tickedBox.ReplaceAllStringFunc(text, func(box string) string {
		m := tickedBox.FindStringSubmatch(box)
		if _, open := wrong[m[3]]; open {
			return m[1] + " " + m[2]
		}
		return box
	})
}

func sameTask(a, b spec.Task) bool {
	return a.Check == b.Check && sameWords(a.Scope, b.Scope) && sameFiles(a.Touches, b.Touches)
}

func sameFiles(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// planChanges says in one line which tasks a new plan adds, changes, drops
// and keeps as finished, against the open one.
func (m *model) planChanges(old, plan spec.Spec) string {
	board, _ := m.evaluateSpec(context.Background(), old)
	built := map[string]bool{}
	for _, row := range board.Rows {
		built[row.ID] = row.Passed
	}
	fallen, _ := m.fallenDesign()
	var added, changed, again, kept []string
	seen := map[string]bool{}
	for _, task := range plan.Tasks {
		was, found := old.Task(task.ID)
		seen[task.ID] = found
		switch {
		case !found:
			added = append(added, task.ID)
		case built[task.ID] && whyAgain(old, plan, task, fallen) == "":
			kept = append(kept, task.ID)
		case built[task.ID] && staysFinished(task, was):
			again = append(again, task.ID+" ("+whyAgain(old, plan, task, fallen)+")")
		case !sameTask(task, was) || whyAgain(old, plan, task, fallen) != "":
			changed = append(changed, task.ID)
		}
	}
	var gone []string
	for _, task := range old.Tasks {
		if !seen[task.ID] {
			gone = append(gone, task.ID)
		}
	}
	var parts []string
	for _, part := range []struct {
		word string
		ids  []string
	}{{"new", added}, {"changed", changed}, {"proven again", again}, {"removed", gone}, {"stay finished", kept}} {
		if len(part.ids) > 0 {
			parts = append(parts, part.word+": "+strings.Join(part.ids, ", "))
		}
	}
	return strings.Join(parts, " · ")
}

// unnamedDecisions tells Main which changed decisions no task rests on.
func (m *model) unnamedDecisions() string {
	_, unnamed := m.fallenDesign()
	if len(unnamed) == 0 {
		return ""
	}
	return "\nNo task says it rests on " + strings.Join(unnamed, ", ") + ", which changed, so nothing finished was opened for it."
}

// planDetails shows the owner what a new plan asks for differently in a task it
// keeps: the check that proves it.
func planDetails(old, plan spec.Spec) string {
	var out strings.Builder
	for _, task := range plan.Tasks {
		was, found := old.Task(task.ID)
		if !found {
			continue
		}
		if was.Check != task.Check {
			fmt.Fprintf(&out, "\nTask %s's check was: %s\nand would be: %s", task.ID, was.Check, task.Check)
		}
		if !sameWords(was.Takes, task.Takes) {
			fmt.Fprintf(&out, "\nTask %s took: %s\nand would take: %s", task.ID, cmp.Or(was.Takes, "nothing said"), cmp.Or(task.Takes, "nothing said"))
		}
		if was.Observed() != task.Observed() {
			fmt.Fprintf(&out, "\nTask %s was seen working by:\n%s\nand would be by:\n%s", task.ID, cmp.Or(was.Observed(), "its check alone"), cmp.Or(task.Observed(), "its check alone"))
		}
	}
	return out.String()
}

// shipsChange shows the owner when a new plan says differently what is handed
// over, how it is made, or what never goes with it.
func shipsChange(old, body string) string {
	was, now := spec.ReadBlueprint(old), spec.ReadBlueprint(body)
	var out strings.Builder
	for _, part := range []struct{ what, was, now string }{
		{"What ships", strings.Join(was.Ships, ", "), strings.Join(now.Ships, ", ")},
		{"The command that makes it", was.ShipsBy, now.ShipsBy},
		{"What who gets it runs", was.UsedBy, now.UsedBy},
		{"What never ships", strings.Join(was.NeverShips, ", "), strings.Join(now.NeverShips, ", ")},
	} {
		if part.was != part.now {
			fmt.Fprintf(&out, "\n%s was: %s\nand would be: %s", part.what, cmp.Or(part.was, "nothing"), cmp.Or(part.now, "nothing"))
		}
	}
	return out.String()
}

var (
	onlyWords  = regexp.MustCompile(`^[A-Za-z']+,?(?: [A-Za-z0-9']+(?:-[A-Za-z0-9']+)*,?){3,}[.]?$`)
	joinsWords = regexp.MustCompile(`(?i) (the|a|an|is|are|and|that|it|with|when|still) `)
)

// isSentence says whether a check is written in words, also when the first of
// them is a program, such as "make sure the page opens".
func isSentence(check string) bool {
	check = strings.TrimSpace(check)
	return onlyWords.MatchString(check) && joinsWords.MatchString(check)
}
