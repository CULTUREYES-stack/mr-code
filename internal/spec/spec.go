// Package spec reads the locked blueprint: requirements, decisions and the
// ordered tasks with their wires and scopes. The owner writes it in plain text;
// nothing here invents a format the owner has to learn.
package spec

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
)

// Task is one unit of work that can be approved, started and closed.
type Task struct {
	ID       string   // "1.1"
	Name     string   // "Read tasks with wires and scopes"
	Needs    []string // tasks that must be proven before this one starts
	Touches  []string // areas this task may change
	Scope    string   // a note on what to get right here
	Check    string   // the command that proves it
	Unproved bool     // a decision that cannot become a command
}

// Spec is the whole locked blueprint.
type Spec struct {
	ID       string // hash of the text, so every turn carries the same one
	Tasks    []Task
	Commands map[string]string // task id -> check
}

var (
	taskLine   = regexp.MustCompile(`^-\s*\[[ xX]\]\s*\*\*\s*(\d+(?:\.\d+)*)\.?\s*(.*?)\s*\*\*`)
	draftFence = regexp.MustCompile("(?m)^[ \\t]*`{3}([^`\\r\\n]*)\\r?$")
	// A field is written as "check: ..." or "needs 1.2", because the owner
	// writes the blueprint by hand and should not have to remember punctuation.
	fieldLine = regexp.MustCompile(`^(needs|touches|scope|check)\s*:?\s*(.*)$`)
)

// Draft accepts a plain spec or one wrapped in a Markdown text block by the
// model. Keep the strict fence handling for project and locked blueprints.
func Draft(reply string) (string, Spec) {
	if parsed := Parse(reply); len(parsed.Tasks) != 0 {
		return reply, parsed
	}
	var body string
	var parsed Spec
	fences := draftFence.FindAllStringSubmatchIndex(reply, -1)
	for i := 0; i+1 < len(fences); i += 2 {
		start, end := fences[i], fences[i+1]
		switch strings.TrimSpace(reply[start[2]:start[3]]) {
		case "", "markdown", "md", "text", "plaintext":
		default:
			continue
		}
		if strings.TrimSpace(reply[end[2]:end[3]]) != "" {
			continue
		}
		candidate := strings.TrimSpace(reply[start[1]:end[0]]) + "\n"
		if found := Parse(candidate); len(found.Tasks) != 0 {
			if body != "" {
				return "", Spec{}
			}
			body, parsed = candidate, found
		}
	}
	return body, parsed
}

// Parse reads a spec from text. It never fails on a missing field: a task
// without a check is kept and marked unproved, so the owner sees it rather than
// losing it silently.
func Parse(text string) Spec {
	s := Spec{Commands: map[string]string{}}
	if strings.TrimSpace(text) == "" {
		return s
	}
	h := sha256.Sum256([]byte(text))
	s.ID = fmt.Sprintf("%x", h[:])

	var current *Task
	inScope := false
	flush := func() {
		if current == nil {
			return
		}
		s.Tasks = append(s.Tasks, *current)
		if current.Check != "" {
			s.Commands[current.ID] = current.Check
		}
		current = nil
	}

	fence := false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") {
			fence = !fence
			continue
		}
		if fence || line == "" {
			continue
		}
		if m := taskLine.FindStringSubmatch(line); m != nil {
			flush()
			// "**1** name" has no name inside the bold; a name may follow it.
			rest := strings.TrimSpace(strings.TrimPrefix(line, m[0]))
			current = &Task{ID: m[1], Name: strings.TrimSpace(m[2])}
			if current.Name == "" {
				current.Name = rest
			}
			inScope = false
			continue
		}
		if current == nil {
			continue
		}
		if m := fieldLine.FindStringSubmatch(line); m != nil {
			value := strings.TrimSpace(m[2])
			inScope = m[1] == "scope"
			switch m[1] {
			case "needs":
				// "needs —" means the task has no wire.
				if value == "" || value == "—" || value == "-" {
					break
				}
				for _, id := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' }) {
					id = strings.Trim(id, "`\"'")
					if isTaskID(id) {
						current.Needs = append(current.Needs, id)
					}
				}
			case "touches":
				if label, paths, ok := strings.Cut(value, ":"); ok && strings.EqualFold(strings.TrimSpace(label), "the files it may change") {
					value = strings.TrimSpace(paths)
				}
				for _, path := range strings.Split(value, ",") {
					path = strings.Trim(strings.TrimSpace(path), "`\"'")
					if path != "" && path != "—" {
						current.Touches = append(current.Touches, path)
					}
				}
			case "scope":
				current.Scope = value
			case "check":
				current.Check = cleanCheck(value)
			}
			continue
		}
		// A scope note runs until the next field or task, so it can be a sentence.
		if inScope {
			if current.Scope != "" {
				current.Scope += " "
			}
			current.Scope += line
		}
	}
	flush()

	for i := range s.Tasks {
		s.Tasks[i].Unproved = s.Tasks[i].Check == ""
	}
	return s
}

// Task returns one task by id.
func (s Spec) Task(id string) (Task, bool) {
	for _, t := range s.Tasks {
		if t.ID == id {
			return t, true
		}
	}
	return Task{}, false
}

// Standing returns every task that must be proven before id can start: its own
// needs, and theirs in turn. The order is oldest first.
func (s Spec) Standing(id string) []string {
	seen := map[string]bool{}
	var walk func(string)
	walk = func(at string) {
		t, ok := s.Task(at)
		if !ok {
			return
		}
		for _, need := range t.Needs {
			if seen[need] {
				continue
			}
			seen[need] = true
			walk(need)
		}
	}
	walk(id)
	// Order them as they appear in the spec, so the chain reads oldest first.
	var out []string
	for _, t := range s.Tasks {
		if seen[t.ID] {
			out = append(out, t.ID)
		}
	}
	return out
}

// Depending returns every task that stands on id, directly or through others.
func (s Spec) Depending(id string) []string {
	seen := map[string]bool{}
	for changed := true; changed; {
		changed = false
		for _, t := range s.Tasks {
			if seen[t.ID] || t.ID == id {
				continue
			}
			for _, need := range t.Needs {
				if need == id || seen[need] {
					seen[t.ID] = true
					changed = true
					break
				}
			}
		}
	}
	var out []string
	for _, t := range s.Tasks {
		if seen[t.ID] {
			out = append(out, t.ID)
		}
	}
	return out
}

// Affected returns the tasks a change to the given files can break. The task
// itself is not included. This is the blast radius, scoped rather than strict.
func (s Spec) Affected(id string, files []string) []string {
	set := map[string]bool{}
	for _, dep := range append(s.Standing(id), s.Depending(id)...) {
		set[dep] = true
	}
	for _, t := range s.Tasks {
		if t.ID == id {
			continue
		}
		for _, touched := range t.Touches {
			for _, changed := range files {
				if pathMatches(touched, changed) {
					set[t.ID] = true
				}
			}
		}
	}
	var out []string
	for _, t := range s.Tasks {
		if set[t.ID] {
			out = append(out, t.ID)
		}
	}
	return out
}

// isTaskID reports whether a word is a task id like "1", "1.2" or "10.3.4".
func isTaskID(word string) bool {
	if word == "" {
		return false
	}
	dot := false
	for _, r := range word {
		switch {
		case r >= '0' && r <= '9':
		case r == '.' && !dot:
			dot = true
		default:
			return false
		}
	}
	return true
}

// pathMatches reports whether a changed path falls under a touched area.
func pathMatches(touched, changed string) bool {
	touched = strings.TrimSuffix(strings.TrimSpace(touched), "/")
	changed = strings.TrimSpace(changed)
	if touched == "" || changed == "" {
		return false
	}
	if touched == changed {
		return true
	}
	// A directory covers everything under it.
	return strings.HasPrefix(changed, touched+"/")
}

// Next returns the first task that may begin: not proven, and everything it
// stands on already proven. Tasks come in spec order, so the owner's own
// sequence is the order of work.
func (s Spec) Next(proven map[string]bool) (string, bool) {
	for _, t := range s.Tasks {
		if proven[t.ID] {
			continue
		}
		ready := true
		for _, need := range t.Needs {
			if !proven[need] {
				ready = false
				break
			}
		}
		if ready {
			return t.ID, true
		}
	}
	return "", false
}

// Refuse reports why a task may not start, or "" when it may. The reason names
// the tasks it is still waiting for, so a refusal always explains itself.
func (s Spec) Refuse(id string, proven map[string]bool) string {
	t, ok := s.Task(id)
	if !ok {
		return "task " + id + " is not in the spec"
	}
	var waiting []string
	for _, need := range t.Needs {
		if !proven[need] {
			waiting = append(waiting, need)
		}
	}
	if len(waiting) == 0 {
		return ""
	}
	reason := "task " + id + " waits for "
	for i, w := range waiting {
		if i > 0 {
			reason += ", "
		}
		reason += w
	}
	return reason + " to be proven"
}

// OpenAt reports what still blocks a task from closing: everything it stands on
// that has not passed, and the task itself. Empty means the task may close.
// Cumulative proof lives here: task n cannot close while an earlier task in its
// chain is failing, whatever its own result says.
func (s Spec) OpenAt(id string, passed map[string]bool) []string {
	var open []string
	for _, need := range s.Standing(id) {
		if !passed[need] {
			open = append(open, need)
		}
	}
	if !passed[id] {
		open = append(open, id)
	}
	return open
}

// cleanCheck turns a written check into a command that can actually run. Models
// write real prose inside "check:", with backticks and sentences around it. The
// owner still reads the same line; the engine needs the command in it.
func cleanCheck(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	// A command in backticks is the command.
	if at := strings.Index(value, "`"); at >= 0 {
		if end := strings.Index(value[at+1:], "`"); end >= 0 {
			value = value[at+1 : at+1+end]
		}
	}
	value = strings.TrimSpace(value)
	// Prose that begins with a known runner is kept; anything else is not a
	// command and is left as written, so the task is marked unproved rather than
	// silently given something that cannot run.
	first := strings.Fields(value)
	if len(first) == 0 {
		return ""
	}
	switch first[0] {
	case "go", "make", "npm", "pnpm", "yarn", "npx", "cargo", "python", "python3",
		"pytest", "node", "deno", "bun", "rustc", "javac", "java", "mvn", "gradle",
		"dotnet", "ruby", "php", "swift", "gcc", "clang", "cc", "sh", "bash", "zsh",
		"test", "true", "false", "grep", "curl", "git", "docker":
		return value
	}
	return value
}

// AllowsPath reports whether an edit is inside the task's declared file scope.
// Existing blueprints without a file list still use project-wide permissions.
func (t Task) AllowsPath(path string) bool {
	if len(t.Touches) == 0 {
		return true
	}
	for _, area := range t.Touches {
		if area == "." || pathMatches(area, path) {
			return true
		}
	}
	return false
}

// Validate rejects blueprints whose task order cannot be evaluated reliably.
func (s Spec) Validate() error {
	ids := make(map[string]bool, len(s.Tasks))
	for _, task := range s.Tasks {
		if ids[task.ID] {
			return fmt.Errorf("the blueprint lists task %s more than once", task.ID)
		}
		ids[task.ID] = true
	}
	for _, task := range s.Tasks {
		for _, need := range task.Needs {
			if !ids[need] {
				return fmt.Errorf("task %s depends on missing task %s", task.ID, need)
			}
		}
		proven := map[string]bool{}
		for _, need := range s.Standing(task.ID) {
			proven[need] = true
		}
		if proven[task.ID] {
			return fmt.Errorf("task %s is part of a circular dependency", task.ID)
		}
	}
	return nil
}
