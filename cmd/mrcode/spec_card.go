package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"github.com/charmbracelet/lipgloss"
)

// specCard is what the owner approves: the objective, the decisions, what is out
// of scope, and every task next to the command that proves it. One card, one
// decision.
type specCard struct {
	blueprint []byte
	Parts     spec.Blueprint
	// UnusedRules counts the rules files' lines the plan does not quote.
	UnusedRules int
	RulesFiles  []string
	Objective   string
	Decisions   []string
	OutOfScope  []string
	Tasks       []spec.Task
	// Replaces names the open plan this one files away when approved.
	Replaces string
	// Why is why this plan was sent, in the model's two plain lines, and
	// Changes what differs from the open plan, counted by Mr. Code.
	Why, Changes string
	// Kind is "study" or "design" for what comes before a plan, "" for a plan.
	Kind string
	// Straight says why this plan came without a study and a design.
	Straight string
	// Size is how big the change is, small, new or large, and SizeFacts why.
	Size, SizeFacts string
	// Apart is where a design and its study do not name each other.
	Apart string
	// Unread names the advisors who could not read this, and why.
	Unread string
	// KindLine is the project's kind and its facts, read once for the card.
	KindLine string
}

// buildSpecCard reads the draft the planner wrote and turns it into the card.
func (m *model) buildSpecCard() (specCard, error) {
	card, waiting := m.waitingBegin()
	if !waiting {
		var err error
		if card, err = m.buildPlanCard(); err != nil {
			return card, err
		}
	}
	return m.filledCard(card), nil
}

// filledCard adds what stands beside a study, a design or a plan. It is read
// once, as the card is made, and not on every draw.
func (m *model) filledCard(card specCard) specCard {
	card.Unread = m.beginText("unread." + cmp.Or(card.Kind, "plan"))
	if card.Kind == "design" {
		card.Apart = m.beginText("apart.design")
	}
	if card.Kind != "" || m.projectKind() != "" {
		card.KindLine = m.kindLine()
	}
	return card
}

// draftPath is where the plan that waits is kept. The work is the project's:
// while a plan is open only its latest revision waits, in every conversation,
// whichever sent it. With none open each conversation has its own draft.
func (m *model) draftPath() string {
	if marker := m.beginText("revision"); marker != "" {
		if _, open, _, ok := m.openPlan(); ok {
			plan, name, _ := strings.Cut(marker, "\n")
			if plan != open.ID || name == "" || filepath.Base(name) != name {
				return ""
			}
			return filepath.Join(m.stateDir, name)
		}
	}
	if m.sessionPath == "" {
		return ""
	}
	return m.sessionPath + ".draft.md"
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
		return specCard{}, fmt.Errorf("no plan is waiting in this conversation; say what you want")
	}
	if err != nil {
		return specCard{}, fmt.Errorf("the plan could not be read: %w", err)
	}
	text := string(data)
	parsed := spec.Parse(text)
	card := specCard{blueprint: data, Tasks: parsed.Tasks}
	card.Parts = spec.ReadBlueprint(text)
	if !m.launch && m.projectTrusted {
		card.RulesFiles = tools.OtherRules(m.root)
		card.UnusedRules = unusedRuleLines(m.root, text)
	}
	card.Objective, card.Decisions, card.OutOfScope = readSpecSections(text)
	if why, err := os.ReadFile(m.whyPath()); err == nil {
		card.Why = strings.TrimSpace(string(why))
	}
	if straight, err := os.ReadFile(m.beginPath("straight")); err == nil {
		card.Straight = strings.TrimSpace(string(straight))
	}
	card.Size, card.SizeFacts, _ = strings.Cut(m.beginText("size"), "\n")
	if current, old, record, ok := m.openPlan(); ok && current != text {
		card.Changes = m.planChanges(old, parsed) + planDetails(old, parsed) + shipsChange(current, text)
		if gone := conditionChanges(current, text); gone != "" {
			card.Changes += "\n" + gone
		}
		card.Replaces = fmt.Sprintf("%q (%s). Approving this files it with its proof.", record.Name, m.board.Count())
	}
	return card, nil
}

// waitingDraft is what waits for the owner's answer: a study, a design or a
// drafted plan.
func (m *model) waitingDraft() (specCard, bool) {
	card, waiting := m.waitingBegin()
	if !waiting {
		if card, waiting = m.waitingPlan(); !waiting {
			return specCard{}, false
		}
	}
	return m.filledCard(card), true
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
		case strings.HasPrefix(lower, "objective"):
			section = "objective"
			continue
		case strings.HasPrefix(lower, "decision"):
			section = "decisions"
			continue
		case strings.Contains(lower, "out of scope"), strings.Contains(lower, "not in scope"):
			section = "out"
			continue
		case strings.HasPrefix(lower, "task"):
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

// planChoices are the plan card's answers. As in other agents, the owner can
// start and be asked before each change, or start with file changes allowed;
// the second is offered only while changes still ask.
//
// Beside an open plan they can also leave the card and go on with that plan.
func (m *model) planChoices() []string {
	if m.specCard != nil && m.specCard.Replaces != "" {
		return append(m.cardAnswers(), "back")
	}
	return m.cardAnswers()
}

func (m *model) cardAnswers() []string {
	if m.specCard != nil {
		switch {
		case m.specCard.Kind == "study":
			return []string{"start", "straight", "talk", "kind"}
		case m.specCard.Kind == "design":
			return []string{"start", "talk", "kind"}
		case m.specCard.Straight != "":
			// No study or design card came before it to correct the kind on.
			answers := []string{"start", "study", "talk"}
			if m.permissionMode == "" {
				answers = []string{"start", "edits", "study", "talk"}
			}
			if m.specCard.KindLine != "" {
				answers = append(answers, "kind")
			}
			return answers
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
		return m.approveBegin(false)
	}
	open, _, _, _ := m.openPlan()
	fault := m.lockFault(string(m.specCard.blueprint), open)
	if err := m.approveSpec(m.specCard.blueprint); err != nil {
		m.specReview = false
		if fault == "" || m.launch {
			m.addBlock("notice", "Plan", err.Error())
			return nil
		}
		m.addBlock("notice", "Plan", "This plan is not approved: something you had already accepted is missing from it, or nothing would show it. Mr. Code will fix it.")
		return m.goOn("The owner tried to approve the plan, and it was refused: " + fault + ". Fix it and send it again with propose_plan.")
	}
	m.specCard, m.specChoice = nil, 0
	m.tipNow("plan")
	if edits {
		m.permissionMode = "edits"
		m.saveLevel()
	}
	start := "Saved and locked, and written in the project's MRCODE.md. Starting the work."
	if m.board.Total > 0 {
		start = fmt.Sprintf("Saved and locked in the project's MRCODE.md: %s. Starting with task %s. Each task is ticked when its check passes; the plan is proven when all pass together.", tasksWord(m.board.Total), strings.Replace(m.board.Next, " ", ": ", 1))
	}
	if edits {
		start += " File changes go ahead without asking in this project; commands still ask."
	}
	m.addBlock("notice", "Plan approved", start)
	return m.startWork("")
}

// studyFirst sets a plan aside that came without a study: the owner wants the
// work understood and designed before it is planned.
func (m *model) studyFirst() tea.Cmd {
	for _, path := range []string{m.draftPath(), m.beginPath("straight"), m.beginPath("skipped")} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			m.addBlock("notice", "Plan", err.Error())
			return nil
		}
	}
	m.specCard, m.draftReady, m.specReview, m.specChoice = nil, false, false, 0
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

// whyLines say what changed since the owner's last yes, and why.
func whyLines(card specCard, inner int) []string {
	if card.Why == "" && card.Changes == "" {
		return nil
	}
	lines := []string{"  " + accentBold.Render("What changed, and why")}
	for _, part := range strings.Split(strings.TrimSpace(card.Why+"\n"+card.Changes), "\n") {
		for _, line := range wrapText(plainMarks(part), inner) {
			lines = append(lines, "   "+line)
		}
	}
	return append(lines, "")
}

// sizeLines say how big the change is, the facts behind it, and how it is
// worked on.
func (m *model) sizeLines(card specCard, inner int) []string {
	if card.Size == "" {
		return nil
	}
	lines := []string{"  " + accentBold.Render("This change is "+card.Size)}
	for _, fact := range strings.Split(card.SizeFacts, "\n") {
		for _, line := range wrapText(plainMarks(fact), inner) {
			lines = append(lines, "   "+line)
		}
	}
	lines = append(lines, "")
	how := m.cardAllotted(card)
	if len(how) == 0 {
		return lines
	}
	lines = append(lines, "  "+accentBold.Render("How it is worked on"))
	for _, one := range how {
		for _, line := range wrapText(one, inner) {
			lines = append(lines, "   "+line)
		}
	}
	return append(lines, "")
}

// unreadLines warn that advisors the owner set have not read what is on the card.
func unreadLines(unread string, inner int) []string {
	if unread == "" {
		return nil
	}
	lines := []string{"  " + warningStyle.Bold(true).Render("Not read by")}
	for _, one := range strings.Split(unread, "\n") {
		for _, line := range wrapText(plainMarks(one), inner) {
			lines = append(lines, "   "+line)
		}
	}
	return append(lines, "")
}

// kindLines is the project's kind and its facts, on every card.
func kindLines(card specCard, inner int) []string {
	if card.KindLine == "" {
		return nil
	}
	var lines []string
	for _, line := range wrapText(plainMarks(card.KindLine), inner) {
		lines = append(lines, "  "+line)
	}
	return append(lines, "")
}

// teamLines is who works on it, on every card that waits for a yes.
func (m *model) teamLines(inner int) []string {
	team := m.teamShown()
	if len(team) == 0 {
		return nil
	}
	lines := []string{"  " + accentBold.Render("The team")}
	for _, member := range team {
		for _, line := range wrapText(member, inner) {
			lines = append(lines, "   "+line)
		}
	}
	return append(lines, "")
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
		short, rest := shortFirst(card.Kind, string(card.blueprint))
		lines = append(lines, unreadLines(card.Unread, inner)...)
		lines = append(lines, whyLines(card, inner)...)
		if short != "" {
			lines = append(append(lines, beginCardLines(short, inner)...), "")
		}
		if card.Apart != "" {
			lines = append(lines, "  "+warningStyle.Bold(true).Render("Beside its study"))
			for _, line := range wrapText(plainMarks(card.Apart), inner) {
				lines = append(lines, "   "+line)
			}
			lines = append(lines, "")
		}
		lines = append(lines, kindLines(card, inner)...)
		lines = append(append(lines, m.sizeLines(card, inner)...), m.teamLines(inner)...)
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
	lines = append(lines, unreadLines(card.Unread, inner)...)
	lines = append(lines, whyLines(card, inner)...)
	if card.Straight != "" {
		lines = append(lines, "  "+warningStyle.Bold(true).Render("No study of its own, no design"))
		for _, line := range wrapText("Mr. Code goes straight to the plan: "+plainMarks(card.Straight), inner) {
			lines = append(lines, "   "+line)
		}
		lines = append(lines, "")
	}
	lines = append(lines, kindLines(card, inner)...)
	lines = append(append(lines, m.sizeLines(card, inner)...), m.teamLines(inner)...)
	if m.root != "" {
		lines = append(lines, "  "+accentBold.Render("Built in")+"  "+m.shortPaths(m.root), "")
	}
	if card.Replaces != "" {
		lines = append(lines, "  "+warningStyle.Bold(true).Render("Replaces the open plan"))
		for _, line := range wrapText(card.Replaces, inner) {
			lines = append(lines, "   "+line)
		}
		lines = append(lines, "")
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
		var rules []string
		for _, r := range parts.Rules {
			rule := fmt.Sprintf("\"%s\" — %s:%d", r.Quote, r.File, r.Line)
			if r.Note != "" {
				rule += " · " + r.Note
			}
			rules = append(rules, rule)
		}
		if len(card.RulesFiles) > 0 {
			rules = append(rules, parts.RulesNote...)
			lines := fmt.Sprintf("%d lines of %s are", card.UnusedRules, strings.Join(card.RulesFiles, ", "))
			if card.UnusedRules == 1 {
				lines = "1 line of " + strings.Join(card.RulesFiles, ", ") + " is"
			}
			rules = append(rules, lines+" not in this plan.")
		}
		bullets("Project rules for this plan", "§", rules, plain)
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
			for _, line := range wrapText(part, inner-5) {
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

// approveSpec locks the reviewed bytes through the same path for the card and /lock.
func (m *model) approveSpec(blueprint []byte) error {
	if m.launch {
		return errors.New("No project is open yet. Say which project folder this plan is for, and Mr. Code opens it first; the plan is then made and kept inside that project.")
	}
	if err := spec.Parse(string(blueprint)).Validate(); err != nil {
		return err
	}
	open, _, _, _ := m.openPlan()
	if fault := m.lockFault(string(blueprint), open); fault != "" {
		return errors.New("This plan cannot be locked: " + fault + ".")
	}
	guard, err := m.lockWork()
	if err != nil {
		return err
	}
	defer guard.Close()
	if m.sessionPath == "" {
		if err := m.saveSession(m.messages); err != nil {
			return err
		}
	}
	_, old, _, _ := m.openPlan()
	fallen, _ := m.fallenDesign()
	draft, asked := m.draftPath(), spec.Parse(string(blueprint)).ID
	blueprint = []byte(openTicked(string(blueprint), m.tickedWrongly(old, spec.Parse(string(blueprint)))))
	openPlan, openTask := m.sessionPlan, ""
	if openPlan != "" {
		if board, err := m.evaluateSpec(context.Background(), m.readSpec()); err == nil && board.Pending {
			openTask = board.NextID
		}
	}
	record, err := m.lockPlan(blueprint)
	if err != nil {
		return err
	}
	if err := writeState(m.sessionPath+".plan", []byte(record.ID), false); err != nil {
		return err
	}
	m.sessionPlan = record.ID
	removeDraft(draft, asked)
	m.dropDraft(old.ID)
	// The next plan, or a change to this one, is read by the advisors anew.
	_ = os.Remove(m.advisedPath())
	_ = os.Remove(m.whyPath())
	_ = os.Remove(m.sizePath())
	_ = os.Remove(m.planChangePath())
	_ = os.Remove(m.beginPath("straight"))
	_ = os.Remove(m.beginPath("skipped"))
	_ = os.Remove(m.beginPath("redesigned"))
	_ = os.Remove(m.beginPath("design.kept.md"))
	m.carryProof(old, m.readSpec(), fallen)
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
		if len(line)+1+len(word) > width {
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
	return strings.NewReplacer("`", "").Replace(underBold.ReplaceAllString(strings.ReplaceAll(s, "**", ""), "$1$2$3"))
}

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
		"kind":  "The project kind is not right — change it to " + nextKind(m.projectKind()),
		"back":  "No, set this aside and go on with the open plan",
	}
	question := "  Approve this plan? It is kept in this project's MRCODE.md, with a log of each step."
	switch {
	case card.Kind == "study":
		question = "  Is this what you mean, and who it is for?"
		labels["start"], labels["straight"] = "Yes, go on to the map and design", "Yes, and go straight to the plan"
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

// choosePlan answers the plan card with its highlighted choice, from Enter at
// the terminal or a tap on the phone.
func (m *model) choosePlan() tea.Cmd {
	switch m.planChoices()[min(m.specChoice, len(m.planChoices())-1)] {
	case "start":
		return m.approvePlanCard(false)
	case "edits":
		return m.approvePlanCard(true)
	case "straight":
		return m.approveBegin(true)
	case "study":
		return m.studyFirst()
	case "kind":
		if err := m.setProjectKind(nextKind(m.projectKind()), "owner", ""); err != nil {
			m.addBlock("notice", "Project kind", err.Error())
		}
		if m.specCard != nil {
			m.specCard.KindLine = m.kindLine()
		}
		return nil
	case "back":
		said := "The open plan goes on as it was."
		if m.planOutdated() {
			said = "The open plan goes on as it was, with the design it was made for."
		}
		if err := m.setAside(); err != nil {
			m.addBlock("notice", "Plan", err.Error())
			return nil
		}
		m.addBlock("notice", "Set aside", said)
		return m.startWork("")
	}
	m.leaveCard()
	return nil
}
