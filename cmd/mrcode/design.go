package main

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

// A design is shaped by what is being made. Screens, looks and languages are
// asked for only where people meet screens; everything else is designed from
// what goes in to what comes out. Every design says what must stay true and
// what it rests on, so the plan can be held to it and a wrong decision can be
// named.

const (
	mustStay = "What must stay true"
	whenFail = "When something fails"
	decided  = "What was decided"
)

// designPart is one heading of a design and what stands under it.
type designPart struct{ name, ask string }

var (
	wayParts = []designPart{
		{"The way through", "From what goes in to what comes out, step by step, today and after: every command, call, file or page someone meets, what each takes and gives, and where it is kept."},
	}
	screenParts = []designPart{
		{"People and their way through", "- Each kind of person and their path, screen by screen: S1 → S2 → S4."},
		{"Screens", "- **S1** name: what is on it, the exact words a person reads there, and what each part does.\n  states: first time, loading, empty, working, something went wrong, no connection"},
		{"Languages and reading", "Which languages, which direction they read, text size and what is spoken aloud."},
		{"Look", "Colours, type, spacing and the feeling, in exact values."},
		{"Behind the screens", "What is stored and where, the services it calls, and what happens when one fails."},
	}
	failParts = []designPart{
		{whenFail, "- **F1** what goes wrong, and what whoever relies on it gets then. test: how that is shown"},
	}
	everyPart = []designPart{
		{"What may change", "The files and behavior this may touch, and nothing else."},
		{mustStay, "- **K1** what is true before and after. test: how that is shown"},
		{decided, "- **D1** the choice, and the finding of the study it rests on, by its name. instead of: what was turned down, and why. wrong if: what would show it is wrong"},
		{"How you will see it running", "The exact way the owner opens it and tries it, and when during the work they first can."},
		{"Live test as a user", "The finished product as a real person gets it: how they get it, the way to the main thing they came for, what each step must show, and what they meet when something fails.\nWhat publishing needs, and what only the owner can do. This becomes the plan's last task."},
	}
)

// seeScreens is how screens are seen while they are built.
const seeScreens = " See each screen with look_at_app while it is built. A phone app: a web version of the same screens where its framework can make one; where not, say that nobody saw them."

// staysFor is what must stay true most often in each kind of project.
var staysFor = map[string]string{
	"service":     "what each caller gets today, and what is stored",
	"data":        "the source as it was, every row accounted for, the shape its readers take",
	"calculation": "the results known to be right, within the tolerance",
	"ML":          "the same model, data and quality, measured the same way",
	"library":     "every public name and what it does",
	"app":         "what people already do in it, and what they saved",
	"mixed":       "what each part hands the next, and what people already do in it",
}

// designParts are the headings a design has for this kind of project.
func designParts(kind string) []designPart {
	switch {
	case kind == "mixed":
		return slices.Concat(screenParts, wayParts, failParts, everyPart)
	case visualKind(kind):
		return slices.Concat(screenParts, everyPart)
	}
	return slices.Concat(wayParts, failParts, everyPart)
}

// designShape is the whole shape of a design for this kind of project.
func designShape(kind string) string {
	var b strings.Builder
	b.WriteString("# Short name of what is being made")
	for _, part := range designParts(kind) {
		b.WriteString("\n## " + part.name + "\n" + part.ask)
		if part.name == mustStay && staysFor[kind] != "" {
			b.WriteString("\n(here first: " + staysFor[kind] + ")")
		}
		if part.name == "How you will see it running" && visualKind(kind) {
			b.WriteString(seeScreens)
		}
	}
	return b.String()
}

var designLine = regexp.MustCompile(`(?m)^\s*[-*]\s+\*\*([SKFD]\d+)\*\*`)

// designLines are the numbered lines of a design, by name, each with all that
// stands under it.
func designLines(text string) (names []string, body map[string]string) {
	body = map[string]string{}
	at := designLine.FindAllStringSubmatchIndex(text, -1)
	for i, line := range at {
		end := len(text)
		if i+1 < len(at) {
			end = at[i+1][0]
		}
		said, _, _ := strings.Cut(text[line[0]:end], "\n## ")
		name := text[line[2]:line[3]]
		if body[name] == "" {
			names = append(names, name)
		}
		body[name] += strings.Join(strings.Fields(said), " ")
	}
	return names, body
}

// apartFromStudy says where a design and its study do not name each other: a
// finding nothing in the design rests on, and a decision that rests on none.
func apartFromStudy(study, design string) string {
	var findings []string
	for _, line := range strings.Split(studyParts(study, beginParts["study"].sections)["What was found"], "\n") {
		if m := studyLine.FindStringSubmatch(line); m != nil && !saysNone(m[2]) {
			findings = append(findings, strings.TrimSpace(m[1]))
		}
	}
	if len(findings) == 0 {
		return ""
	}
	lower := strings.ToLower(design)
	var apart []string
	for _, name := range findings {
		if !strings.Contains(lower, strings.ToLower(name)) {
			apart = append(apart, "nothing in the design names what the study found on \""+name+"\"")
		}
	}
	names, body := designLines(design)
	for _, name := range names {
		if name[0] == 'D' && !slices.ContainsFunc(findings, func(found string) bool {
			return strings.Contains(strings.ToLower(body[name]), strings.ToLower(found))
		}) {
			apart = append(apart, name+" names no finding of the study")
		}
	}
	if len(apart) == 0 {
		return ""
	}
	return strings.Join(apart, "; ")
}

// numbered holds the lines of one part to what each must say.
func numbered(part, letter, text string, says ...string) error {
	names, body := designLines(text)
	names = slices.DeleteFunc(names, func(name string) bool { return !strings.HasPrefix(name, letter) })
	if len(names) == 0 {
		return fmt.Errorf("\"%s\" lists none. Begin each with \"- **%s1** \", so the plan can be held to it", part, letter)
	}
	for _, name := range names {
		for _, word := range says {
			at := regexp.MustCompile(`(?i)\b` + word + `:`).FindStringIndex(body[name])
			if at == nil || strings.TrimSpace(body[name][at[1]:]) == "" {
				return fmt.Errorf("%s does not say \"%s:\"", name, word)
			}
		}
	}
	return nil
}

// complete says what the design still lacks, so the next version adds that.
func (p beginPart) complete(text, kind string) error {
	found := p.read(text)
	var missing []string
	for _, part := range designParts(kind) {
		if strings.TrimSpace(found[part.name]) == "" {
			missing = append(missing, "\"## "+part.name+"\"")
		}
	}
	if len(missing) > 0 {
		return errors.New("it lacks " + strings.Join(missing, ", ") + ", each a heading with its text under it. The whole shape:\n" + designShape(kind))
	}
	faults := []error{numbered(mustStay, "K", found[mustStay], "test"), numbered(decided, "D", found[decided], "instead of", "wrong if")}
	// Written without being asked for, they are still held to the shape.
	if visualKind(kind) || designLine.MatchString(found["Screens"]) {
		faults = append(faults, numbered("Screens", "S", found["Screens"], "states"))
	}
	if !visualKind(kind) || kind == "mixed" || designLine.MatchString(found[whenFail]) {
		faults = append(faults, numbered(whenFail, "F", found[whenFail], "test"))
	}
	for _, fault := range faults {
		if fault != nil {
			return noted{fault}
		}
	}
	return nil
}

var (
	testField  = regexp.MustCompile(`(?i)\btest:`)
	fieldUnder = regexp.MustCompile(`(?i)^(because|proof):`)
)

// designSays is a K or F line as the plan carries it: the approved words, and
// how the design says it is shown.
func designSays(line string) (text, shown string) {
	line = strings.TrimSpace(designLine.ReplaceAllString(line, ""))
	if at := testField.FindStringIndex(line); at != nil {
		line, shown = line[:at[0]], strings.TrimSpace(line[at[1]:])
	}
	return strings.TrimRight(strings.TrimSpace(line), ". "), shown
}

// heldDesign is the approved design a plan here is held to, or "".
func (m *model) heldDesign() string {
	if m.launch || m.beginText("skipped") != "" {
		return ""
	}
	return m.beginText("design.md")
}

// fromDesign writes the approved words of the design into the plan: the model
// names the line and its proof, and the words are never its own.
func (m *model) fromDesign(plan string) string {
	_, approved := designLines(m.heldDesign())
	lines := strings.Split(plan, "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		c, ok := spec.ReadCondition(lines[i])
		if !ok || c.ID[0] == 'C' || approved[c.ID] == "" {
			out = append(out, lines[i])
			continue
		}
		// Its fact or proof may stand on a line of its own; any other line is
		// not part of it, and stays.
		whole := strings.TrimSpace(lines[i])
		for i+1 < len(lines) {
			next := strings.TrimSpace(lines[i+1])
			if !fieldUnder.MatchString(next) {
				break
			}
			whole, i = whole+" "+next, i+1
		}
		c, _ = spec.ReadCondition(whole)
		text, shown := designSays(approved[c.ID])
		line := "  - **" + c.ID + "** " + text + ". because: the approved design"
		if len(c.Proof) > 0 {
			line += ". proof: " + strings.Join(c.Proof, ", ")
			if shown != "" {
				line += " (" + shown + ")"
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

var designName = regexp.MustCompile(`\b[SKFD]\d+\b`)

// lockFault says why a plan cannot be locked: something of the approved
// design or of the plan before it is gone without a word.
func (m *model) lockFault(body, before string) string {
	b := spec.ReadBlueprint(body)
	has := map[string]bool{}
	for _, c := range b.Conditions() {
		has[c.ID] = true
	}
	var gaps []string
	design := m.heldDesign()
	names, _ := designLines(design)
	if design != "" {
		var lost, unnamed []string
		for _, name := range names {
			switch {
			case name[0] == 'S' && !regexp.MustCompile(`\b`+name+`\b`).MatchString(body):
				unnamed = append(unnamed, name)
			case (name[0] == 'K' || name[0] == 'F') && !has[name]:
				lost = append(lost, name)
			}
		}
		if len(unnamed) > 0 {
			gaps = append(gaps, "it never names "+strings.Join(unnamed, ", ")+" from the approved design. Name each one in the requirement or task that makes it, or, when the owner agreed to leave it out, under \"Not in this plan\" with the reason")
		}
		if len(lost) > 0 {
			gaps = append(gaps, "no condition for "+strings.Join(lost, ", ")+" of the design. Write each under its requirement, such as \"- **"+lost[0]+"** proof: 1\"; the approved words are filled in")
		}
		if m.fromDesign(body) != body {
			gaps = append(gaps, "it words a line of the approved design differently. Send it with propose_plan; the approved words are filled in")
		}
	}
	left := strings.Join(b.NotInPlan, "\n")
	accepted := spec.ReadBlueprint(before).Conditions()
	for _, c := range b.Conditions() {
		known := func(was spec.Condition) bool { return was.ID == c.ID }
		if c.ID[0] != 'C' && c.Text != "" && !slices.Contains(names, c.ID) && (design != "" || !slices.ContainsFunc(accepted, known)) {
			gaps = append(gaps, c.ID+" is not in an approved design. A condition of the plan's own is named C, with WHEN … THEN …")
		}
	}
	var dropped []string
	for _, c := range accepted {
		// A line of the design goes only with the design.
		if (c.ID[0] == 'C' || design == "") && !has[c.ID] && !regexp.MustCompile(`\b`+c.ID+`\b`).MatchString(left) {
			dropped = append(dropped, c.ID+" ("+c.Text+")")
		}
	}
	if len(dropped) > 0 {
		gaps = append(gaps, "it drops "+strings.Join(dropped, "; ")+". Keep each one. One the owner agreed to drop goes under \"Not in this plan\" with the reason")
	}
	return strings.Join(gaps, ". Also, ")
}

// restsOnNothing names the conditions that rest on a line the approved design
// does not have.
func (m *model) restsOnNothing(body string) string {
	design := m.heldDesign()
	if design == "" {
		return ""
	}
	names, _ := designLines(design)
	var gaps []string
	for _, c := range spec.ReadBlueprint(body).Conditions() {
		for _, name := range designName.FindAllString(c.Because, -1) {
			if !slices.Contains(names, name) {
				gaps = append(gaps, c.ID+" rests on "+name+", which the approved design does not have")
			}
		}
	}
	return strings.Join(gaps, "; ")
}

// conditionChanges are the conditions a new plan drops or changes.
func conditionChanges(old, text string) string {
	read := func(text string) (names []string, said map[string]string) {
		said = map[string]string{}
		for _, c := range spec.ReadBlueprint(text).Conditions() {
			names = append(names, c.ID)
			said[c.ID] = c.Text
			if c.Because != "" {
				said[c.ID] += " because: " + c.Because
			}
		}
		return names, said
	}
	names, was := read(old)
	_, now := read(text)
	return lineChanges(names, was, nil, now)
}

// redesignFault holds a design that replaces an approved one, while its plan
// is open, to its reason: which decision fell, and what stands there now.
func (m *model) redesignFault(text, why string) error {
	// After a corrected study there is none: the study is the reason.
	old := m.beginText("design.md")
	if _, _, _, open := m.openPlan(); !open || old == "" {
		return nil
	}
	if strings.TrimSpace(why) == "" {
		return errors.New("the owner approved a design and its plan is open, so say in \"why\" which decision no longer holds, such as D1, and what showed it, or what the owner changed")
	}
	_, was := designLines(old)
	_, now := designLines(text)
	names := regexp.MustCompile(`\bD\d+\b`).FindAllString(why, -1)
	if open, found := m.openCause(m.readSpec().ID, time.Time{}); found && open.Line != "" {
		names = append(names, open.Line)
	}
	for _, name := range names {
		if was[name] == "" {
			return fmt.Errorf("the approved design has no %s", name)
		}
		if was[name] == now[name] {
			return fmt.Errorf("you say %s no longer holds, and the new design still says the same", name)
		}
	}
	return nil
}

// designChanges are the numbered lines a new design drops, changes or adds.
func designChanges(old, text string) string {
	names, was := designLines(old)
	added, now := designLines(text)
	return lineChanges(names, was, added, now)
}

// lineChanges lists numbered lines that are gone, changed or new.
func lineChanges(names []string, was map[string]string, added []string, now map[string]string) string {
	plain := func(line string) string {
		return strings.TrimSpace(designLine.ReplaceAllString(line, ""))
	}
	var out []string
	for _, name := range names {
		switch {
		case now[name] == "":
			out = append(out, "Gone: "+name+" "+plain(was[name]))
		case now[name] != was[name]:
			out = append(out, "Changed: "+name+" was: "+plain(was[name]))
		}
	}
	for _, name := range added {
		if was[name] == "" {
			out = append(out, "New: "+name+" "+plain(now[name]))
		}
	}
	return strings.Join(out, "\n")
}

// namesToPlan tells which lines of the design the plan has to carry.
func namesToPlan(design string) string {
	names, _ := designLines(design)
	var screens, promised []string
	for _, name := range names {
		switch name[0] {
		case 'S':
			screens = append(screens, name)
		case 'K', 'F':
			promised = append(promised, name)
		}
	}
	said := ""
	if len(screens) > 0 {
		said += " Name each of " + strings.Join(screens, ", ") + " in the task that makes it."
	}
	if len(promised) > 0 {
		said += " Carry each of " + strings.Join(promised, ", ") + " as a condition under the requirement it belongs to, only its name and proof, such as \"- **" + promised[0] + "** proof: 1\"; The approved words are filled in."
	}
	return said
}

// designOfPlan is the design the owner approved last, also after a corrected
// study took it away from an open plan.
func (m *model) designOfPlan() string {
	if text := m.beginText("design.md"); text != "" {
		return text
	}
	return m.beginText("design.kept.md")
}

// holdForDesign holds the open plan while the owner's new design has no plan
// of its own yet, and keeps the design that plan was made for.
func (m *model) holdForDesign() error {
	_, plan, _, open := m.openPlan()
	if !open || m.planOutdated() {
		return nil
	}
	if err := writeState(m.beginPath("design.kept.md"), []byte(m.designOfPlan()), false); err != nil {
		return err
	}
	return writeState(m.beginPath("redesigned"), []byte(plan.ID), false)
}

// planOutdated reports an open plan that was made for a design the owner has
// replaced since: nothing is built on it before the revised plan.
func (m *model) planOutdated() bool {
	_, plan, _, open := m.openPlan()
	return open && m.beginText("redesigned") == plan.ID
}

// followDesign is what comes after a corrected design.
const followDesign = "The owner approved a corrected design, and the open plan was made for the one before. Correct the plan's lines that this changes, with propose_plan and changes; the work goes on after the owner's yes."

// followNext is what the open plan waits for: the plan made for the corrected
// design, or the new one the owner chose in its place.
func (m *model) followNext() string {
	if m.nextWay() == fullPlanKind {
		return "The owner chose a full plan in place of the open one, which waits. The new one comes first: its design (propose_design), then the whole plan (propose_plan)."
	}
	return followDesign
}

// planBefore is the open plan a new one is held to: none when the owner chose
// another in its place.
func (m *model) planBefore() string {
	if m.nextWay() == fullPlanKind {
		return ""
	}
	open, _, _, _ := m.openPlan()
	return open
}

// wrongDesign is how the work goes back to a design it shows wrong.
func (m *model) wrongDesign() string {
	if m.beginText("design.md") == "" {
		return ""
	}
	return "- A decision of the design is wrong: propose_design first, naming it and what showed it.\n"
}

// planShape is the plan's format, with the lines the approved design adds.
func (m *model) planShape() string {
	if m.chosen() == fixPlanKind {
		return fixPlanShape
	}
	names, _ := designLines(m.heldDesign())
	names = slices.DeleteFunc(names, func(name string) bool { return name[0] != 'K' && name[0] != 'F' })
	if len(names) == 0 {
		return planFormat + m.observedShape()
	}
	return planFormat + m.observedShape() + "\n- The approved design's " + strings.Join(names, ", ") + " are conditions too, each under the requirement it belongs to, only its name and proof: \"- **" + names[0] + "** proof: 1\". The approved words are filled in."
}

// planGap holds a drafted plan to the one the owner has open and to the one
// waiting in front of them.
func (m *model) planGap(body string) string {
	open := m.planBefore()
	if fault := m.lockFault(body, open); fault != "" {
		return fault
	}
	// A plan by another name is another idea, not a new version of this one.
	name := func(text string) string { return planName(text, spec.Parse(text)) }
	if seen, waiting := m.waitingPlan(); waiting && name(string(seen.blueprint)) == name(body) {
		return m.lockFault(body, string(seen.blueprint))
	}
	return ""
}
