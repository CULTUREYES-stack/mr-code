package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// A plan is tried against the rules its work runs under before the owner
// sees it, and a plan that only needs mending is mended without them.

// planFault is the first thing in a plan's tasks that the work could never
// do: a check the command rules refuse, or a file list that names no path or
// a protected one.
func (m *model) planFault(plan spec.Spec) error {
	for _, task := range plan.Tasks {
		if ref, blocked := tools.BlockedCommand(m.root, task.Check); blocked {
			return fmt.Errorf("task %s's check can never run: Mr. Code refuses a command that names a protected file, and %q could be one. Write the check without it, for example as a small test script, or with full names instead of a pattern", task.ID, ref)
		}
		if m.stateDir != "" {
			if rule, found := m.checkRule("run command", fmt.Sprintf("Working directory: %s\nCommand: %s", m.root, task.Check)); found && rule == "deny" {
				return fmt.Errorf("task %s's check can never run: the owner's rules never allow that command", task.ID)
			}
		}
		for _, path := range task.Touches {
			if why := pathFault(path); why != "" {
				return fmt.Errorf("task %s's touches: %q %s. Write project paths, separated by commas, and nothing else on the line", task.ID, path, why)
			}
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
	case filepath.IsAbs(path) || strings.HasPrefix(slashed, "~") || strings.HasPrefix(slashed, "../") || strings.Contains(slashed, "/../"):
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
func (m *model) planHints(plan spec.Spec) string {
	var hints []string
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
	return "\nLook again at these, and send the plan once more if one is a mistake:\n- " + strings.Join(hints, "\n- ")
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

// A correction can change the check alone. Changing scope needs the owner's decision.
func ownCorrection(old, revised string) (changes, tasks []string, ok bool) {
	if !reflect.DeepEqual(spec.ReadBlueprint(old), spec.ReadBlueprint(revised)) {
		return nil, nil, false
	}
	before, after := spec.Parse(old), spec.Parse(revised)
	if len(before.Tasks) != len(after.Tasks) {
		return nil, nil, false
	}
	for i, a := range before.Tasks {
		b := after.Tasks[i]
		checkOld, checkNew := a.Check, b.Check
		a.Check, b.Check = "", ""
		a.Done, b.Done = false, false
		if !reflect.DeepEqual(a, b) || checkNew == "" || len(a.Touches) == 0 {
			return nil, nil, false
		}
		if checkNew != checkOld {
			changes = append(changes, fmt.Sprintf("Task %s's check was `%s` and is now `%s`.", a.ID, checkOld, checkNew))
			tasks = append(tasks, a.ID)
		}
	}
	return changes, tasks, len(changes) > 0
}

// scopeAction is a change to a project file the current task does not list.
// Only the owner opens it below trusted: their yes adds the file
// to the task, so the lock holds the model and never the owner's own answer.
const scopeAction = "Change a file outside the task"

// anyProjectFile is what "this session" and "always" allow on that card.
const anyProjectFile = "any project file a task does not list"

// openForTask asks the owner to let the task change these files, and adds
// them to the task in the open plan. It reports whether they are open now.
func (m *model) openForTask(ctx context.Context, plan spec.Spec, task spec.Task, files []string) (bool, error) {
	for _, file := range files {
		if pathFault(file) != "" || strings.Contains(file, ",") {
			return false, nil
		}
	}
	if m.project == nil || m.project.ApproveCommand == nil {
		return false, nil
	}
	names := strings.Join(files, ", ")
	detail := "Path: " + names + "\nTask " + task.ID + " (" + task.Name + ") does not list this in the approved plan. A yes adds it to the task."
	if m.headless && m.decide(scopeAction, detail) != "allow" {
		return false, nil
	}
	ok, err := m.project.ApproveCommand(ctx, scopeAction, detail)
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

// correctPlan mends the open plan in place. The plan stays the one the owner
// approved, with its proof; a task whose check changed is proven again.
func (m *model) correctPlan(revised string, changes []string) error {
	before := m.readSpec()
	said := strings.Join(changes, "\n")
	// Record permission provenance before the changed check can run.
	path := m.mendedPath(before.ID)
	kept, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, task := range spec.Parse(revised).Tasks {
		if was, ok := before.Task(task.ID); ok && was.Check != task.Check {
			kept = append(kept, strings.TrimSpace(task.Check)+"\n"...)
		}
	}
	if err := writeState(path, kept, false); err != nil {
		return err
	}
	return m.rewritePlan(revised, "Mr. Code mended its own plan. What you get is the same.\n"+said, "Mr. Code mended the plan itself: "+said)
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
	kept, _ := os.ReadFile(path)
	return writeState(path, append(kept, []byte("- "+strings.Join(strings.Fields(note), " ")+"\n")...), false)
}

// carryProof keeps finished tasks finished under a newly approved plan: a
// task as it was, or one left ticked with the same check in other words,
// brings its receipt. The final proof still runs every check again.
func (m *model) carryProof(old, plan spec.Spec) {
	if old.ID == "" || old.ID == plan.ID {
		return
	}
	m.carryStarts(old, plan)
	for _, task := range plan.Tasks {
		for _, was := range old.Tasks {
			if !staysFinished(task, was) {
				continue
			}
			run, ran, err := m.lastCheck(old.ID, was.ID)
			if err != nil || !ran || run.Status != "passed" || run.ProofVersion != currentProofVersion {
				continue
			}
			run.Plan, run.Task = plan.ID, task.ID
			if err := m.recordExecution(run); err != nil {
				logEvent("plan", "proof not carried", err)
			}
			break
		}
	}
	if notes, err := os.ReadFile(filepath.Join(m.stateDir, "jobs", old.ID, "notes")); err == nil {
		_ = writeState(filepath.Join(m.stateDir, "jobs", plan.ID, "notes"), notes, false)
	}
}

// staysFinished reports a finished task the new plan asks no more work of. A
// box left open under a new scope is work to do again, and so is a task that
// gained a file.
func staysFinished(task, was spec.Task) bool {
	if task.Check == "" || task.Check != was.Check {
		return false
	}
	gained := slices.ContainsFunc(task.Touches, func(path string) bool { return !slices.Contains(was.Touches, path) })
	return sameTask(task, was) || task.Done && task.ID == was.ID && !gained
}

func sameTask(a, b spec.Task) bool {
	return a.Check == b.Check && a.Scope == b.Scope && sameFiles(a.Touches, b.Touches)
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
	var added, changed, kept, reworded []string
	seen := map[string]bool{}
	for _, task := range plan.Tasks {
		was, found := old.Task(task.ID)
		seen[task.ID] = found
		switch {
		case !found:
			added = append(added, task.ID)
		case built[task.ID] && staysFinished(task, was):
			kept = append(kept, task.ID)
			if !sameTask(task, was) {
				reworded = append(reworded, task.ID)
			}
		case !sameTask(task, was):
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
	}{{"new", added}, {"changed", changed}, {"removed", gone}, {"stay finished", kept}, {"finished, only reworded", reworded}} {
		if len(part.ids) > 0 {
			parts = append(parts, part.word+": "+strings.Join(part.ids, ", "))
		}
	}
	return strings.Join(parts, " · ")
}

// whyPath keeps the model's two lines on why the waiting plan was sent.
func (m *model) whyPath() string { return filepath.Join(m.stateDir, "start", "why") }
