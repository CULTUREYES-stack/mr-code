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
}

// Rule is a project rule the plan follows, quoted from the file it came from.
type Rule struct {
	Quote, File string
	Line        int
	Note        string
}

// Blueprint is a plan's parts besides its tasks.
type Blueprint struct {
	Study        []string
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
	// ShipsUnread is a command on the Ships line that nothing says makes it.
	ShipsUnread string
	SaysShips   bool
}

var (
	requirementLine = regexp.MustCompile(`^(?:[-*]\s*)?(?:#+\s*)?\**\s*(R\d+)\s*[.:)]?\s*\**\s*[.:—–-]?\s*(.*)$`)
	criterionLine   = regexp.MustCompile(`(?i)^(?:[-*]\s*|\d+[a-z]?[.)]\s*)?when\b.*\bthen\b`)
	ruleQuote       = regexp.MustCompile("^(?:[-*]\\s*)?[\"“`](.+?)[\"”`]\\s*[—–-]+\\s*([^\\s:]+?):(\\d+)\\s*(.*)$")
	requirementID   = regexp.MustCompile(`R\d+`)
)

// sectionOf names the part a heading opens, or "".
var partPrefix = regexp.MustCompile(`^(part\s+\d+\s*[—–:.-]\s*|\d+[.)]\s*)`)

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
	switch {
	case strings.HasPrefix(h, "project rules"):
		return "rules"
	case strings.HasPrefix(h, "not in this plan"), strings.Contains(h, "out of scope"):
		return "not"
	case h == "study":
		return "study"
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
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "# ") {
			continue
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
		case "requirements":
			if m := requirementLine.FindStringSubmatch(line); m != nil && !criterionLine.MatchString(line) {
				b.Requirements = append(b.Requirements, Requirement{ID: m[1], Text: strings.Trim(m[2], "* ")})
				continue
			}
			if len(b.Requirements) == 0 {
				continue
			}
			r := &b.Requirements[len(b.Requirements)-1]
			if criterionLine.MatchString(line) {
				r.Criteria = append(r.Criteria, item)
			} else if len(r.Criteria) > 0 {
				r.Criteria[len(r.Criteria)-1] += " " + line
			} else {
				r.Text = strings.TrimSpace(r.Text + " " + line)
			}
		case "design":
			b.readShips(item)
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
	return b
}

var (
	shipsLine = regexp.MustCompile(`(?i)^\**(never ships|ships)\s*:?\**\s*:?\s*(.*)$`)
	madeBy    = regexp.MustCompile("(?i)[,;]?\\s*\\(?(?:is |are )?(?:made|built|created|produced|generated|packed|written)\\b[^`]*\\b(?:by|with|using)\\b[^`]*`([^`]+)`.*$")
	// aCommand is a program with something after it, in code marks.
	aCommand  = regexp.MustCompile("`([\\w./-]+ [^`]+)`")
	inMarks   = regexp.MustCompile("`([^`]+)`")
	inBracket = regexp.MustCompile(`\([^)]*\)`)
	// handsOver is a plan that builds, packs or releases something.
	handsOver = regexp.MustCompile(`(?i)\b(release|publish|deploy|bundle|run build)\b|(^|[\s/"'=(])(dist|\.next|\.output)(/|["'\s)]|$)`)
)

// readShips reads the Design's lines on what is handed over.
func (b *Blueprint) readShips(item string) {
	m := shipsLine.FindStringSubmatch(item)
	if m == nil {
		return
	}
	value, never := m[2], strings.EqualFold(m[1], "never ships")
	if by := madeBy.FindStringSubmatch(value); by != nil && !never {
		b.ShipsBy, value = strings.TrimSpace(by[1]), madeBy.ReplaceAllString(value, "")
	}
	if cmd := aCommand.FindStringSubmatch(value); cmd != nil && !never && b.ShipsBy == "" {
		b.ShipsUnread = cmd[1]
	}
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
		if never || !marked || !strings.Contains(part, " ") {
			parts = append(parts, part)
		}
	}
	for _, path := range parts {
		if path = strings.TrimRight(strings.TrimLeft(path, "`\"' \t"), "`\"'. \t"); path != "" && strings.Trim(path, "—–-") != "" && !strings.EqualFold(path, "nothing") && !strings.EqualFold(path, "none") {
			paths = append(paths, path)
		}
	}
	if never {
		b.NeverShips, b.SaysShips = append(b.NeverShips, paths...), true
	} else {
		b.Ships = append(b.Ships, paths...)
	}
}

// Complete says what a drafted blueprint lacks, or nil: every part written,
// every requirement with criteria and served by a task, every task serving one.
func Complete(text string) error {
	b, s := ReadBlueprint(text), Parse(text)
	var gaps []string
	if len(b.Requirements) == 0 {
		gaps = append(gaps, "a Requirements part (each line '- **R1** what must be true', with 'WHEN … THEN …' criteria under it)")
	}
	if len(b.Design) == 0 {
		gaps = append(gaps, "a Design part (every decision taken and why, and what stays unchanged)")
	}
	if len(s.Tasks) == 0 {
		gaps = append(gaps, "a Tasks part")
	}
	if !b.SaysShips && slices.ContainsFunc(s.Tasks, func(t Task) bool { return handsOver.MatchString(strings.Join(t.Touches, "\n") + "\n" + t.Check) }) {
		gaps = append(gaps, "what never ships: this plan makes something people are handed, so the Design says it on one line, '- Never ships: ' and the files, folders or patterns that are secret from the people who get it, no word of which may be in it (not the files whose words it shows, nor the script that makes it), or — when nothing is secret; with '- Ships: <folder>, made by `<the command that only builds it>`' above it")
	}
	known := map[string]bool{}
	for _, r := range b.Requirements {
		known[r.ID] = true
		if len(r.Criteria) == 0 {
			gaps = append(gaps, fmt.Sprintf("criteria for %s ('WHEN … THEN …' lines)", r.ID))
		}
	}
	served := map[string]bool{}
	for _, t := range s.Tasks {
		ids := t.Serves
		if len(ids) == 0 {
			gaps = append(gaps, fmt.Sprintf("a 'serves:' line on task %s naming the requirements it is for", t.ID))
		}
		for _, id := range ids {
			if !known[id] {
				gaps = append(gaps, fmt.Sprintf("requirement %s, which task %s serves", id, t.ID))
			}
			served[id] = true
		}
	}
	for _, r := range b.Requirements {
		if !served[r.ID] {
			gaps = append(gaps, fmt.Sprintf("a task that serves %s", r.ID))
		}
	}
	if len(gaps) == 0 {
		return nil
	}
	return fmt.Errorf("the blueprint is missing %s", strings.Join(gaps, "; "))
}
