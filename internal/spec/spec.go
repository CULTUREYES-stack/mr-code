// Package spec reads the locked blueprint: requirements, decisions and the
// ordered tasks with their wires and scopes. The owner writes it in plain text;
// nothing here invents a format the owner has to learn.
package spec

import (
	"crypto/sha256"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Task is one unit of work that can be approved, started and closed.
type Task struct {
	ID         string   // "1.1"
	Name       string   // "Read tasks with wires and scopes"
	Serves     []string // requirements this task is for
	Obligation string   `json:"-"` // exact requirement text and criteria for proof reuse
	Needs      []string // tasks that must be proven before this one starts
	Takes      string   // what it uses from those tasks, and the shape both keep to
	Touches    []string // areas this task may change
	Scope      string   // a note on what to get right here
	Check      string   // the command that proves it
	Judge      string   // a check written in words: the owner judges it
	AsUser     string   // the live test: the way a person goes through the finished product
	Runs       string   // the command that starts it, to be seen running
	Answers    []string // an address and the words it must answer with, while it runs
	Measure    string   // the command whose output and time are compared
	Result     string   // what that comparison must show
	Unproved   bool     // a decision that cannot become a command
	Done       bool     // its box is ticked: written as finished already
}

// Spec is the whole locked blueprint.
type Spec struct {
	ID    string // hash of the text, so every turn carries the same one
	Tasks []Task
	// hidden is the first task inside a ``` block that never closes.
	hidden string
}

var (
	taskLine   = regexp.MustCompile(`^-\s*\[[ xX]\]\s*\*\*\s*(\d+(?:\.\d+)*)\.?\s*(.*?)\s*\*\*`)
	draftFence = regexp.MustCompile("(?m)^[ \\t]*`{3}([^`\\r\\n]*)\\r?$")
	// A field is written as "check: ..." or "needs 1.2", because the owner
	// writes the blueprint by hand and should not have to remember punctuation.
	fieldLine = regexp.MustCompile(`^(serves|needs|touches|scope|check|judge|as a user|(?:takes|runs|answers|measure|result)(?:\s*:))\s*:?\s*(.*)$`)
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
	var s Spec
	if strings.TrimSpace(text) == "" {
		return s
	}
	h := sha256.Sum256([]byte(text))
	s.ID = fmt.Sprintf("%x", h[:])

	var current *Task
	inScope := false
	lastField := ""
	flush := func() {
		if current == nil {
			return
		}
		s.Tasks = append(s.Tasks, *current)
		current = nil
	}

	fence := false
	hidden := "" // the first task inside the open fence
	// A check may be a script in a fenced block right under "check:".
	var script []string
	scriptFor, indent := (*Task)(nil), ""
	// A check may also be one shell command whose quote spans lines
	// (check: sh -c ' … '); it runs to the line that closes the quote.
	var quoted *Task
	// Or a block under "check: |": the lines set further in than that line.
	var block *Task
	under := 0
	setIn := func(raw string) int { return len(raw) - len(strings.TrimLeft(raw, " \t")) }
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if block != nil {
			if line == "" || setIn(raw) > under {
				if len(script) == 0 {
					indent = raw[:setIn(raw)]
				}
				if line != "" || len(script) > 0 {
					script = append(script, strings.TrimRight(strings.TrimPrefix(raw, indent), " \t\r"))
				}
				block.Check = strings.TrimSpace(strings.Join(script, "\n"))
				continue
			}
			block = nil
		}
		if quoted != nil && taskLine.MatchString(line) {
			quoted = nil // never closed: the plan check below says so
		}
		if quoted != nil {
			quoted.Check += "\n" + strings.TrimRight(raw, " \t\r")
			if !openQuote(quoted.Check) {
				quoted = nil
			}
			continue
		}
		if strings.HasPrefix(line, "```") {
			fence, hidden = !fence, ""
			if fence && current != nil && current.Check == "" && lastField == "check" {
				scriptFor, script = current, nil
				indent = raw[:len(raw)-len(strings.TrimLeft(raw, " \t"))]
			} else if !fence && scriptFor != nil {
				scriptFor.Check = strings.TrimSpace(strings.Join(script, "\n"))
				scriptFor = nil
			}
			continue
		}
		if fence {
			if m := taskLine.FindStringSubmatch(line); m != nil && hidden == "" {
				hidden = m[1]
			}
			if scriptFor != nil {
				if indent == "\x00" {
					// Opened inline: the first line sets the block's indent.
					indent = raw[:len(raw)-len(strings.TrimLeft(raw, " \t"))]
				}
				script = append(script, strings.TrimRight(strings.TrimPrefix(raw, indent), " \t\r"))
			}
			continue
		}
		if line == "" {
			continue
		}
		if m := taskLine.FindStringSubmatch(line); m != nil {
			flush()
			// "**1** name" has no name inside the bold; a name may follow it.
			rest := strings.TrimSpace(strings.TrimPrefix(line, m[0]))
			current = &Task{ID: m[1], Name: strings.TrimSpace(m[2]), Done: strings.ContainsAny(line[:strings.Index(line, "]")], "xX")}
			lastField = ""
			if current.Name == "" {
				current.Name = rest
			}
			inScope = false
			continue
		}
		if current == nil {
			continue
		}
		if m := fieldLine.FindStringSubmatch(line); m != nil && !(inScope && current.has(m[1]) && !strings.HasPrefix(line[len(m[1]):], ":")) {
			value := strings.TrimSpace(m[2])
			m[1] = strings.TrimRight(m[1], ": \t")
			inScope = m[1] == "scope"
			lastField = m[1]
			switch m[1] {
			case "serves":
				current.Serves = append(current.Serves, requirementID.FindAllString(value, -1)...)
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
			case "takes":
				current.Takes = value
			case "scope":
				current.Scope = value
			case "check":
				// "check: ```" opens the script block on the same line, the way
				// models often write it; the block runs to the closing fence.
				if strings.HasPrefix(value, "```") && !strings.Contains(strings.TrimPrefix(value, "```"), "```") {
					fence, scriptFor, script, indent = true, current, nil, "\x00"
					break
				}
				if slices.Contains([]string{"|", "|-", ">", ">-"}, value) {
					block, under, script = current, setIn(raw), nil
					break
				}
				current.Check = cleanCheck(value)
				if openQuote(current.Check) {
					current.Check, quoted = value, current
				}
			case "runs":
				current.Runs = cleanCheck(value)
			case "answers":
				current.Answers = append(current.Answers, value)
			case "measure":
				current.Measure = cleanCheck(value)
			case "result":
				current.Result = value
			case "judge":
				current.Judge = value
			case "as a user":
				current.AsUser = value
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
	if fence {
		s.hidden = hidden
	}

	requirements := ReadBlueprint(text).Requirements
	for i := range s.Tasks {
		task := &s.Tasks[i]
		task.Unproved = task.Check == ""
		for _, r := range requirements {
			if slices.Contains(task.Serves, r.ID) {
				// What must be true, without its number, fact and proof: those
				// can be put right without the finished work changing.
				said := slices.Clone(r.Criteria)
				for i := range said {
					if c, ok := ReadCondition(said[i]); ok {
						said[i] = c.Text
					}
					said[i] = listNumber.ReplaceAllString(said[i], "")
				}
				task.Obligation += fmt.Sprintf("%q:%q:%q;", r.ID, r.Text, said)
			}
		}
	}
	return s
}

// has reports a field the task already gives. In a scope note, a sentence
// that goes on with such a word ("check that ...") is the note's own text.
func (t *Task) has(field string) bool {
	switch field {
	case "touches":
		return len(t.Touches) > 0
	case "check":
		return t.Check != ""
	case "judge":
		return t.Judge != ""
	case "needs":
		return len(t.Needs) > 0
	case "serves":
		return len(t.Serves) > 0
	case "as a user":
		return t.AsUser != ""
	case "runs":
		return t.Runs != ""
	case "answers":
		return len(t.Answers) > 0
	case "measure":
		return t.Measure != ""
	case "result":
		return t.Result != ""
	}
	return false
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
	for _, part := range strings.Split(word, ".") {
		if part == "" {
			return false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

// pathMatches reports whether a changed path falls under a touched area.
func pathMatches(touched, changed string) bool {
	touched, changed = strings.TrimSpace(touched), strings.TrimSpace(changed)
	if touched == "" || changed == "" {
		return false
	}
	touched = path.Clean(touched)
	if touched == changed {
		return true
	}
	// A directory covers everything under it.
	return strings.HasPrefix(changed, touched+"/")
}

// openQuote reports a shell command whose quote is not closed yet.
func openQuote(command string) bool {
	var quote rune
	escaped, comment := false, false
	previous := ' '
	for _, r := range command {
		if comment {
			comment = r != '\n'
			previous = r
			continue
		}
		switch {
		case escaped:
			escaped = false
		case quote == 0 && r == '#' && (previous == ' ' || previous == '\t' || previous == '\n' || previous == ';'):
			comment = true // a shell comment: "# don't" opens nothing
		case r == '\\' && quote != '\'':
			escaped = true
		case quote == 0 && (r == '\'' || r == '"'):
			quote = r
		case r == quote:
			quote = 0
		}
		previous = r
	}
	return quote != 0
}

// cleanCheck turns a written check into a command that can actually run. Models
// write real prose inside "check:", with backticks and sentences around it. The
// owner still reads the same line; the engine needs the command in it.
func cleanCheck(value string) string {
	value = strings.TrimSpace(value)
	// "Run `go test ./...` and see it pass": the first backticked span is the
	// command. The rule looks only at the text, so a plan reads the same on
	// every machine; the card shows the exact command before approval.
	if at := strings.Index(value, "`"); at >= 0 {
		if end := strings.Index(value[at+1:], "`"); end > 0 {
			return strings.TrimSpace(value[at+1 : at+1+end])
		}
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

// AddTouches adds files to the list a task may change, in the plan's own text.
func AddTouches(text, id string, files []string) string {
	lines := strings.Split(text, "\n")
	inTask := false
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if m := taskLine.FindStringSubmatch(line); m != nil {
			inTask = m[1] == id
		} else if m := fieldLine.FindStringSubmatch(line); inTask && m != nil && m[1] == "touches" {
			lines[i] = strings.TrimRight(raw, " \t\r,") + ", " + strings.Join(files, ", ")
			break
		}
	}
	return strings.Join(lines, "\n")
}

// Validate rejects blueprints whose task order cannot be evaluated reliably.
func (s Spec) Validate() error {
	if s.hidden != "" {
		return fmt.Errorf("a ``` block is opened and never closed, so task %s and what follows were not read; close it", s.hidden)
	}
	ids := make(map[string]bool, len(s.Tasks))
	for _, task := range s.Tasks {
		if ids[task.ID] {
			return fmt.Errorf("the blueprint lists task %s more than once", task.ID)
		}
		ids[task.ID] = true
	}
	for _, task := range s.Tasks {
		// A fence left in a check means its block was never closed or read.
		if strings.Contains(task.Check, "```") {
			return fmt.Errorf("task %s's check still holds a ``` fence; write the command on the check: line, or as a script in a ``` block that is closed", task.ID)
		}
		if openQuote(task.Check) {
			return fmt.Errorf("task %s's check opens a quote that never closes; close it, or write the script in a ``` block", task.ID)
		}
		if err := task.observedFault(); err != nil {
			return fmt.Errorf("task %s's %w", task.ID, err)
		}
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
