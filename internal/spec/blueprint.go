package spec

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Requirement is what must be true, with the criteria that show it is.
type Requirement struct {
	ID       string
	Text     string
	Criteria []string
	// Conditions are the numbered criteria: what each says, the fact it rests
	// on and the tasks whose checks show it.
	Conditions []Condition
}

// Condition is one numbered thing the plan promises. C is the plan's own; K
// and F come from the approved design, in its words.
type Condition struct {
	ID, Text, Because string
	Proof             []string
}

// Rule is a project rule the plan follows, quoted from the file it came from.
type Rule struct {
	Quote, File string
	Line        int
	Note        string
}

// Blueprint is a plan's parts besides its tasks.
type Blueprint struct {
	Study []string
	// Findings and Located open the plan of a fix, in place of requirements.
	Findings, Located []string
	// Stays is what the fix must leave as it is.
	Stays        []string
	Requirements []Requirement
	Design       []string
	Rules        []Rule
	RulesNote    []string
	NotInPlan    []string
	// What people are handed, the command that only builds it, and the files
	// whose content and names never go with it.
	Ships      []string
	ShipsBy    string
	NeverShips []string
	// UsedBy is how who gets it uses it, with only what ships there.
	UsedBy string
	// Data is what the work reads and never changes, approved with the plan.
	Data     []string
	SaysData bool
	// ShipsUnread is a command on the Ships line that nothing says makes it.
	ShipsUnread string
	SaysShips   bool
}

var (
	requirementLine = regexp.MustCompile(`^(?:[-*]\s*)?(?:#+\s*)?\**\s*(R\d+)\s*[.:)]?\s*\**\s*[.:—–-]?\s*(.*)$`)
	criterionLine   = regexp.MustCompile(`(?i)^(?:[-*]\s*|\d+[a-z]?[.)]\s*)?when\b.*\bthen\b`)
	conditionLine   = regexp.MustCompile(`^(?:[-*]\s*|\d+[a-z]?[.)]\s*)?\*\*([CKF]\d+)\.?\*\*\s*[.:—–-]?\s*(.*)$`)
	listNumber      = regexp.MustCompile(`^\d+[a-z]?[.)]\s*`)
	becauseField    = regexp.MustCompile(`(?i)\bbecause:`)
	proofField      = regexp.MustCompile(`(?i)\bproof:`)
	taskNumber      = regexp.MustCompile(`\d+(?:\.\d+)*`)
	ruleQuote       = regexp.MustCompile("^(?:[-*]\\s*)?[\"“`](.+?)[\"”`]\\s*[—–-]+\\s*([^\\s:]+?):(\\d+)\\s*(.*)$")
	requirementID   = regexp.MustCompile(`R\d+`)
)

var partPrefix = regexp.MustCompile(`^(part\s+\d+\s*[—–:.-]\s*|\d+[.)]\s*)`)

// partName reports a heading that is only the name of a part.
func partName(line string) bool {
	switch strings.ToLower(strings.Trim(line, "#*: ")) {
	case "study", "requirements", "design", "tasks", "not in this plan":
		return true
	}
	return false
}

// sectionOf names the part a heading opens, or "".
func sectionOf(line string) string {
	marked := strings.HasPrefix(line, "#") || strings.HasSuffix(line, ":") || strings.HasPrefix(strings.ToLower(line), "part ")
	h := partPrefix.ReplaceAllString(strings.ToLower(strings.Trim(line, "#*: ")), "")
	h = strings.Trim(h, "*: ")
	if !marked {
		switch h {
		case "requirements", "design", "tasks", "not in this plan", "project rules for this plan":
		default:
			return ""
		}
	}
	if !strings.HasPrefix(line, "#") && !strings.HasPrefix(strings.ToLower(line), "part ") && len(strings.Fields(h)) > 2 &&
		(strings.HasPrefix(h, "requirement") || strings.HasPrefix(h, "design") || strings.HasPrefix(h, "task")) {
		return "" // A sentence that ends in a colon, such as "Tasks that exist today:".
	}
	switch {
	case strings.HasPrefix(h, "project rules"):
		return "rules"
	case strings.HasPrefix(h, "not in this plan"), strings.Contains(h, "out of scope"):
		return "not"
	case h == "study":
		return "study"
	case strings.HasPrefix(line, "#") && (h == "findings" || h == "located"):
		return h
	case strings.HasPrefix(line, "#") && h == "stays as it is":
		return "stays"
	case strings.HasPrefix(h, "requirement"):
		return "requirements"
	case strings.HasPrefix(h, "design"):
		return "design"
	case strings.HasPrefix(h, "task"):
		return "tasks"
	}
	return ""
}

// ReadBlueprint reads the parts of a plan that are not tasks.
func ReadBlueprint(text string) Blueprint {
	var b Blueprint
	section := ""
	// ships is the line in the Design on what is handed over, with the lines
	// that go on from it; deep is how far in it begins.
	ships, deep := "", 0
	closeShips := func() {
		b.readShips(ships)
		ships = ""
	}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "# ") && !partName(line) {
			continue
		}
		if section != "design" || strings.HasPrefix(line, "#") {
			closeShips()
		}
		if s := sectionOf(line); s != "" {
			section = s
			continue
		}
		if taskLine.MatchString(line) {
			section = "tasks"
			continue
		}
		item := strings.TrimSpace(strings.TrimLeft(line, "-*• "))
		switch section {
		case "study":
			b.Study = append(b.Study, item)
		case "findings":
			b.Findings = append(b.Findings, item)
		case "located":
			b.Located = append(b.Located, item)
		case "stays":
			b.Stays = append(b.Stays, item)
		case "requirements":
			if m := requirementLine.FindStringSubmatch(line); m != nil && !criterionLine.MatchString(line) {
				b.Requirements = append(b.Requirements, Requirement{ID: m[1], Text: strings.Trim(m[2], "* ")})
				continue
			}
			if len(b.Requirements) == 0 {
				continue
			}
			r := &b.Requirements[len(b.Requirements)-1]
			if conditionLine.MatchString(line) {
				r.Criteria = append(r.Criteria, line)
			} else if criterionLine.MatchString(line) {
				r.Criteria = append(r.Criteria, item)
			} else if len(r.Criteria) > 0 {
				r.Criteria[len(r.Criteria)-1] += " " + line
			} else {
				r.Text = strings.TrimSpace(r.Text + " " + line)
			}
		case "design":
			in := len(raw) - len(strings.TrimLeft(raw, " \t"))
			bullet := item != line && !strings.HasPrefix(line, "**")
			switch {
			case shipsLine.MatchString(item) || dataNames.MatchString(item):
				closeShips()
				ships, deep = item, in
			case ships != "" && bullet && in > deep:
				ships += ", " + item
			case ships != "" && !bullet && !namedLine.MatchString(line):
				ships += " " + item
			default:
				closeShips()
			}
			if strings.HasPrefix(line, "-") || strings.HasPrefix(line, "*") || strings.HasPrefix(line, "•") || len(b.Design) == 0 {
				b.Design = append(b.Design, item)
			} else {
				b.Design[len(b.Design)-1] += " " + line
			}
		case "rules":
			if m := ruleQuote.FindStringSubmatch(line); m != nil {
				var n int
				fmt.Sscan(m[3], &n)
				b.Rules = append(b.Rules, Rule{Quote: m[1], File: m[2], Line: n, Note: strings.TrimSpace(strings.TrimLeft(m[4], "—–-:· "))})
			} else {
				b.RulesNote = append(b.RulesNote, item)
			}
		case "not":
			b.NotInPlan = append(b.NotInPlan, item)
		}
	}
	for i := range b.Requirements {
		r := &b.Requirements[i]
		for _, said := range r.Criteria {
			if c, ok := ReadCondition(said); ok {
				r.Conditions = append(r.Conditions, c)
			}
		}
	}
	closeShips()
	return b
}

// ReadCondition reads one numbered condition. Its proof ends at a bracket,
// where a design's own words on how it is shown may follow.
func ReadCondition(line string) (Condition, bool) {
	m := conditionLine.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return Condition{}, false
	}
	c, text := Condition{ID: m[1]}, m[2]
	because, proof := becauseField.FindStringIndex(text), proofField.FindStringIndex(text)
	end := len(text)
	if because != nil {
		stop := len(text)
		if proof != nil && proof[0] > because[0] {
			stop = proof[0]
		}
		c.Because, end = strings.TrimSpace(text[because[1]:stop]), because[0]
	}
	if proof != nil {
		stop := len(text)
		if because != nil && because[0] > proof[0] {
			stop = because[0]
		}
		tasks, _, _ := strings.Cut(text[proof[1]:stop], "(")
		c.Proof, end = taskNumber.FindAllString(tasks, -1), min(end, proof[0])
	}
	c.Text = strings.TrimSpace(text[:end])
	return c, true
}

// Conditions are all numbered conditions of a plan, in its order.
func (b Blueprint) Conditions() []Condition {
	var all []Condition
	for _, r := range b.Requirements {
		all = append(all, r.Conditions...)
	}
	return all
}

// Unproven says which conditions nothing would show: one with no fact under
// it, or no task whose check or judgment shows it.
func Unproven(b Blueprint, s Spec) []string {
	var gaps []string
	seen := map[string]bool{}
	for _, r := range b.Requirements {
		for _, c := range r.Conditions {
			if seen[c.ID] {
				gaps = append(gaps, "a number of its own for the second "+c.ID)
			}
			seen[c.ID] = true
			if c.Text == "" && c.ID[0] != 'C' {
				gaps = append(gaps, c.ID+" in an approved design: there is none by that name")
				continue
			}
			if c.ID[0] == 'C' && !criterionLine.MatchString(c.Text) {
				gaps = append(gaps, "WHEN … THEN … in "+c.ID)
			}
			if c.Because == "" {
				gaps = append(gaps, "'because:' and the fact it rests on in "+c.ID)
			}
			if len(c.Proof) == 0 {
				gaps = append(gaps, "'proof:' and the task whose check shows it in "+c.ID)
			}
			for _, id := range c.Proof {
				if t, ok := s.Task(id); !ok {
					gaps = append(gaps, fmt.Sprintf("task %s, which %s names as its proof", id, c.ID))
				} else if t.Check == "" && t.Judge == "" {
					gaps = append(gaps, fmt.Sprintf("a check on task %s, the proof of %s", id, c.ID))
				} else if !slices.Contains(t.Serves, r.ID) {
					gaps = append(gaps, fmt.Sprintf("%s on task %s's 'serves:' line, since it proves %s", r.ID, id, c.ID))
				}
			}
		}
	}
	return gaps
}

var (
	shipsLine = regexp.MustCompile(`(?i)^\**(never ships|ships)\s*:?\**\s*:?\s*(.*)$`)
	// namedLine begins a line of its own, such as "Storage: one file".
	namedLine = regexp.MustCompile(`^\**\p{L}[\p{L} ]{0,40}\**:`)
	dataNames = regexp.MustCompile(`(?i)^\**approved data\s*:?\**\s*:?\s*(.*)$`)
	madeBy    = regexp.MustCompile("(?i)[,;]?\\s*\\(?(?:is |are )?(?:made|built|created|produced|generated|packed|written)\\b[^`]*\\b(?:by|with|using)\\b[^`]*`([^`]+)`.*$")
	usedBy    = regexp.MustCompile("(?i)[,;]?\\s*(?:and\\s+)?\\bused\\s+(?:by|with)\\b[^`]*`([^`]+)`")
	// aCommand is a program with something after it, in code marks.
	aCommand  = regexp.MustCompile("`([\\w./-]+ [^`]+)`")
	inMarks   = regexp.MustCompile("`([^`]+)`")
	inBracket = regexp.MustCompile(`\([^)]*\)`)
	// handsOver is a plan that builds, packs or releases something.
	handsOver = regexp.MustCompile(`(?i)\b(release|publish|deploy|bundle|run build)\b|(^|[\s/"'=(])(dist|\.next|\.output)(/|["'\s)]|$)`)
)

// namedPaths are the paths a Design line names. every keeps words that are no
// path too, for the plan to be refused over.
func namedPaths(value string, every bool) []string {
	var paths []string
	// What stands in code marks is the path; the words around it explain it.
	var parts []string
	marked := inMarks.MatchString(value)
	for _, part := range strings.Split(inBracket.ReplaceAllString(value, ""), ",") {
		if named := inMarks.FindAllStringSubmatch(part, -1); named != nil {
			for _, m := range named {
				parts = append(parts, m[1])
			}
			continue
		}
		part, _, _ = strings.Cut(strings.TrimSpace(part), " — ")
		// Words after what ships are no file of it. What never ships stays, for
		// the plan to be refused over: nothing private is dropped in silence.
		if every || !marked || !strings.Contains(part, " ") {
			parts = append(parts, part)
		}
	}
	for _, path := range parts {
		if path = strings.TrimRight(strings.TrimLeft(path, "`\"' \t"), "`\"'. \t"); path != "" && strings.Trim(path, "—–-") != "" && !strings.EqualFold(path, "nothing") && !strings.EqualFold(path, "none") {
			paths = append(paths, path)
		}
	}
	return paths
}

// readShips reads the Design's lines on what is handed over and what data it
// reads.
func (b *Blueprint) readShips(item string) {
	if m := dataNames.FindStringSubmatch(item); m != nil {
		b.Data, b.SaysData = append(b.Data, namedPaths(m[1], true)...), true
		return
	}
	m := shipsLine.FindStringSubmatch(item)
	if m == nil {
		return
	}
	value, never := m[2], strings.EqualFold(m[1], "never ships")
	if by := usedBy.FindStringSubmatch(value); by != nil && !never {
		b.UsedBy, value = strings.TrimSpace(by[1]), usedBy.ReplaceAllString(value, "")
	}
	if by := madeBy.FindStringSubmatch(value); by != nil && !never {
		b.ShipsBy, value = strings.TrimSpace(by[1]), madeBy.ReplaceAllString(value, "")
	}
	if cmd := aCommand.FindStringSubmatch(value); cmd != nil && !never && b.ShipsBy == "" {
		b.ShipsUnread = cmd[1]
	}
	paths := namedPaths(value, never)
	if never && strings.Trim(value, "*: ") == "" {
		return // Named and left empty says nothing.
	}
	if never {
		b.NeverShips, b.SaysShips = append(b.NeverShips, paths...), true
	} else {
		b.Ships = append(b.Ships, paths...)
	}
}

// IsFix reports the plan of a fix: what was found, where it is, and its tasks.
func (b Blueprint) IsFix() bool {
	return len(b.Requirements) == 0 && len(b.Findings)+len(b.Located) > 0
}

// Complete says what a drafted blueprint lacks, or nil: every part written,
// every requirement with criteria and served by a task, every task serving one.
func Complete(text string) error {
	must, notes := Gaps(text)
	return missing(append(must, notes...))
}

// Gaps are what a drafted blueprint lacks: what it cannot be built or handed
// out without, and what Main is told of and decides on.
func Gaps(text string) (must, gaps []string) {
	b, s := ReadBlueprint(text), Parse(text)
	fix := b.IsFix()
	if fix && len(b.Findings) == 0 {
		gaps = append(gaps, "a Findings part (what is wrong, and what showed it)")
	}
	if fix && len(b.Located) == 0 {
		gaps = append(gaps, "a Located part (each place the fault is in: the file and the lines)")
	}
	if fix && len(b.Stays) == 0 {
		gaps = append(gaps, "a Stays as it is part (what works there today and must keep working)")
	}
	if len(b.Requirements) == 0 && !fix {
		gaps = append(gaps, "a Requirements part (each line '- **R1** what must be true', with numbered conditions under it, each '- **C1** WHEN … THEN … because: … proof: 1')")
	}
	if len(b.Design) == 0 && !fix {
		gaps = append(gaps, "a Design part (every decision taken and why, and what stays unchanged)")
	}
	if len(s.Tasks) == 0 {
		must = append(must, "a Tasks part")
	}
	if !b.SaysShips && slices.ContainsFunc(s.Tasks, func(t Task) bool { return handsOver.MatchString(strings.Join(t.Touches, "\n") + "\n" + t.Check) }) {
		must = append(must, "what never ships: people are handed what this plan makes. One line in the Design: '- Never ships: ' and the private files, folders or patterns, or — when nothing is private. Above it: '- Ships: <folder>, made by `<the command that only builds it>`, used by `<what who gets it runs>`'")
	}
	known := map[string]bool{}
	for _, r := range b.Requirements {
		known[r.ID] = true
		if len(r.Criteria) == 0 || len(r.Criteria) > len(r.Conditions) {
			gaps = append(gaps, fmt.Sprintf("numbered conditions for %s (each '- **C1** WHEN … THEN … because: … proof: 1', with one count through the whole plan)", r.ID))
		}
	}
	gaps = append(gaps, Unproven(b, s)...)
	served := map[string]bool{}
	for _, t := range s.Tasks {
		ids := t.Serves
		if len(ids) == 0 && !fix {
			gaps = append(gaps, fmt.Sprintf("a 'serves:' line on task %s naming the requirements it is for", t.ID))
		}
		for _, id := range ids {
			if !known[id] {
				gaps = append(gaps, fmt.Sprintf("requirement %s, which task %s serves", id, t.ID))
			}
			served[id] = true
		}
		// The live test uses the finished whole, so it has no one join to name.
		if len(t.Needs) > 0 && t.Takes == "" && t.AsUser == "" {
			gaps = append(gaps, fmt.Sprintf("a 'takes:' line on task %s: what it uses from task %s, and the shape both keep to", t.ID, strings.Join(t.Needs, ", ")))
		}
	}
	for _, r := range b.Requirements {
		if !served[r.ID] {
			gaps = append(gaps, fmt.Sprintf("a task that serves %s", r.ID))
		}
	}
	return must, gaps
}

// Lacks is the part of Complete that stops a plan.
func Lacks(text string) error {
	must, _ := Gaps(text)
	return missing(must)
}

func missing(gaps []string) error {
	if len(gaps) == 0 {
		return nil
	}
	return fmt.Errorf("the blueprint is missing %s", strings.Join(gaps, "; "))
}
