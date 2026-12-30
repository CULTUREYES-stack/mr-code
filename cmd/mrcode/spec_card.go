package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/charmbracelet/lipgloss"
)

// specCard is what the owner approves: the objective, the decisions, what is out
// of scope, and every task next to the command that proves it. One card, one
// decision.
type specCard struct {
	blueprint  []byte
	Parts      spec.Blueprint
	Objective  string
	Decisions  []string
	OutOfScope []string
	Tasks      []spec.Task
	// Replaces names the open plan this one changes.
	Replaces string
	// Why is why this plan was sent, in the model's two plain lines, and
	// Changes what differs from the open plan, counted by Mr. Code.
	Why, Changes string
	// Kind is "study" or "design" for what comes before a plan, "" for a plan.
	Kind string
	// Straight says why this plan came without a map and design.
	Straight string
	// Size is how big the change is, small, new or large, and SizeFacts why.
	Size, SizeFacts string
	// Unread names the advisors who could not read this, and why.
	Unread string
}

// buildSpecCard is the card of what waits, or why there is none.
func (m *model) buildSpecCard() (specCard, error) {
	if card, waiting := m.waitingDraft(); waiting {
		return card, nil
	}
	card, err := m.buildPlanCard()
	if err != nil {
		return card, err
	}
	return m.filledCard(card), nil
}

// filledCard adds what stands beside a study, a design or a plan. It is read
// once, as the card is made, and not on every draw.
func (m *model) filledCard(card specCard) specCard {
	if card.Kind != "" || !m.factsGone() { // else it is of another chat's plan
		card.Unread = m.beginText("unread." + cmp.Or(card.Kind, "plan"))
	}
	return card
}

// draftPath is where the plan that waits is kept. The work is the project's:
// while a plan is open only its latest revision waits, in every conversation,
// whichever sent it. With none open each conversation has its own draft.
func (m *model) draftPath() string {
	own, _ := m.ownDraft()
	return own
}

// workDraft marks a revision its own work sent, on the way or at its end.
const workDraft = "work"

// ownDraft is where a change to the open plan waits, or a first plan with none
// open, and whether the work sent it. A first plan left in a chat is no change
// to a plan opened since.
func (m *model) ownDraft() (string, bool) {
	if _, open, _, ok := m.openPlan(); ok {
		plan, rest, _ := strings.Cut(m.beginText("revision"), "\n")
		name, by, _ := strings.Cut(rest, "\n")
		if plan != open.ID || name == "" || filepath.Base(name) != name {
			return "", false
		}
		return filepath.Join(m.stateDir, name), by == workDraft
	}
	if m.sessionPath == "" {
		return "", false
	}
	return m.sessionPath + ".draft.md", false
}

// dropDraft removes this conversation's draft of a plan already answered, so
// it never waits again; a draft of anything else stays.
func (m *model) dropDraft(answered string) {
	if m.sessionPath != "" {
		removeDraft(m.sessionPath+".draft.md", answered)
	}
}

// removeDraft removes the draft at path when it is of this plan.
func removeDraft(path, plan string) {
	if data, err := os.ReadFile(path); err == nil && plan != "" && spec.Parse(string(data)).ID == plan {
		_ = os.Remove(path)
	}
}

func (m *model) buildPlanCard() (specCard, error) {
	path := m.draftPath()
	data, err := os.ReadFile(path)
	if path == "" || errors.Is(err, os.ErrNotExist) {
		if m.chooseQuestionWaiting() != nil {
			return specCard{}, errors.New("no plan is written yet: which plan waits for your answer. Say full plan, fix or open")
		}
		return specCard{}, fmt.Errorf("no plan is waiting in this conversation; say what you want")
	}
	if err != nil {
		return specCard{}, fmt.Errorf("the plan could not be read: %w", err)
	}
	text := string(data)
	parsed := spec.Parse(text)
	card := specCard{blueprint: data, Tasks: parsed.Tasks}
	card.Parts = spec.ReadBlueprint(text)
	card.Objective, card.Decisions, card.OutOfScope = readSpecSections(text)
	card.Why, card.Straight = m.beginText("why"), m.beginText("straight")
	card.Size, card.SizeFacts, _ = strings.Cut(m.planSizeText(), "\n")
	if m.factsGone() {
		card.Why, card.Straight, card.Size = "", "", ""
		card.SizeFacts = "What was judged for this plan, such as whether it can be undone, is not kept any more. Ask Mr. Code to send the plan again to see it."
	}
	if current, old, record, ok := m.openPlan(); ok && current != text {
		card.Changes = m.planChanges(old, parsed) + planDetails(old, parsed) + shipsChange(current, text)
		if gone := conditionChanges(current, text); gone != "" {
			card.Changes += "\n" + gone
		}
		card.Replaces = fmt.Sprintf("%q (%s)", record.Name, m.board.Count())
	}
	return card, nil
}

// waitingDraft is what waits for the owner's answer: a study, a design or a
// drafted plan.
func (m *model) waitingDraft() (specCard, bool) {
	card, waiting := m.waitingBegin()
	if _, _, _, open := m.openPlan(); !waiting || open && card.Kind == "study" {
		// The open plan's own comes before something new. With none open a study
		// comes before a plan drafted without it.
		if plan, waits := m.waitingPlan(); waits {
			card, waiting = plan, true
		}
	}
	if !waiting {
		return specCard{}, false
	}
	return m.filledCard(card), true
}

// ownWaits is whether what waits holds the open plan's work. A study does not:
// it belongs to no plan.
func (m *model) ownWaits() bool {
	card, waiting := m.waitingDraft()
	return waiting && card.Kind != "study"
}

// draftWaits is whether one waits, without reading the project for its card.
func (m *model) draftWaits() bool {
	if _, waiting := m.waitingBegin(); waiting {
		return true
	}
	_, waiting := m.waitingPlan()
	return waiting
}

// waitingPlan is a drafted plan in this conversation that the owner has not
// approved yet.
func (m *model) waitingPlan() (specCard, bool) {
	card, err := m.buildPlanCard()
	if err != nil || len(card.Tasks) == 0 {
		return specCard{}, false
	}
	approved, _ := os.ReadFile(m.sessionPath + ".plan")
	id := spec.Parse(string(card.blueprint)).ID
	return card, id != string(approved) && id != m.readSpec().ID
}

var taskBox = regexp.MustCompile(`^- \[[ xX~-]\] `)

// readSpecSections pulls the parts that are not tasks out of the draft, so the
// card shows them rather than making the owner scroll a transcript.
func readSpecSections(text string) (objective string, decisions, outOfScope []string) {
	var section string
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		heading := strings.Trim(line, "#* ")
		if number, remainder, found := strings.Cut(heading, ". "); found {
			if _, err := strconv.Atoi(number); err == nil {
				heading = strings.Trim(remainder, "* ")
			}
		}
		lower := strings.ToLower(strings.TrimRight(heading, ":"))
		lower = strings.TrimSpace(strings.TrimPrefix(lower, "the "))
		// A heading may carry its value on the same line: "Objective: ...".
		if at := strings.Index(heading, ":"); at > 0 {
			head := strings.TrimPrefix(strings.ToLower(strings.Trim(heading[:at], "* ")), "the ")
			value := strings.TrimSpace(strings.TrimPrefix(heading[at+1:], "**"))
			if value != "" {
				switch head {
				case "objective":
					if objective == "" {
						objective = value
					} else {
						objective += " " + value
					}
					section = "objective"
					continue
				case "decision", "decisions", "decisions taken":
					decisions = append(decisions, value)
					section = "decisions"
					continue
				}
			}
		}
		switch {
		case headingLine(line, lower, "objective"):
			section = "objective"
			continue
		case headingLine(line, lower, "decision", "decisions"):
			section = "decisions"
			continue
		case strings.Contains(lower, "out of scope"), strings.Contains(lower, "not in scope"):
			section = "out"
			continue
		case headingLine(line, lower, "task", "tasks"):
			section = "tasks"
			continue
		}
		// The first task ends the sections above it, heading or not.
		if taskBox.MatchString(line) {
			section = "tasks"
			continue
		}
		if strings.HasPrefix(lower, "needs") ||
			strings.HasPrefix(lower, "touches") || strings.HasPrefix(lower, "scope:") ||
			strings.HasPrefix(lower, "check:") || strings.HasPrefix(line, "#") {
			continue
		}
		item := strings.TrimPrefix(strings.TrimPrefix(line, "- "), "* ")
		item = strings.TrimPrefix(item, "• ")
		switch section {
		case "objective":
			if objective == "" {
				objective = item
			} else {
				objective += " " + item
			}
		case "decisions":
			decisions = append(decisions, item)
		case "out":
			outOfScope = append(outOfScope, item)
		}
	}
	return objective, decisions, outOfScope
}

// headingLine says whether a line is a heading for one of these words: marked
// as one, or the word alone. "Task manager for my shop" is a goal.
func headingLine(line, lower string, words ...string) bool {
	marked := strings.HasPrefix(line, "#") || strings.HasPrefix(line, "**") || strings.HasSuffix(line, ":")
	return slices.ContainsFunc(words, func(word string) bool {
		return lower == word || marked && strings.HasPrefix(lower, word)
	})
}

// staysAsIs is what a plan keeps as it is. A fix that names nothing says so.
func (c specCard) staysAsIs() []string {
	if len(c.Parts.Stays) == 0 && c.Parts.IsFix() {
		return []string{"Not said."}
	}
	return c.Parts.Stays
}

func (m *model) planReviewReady() bool {
	return m.specCard != nil && m.draftReady
}

// leaveCard closes the card without an answer; /plan review opens it again.
func (m *model) leaveCard() {
	m.keepCardWords()
	m.specReview, m.cardLeft = false, string(m.specCard.blueprint)
}

func (m *model) planReviewOpen() bool {
	return m.specReview && m.planReviewReady() && m.pending == nil
}

func (m *model) specPageSize() int {
	// Room left after the chat's last lines, the card's title and its answers.
	room := m.height - m.headerRows() - footerRows - 14 - len(m.planChoices())
	if m.cardWriting {
		room -= 2
	}
	// The chat keeps a third of the screen, so what led to the plan stays in
	// sight and scrolls under the wheel; a small screen keeps the plan readable.
	room = max(min(room, 8), room-room/3)
	return max(1, room)
}

// planChoices are the plan card's answers: start and be asked before each
// change, start with file changes allowed while changes still ask or, while a
// plan is open, go on with that plan.
func (m *model) planChoices() []string {
	if _, _, _, open := m.openPlan(); m.specCard != nil && (m.specCard.Replaces != "" || open && m.specCard.Kind == "study") {
		return append(m.cardAnswers(), "back")
	}
	return m.cardAnswers()
}

func (m *model) cardAnswers() []string {
	if m.specCard != nil {
		switch {
		case m.specCard.Kind == "study":
			return []string{"start", "talk"}
		case m.specCard.Kind == "design":
			return []string{"start", "talk"}
		case m.specCard.Straight != "":
			if m.permissionMode == "" {
				return []string{"start", "edits", "study", "talk"}
			}
			return []string{"start", "study", "talk"}
		}
	}
	if m.permissionMode == "" {
		return []string{"start", "edits", "talk"}
	}
	return []string{"start", "talk"}
}

// approvePlanCard locks the plan on the card and starts the work; edits
// first allows file changes for this session.
func (m *model) approvePlanCard(edits bool) tea.Cmd {
	if m.busy {
		return nil
	}
	if m.specCard.Kind != "" {
		return m.approveBegin()
	}
	fault := m.lockFault(string(m.specCard.blueprint), m.openText())
	if err := m.approveSpec(m.specCard.blueprint); err != nil {
		m.specReview = false
		if fault == "" || m.launch {
			m.addBlock("notice", "Plan", err.Error())
			return nil
		}
		m.addBlock("notice", "Plan", "Not approved yet: something you had accepted is missing from it, or nothing would show it. Mr. Code is fixing it.")
		return m.goOn("The owner tried to approve the plan, and it was refused: " + fault + ". Correct only that: propose_plan with changes.")
	}
	m.specCard, m.specChoice = nil, 0
	m.tipNow("plan")
	kept := ""
	if edits {
		m.permissionMode = "edits"
		kept = m.saveLevel()
	}
	start := "Starting the work."
	if m.board.Total > 0 {
		start = tasksWord(m.board.Total) + ". "
		if m.board.Next == "" {
			start += "All of them are built; the final check is next."
		} else {
			start += "Starting with task " + strings.Replace(m.board.Next, " ", ": ", 1) + "."
		}
	}
	if edits {
		start += " File changes go ahead without asking; commands still ask." + kept
	}
	m.addBlock("notice", "Plan approved", start)
	return m.startWork("")
}

// studyFirst sets a plan aside that came without a map and design: the owner wants the
// work understood and designed before it is planned.
func (m *model) studyFirst() tea.Cmd {
	guard, err := m.lockWork()
	if err != nil {
		m.addBlock("notice", "Plan", err.Error())
		return nil
	}
	defer guard.Close()
	studied := m.beginText("study.md") != ""
	paths := []string{m.draftPath(), m.beginPath("skipped")}
	if !studied {
		paths = append(paths, m.beginPath(chosenFile))
	}
	if !m.factsGone() {
		for _, name := range planFacts {
			paths = append(paths, m.beginPath(name))
		}
	}
	if err := removeState(paths...); err != nil {
		m.addBlock("notice", "Plan", err.Error())
		return nil
	}
	m.specCard, m.draftReady, m.specReview, m.specChoice = nil, false, false, 0
	if studied {
		m.addBlock("notice", "Design first", "The plan is set aside. The study you approved stays.")
		return m.goOn("The owner set the plan aside: they want it designed with them first. The approved study stays. Begin with the design (propose_design).")
	}
	m.addBlock("notice", "Study first", "The plan is set aside. Mr. Code starts with you.")
	return m.goOn("The owner set the plan aside: they want this studied and designed with them first. Begin with the study: say back what you understood and ask what you need to know.")
}

// provedBy is the fact under a condition and what shows it.
func provedBy(c spec.Condition, tasks []spec.Task) string {
	var shown []string
	for _, id := range c.Proof {
		for _, task := range tasks {
			if task.ID != id {
				continue
			}
			by, _, _ := strings.Cut(cmp.Or(task.Check, "you judge: "+task.Judge), "\n")
			shown = append(shown, "task "+id+": "+by)
		}
	}
	said := ""
	if c.Because != "" {
		said = "because " + c.Because
	}
	if len(shown) > 0 {
		said = strings.TrimLeft(said+" · proof: "+strings.Join(shown, "; "), " ·")
	}
	return said
}

// cardPart is one thing the owner must know before a yes. The terminal and the
// phone both draw this list, so neither shows what the other does not.
type cardPart struct {
	Head, Text string
	Warn       bool
}

// tellsOwner starts each fact about a change that the owner answers for. The
// others are Mr. Code's own and stay with him.
var tellsOwner = []string{cannotUndo, notKnown, "Not said", dataShown, dataChanged}

// ownerFacts keeps those facts of a change.
func ownerFacts(facts string) (know []string) {
	for _, fact := range strings.Split(facts, "\n") {
		if slices.ContainsFunc(tellsOwner, func(start string) bool { return strings.HasPrefix(fact, start) }) {
			know = append(know, fact)
		}
	}
	return know
}

func (m *model) cardParts(card specCard) (parts []cardPart) {
	add := func(head, text string, warn bool) {
		if text = strings.TrimSpace(text); text != "" {
			parts = append(parts, cardPart{head, text, warn})
		}
	}
	var unread []string
	for _, line := range strings.Split(card.Unread, "\n") {
		name, _, _ := strings.Cut(line, " (")
		unread = append(unread, name)
	}
	add("Not read by", strings.Join(unread, ", "), true)
	add("What changed, and why", strings.TrimSpace(card.Why)+"\n"+strings.TrimSpace(card.Changes), false)
	short, _ := shortFirst(card.Kind, string(card.blueprint))
	add("", short, false)
	know := ownerFacts(card.SizeFacts)
	if card.Straight != "" {
		know = append(know, "It has no map and design of its own.")
	}
	if line := m.unpricedLine(m.team()); line != "" {
		know = append(know, line)
	}
	add("Before you say yes", strings.Join(know, "\n"), true)
	add("Changes the open plan", card.Replaces, true)
	return parts
}

// partLines draws those parts in the terminal.
func partLines(parts []cardPart, inner int) (lines []string) {
	for _, part := range parts {
		if part.Head == "" {
			lines = append(append(lines, beginCardLines(part.Text, inner)...), "")
			continue
		}
		style := accentBold
		if part.Warn {
			style = warningStyle.Bold(true)
		}
		lines = append(lines, "  "+style.Render(part.Head))
		for _, one := range strings.Split(part.Text, "\n") {
			for i, line := range wrapText(plainMarks(one), inner) {
				if head, rest, said := strings.Cut(line, ":"); i == 0 && said && part.Warn {
					switch head {
					case notKnown: // still undecided
						line = errorStyle.Render(head+":") + rest
					case cannotUndo:
						line = warningStyle.Render(head+":") + rest
					}
				}
				lines = append(lines, "   "+line)
			}
		}
		lines = append(lines, "")
	}
	return lines
}

// phoneText is the whole card as the phone draws it.
func (m *model) phoneText(card specCard) string {
	var text []string
	for _, part := range m.cardParts(card) {
		if part.Head != "" {
			text = append(text, "## "+part.Head)
		}
		text = append(text, strings.ReplaceAll(part.Text, "\n", "\n\n"))
	}
	if card.Kind != "" {
		_, rest := shortFirst(card.Kind, string(card.blueprint))
		return strings.Join(append(text, rest), "\n\n")
	}
	list := func(head string, items []string) {
		if len(items) > 0 {
			text = append(text, "## "+head, "- "+plainMarks(strings.Join(items, "\n- ")))
		}
	}
	list("The short study", card.Parts.Study)
	list("Findings", card.Parts.Findings)
	list("Located", card.Parts.Located)
	list("Stays as it is", card.staysAsIs())
	if len(card.Parts.Requirements) > 0 {
		text = append(text, "## Requirements")
		for _, r := range card.Parts.Requirements {
			text = append(text, "**"+r.ID+"** "+plainMarks(r.Text))
			var under []string
			for _, c := range r.Criteria {
				if said, ok := spec.ReadCondition(c); ok {
					c = said.ID + " " + said.Text
					if by := provedBy(said, card.Tasks); by != "" {
						c += " · " + by
					}
				}
				under = append(under, c)
			}
			if len(under) > 0 {
				text = append(text, "- "+strings.Join(under, "\n- "))
			}
		}
		list("Design", card.Parts.Design)
		list("Project rules for this plan", planRules(card.Parts))
		list("Not in this plan", card.Parts.NotInPlan)
	} else {
		if card.Objective != "" {
			text = append(text, "## Goal", card.Objective)
		}
		list("Decisions", card.Decisions)
		list("Not in this plan", card.OutOfScope)
	}
	text = append(text, "## Tasks")
	for _, t := range card.Tasks {
		text = append(text, "**"+t.ID+"  "+plainMarks(t.Name)+"**")
		if t.Scope != "" {
			text = append(text, t.Scope)
		}
		if len(t.Touches) > 0 {
			text = append(text, "Files: "+strings.Join(t.Touches, ", "))
		}
		switch {
		case t.Check != "":
			text = append(text, "Check:\n```\n"+t.Check+"\n```")
		case t.Judge != "":
			text = append(text, "You judge: "+t.Judge)
		default:
			text = append(text, "You judge this one.")
		}
		if t.Observed() != "" {
			text = append(text, "And seen working, "+t.Observed())
		}
	}
	return strings.Join(text, "\n\n")
}

// planRules are the project's own rules the plan quotes.
func planRules(parts spec.Blueprint) (rules []string) {
	for _, r := range parts.Rules {
		rule := fmt.Sprintf("\"%s\" — %s:%d", r.Quote, r.File, r.Line)
		if r.Note != "" {
			rule += " · " + r.Note
		}
		rules = append(rules, rule)
	}
	return append(rules, parts.RulesNote...)
}

// specCardView draws the card, so the owner sees exactly what they approve.
func (m *model) specCardView(card specCard, width int) []string {
	// Text is wrapped once, with its indent counted, so no line spills past
	// the border: the box's content is width-6 wide, and the indent is 3.
	inner := max(20, width-10)
	section := func(name string) string { return "  " + accentBold.Render(name) }
	title := "Plan"
	for _, line := range strings.Split(string(card.blueprint), "\n") {
		if t, ok := strings.CutPrefix(strings.TrimSpace(line), "# "); ok {
			title = plainMarks(t)
			break
		}
	}
	if card.Kind != "" {
		head := assistantStyle.Render("☰ " + title)
		name := beginParts[card.Kind].title
		gap := max(1, width-6-lipgloss.Width(head)-lipgloss.Width(name))
		lines := []string{head + strings.Repeat(" ", gap) + dimStyle.Render(name), ""}
		_, rest := shortFirst(card.Kind, string(card.blueprint))
		lines = append(lines, partLines(m.cardParts(card), inner)...)
		return m.cardWithChoices(append(lines, beginCardLines(rest, inner)...), width, card)
	}
	count := tasksWord(len(card.Tasks))
	if checks := countChecks(card.Tasks); checks == len(card.Tasks) {
		count += " · each with a check"
	} else {
		count += fmt.Sprintf(" · %d with a check", checks)
	}
	head := assistantStyle.Render("☰ " + title)
	gap := max(1, width-6-lipgloss.Width(head)-lipgloss.Width(count))
	lines := []string{head + strings.Repeat(" ", gap) + dimStyle.Render(count), ""}
	lines = append(lines, partLines(m.cardParts(card), inner)...)
	if m.root != "" {
		lines = append(lines, "  "+accentBold.Render("Built in")+"  "+m.shortPaths(m.root), "")
	}
	bullets := func(name, mark string, items []string, style func(...string) string) {
		if len(items) == 0 {
			return
		}
		lines = append(lines, section(name))
		for _, item := range items {
			for i, line := range wrapText(plainMarks(item), inner-2) {
				lead := mark + " "
				if i > 0 {
					lead = "  "
				}
				lines = append(lines, "   "+style(lead+line))
			}
		}
		lines = append(lines, "")
	}
	plain := func(s ...string) string { return strings.Join(s, "") }
	bullets("The short study", "•", card.Parts.Study, plain)
	bullets("Findings", "•", card.Parts.Findings, plain)
	bullets("Located", "•", card.Parts.Located, plain)
	bullets("Stays as it is", "•", card.staysAsIs(), plain)
	if parts := card.Parts; len(parts.Requirements) > 0 {
		lines = append(lines, section("Requirements"))
		for _, r := range parts.Requirements {
			for i, line := range wrapText(plainMarks(r.Text), inner-5) {
				lead := accentBold.Render(fmt.Sprintf("%-4s", r.ID)) + " "
				if i > 0 {
					lead = "     "
				}
				lines = append(lines, "   "+lead+line)
			}
			for _, c := range r.Criteria {
				rests := ""
				if said, ok := spec.ReadCondition(c); ok {
					c, rests = said.ID+" "+said.Text, provedBy(said, card.Tasks)
				}
				for i, line := range wrapText(plainMarks(c), inner-9) {
					lead := "     · "
					if i > 0 {
						lead = "       "
					}
					lines = append(lines, "   "+dimStyle.Render(lead+line))
				}
				if rests != "" {
					for _, line := range wrapText(plainMarks(rests), inner-11) {
						lines = append(lines, "            "+dimStyle.Render(line))
					}
				}
			}
		}
		lines = append(lines, "")
		bullets("Design", "•", parts.Design, plain)
		bullets("Project rules for this plan", "§", planRules(parts), plain)
		bullets("Not in this plan", "–", parts.NotInPlan, dimStyle.Render)
	} else {
		// A plan approved before the full blueprint keeps its old shape.
		if card.Objective != "" {
			lines = append(lines, section("Goal"))
			for _, line := range wrapText(plainMarks(card.Objective), inner) {
				lines = append(lines, "   "+line)
			}
			lines = append(lines, "")
		}
		bullets("Decisions", "•", card.Decisions, plain)
		bullets("Not in this plan", "–", card.OutOfScope, dimStyle.Render)
	}
	lines = append(lines, section("Tasks"))
	for _, t := range card.Tasks {
		mark := dimStyle.Render("○")
		if t.Unproved {
			mark = warningStyle.Render("?")
		}
		lines = append(lines, "   "+mark+" "+accentBold.Render(t.ID)+"  "+plainMarks(t.Name))
		var wires []string
		if len(t.Serves) > 0 {
			wires = append(wires, "serves "+strings.Join(t.Serves, ", "))
		}
		if len(t.Needs) > 0 {
			wires = append(wires, "needs "+strings.Join(t.Needs, ", "))
		}
		if t.Takes != "" {
			wires = append(wires, "takes "+t.Takes)
		}
		if len(wires) > 0 {
			for _, line := range wrapText(strings.Join(wires, " · "), inner-5) {
				lines = append(lines, dimStyle.Render("      "+line))
			}
		}
		if len(t.Touches) > 0 {
			for _, line := range wrapText("files  "+strings.Join(t.Touches, ", "), inner-5) {
				lines = append(lines, dimStyle.Render("      "+line))
			}
		}
		if t.Scope != "" {
			for _, line := range wrapText("scope  "+plainMarks(t.Scope), inner-5) {
				lines = append(lines, dimStyle.Render("      "+line))
			}
		}
		under := "check  none: you judge this one"
		if t.Check != "" {
			under = "check  " + t.Check
		} else if t.Judge != "" {
			under = "check  you judge: " + t.Judge
		}
		if t.Observed() != "" {
			under += "\nand seen working, " + t.Observed()
		}
		// A script keeps its own lines, as it runs.
		for i, part := range strings.Split(under, "\n") {
			if i > 0 {
				part = "       " + part
			}
			for _, line := range strings.Split(ansi.Hardwrap(strings.ReplaceAll(part, "\t", "    "), max(8, inner-5), true), "\n") {
				lines = append(lines, dimStyle.Render("      "+line))
			}
		}
	}
	return m.cardWithChoices(lines, width, card)
}

// cardWithChoices shows one page of the card's lines, its answers under them.
func (m *model) cardWithChoices(lines []string, width int, card specCard) []string {
	body := strings.Split(wrapANSI(strings.Join(lines[2:], "\n"), width-6), "\n")
	lines = append(lines[:2:2], body...)
	page := m.specPageSize()
	if m.height > 0 && len(lines)-2 > page {
		body := lines[2:]
		m.approvalOffset = min(m.approvalOffset, len(body)-page)
		end := m.approvalOffset + page
		lines = append(lines[:2:2], body[m.approvalOffset:end]...)
		more := fmt.Sprintf("   ↓ %d more lines below · PgDn", len(body)-end)
		if end == len(body) {
			more = "   ↑ the start is above · PgUp"
		}
		lines = append(lines, accentStyle.Render(more))
	}
	question, labels := m.planWords(card)
	lines = append(lines, "", "  "+question)
	for i, choice := range m.planChoices() {
		number := fmt.Sprintf("%d. ", i+1)
		if i == min(m.specChoice, len(m.planChoices())-1) {
			lines = append(lines, "  "+accentStyle.Render("❯ "+number)+accentBold.Render(labels[choice]))
		} else {
			lines = append(lines, "    "+dimStyle.Render(number)+labels[choice])
		}
	}
	hint := fmt.Sprintf("  ↑↓ or 1–%d · Space adds your words · Enter confirms · Esc reads the reply", len(m.planChoices()))
	if m.cardWriting {
		lines = append(lines, "", m.questionInput.View())
		hint = "  " + writingHint + " · Esc reads the reply"
	}
	lines = append(lines, "", dimStyle.Render(hint))
	return []string{screenBox(strings.Join(lines, "\n"), width, colAccent)}
}

// openText is the open plan, which a new one is held to, or none.
func (m *model) openText() string {
	open, _, _, _ := m.openPlan()
	return open
}

// ownStart is whether what was judged, studied and chosen goes into the plan
// that is approved. It does not when another study was closed since the plan was
// sent. Beside an open plan it does not when the work corrected itself, nor
// while something new is studied or not chosen yet.
func (m *model) ownStart() bool {
	if of := m.beginText(judgedFor); of != "" && of != filepath.Base(m.sessionPath) {
		return m.beginText(studyPlace) == ""
	}
	if place, _ := m.planMadeFrom(); m.beginText(studyPlace) != place {
		return false
	}
	if _, _, _, open := m.openPlan(); !open {
		return true
	}
	if draft, work := m.ownDraft(); work && fileReadable(draft) {
		return false
	}
	way := m.stageWay()
	return way != studiedWay && way != openPlanKind && m.beginText("study.draft.md")+m.beginText("read.study")+m.beginText("rounds.study") == ""
}

// approveSpec locks the reviewed bytes through the same path for the card and /lock.
func (m *model) approveSpec(blueprint []byte) error {
	if m.launch {
		return errors.New("No project is open yet. Say which project folder this plan is for, and Mr. Code opens it first; the plan is then made and kept inside that project.")
	}
	if err := spec.Parse(string(blueprint)).Validate(); err != nil {
		return err
	}
	guard, err := m.lockWork()
	if err != nil {
		return err
	}
	defer guard.Close()
	// A close that failed is finished first, so this plan begins without the last one's design.
	if err := m.finishClosing(); err != nil {
		return err
	}
	if fault := m.lockFault(string(blueprint), m.openText()); fault != "" {
		return errors.New("This plan cannot be locked: " + fault + ".")
	}
	if m.sessionPath == "" {
		if err := m.saveSession(m.messages); err != nil {
			return err
		}
	}
	before, old, _, _ := m.openPlan()
	fallen, _ := m.fallenDesign()
	draft, _ := m.ownDraft()
	starts := m.ownStart()
	study, judged := m.planMadeFrom()
	if !starts && !fileReadable(m.beginPath(planFrom)) || m.factsGone() && m.beginText(judgedFor) != "" {
		study = ""
	}
	asked := spec.Parse(string(blueprint)).ID
	blueprint = []byte(openTicked(string(blueprint), m.tickedWrongly(old, spec.Parse(string(blueprint)))))
	openPlan, openTask := m.sessionPlan, ""
	if openPlan != "" {
		if board, err := m.evaluateSpec(context.Background(), m.readSpec()); err == nil && board.Pending {
			openTask = board.NextID
		}
	}
	if m.factsGone() {
		for _, name := range append([]string{"size"}, planFacts...) {
			if err := removeState(m.beginPath(name)); err != nil {
				return err
			}
		}
	}
	record, err := m.lockPlan(blueprint, study)
	if err != nil {
		return err
	}
	if err := writeState(m.sessionPath+".plan", []byte(record.ID), false); err != nil {
		return err
	}
	m.sessionPlan = record.ID
	removeDraft(draft, asked)
	m.dropDraft(old.ID)
	if err := m.keepUnknown(record.ID); err != nil {
		return err
	}
	// The next plan, or a change to this one, is read by the advisors anew.
	for _, name := range []string{"rounds.plan", "rounds.design", "read.plan", "read.design", "why", judgedFor, planFrom, planSize, "change.json", "straight", "revision", "redesigned", "design.kept.md"} {
		if err := removeState(m.beginPath(name)); err != nil {
			return err
		}
	}
	if starts {
		if err := m.settleStart(m.beginText("study.draft.md") != "" || m.beginText("judged.json") != judged); err != nil {
			return err
		}
	}
	m.carryProof(old, m.readSpec(), fallen, shipsChange(before, string(blueprint)) != "")
	if err := m.approveData(m.readSpec(), string(blueprint)); err != nil {
		// The plan is locked by now; dataHeld records the data as the work starts.
		m.addBlock("notice", "Approved data", "The plan is approved. Its data could not be recorded yet: "+err.Error()+"\nMr. Code tries again as the work starts, and stops there if it still cannot.")
	}
	m.rememberAgreedRules()
	m.blueprintLocked = true
	m.specCard, m.draftReady = nil, false
	m.specReview = false
	m.reviewing = false
	m.board = taskBoard{}
	// Evaluate once now so the board appears immediately. It is not re-evaluated
	// on every frame; refreshBoard is called only when proof can change.
	ctx, cancel := context.WithTimeout(context.Background(), 750*time.Millisecond)
	m.refreshBoard(ctx)
	cancel()
	m.carryTestsAtStart(openPlan, openTask, record.ID, m.board.NextID)
	return nil
}

func countChecks(tasks []spec.Task) int {
	n := 0
	for _, t := range tasks {
		if t.Check != "" {
			n++
		}
	}
	return n
}

// wrapText breaks a sentence into lines that fit, without a word processor.
func wrapText(text string, width int) []string {
	if width < 8 {
		return []string{text}
	}
	var out []string
	line := ""
	for _, word := range strings.Fields(text) {
		if line == "" {
			line = word
			continue
		}
		if ansi.StringWidth(line)+1+ansi.StringWidth(word) > width {
			out = append(out, line)
			line = word
			continue
		}
		line += " " + word
	}
	if line != "" {
		out = append(out, line)
	}
	return out
}

// plainMarks drops markdown's emphasis and code marks, so the card reads as
// text: "**Files:** `note.py`" shows as "Files: note.py".
func plainMarks(s string) string {
	return strings.NewReplacer("`", "").Replace(underBold.ReplaceAllString(boldMark.ReplaceAllString(s, "$1$2"), "$1$2$3"))
}

// boldMark is a ** that stands at no slash; src/**/x stays as it is.
var boldMark = regexp.MustCompile(`(^|[^/])\*\*([^/]|$)`)

// underBold is __bold__ standing as words; __init__.py in a path stays as it is.
var underBold = regexp.MustCompile(`(^|[\s(])__([^\s_](?:[^_]*[^\s_])?)__([\s.,;:!?)]|$)`)

// planWords is the plan card's question and the words of each answer, the
// same on the terminal and the phone.
func (m *model) planWords(card specCard) (string, map[string]string) {
	labels := map[string]string{
		"start": "Yes, start the work",
		"edits": "Yes, start, and let file changes go ahead without asking",
		"study": "No, study and design it with me first",
		"talk":  "Not yet, keep talking about it",
		"back":  "No, set this aside and go on with the open plan",
	}
	question := "  Approve this plan?"
	switch {
	case card.Kind == "study":
		question = "  Is this what you mean, and who it is for?"
		labels["start"] = "Yes, that is it"
	case card.Kind == "design":
		question = "  Is this how it should be?"
		labels["start"] = "Yes, go on to the plan"
	case m.permissionMode == "":
		labels["start"] = "Yes, start, and ask me before each change"
	}
	return strings.TrimSpace(question), labels
}

// answerPlan answers the plan card and passes on the words written with it.
// open says the card stays, and its words with it.
func (m *model) answerPlan(words string) (cmd tea.Cmd, open bool) {
	talk := m.planChoices()[min(m.specChoice, len(m.planChoices())-1)] == "talk"
	if talk {
		// Its words are sent, not put back in the box.
		m.closeCardWords()
	}
	card := "plan"
	if m.specCard != nil && m.specCard.Kind != "" {
		card = m.specCard.Kind
	}
	cmd = m.choosePlan()
	if m.planReviewOpen() {
		return cmd, true
	}
	if !talk && !m.busy {
		// The answer did not go through; the card's notice says why.
		m.backToBox(words)
		return cmd, false
	}
	m.learnOwner(card, words)
	return withWords(cmd, m.sayWords(words)), false
}

// cardOutdated reports that what waits is no longer what this card shows, and
// shows what waits now. Nothing is answered.
func (m *model) cardOutdated() bool {
	now, waiting := m.waitingDraft()
	if waiting && now.Kind == m.specCard.Kind && string(now.blueprint) == string(m.specCard.blueprint) {
		return false
	}
	m.specCard, m.draftReady, m.specReview, m.specChoice = nil, false, false, 0
	said := "Nothing was answered: what this card showed is no longer waiting."
	if waiting {
		m.specCard, m.draftReady, m.specReview, m.approvalOffset = &now, true, true, 0
		said = "Nothing was answered: this changed since the card opened. Here is what waits now."
	}
	m.addBlock("notice", "Plan", said)
	return true
}

// choosePlan answers the plan card with its highlighted choice, from Enter at
// the terminal or a tap on the phone.
func (m *model) choosePlan() tea.Cmd {
	choice := m.planChoices()[min(m.specChoice, len(m.planChoices())-1)]
	if slices.Contains([]string{"start", "edits", "study", "back"}, choice) && m.cardOutdated() {
		return nil
	}
	switch choice {
	case "start":
		return m.approvePlanCard(false)
	case "edits":
		return m.approvePlanCard(true)
	case "study":
		return m.studyFirst()
	case "back":
		said := "The open plan goes on as it was."
		if m.planOutdated() {
			said = "The open plan goes on as it was, with the design it was made for."
		}
		guard, err := m.lockWork()
		if err == nil {
			err = m.setAside(cmp.Or(m.specCard.Kind, "plan"))
			guard.Close()
		}
		if err != nil {
			m.addBlock("notice", "Plan", err.Error())
			return nil
		}
		m.addBlock("notice", "Set aside", said)
		return m.startWork("")
	}
	m.leaveCard()
	return nil
}
