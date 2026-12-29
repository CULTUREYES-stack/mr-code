package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	tea "github.com/charmbracelet/bubbletea"
)

// New work starts with understanding it: a study the owner approves, then a
// map and design the owner approves, and only then the plan. Both belong to
// the project, ride with every turn, and are filed when the work closes.

// beginPart is one of the two pieces that come before a plan.
type beginPart struct {
	kind, title string
	// sections are the headings it must hold, each with something under it.
	sections []string
}

var beginParts = map[string]beginPart{
	"study": {"study", "Study", []string{
		"What you want",
		"What it is made of",
		"What matters most",
		lookedInto,
		"What was found",
		"What follows",
		stillOpen,
	}},
	"design": {"design", "Map and design", designNames()},
}

// The start of each piece of work is one folder, with the same names in each:
// start/ for the work at hand, start/beside/ for what comes next while a plan
// is open.
const besideDir = "beside"

func (m *model) workPath(name string, next bool) string {
	if next {
		return m.beginPath(besideDir + "/" + name)
	}
	return m.beginPath(name)
}

func (m *model) workText(name string, next bool) string {
	if m.stateDir == "" || m.launch {
		return ""
	}
	data, _ := os.ReadFile(m.workPath(name, next))
	return strings.TrimSpace(string(data))
}

func (m *model) beginPath(name string) string {
	return filepath.Join(m.stateDir, "start", filepath.FromSlash(name))
}

func (m *model) beginText(name string) string { return m.workText(name, false) }

// removeState removes these; one that is not there is no error.
func removeState(paths ...string) error {
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// chooseQuestionFile keeps the "which plan" question a run without a screen
// left for the owner.
const chooseQuestionFile = "choose.q"

type chooseQuestion struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
}

// chooseQuestionWaiting is the unanswered "which plan" question, or nil.
func (m *model) chooseQuestionWaiting() *chooseQuestion {
	var q chooseQuestion
	_, _, _, open := m.openPlan()
	if json.Unmarshal([]byte(m.workText(chooseQuestionFile, open)), &q) != nil || q.Question == "" || open && m.nextWay() == "" {
		return nil
	}
	q.Question = m.whichPlan(q.Question)
	return &q
}

// whichPlan ends the question with what each choice does to the plan that is
// open when it is asked.
func (m *model) whichPlan(question string) string {
	const ask = "Which plan?"
	question = strings.TrimSpace(strings.TrimSuffix(question, ask))
	if _, _, record, open := m.openPlan(); open {
		question += fmt.Sprintf("\n%q is open. A full plan replaces it, and it is kept with its proof. A fix goes into it. Open leaves it as it is.", record.Name)
	}
	return strings.TrimSpace(question + "\n" + ask)
}

// askChooseQuestion asks it on a card; the pick is kept and sent on as the
// owner's message.
func (m *model) askChooseQuestion(q *chooseQuestion) tea.Cmd {
	return m.putQuestion(q.Question, q.Options, func(m *model, answer string) tea.Cmd {
		if answer == "" {
			m.status = "Ready"
			return nil // closed: it waits for the owner next time
		}
		if kind := planKindOf(answer); kind != "" {
			if now := m.chooseQuestionWaiting(); now == nil || now.Question != q.Question {
				m.addBlock("notice", "Plan", "Nothing was chosen: what this question was about has changed since. Say what you want.")
				return nil
			}
			if _, err := m.choose(kind); err != nil {
				m.addBlock("notice", "Plan", err.Error())
				return nil
			}
		}
		_, _, _, open := m.openPlan()
		_ = os.Remove(m.workPath(chooseQuestionFile, open))
		return m.sendMessage(answer)
	})
}

// beginStage is what comes next before a plan can be sent: "study", "choose"
// once the study is closed, "design", or "" when the way to the plan is open.
func (m *model) beginStage() string {
	_, _, _, open := m.openPlan()
	way := m.nextWay()
	if !open {
		way = m.stageWay(false)
	}
	switch {
	case m.launch || m.workText("skipped", open) != "" || m.workText("design.md", open) != "":
		return ""
	case way == fullPlanKind:
		return "design"
	case way == studiedWay:
		return "choose"
	case !open && (way == "" || way == judgedWay):
		return "study"
	}
	return ""
}

// stageOf is beginStage for one plan: the open one, sent again with the
// owner's additions, is past "choose".
func (m *model) stageOf(body string, plan spec.Spec) string {
	stage := m.beginStage()
	if text, open, _, ok := m.openPlan(); ok && stage == "choose" && planName(text, open) == planName(body, plan) {
		return ""
	}
	return stage
}

// waitingBegin is a study or a design the owner has not answered yet.
func (m *model) waitingBegin() (specCard, bool) {
	_, _, record, open := m.openPlan()
	for _, next := range []bool{false, true} {
		for _, kind := range []string{"study", "design"} {
			text := m.workText(kind+".draft.md", next)
			if text == "" || next && !open {
				continue
			}
			card := specCard{Kind: kind, Next: next, blueprint: []byte(text), Why: m.workText(kind+".why", next)}
			card.Size, card.SizeFacts, _ = strings.Cut(m.workText("size", next), "\n")
			if old := m.designOfPlan(); kind == "design" && old != "" {
				card.Changes = designChanges(old, text)
			}
			if open && !(next && kind == "study") { // after that study, the owner still chooses
				card.Replaces = record.Name
			}
			return card, true
		}
	}
	return specCard{}, false
}

// beginWaits is whether a study or a design waits that holds the plan sent now.
// One for what comes next never holds what the open plan's work corrects.
func (m *model) beginWaits() bool {
	card, waiting := m.waitingBegin()
	return waiting && !(card.Next && m.working)
}

// waits names what the card holds, in plain words.
func (c specCard) waits() string {
	switch c.Kind {
	case "study":
		return "The study"
	case "design":
		return "The map and design"
	}
	return "The drafted plan"
}

// replacedDesign is the approved design a later study of the same work put
// aside. The one of the work before is kept apart from it.
const replacedDesign = "design.replaced.md"

// clearBegin files what was agreed at the start once its work has closed: the
// next start grows from the texts.
func (m *model) clearBegin() error {
	for _, kind := range []string{"study", "design"} {
		if m.beginText(kind+".md") != "" {
			if err := os.Rename(m.beginPath(kind+".md"), m.beginPath(kind+".before.md")); err != nil {
				return err
			}
		}
	}
	return m.emptyBegin()
}

// outlives are the files of the start that belong to the project, not to one
// piece of work.
var outlives = []string{"kind", "kind.by", "kind.why", "study.before.md", "design.before.md", "plan.before", besideDir, movingDir, closingFile}

// emptyBegin removes everything kept for the work at hand.
func (m *model) emptyBegin() error {
	m.keepSent("", sentPiece{})
	files, err := os.ReadDir(m.beginPath(""))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, file := range files {
		if !slices.Contains(outlives, file.Name()) {
			if err := removeState(m.beginPath(file.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// beginNote carries what was agreed at the start into every turn, and what was
// agreed since for what comes next beside an open plan.
func (m *model) beginNote() string {
	note := m.beginPart("study") + m.beginPart("design")
	if m.nextWay() == "" {
		return note
	}
	for _, kind := range []string{"study", "design"} {
		if text := m.workText(kind+".md", true); text != "" {
			note += fmt.Sprintf("\n\nThe %s the owner approved for what comes next\n- It is not the open plan's.\n\n%s", strings.ToLower(beginParts[kind].title), text)
		}
	}
	return note
}

// beginPart is the study or the design in it.
func (m *model) beginPart(kind string) string {
	name := strings.ToLower(beginParts[kind].title)
	if text := m.beginText(kind + ".md"); text != "" {
		return fmt.Sprintf("\n\nThe %s the owner approved\n- Hold to it in every step.\n\n%s", name, text)
	}
	if text := m.beginText(replacedDesign); kind == "design" && text != "" {
		return "\n\nThe design approved before the study\n- Correct what the study changes.\n\n" + text
	}
	text := m.beginText(kind + ".before.md")
	if text != "" && m.beginStage() != "" {
		return fmt.Sprintf("\n\nThe %s of the work before this\n- Build the next one on it and correct what changed.\n\n%s", name, text)
	}
	return ""
}

// lockedNote is the approved plan as every request carries it.
func lockedNote(blueprint string) string {
	return "\n\nLocked blueprint\n- The owner approved it. " + toOwner + "\n\n" + blueprint
}

// beginRule tells the model where the start stands and what comes next.
func (m *model) beginRule() string {
	shape := "whole, in the shape you get once judge_change and set_project_kind are done."
	if _, judged := m.judgedChange(m.forNext("study")); judged && m.projectKind() != "" {
		shape = "whole, every line of this shape filled:\n" + m.studyShape()
	}
	stage := m.beginStage()
	if stage == "" {
		if m.launch {
			return "" // launchNote says it
		}
		switch m.chosen() {
		case fixPlanKind:
			return "\n- Chosen: a fix. propose_plan, in the shape of a fix."
		case openPlanKind:
			return "\n- Chosen: open. Go on together here, as long as it takes. If it grows into a plan: choose_plan again."
		}
		return "\n- Chosen: a full plan. propose_plan."
	}
	rule := "\n\nProject kind: " + m.projectKind() + "."
	if m.projectKind() == "" {
		rule = "\n\nProject facts\n- Kind: not recorded yet: set_project_kind, from these facts or from the owner.\n" + m.factsForPrompt()
	}
	switch stage {
	case "study":
		rule += "\n\nThe study, with the owner" +
			"\n- Say back what you understood: what it is, who it is for, what must be true when it is done." +
			"\n- Ask the few questions whose answers would change it, and end there." +
			"\n- judge_change says what to find out. What would cost most if wrong comes first." +
			"\n- See it for yourself: read it, try_in_copy, open the page." +
			"\n- Say what you found and what is still open. Talk as often as it takes." +
			"\n- The owner is satisfied: propose_study, " + shape +
			"\n- It ends with what you recommend. Next, separate from it: choose_plan."
	case "choose":
		rule += "\n\nThe study is closed\n- Now, apart from it: choose_plan. Not enough is known: say so and look further."
	default:
		rule += "\n\nThe map and design, with the owner"
		if visualKind(m.projectKind()) {
			rule += "\n- People meet screens here: the skill " + appDesign + ", and the owner's own design skills. Theirs win."
		}
		rule += "\n- Ask what the map needs from them, a few questions at a time, and end there." +
			"\n- The whole way through comes before any task: what may change, what stays, what each decision rests on." +
			"\n- It is settled: propose_design, in this shape:\n" + designShape(m.projectKind())
	}
	return rule
}

// waitingShape is the shape of the study or design that waits, for sending it
// again corrected, also in a chat that never held it.
func (m *model) waitingShape() string {
	card, waits := m.waitingBegin()
	switch {
	case waits && card.Kind == "study":
		return "\n\nIts shape\n" + m.studyShape()
	case waits:
		return "\n\nIts shape\n" + designShape(m.projectKind())
	case m.chosen() == fixPlanKind:
		return fixPlanShape
	}
	return ""
}

// The plan is chosen after the study and apart from it: Mr. Code proposes one
// of these, and the owner has the last word.
const (
	chosenFile = "chosen"

	fullPlanKind = "full"
	fixPlanKind  = "fix"
	openPlanKind = "open"
)

// How far a piece of work has come before the owner chose its plan.
const (
	judgedWay  = "judged"
	studiedWay = "studied"
)

// stageWay reads how far one has come from what is kept of it: judged, studied,
// the kind the owner chose, or "".
func (m *model) stageWay(next bool) string {
	switch {
	case m.workText(chosenFile, next) != "":
		return m.workText(chosenFile, next)
	case m.workText("study.md", next) != "":
		return studiedWay
	case m.workText("judged.json", next) != "":
		return judgedWay
	}
	return ""
}

// wayBeside is how far what comes next beside the open plan has come.
func (m *model) wayBeside() string {
	if _, _, _, open := m.openPlan(); open {
		return m.stageWay(true)
	}
	return ""
}

// nextWay is wayBeside, or "" while the open plan is worked on or corrected.
func (m *model) nextWay() string {
	if m.working || m.correcting() {
		return ""
	}
	return m.wayBeside()
}

// correcting is whether the open plan's own study, design or plan is being
// corrected: a fault was named in it, its card waits, or the plan must still
// follow it.
func (m *model) correcting() bool {
	_, plan, _, open := m.openPlan()
	if !open {
		return false
	}
	if m.beginText("study.draft.md") != "" || m.beginText("design.draft.md") != "" || m.planOutdated() {
		return true
	}
	if path, work := m.ownDraft(); work && fileReadable(path) {
		return true
	}
	_, held := m.openCause(plan.ID, time.Now()) // a question to the owner corrects nothing
	return held
}

// forNext is whether a piece sent now is for what comes next, and not the open
// plan's own.
func (m *model) forNext(kind string) bool {
	_, plan, _, open := m.openPlan()
	if !open || m.working {
		return false
	}
	if kind != "study" {
		return m.nextWay() == fullPlanKind
	}
	// The open plan's own is sent again while it waits, or was found wrong.
	cause, held := m.openCause(plan.ID, time.Now())
	return m.beginText("study.draft.md") == "" && !(held && cause.Where == "study" && !m.studyCorrected(cause))
}

// agreed is the approved study or design that what is written now rests on.
func (m *model) agreed(kind string) string {
	return m.workText(kind+".md", m.nextWay() == fullPlanKind)
}

// chosen is the kind of plan that is written now, or the open one's own.
func (m *model) chosen() string {
	if way := m.nextWay(); way == fullPlanKind || way == openPlanKind {
		return way
	}
	return m.beginText(chosenFile)
}

// skipped is the owner's leave to go without a study or a design.
func (m *model) skipped() string {
	_, _, _, open := m.openPlan()
	return m.workText("skipped", open)
}

func (m *model) setSkipped(why string) error {
	_, _, _, open := m.openPlan()
	return errors.Join(writeState(m.workPath(chosenFile, open), []byte(fullPlanKind), false), writeState(m.workPath("skipped", open), []byte(why), false))
}

// fixIntoPlan is what Main is told when a fix is chosen beside an open plan.
const fixIntoPlan = "\n- Chosen: a fix. It goes into the open plan: propose_plan with changes. What was found, where it is, what must stay as it is, and the task that changes only those lines and checks both. The rest stays, and the work goes on after their yes."

// choose keeps the owner's choice and says what follows from it. Beside an
// open plan a full one takes its place once approved, a fix goes into it, and
// open leaves it as it is.
func (m *model) choose(kind string) (string, error) {
	_, _, _, open := m.openPlan()
	if err := writeState(m.workPath(chosenFile, open), []byte(kind), false); err != nil {
		return "", err
	}
	_ = os.Remove(m.workPath(chooseQuestionFile, open))
	if open && kind != fullPlanKind {
		if err := m.dropNextPlan(); err != nil {
			return "", err
		}
	} else if path, work := m.ownDraft(); open && !work && path != "" {
		_ = os.Remove(path) // a change the owner left for a new plan
	}
	switch {
	case kind == fixPlanKind && open:
		return fixIntoPlan, nil
	case kind == fixPlanKind:
		return fixPlanShape, nil
	}
	return m.beginRule(), nil
}

// closingFile names the plan that is closing, its folder in closed/ and its
// waiting revision, until every step is done. movingDir holds what came next
// on its way to the work at hand.
const (
	closingFile = "closing"
	movingDir   = "moving"
)

// finishClosing does the rest of a close, also one that a stop cut short.
func (m *model) finishClosing() error {
	closing := m.beginText(closingFile)
	if closing == "" {
		return nil
	}
	dir, rest, _ := strings.Cut(closing, "\n")
	revision, name, _ := strings.Cut(rest, "\n")
	dir = filepath.Join(m.stateDir, "closed", filepath.Base(dir))
	if _, _, _, open := m.openPlan(); open { // stopped before it closed: it is still open
		return errors.Join(os.RemoveAll(dir), removeState(m.beginPath(closingFile)))
	}
	if path := filepath.Join(m.stateDir, filepath.Base(revision)); revision != "" && fileReadable(path) {
		// A correction of a plan that is closed corrects nothing any more.
		if err := os.Rename(path, filepath.Join(dir, "revision.md")); err != nil {
			return err
		}
	}
	if _, err := os.Stat(m.beginPath(movingDir)); errors.Is(err, os.ErrNotExist) {
		if err := m.clearBegin(); err != nil {
			return err
		}
		if err := os.Rename(m.beginPath(besideDir), m.beginPath(movingDir)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := m.takeNext(); err != nil {
		return err
	}
	// Its name tells a later plan for the same product from new work.
	if err := writeState(m.beginPath("plan.before"), []byte(name), false); err != nil {
		return err
	}
	// Failed checks and the owner's answers were for this work only.
	if err := errors.Join(os.RemoveAll(filepath.Join(m.stateDir, "failed")), removeState(m.beginPath(closingFile))); err != nil {
		return err
	}
	m.forgetTold()
	return os.RemoveAll(m.beginPath(movingDir))
}

// takeNext makes what came next the work at hand.
func (m *model) takeNext() error {
	moving := func(name string) string { return filepath.Join(m.beginPath(movingDir), name) }
	draft, _ := os.ReadFile(moving("plan.draft.md"))
	sentIn, _ := os.ReadFile(moving("chat"))
	if chat := cmp.Or(strings.TrimSpace(string(sentIn)), filepath.Base(m.sessionPath)); len(draft) > 0 && chat != "." && filepath.Base(chat) == chat {
		path := filepath.Join(m.stateDir, chat+".draft.md") // in the chat that sent it, open here or not
		if err := writeState(path, draft, false); err != nil {
			return err
		}
		if path != m.sessionPath+".draft.md" {
			go m.say("The next plan waits in the conversation that sent it: /sessions opens it.") // also called from the window itself
		}
	}
	if err := removeState(moving("plan.draft.md"), moving("chat")); err != nil {
		return err
	}
	files, err := os.ReadDir(m.beginPath(movingDir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, file := range files {
		if err := os.Rename(moving(file.Name()), m.beginPath(file.Name())); err != nil {
			return err
		}
	}
	return nil
}

// dropNextPlan forgets the design and plan written for what comes next and not
// approved yet.
func (m *model) dropNextPlan() error {
	for _, what := range []string{"design", "design-changed", "plan", "plan-changed"} {
		m.forgetAdvised(what, true)
	}
	for _, name := range append([]string{"design.draft.md", "design.why", "plan.draft.md", "chat"}, planFacts...) {
		if err := removeState(m.workPath(name, true)); err != nil {
			return err
		}
	}
	return nil
}

// planFacts are what the card of a waiting plan shows beside it.
var planFacts = []string{"why", "change.json", "straight", "approved-data"}

// ownOpen reports something of the open plan's own that waits or was found
// wrong: that is answered and cancelled first, and what comes next stays.
func (m *model) ownOpen() bool {
	_, plan, _, open := m.openPlan()
	if !open {
		return false
	}
	_, held := m.openCause(plan.ID, time.Time{})
	return held || m.correcting() || m.ownWaits()
}

// dropNext forgets what comes next; the open plan stays as it is.
func (m *model) dropNext() error { return os.RemoveAll(m.beginPath(besideDir)) }

// planKinds are their names on the owner's card, in the order they are shown.
var planKinds = []struct{ kind, label string }{
	{fullPlanKind, "Full plan: requirements, design, tasks"},
	{fixPlanKind, "Fix: what was found, where it is, only those lines"},
	{openPlanKind, "Open: go on together here, no plan"},
}

// fixPlanShape is the plan of a fix: the same card, lock, checks and proof as
// any plan, only simpler.
const fixPlanShape = "\n\nChosen: a fix. Its plan, sent with propose_plan, has this shape" +
	"\n# Short name of the fix" +
	"\n## Findings" +
	"\n- Goal: what must be true when it is fixed, and what will show it." +
	"\n- What is wrong, and the `command` or `file` that showed it. The cause, not only the sign." +
	"\n## Located" +
	"\n- `path/file:lines` what is at fault there. Also each file made for it, such as its test." +
	"\n## Stays as it is" +
	"\n- What works there today and must keep working, also for those who use the place, and the `command` or `file` that shows it." +
	"\n## Design" +
	"\nOnly when people are handed something:" +
	"\n- Ships: the folder, made by `the command that only builds it`, used by `what who gets it runs`" +
	"\n- Never ships: the private files, folders or patterns, separated by commas, or —" +
	"\n## Tasks" +
	"\n- [ ] **1** short name" +
	"\n      needs: —" +
	"\n      touches: only files named under Located" +
	"\n      scope: which lines change, and to what. Only the lines at fault; the rest stays." +
	"\n      check: the command that passes only when the goal is met, what stays still works, and the project's own tests still pass" +
	"\n- When a person meets it, the last task walks only the part it changed."

// notTheirWords refuses owner_said that the owner did not write.
const notTheirWords = "the owner did not write owner_said in this chat. Give their exact words, or leave it out and they are asked."

// choosePlanTool puts the kind of plan to the owner, with what Mr. Code
// proposes first. Where nobody is there his proposal stands, and the plan's
// own card waits for them.
func (m *model) choosePlanTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "choose_plan",
			Description: "Once the owner closed the study, and apart from it: propose which kind of plan this needs. The owner has the last word.\n- full: new or large. Requirements, design, tasks.\n- fix: debugging or a fast fix. Findings, located, tasks that change only those lines.\n- open: no plan. Go on together here, back and forth.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string","enum":["full","fix","open"]},"found":{"type":"string","description":"For the owner: what the study found and what you recommend, one or two plain lines"},"why":{"type":"string","description":"Why this kind, one plain line"},"owner_said":{"type":"string","description":"Only when the owner already chose: their words that say it, exactly as they wrote them"}},"required":["kind","found","why"],"additionalProperties":false}`),
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			refuse := func(why string) (agent.ToolResult, error) {
				return agent.ToolResult{Content: "Nothing is chosen: " + why, IsError: true}, nil
			}
			var args struct {
				Kind, Found, Why string
				OwnerSaid        string `json:"owner_said"`
			}
			err := json.Unmarshal(raw, &args)
			args.Found, args.Why = strings.TrimSpace(args.Found), strings.TrimSpace(args.Why)
			if err != nil || planLabel(args.Kind) == "" || args.Found == "" || args.Why == "" {
				return refuse("send kind (full, fix or open), found and why.")
			}
			if m.launch {
				return refuse(noFolderYet)
			}
			if _, waiting := m.waitingDraft(); waiting {
				return refuse("the owner has not answered what you already sent them. End your reply and let them read it in its card.")
			}
			if m.correcting() {
				return refuse("a correction of the open plan comes first, up to the owner's yes; /plan cancel leaves the plan as it is.")
			}
			if open := m.studyOpen(); open != "" {
				return refuse(open)
			}
			kind := args.Kind
			keep := func() (agent.ToolResult, error) {
				next, err := m.choose(kind)
				if err != nil {
					return refuse(err.Error())
				}
				return agent.ToolResult{Content: "Chosen: " + planLabel(kind) + "." + next}, nil
			}
			_, _, _, open := m.openPlan()
			said := strings.TrimSpace(args.OwnerSaid) != ""
			if m.workText(chosenFile, open) == kind && !said {
				return keep() // the owner already chose, and is not asked again
			}
			// What a full plan must show follows from what the project is.
			if kind == fullPlanKind && m.projectKind() == "" {
				return refuse("no project kind is recorded yet: read the facts and record it with set_project_kind.")
			}
			options := []string{planLabel(kind)}
			for _, one := range planKinds {
				if one.kind != kind {
					options = append(options, one.label)
				}
			}
			question := args.Found + "\n\nMr. Code proposes the first: " + args.Why
			switch {
			case said:
				if !ownerWrote(ctx, args.OwnerSaid) {
					return refuse(notTheirWords)
				}
			case m.project == nil || m.project.AskOwner == nil:
				if kind == openPlanKind {
					return refuse("nobody is here to go on with. Choose full or fix; its card waits for the owner.")
				}
				if m.headless && m.project != nil {
					// Nobody answers in the run: the question waits for the owner in the window, as on screen.
					data, err := json.Marshal(chooseQuestion{Question: question, Options: options})
					if err != nil {
						return refuse(err.Error())
					}
					if err := writeState(m.workPath(chooseQuestionFile, open), data, false); err != nil {
						return refuse(err.Error())
					}
					return agent.ToolResult{Content: "The owner chooses which plan: the question waits for them in the window. End your reply now and wait for their answer.", AwaitOwner: true}, nil
				}
			default:
				answer, err := m.project.AskOwner(ctx, m.whichPlan(question), options)
				if err != nil {
					return agent.ToolResult{}, err
				}
				if answer == "" {
					return agent.ToolResult{Content: "The owner closed the question without choosing. End your reply now, and let them say how to go on.", AwaitOwner: true}, nil
				}
				if kind = planKindOf(answer); kind == "" {
					return agent.ToolResult{Content: "Nothing is chosen yet. Owner answer: " + answer, Owner: true}, nil
				}
			}
			return keep()
		},
	}
}

// studyOpen is why no plan can be chosen yet. A study under way, and one the
// change needs, is closed by the owner first; only they skip it.
func (m *model) studyOpen() string {
	_, _, _, open := m.openPlan()
	way := m.nextWay()
	studied := open && way != "" && way != judgedWay || !open && (m.beginText("study.md") != "" || m.skipped() != "")
	if studied && !m.judgedSince(open) {
		return ""
	}
	if m.advised("study", m.forNext("study")) || slices.ContainsFunc(m.lanesActive(), func(l *bgLane) bool { return l.label == advisorsOn("study", m.forNext("study")) }) {
		return "the study is not closed. What the advisors say goes into it first; then propose_study, and the owner closes it."
	}
	judged, found := m.judgedChange(m.forNext("study"))
	if !found || open && way == "" {
		return "the way here is judge_change, set_project_kind, propose_study, and the owner closes the study. Nobody has judged this change yet."
	}
	if allowed, _ := m.checkRule(straightAction, ""); judged.Study && allowed != "allow" {
		return "this change is " + judged.Size + ", and its study is not closed: propose_study, and the owner closes it. Only the owner decides to skip it, with /plan skip."
	}
	return ""
}

// judgedSince reports something else judged after open or a fix was chosen: the
// study before it says nothing about it.
func (m *model) judgedSince(next bool) bool {
	if way := m.stageWay(next); way != openPlanKind && way != fixPlanKind {
		return false
	}
	chosen, err := os.Stat(m.workPath(chosenFile, next))
	judged, none := os.Stat(m.workPath("judged.json", next))
	return err == nil && none == nil && judged.ModTime().After(chosen.ModTime())
}

func planLabel(kind string) string {
	for _, one := range planKinds {
		if one.kind == kind {
			return one.label
		}
	}
	return ""
}

func planKindOf(label string) string {
	for _, one := range planKinds {
		if one.label == strings.TrimSpace(label) {
			return one.kind
		}
	}
	return ""
}

// fixFault holds a fix to its place: no task it adds or changes touches a file
// that is not located. before is the open plan it goes into, if any. notes are
// what Main decides on.
func fixFault(body string, plan, before spec.Spec) (fault string, notes []string) {
	b := spec.ReadBlueprint(body)
	if !sourceMark.MatchString(strings.Join(b.Findings, "\n")) {
		notes = append(notes, "Findings names nothing that showed the fault: the `command`, `file` or address")
	}
	if !b.IsFix() { // in a full plan nothing else says these are missing
		if len(b.Located) == 0 {
			notes = append(notes, "Located is missing: each place the fault is in, the file and the lines")
		}
		if len(b.Stays) == 0 {
			notes = append(notes, "Stays as it is is missing: what works there today and must keep working")
		}
	}
	if len(b.Located) == 0 {
		return "", notes
	}
	var faults []string
	located := strings.Join(b.Located, "\n")
	for _, task := range plan.Tasks {
		if was, ok := before.Task(task.ID); ok && slices.Equal(was.Touches, task.Touches) {
			continue
		}
		for _, file := range task.Touches {
			if !strings.Contains(located, file) {
				faults = append(faults, "task "+task.ID+" may change "+file+", which Located does not name")
			}
		}
	}
	return strings.Join(faults, ". Also, "), notes
}

// proposeBeginTools hand the owner the study and the design, each in its own
// card. heard says whether the owner has answered since the change was judged; it
// is nil where nobody can, and the card itself carries what is open to them.
func (m *model) proposeBeginTools(heard func() bool, saved func(kind string)) []agent.Tool {
	about := map[string]string{
		"study":  "Sum up what you and the owner settled in the chat, for their yes in its card. Never to ask them something.",
		"design": "Send the map and design for the owner to approve in its card, after the approved study.",
	}
	more := map[string]string{"design": `,"why":{"type":"string","description":"For a changed design: which decision no longer holds, and what showed it"}`}
	var out []agent.Tool
	for _, kind := range []string{"study", "design"} {
		part := beginParts[kind]
		out = append(out, agent.ToolFunc{
			ToolSpec: provider.ToolSpec{
				Name:        "propose_" + kind,
				Description: about[kind],
				Parameters:  json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","description":"A new ` + kind + `, the first time it is sent: whole, in the shape from the instructions. After that, refused or not: changes"},` + asReadField + `,` + changesField + `,` + answerField + more[kind] + `},"required":[],"additionalProperties":false}`),
			},
			Run: func(ctx context.Context, raw json.RawMessage) (out agent.ToolResult, _ error) {
				refuse := func(why string) (agent.ToolResult, error) {
					return agent.ToolResult{Content: "The " + kind + " was not saved: " + why, IsError: true}, nil
				}
				var args struct {
					Text, Why, Answer string
					AsRead            bool `json:"as_read"`
					Changes           wordChanges
				}
				err := json.Unmarshal(raw, &args)
				if err == nil {
					if args.Text, err = m.pieceSent(kind, args.Text, args.AsRead, args.Changes); err != nil {
						return refuse(err.Error())
					}
					defer func() { out.Content += m.stillSaid(kind, args.Text, args.Changes) }()
				}
				if err != nil || strings.TrimSpace(args.Text) == "" {
					return refuse("send it whole as {\"text\": \"...\"}")
				}
				if m.launch {
					return refuse(noFolderYet)
				}
				text, next := strings.TrimSpace(args.Text), m.forNext(kind)
				form, note := m.beginFault(part, text, next), ""
				if kind == "design" && m.projectKind() == "" {
					form = errors.New("no project kind is recorded yet. Record it with set_project_kind first: it decides whether the design needs screens")
				}
				if form != nil && onlyNoted(form) {
					note = form.Error()
				}
				if kind == "study" {
					lacks, err := m.talkLacks(text, heard)
					if err != nil {
						return agent.ToolResult{}, err
					}
					if len(lacks) > 0 {
						return refuse(strings.Join(lacks, ".\n- And ") + onlyThat(kind))
					}
				}
				if stage := m.beginStage(); kind == "design" && !m.ownOpen() && (stage == "study" || stage == "choose" || m.nextWay() == judgedWay) {
					return refuse(notChosen)
				}
				if kind == "design" {
					var lacks []string
					for _, err := range []error{form, m.redesignFault(text, args.Why)} {
						if !onlyNoted(err) {
							lacks = append(lacks, err.Error())
						}
					}
					if len(lacks) > 0 {
						return refuse(strings.Join(lacks, ".\n- And ") + onlyThat(kind))
					}
				}
				ask, apart := "", ""
				if kind == "design" {
					beside := apartFromStudy(m.agreed("study"), text)
					told := beside == m.workText("apart.design", next) && m.advised(kind, next) // with what the advisors said
					if err := writeState(m.workPath("apart.design", next), []byte(beside), false); err != nil {
						return refuse(err.Error())
					}
					if beside != "" && !told {
						apart = "\n- Beside the study: " + beside + ". Right only where it changes nothing."
					}
				}
				if heard != nil {
					ask = "\n- What only the owner can settle, ask in the chat and end your reply there; send it after they answer."
				}
				again := "as_read or with changes."
				if kind == "study" {
					again = "with changes. Under What was found, **" + advisorsSaid + ":** each point: taken, checked, or left and why."
				}
				// Changed on the owner's word, it is a new one for the advisors too.
				if card, waits := m.waitingBegin(); waits && card.Kind == kind && strings.TrimSpace(string(card.blueprint)) != text && !m.advised(kind+"-changed", next) {
					m.forgetAdvised(kind, next)
					m.markAdvised(kind+"-changed", next)
				}
				if result, waits := m.advisorsFirst(ctx, kind, text, args.Answer, "- Clear: you close it. propose_"+kind+" without \"answer\", "+again+ask+apart); waits {
					result.Content += m.notesFor(kind, note)
					return result, nil
				}
				if kind == "study" && m.advised(kind, next) && strings.TrimSpace(studyParts(text, append([]string{advisorsSaid}, part.sections...))[advisorsSaid]) == "" {
					return refuse("what the advisors said is not in it. Under What was found, **" + advisorsSaid + ":** each point: taken, checked, or left and why.\nCorrect only that: propose_study with changes.")
				}
				if err := writeState(m.workPath(kind+".draft.md", next), []byte(text), false); err != nil {
					return refuse(err.Error())
				}
				if err := writeState(m.workPath(kind+".why", next), []byte(strings.TrimSpace(m.project.Hide(args.Why))), false); err != nil {
					return refuse(err.Error())
				}
				m.forgetAdvised(kind+"-changed", next)
				saved(kind)
				notes := m.notesFor(kind, note)
				return agent.ToolResult{Content: part.title + " saved. Its card opens under your reply, where the owner approves it or keeps talking. End your reply now with two or three plain sentences: what matters most in it." + apart + notes, AwaitOwner: notes == ""}, nil
			},
		})
	}
	out = append(out, m.choosePlanTool(), m.judgeChangeTool(), m.tryInCopyTool(), agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "set_project_kind",
			Description: "Record what kind of project this is, one of: " + strings.Join(projectKinds, ", ") + ".\n- app: people meet screens. mixed: screens and a part behind them. A command-line tool is the kind of what it does.\n- The owner says what it is: give their words in owner_said. It then changes only on their words.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string"},"why":{"type":"string","description":"One sentence naming the facts it rests on"},"owner_said":{"type":"string","description":"The owner's words that say it, exactly as they wrote them"}},"required":["kind"],"additionalProperties":false}`),
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			if m.launch {
				return agent.ToolResult{Content: "The kind was not saved: " + noFolderYet, IsError: true}, nil
			}
			var args struct {
				Kind, Why string
				OwnerSaid string `json:"owner_said"`
			}
			if err := json.Unmarshal(raw, &args); err != nil || !validKind(strings.TrimSpace(args.Kind)) {
				return agent.ToolResult{Content: "The kind was not saved. Give one of: " + strings.Join(projectKinds, ", "), IsError: true}, nil
			}
			by, now := "main", m.projectKind()
			switch {
			case strings.TrimSpace(args.OwnerSaid) != "":
				if !ownerWrote(ctx, args.OwnerSaid) {
					return agent.ToolResult{Content: "The kind was not saved: the owner did not write owner_said in this chat. Give their exact words, or leave it out.", IsError: true}, nil
				}
				by = "owner"
			case now != "" && strings.TrimSpace(m.beginText("kind.by")) == "owner":
				if strings.EqualFold(now, strings.TrimSpace(args.Kind)) {
					by = "owner"
					break
				}
				return agent.ToolResult{Content: "The kind stays " + now + ": the owner set it. It changes with their words in owner_said.", IsError: true}, nil
			}
			if err := m.setProjectKind(strings.TrimSpace(args.Kind), by, args.Why); err != nil {
				return agent.ToolResult{Content: "The kind was not saved: " + err.Error(), IsError: true}, nil
			}
			return agent.ToolResult{Content: "Project kind recorded as " + m.projectKind() + ". " + m.needsNow()}, nil
		},
	})
	return out
}

var (
	sourceMark = regexp.MustCompile("https?://|`[^`]+`")
)

// designNames are the headings of every kind of design.
func designNames() []string {
	var names []string
	for _, part := range designParts("mixed") {
		names = append(names, part.name)
	}
	return names
}

// beginFault says what a study or a design still lacks for this project and
// this change.
func (m *model) beginFault(part beginPart, text string, next bool) error {
	if part.kind != "study" {
		return part.complete(text, m.projectKind())
	}
	judged, _ := m.judgedChange(next)
	return studyFault(text, studyNeeds(judged, m.projectKind()), m.ran(next))
}

// needsNow lists what the study of the judged change must find out.
func (m *model) needsNow() string {
	judged, found := m.judgedChange(m.forNext("study"))
	switch {
	case !found || judged.Study && m.projectKind() == "":
		return ""
	case judged.Study:
		return "\nLook first at what you have for it: use_skill with search. Then its study, sent whole, every line of this shape filled:\n" + m.studyShape()
	}
	return needsText(studyNeeds(judged, m.projectKind()))
}

// read splits the text at its ## headings.
func (p beginPart) read(text string) map[string]string {
	out := map[string]string{}
	name := ""
	for _, line := range strings.Split(text, "\n") {
		if heading, ok := strings.CutPrefix(line, "## "); ok {
			name = strings.Trim(heading, "#*: \t\r")
			for _, want := range p.sections {
				if strings.EqualFold(want, name) {
					name = want
				}
			}
			continue
		}
		if name != "" {
			out[name] += line + "\n"
		}
	}
	return out
}

// notChosen is why neither a design nor a plan goes out yet.
const notChosen = "no plan is chosen yet. Study first; when it ends, apart from it: choose_plan"

// straightAction asks the owner whether new work may go without a map and
// design. The name is what their saved answers are kept under.
const straightAction = "Skip the study"

// builtOn is why the next plan for the work just finished needs no study of its
// own: it builds on the approved one.
func (m *model) builtOn(body string, plan spec.Spec) string {
	if name := planName(body, plan); name == m.beginText("plan.before") && m.beginText("study.before.md") != "" {
		return "More work on \"" + name + "\", built on its approved study and design"
	}
	return ""
}

// wayToPlan reports why a plan cannot be sent yet, or "" when it can. straight
// is the model's one-line reason for going without a map and design.
func (m *model) wayToPlan(ctx context.Context, straight string, plan spec.Spec, body string, judged changeSize, ask bool) (string, error) {
	if m.beginWaits() {
		return "the owner has not answered what you already sent them. End your reply and let them read it in its card", nil
	}
	stage := m.stageOf(body, plan)
	switch {
	case stage == "study" || stage == "choose":
		if text, open, _, ok := m.openPlan(); ok {
			return notChosen + ". A change to the open plan keeps its title: " + planName(text, open), nil
		}
		return notChosen, nil
	case stage == "" && m.beginText(chosenFile) == openPlanKind:
		return "open was chosen, which has no plan. When it grew into one: choose_plan again", nil
	}
	if _, _, _, open := m.openPlan(); (!open || m.nextWay() == fullPlanKind) && !m.launch {
		switch fix := spec.ReadBlueprint(body).IsFix(); {
		case fix && m.chosen() != fixPlanKind:
			return "the plan of a fix was not chosen. A full plan begins with its requirements; for a fix: choose_plan again", nil
		case !fix && m.chosen() == fixPlanKind:
			return "a fix was chosen." + fixPlanShape, nil
		case len(spec.ReadBlueprint(body).Study) > 0:
			return "the study is no part of a plan. Take \"## Study\" out: a full plan begins with its requirements", nil
		}
	}
	if stage == "" {
		if m.beginText("skipped") == "" && !m.launch {
			gap := m.planGap(body)
			if err := m.liveTestFault(body, plan); err != nil {
				gap = strings.TrimPrefix(gap+". Also, "+err.Error(), ". Also, ")
			}
			return gap, nil
		}
		return "", nil
	}
	if straight == "" {
		straight = m.builtOn(body, plan)
	}
	if straight == "" {
		return "the owner has not approved a design yet.\n- New, not known enough, or cannot be undone: propose_design.\n- Otherwise, or on the owner's word: send it with \"straight\" and why, in a line", nil
	}
	// An edit whose facts are all known goes on; its card says who uses it,
	// and offers the study.
	if !judged.Study || !ask {
		return "", nil
	}
	// A run without a screen has only the owner's standing yes to go on.
	if m.headless {
		if m.decide(straightAction, "") == "allow" {
			return "", nil
		}
		return "this change is " + judged.Size + ", and nobody is here to say it may go without a design:\n" + judged.Facts + "\nSend the design with propose_design. It waits for them", nil
	}
	if m.project == nil || m.project.ApproveCommand == nil {
		return "only the owner can skip the design, and there is no one to ask here", nil
	}
	ok, err := m.project.ApproveCommand(ctx, straightAction, "Straight to a plan with "+tasksWord(len(plan.Tasks))+", without a map and design:\n"+strings.Join(append([]string{straight}, ownerFacts(judged.Facts)...), "\n"))
	if err != nil {
		return "", err
	}
	if !ok {
		return "the owner wants it designed first: propose_design", nil
	}
	return "", m.setSkipped(straight)
}

// approveBegin records the owner's yes to the study or the design on the card
// and goes on with the next step.
func (m *model) approveBegin() tea.Cmd {
	card := *m.specCard
	fail := func(err error) tea.Cmd {
		m.specReview = false
		m.addBlock("notice", beginParts[card.Kind].title, err.Error())
		return nil
	}
	// The kind can have been corrected after the draft was sent;
	// the design must still fit the kind the owner is approving under.
	if card.Kind == "design" && m.projectKind() == "" {
		m.specReview = false
		m.addBlock("notice", beginParts[card.Kind].title, "Not approved yet; Mr. Code is fixing it.")
		return m.goOn("The owner said yes to the design, and it could not be approved: no project kind is recorded (set_project_kind). With the kind, the design goes to them again (propose_design).")
	}
	if err := m.beginFault(beginParts[card.Kind], string(card.blueprint), card.Next); !onlyNoted(err) {
		m.specReview = false
		missing := err.Error()
		if at := strings.Index(missing, ". The whole shape"); at > 0 {
			missing = missing[:at]
		}
		m.addBlock("notice", beginParts[card.Kind].title, "Not approved yet; Mr. Code is fixing it: "+missing+".")
		return m.goOn("The owner tried to approve the " + card.Kind + ", and it was refused: " + err.Error() + " Correct only that: propose_" + card.Kind + " with changes.")
	}
	_, _, _, open := m.openPlan()
	beside := open && card.Next
	corrects := open && !beside // the open plan's own
	if !beside && card.Kind == "design" {
		if err := m.holdForDesign(); err != nil {
			return fail(err)
		}
	}
	if err := writeState(m.workPath(card.Kind+".md", beside), card.blueprint, false); err != nil {
		return fail(err)
	}
	if err := removeState(m.workPath(card.Kind+".draft.md", beside)); err != nil {
		return fail(err)
	}
	m.forgetAdvised(card.Kind, beside)
	was := ""
	if card.Kind == "study" {
		// The next study has a talk of its own, and the early points were about
		// the one before.
		over := []string{chooseQuestionFile, "talk", "views.md"}
		if !corrects {
			over = append(over, chosenFile)
		}
		if beside {
			over = append(over, "skipped")
			if err := m.dropNextPlan(); err != nil {
				return fail(err)
			}
		}
		for _, name := range over {
			if err := removeState(m.workPath(name, beside)); err != nil {
				return fail(err)
			}
		}
		// A design drawn for an earlier study no longer holds.
		if was = m.workText("design.md", beside); was != "" {
			if corrects && !m.planOutdated() {
				if err := writeState(m.beginPath("design.kept.md"), []byte(was), false); err != nil {
					return fail(err)
				}
			}
			if err := os.Rename(m.workPath("design.md", beside), m.workPath(replacedDesign, beside)); err != nil {
				return fail(err)
			}
			was = "\n\nThe design approved before this study. Correct what the new study changes:\n" + was
		}
	}
	m.specCard, m.draftReady, m.specReview, m.specChoice = nil, false, false, 0
	said, next := "Saved. Next: which plan it needs.", "The owner approved the study, and it is closed. Next, apart from it: propose which plan it needs (choose_plan)."
	if corrects {
		said, next = "Saved. Next: the plan follows it.", "The owner approved the corrected study. Correct what it changes: the design where there is one (propose_design), then the plan (propose_plan with changes)."
	}
	if card.Kind == "design" {
		if err := removeState(m.workPath(replacedDesign, beside)); err != nil {
			return fail(err)
		}
	}
	if beside && card.Kind == "design" { // a plan drawn for the design before this one
		if err := m.dropNextPlan(); err != nil {
			return fail(err)
		}
	}
	if beside && m.correcting() {
		said, next = "Saved. The open plan's correction comes first.", "The owner approved this for what comes next. The correction of the open plan comes first; then go on with it."
	} else if card.Kind == "design" {
		said, next = "Saved. Next: the plan.", "The owner approved the map and design. The plan that builds all of it comes next (propose_plan)."+namesToPlan(string(card.blueprint))
	}
	m.addBlock("notice", beginParts[card.Kind].title+" approved", said)
	return m.goOn(next + was)
}

// changedIdea is what to do when the owner's idea outgrows the open plan.
const changedIdea = "\n- It changes who this is for, how it is used or what it does: say that back, ask, then judge_change, then a study of its own (propose_study, whole). It is what comes next; this plan stays until they choose."

// setAside is the owner's order to leave what waits and keep the open plan.
func (m *model) setAside() error {
	draft, _ := m.ownDraft()
	// What is the open plan's own goes alone; what comes next stays.
	if !m.ownOpen() {
		if err := m.setNextAside(); err != nil {
			return err
		}
	}
	if plan := m.readSpec(); plan.ID != "" {
		if err := m.settleCauses(plan.ID, plan.ID); err != nil {
			return err
		}
	}
	// The plan that stays goes on with the design it was made for, or none.
	if kept := m.beginText("design.kept.md"); kept != "" {
		if err := writeState(m.beginPath("design.md"), []byte(kept), false); err != nil {
			return err
		}
	} else if m.planOutdated() {
		if err := removeState(m.beginPath("design.md")); err != nil {
			return err
		}
	}
	paths := []string{draft}
	for _, name := range append([]string{"study.draft.md", "study.why", "design.draft.md", "design.why", "size", "revision", "redesigned", "design.kept.md", replacedDesign}, planFacts...) {
		paths = append(paths, m.beginPath(name))
	}
	if err := removeState(paths...); err != nil {
		return err
	}
	for _, what := range []string{"study", "study-changed", "design", "design-changed", "plan", "plan-changed"} {
		m.forgetAdvised(what, false)
	}
	m.asideDone()
	return nil
}

// setNextAside drops what comes next, asked or agreed; the open plan stays, and
// so does a correction of it.
func (m *model) setNextAside() error {
	if err := m.dropNext(); err != nil {
		return err
	}
	m.asideDone()
	return nil
}

// setCardAside sets aside what this card is about. What the owner approved for
// what comes next stays, and which plan it gets is asked again.
func (m *model) setCardAside(card specCard) error {
	if !card.Next {
		return m.setAside()
	}
	if len(m.agreedBeside()) == 0 {
		return m.setNextAside()
	}
	if card.Kind == "study" {
		m.forgetAdvised("study", true)
		if err := removeState(m.workPath("study.draft.md", true), m.workPath("study.why", true)); err != nil {
			return err
		}
	} else {
		if err := m.dropNextPlan(); err != nil {
			return err
		}
		if m.workText("design.md", true) == "" {
			if err := removeState(m.workPath(chosenFile, true), m.workPath("skipped", true)); err != nil {
				return err
			}
		}
	}
	m.asideDone()
	return nil
}

// agreedBeside names what the owner approved for what comes next.
func (m *model) agreedBeside() (names []string) {
	for _, kind := range []string{"study", "design"} {
		if m.workText(kind+".md", true) != "" {
			names = append(names, "the "+strings.ToLower(beginParts[kind].title)+" you approved for what comes next")
		}
	}
	return names
}

// staysBeside says that it stays.
func (m *model) staysBeside() string {
	names := m.agreedBeside()
	if len(names) == 0 {
		return ""
	}
	return " Kept: " + strings.Join(names, ", ") + ". /plan cancel drops it."
}

// asideDone clears the card and the data kept for it.
func (m *model) asideDone() {
	m.dropDataCopies()
	m.specCard, m.draftReady, m.specReview, m.specChoice = nil, false, false, 0
}

// cancelStart drops what is not approved yet: the drafted plan, the study and
// the design that wait and, with no plan open, those agreed. An open plan
// stays. It returns what the owner reads and what the model is told.
func (m *model) cancelStart() (string, string) {
	_, _, _, open := m.openPlan()
	gone := m.toCancel()
	if len(gone) == 0 {
		if open {
			return "Plan", "Nothing waits to be cancelled. The open plan stays; /unlock files it unfinished."
		}
		return "Plan", "Nothing waits to be cancelled."
	}
	if err := m.setAside(); err != nil {
		return "Plan", err.Error()
	}
	if !open {
		if err := m.emptyBegin(); err != nil {
			return "Plan", err.Error()
		}
	}
	m.messages = append(m.messages, provider.Message{Role: "user", Note: true, Content: agent.NotePrefix + "The owner cancelled " + strings.Join(gone, ", ") + ". Do not go back to it or build on it; start from what the owner says next."})
	said := "Thrown away: " + strings.Join(gone, ", ") + ". Say what you want next."
	if open {
		said += " The open plan stays as it was."
	}
	if err := m.saveSession(m.messages); err != nil {
		said += "\nThe note to Mr. Code could not be saved: " + err.Error()
	}
	return "Cancelled", said
}

// toCancel names what /plan cancel throws away now.
func (m *model) toCancel() []string {
	_, _, _, open := m.openPlan()
	var gone []string
	own := m.ownOpen()
	if card, waiting := m.waitingBegin(); waiting && !(own && card.Next) {
		gone = append(gone, strings.ToLower(card.waits()))
	}
	drafted := m.draftPath()
	if own {
		drafted, _ = m.ownDraft()
	}
	if !open && m.planReviewReady() || fileReadable(drafted) {
		gone = append(gone, "the drafted plan")
	}
	if m.planOutdated() {
		gone = append(gone, "the corrected design")
	}
	next := m.nextWay()
	if own {
		next = ""
	}
	if next != "" {
		gone = append(gone, m.agreedBeside()...)
	}
	if next == fullPlanKind {
		gone = append(gone, "the new plan you chose in place of the open one")
	}
	if cause, held := m.openCause(m.readSpec().ID, time.Time{}); open && held {
		gone = append(gone, "the fault Mr. Code named in "+faultPlaces[cause.Where].named)
	}
	if !open {
		for _, kind := range []string{"study", "design"} {
			if m.beginText(kind+".md") != "" {
				gone = append(gone, "the "+strings.ToLower(beginParts[kind].title)+" you approved for it")
			}
		}
	}
	return gone
}

// toSkip says what /plan skip does now, or nothing where there is nothing to skip.
func (m *model) toSkip() string {
	_, _, _, open := m.openPlan()
	card, waiting := m.waitingBegin()
	stage := m.beginStage()
	if waiting && (card.Next || card.Replaces != "") && !(card.Next && card.Kind == "design") {
		said := "Set aside: " + strings.ToLower(card.waits()) + ". The open plan stays as it was."
		if card.Next {
			said += m.staysBeside()
		}
		return said
	}
	does := ""
	switch {
	case stage == "study" || m.nextWay() == judgedWay:
		does = "Skip the study and the design and go straight to a full plan."
	case stage != "" || waiting:
		does = "Skip the design and go straight to a full plan."
		if m.workText("study.md", open) != "" {
			does += " The study you approved stays."
		}
	}
	return does
}

// asideNow is what /plan cancel or /plan skip does now, and what it does it to.
func (m *model) asideNow(what string) (does, to string) {
	if what == "skip" {
		does = m.toSkip()
	} else if gone := m.toCancel(); len(gone) > 0 {
		does = "Throw away: " + strings.Join(gone, ", ") + "."
	}
	card, _ := m.waitingDraft()
	return does, does + "\n" + string(card.blueprint)
}

// agreedAside is what the owner agreed to set aside as the turn ends.
type agreedAside struct{ what, to string }

// runAside does it, unless something else waits by then. The note is for Main.
func (m *model) runAside(agreed agreedAside) (note string) {
	if _, to := m.asideNow(agreed.what); to != agreed.to {
		m.addBlock("notice", "Plan", "Nothing was set aside: what waits has changed since you agreed. /plan review shows it.")
		return "What the owner agreed to set aside changed since, so nothing was. Tell them what waits now."
	}
	m.runTaskCommand("plan", "/plan "+agreed.what)
	return "What the owner agreed to is done (/plan " + agreed.what + "). Go on from there with what they want."
}

// setAsideTool lets Mr. Code suggest what the owner can type as /plan cancel
// and /plan skip. Their yes runs that same command as the turn ends.
func (m *model) setAsideTool(agreed func(agreedAside)) agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "set_aside",
			Description: "Suggest to the owner what is no longer needed on the way to a plan. They decide.\n- cancel: throw away what is not approved yet, when it no longer fits what they want.\n- skip: go straight to the plan, when a study or design would add nothing.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"what":{"type":"string","enum":["cancel","skip"]},"why":{"type":"string","description":"For the owner: why, one plain line"},"owner_said":{"type":"string","description":"Only when the owner already asked for it: their words that say it, exactly as they wrote them"}},"required":["what","why"],"additionalProperties":false}`),
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			refuse := func(why string) (agent.ToolResult, error) {
				return agent.ToolResult{Content: "Nothing changed: " + why, IsError: true}, nil
			}
			var args struct {
				What, Why string
				OwnerSaid string `json:"owner_said"`
			}
			err := json.Unmarshal(raw, &args)
			if args.Why = strings.TrimSpace(args.Why); err != nil || args.Why == "" || args.What != "cancel" && args.What != "skip" {
				return refuse("send what (cancel or skip) and why.")
			}
			does, to := m.asideNow(args.What)
			if does == "" {
				return refuse("there is nothing to " + args.What + ".")
			}
			if strings.TrimSpace(args.OwnerSaid) != "" {
				if !ownerWrote(ctx, args.OwnerSaid) {
					return refuse(notTheirWords)
				}
			} else {
				if m.project == nil || m.project.AskOwner == nil {
					return refuse("nobody is here to answer. Say it in your reply; the owner can type /plan " + args.What + ".")
				}
				const yes = "Yes, do it"
				answer, err := m.project.AskOwner(ctx, "Mr. Code suggests: "+does+"\n"+args.Why, []string{yes, "No, keep it"})
				if err != nil {
					return agent.ToolResult{}, err
				}
				if answer != yes {
					return agent.ToolResult{Content: "Nothing changed. Owner answer: " + cmp.Or(answer, "none; they closed the question"), Owner: true}, nil
				}
			}
			agreed(agreedAside{args.What, to})
			return agent.ToolResult{Content: "The owner agreed. It is done as this turn ends: " + does, EndTurn: true}, nil
		},
	}
}

// skipBegin is the owner's own order to go without a study or a design.
func (m *model) skipBegin(why string) error {
	_, _, _, open := m.openPlan()
	if open {
		if err := m.dropNextPlan(); err != nil {
			return err
		}
	}
	if err := removeState(m.workPath("study.draft.md", open), m.workPath("design.draft.md", open), m.workPath(chooseQuestionFile, open)); err != nil {
		return err
	}
	return m.setSkipped(why)
}

// goOn runs the next step of the start with Mr. Code's own note.
func (m *model) goOn(note string) tea.Cmd {
	if m.wayBeside() != "" {
		note += "\n\nThe open plan stays as it is until the owner approves a new one or a change to it."
	} else if _, _, _, open := m.openPlan(); open {
		note += "\n\nThe open plan was made for the earlier idea. Leave its work until the owner approves the revised plan."
	}
	return m.goOnFrom(note)
}

// goOnFrom starts a turn with Mr. Code's own note, as it is.
func (m *model) goOnFrom(note string) tea.Cmd {
	if m.client == nil || m.modelName == "" {
		m.addBlock("notice", "Connect a model first", "Then just write, and Mr. Code goes on from here.")
		return nil
	}
	m.busy = true
	m.status = "Waiting for model · Esc cancels"
	return m.runTurn(agent.NotePrefix+note, "plan")
}

// talk is where the talk before a study stands: the conversation it is held
// in, what it is about, and whether the owner has answered what was found.
type talk struct {
	Chat  string
	Files []string
	Heard bool
}

func (m *model) talk() (t talk) {
	_ = json.Unmarshal([]byte(m.workText("talk", m.forNext("study"))), &t)
	return t
}

func (m *model) keepTalk(t talk) error {
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return writeState(m.workPath("talk", m.forNext("study")), data, false)
}

// awaitOwner marks that what was found waits for the owner's answer. One given
// already stays, unless this is another conversation or about other files.
func (m *model) awaitOwner(files []string) error {
	t, chat := m.talk(), filepath.Base(m.sessionPath)
	same := len(files) == 0 || len(t.Files) == 0
	for _, now := range files {
		for _, was := range t.Files {
			now, was := path.Clean(now)+"/", path.Clean(was)+"/"
			same = same || strings.HasPrefix(now, was) || strings.HasPrefix(was, now)
		}
	}
	if !same {
		t.Files = nil
	}
	t.Heard = t.Heard && same && t.Chat == chat
	t.Chat = chat
	t.Files = append(t.Files, files...)
	slices.Sort(t.Files)
	t.Files = slices.Compact(t.Files)
	return m.keepTalk(t)
}

// ownerAnswers notes that the owner spoke after that. A message typed while Mr.
// Code still works is not one: they have not read what he found.
func (m *model) ownerAnswers() {
	if t := m.talk(); !t.Heard && t.Chat == filepath.Base(m.sessionPath) {
		t.Heard = true
		if err := m.keepTalk(t); err != nil {
			logEvent("study", "cannot keep that the owner answered", err)
		}
	}
}

// ownerHeard reports whether they did.
func (m *model) ownerHeard() bool {
	t := m.talk()
	return t.Heard && t.Chat == filepath.Base(m.sessionPath)
}

// talkLacks says all that keeps a study from the owner, in one answer.
func (m *model) talkLacks(text string, heard func() bool) (lacks []string, err error) {
	if heard != nil && !heard() {
		lacks = append(lacks, "the owner has not answered what you found. Tell them in the chat, in plain words, what you understood, what you found and what is still open, and end your reply there; send the study once they are satisfied")
		if err := m.awaitOwner(nil); err != nil {
			return nil, err
		}
	}
	if open := strings.TrimSpace(studyParts(text, beginParts["study"].sections)[stillOpen]); heard != nil && open != "" && !saysNone(open) {
		lacks = append(lacks, "it still asks the owner: "+open+"\nAsk that in the chat and end your reply there. In the study write None, with what they decided or left for later")
	}
	next := m.forNext("study")
	kind, size := m.projectKind() != "", fileReadable(m.workPath("size", next))
	if !kind {
		lacks = append(lacks, "no project kind is recorded yet. Read the facts and record it with set_project_kind first; a study does not go out without one")
	}
	if !size {
		lacks = append(lacks, "nobody has judged this change yet. Name what it would change with judge_change first")
	}
	// What the study must find out follows from both.
	if kind && size {
		if fault := m.beginFault(beginParts["study"], text, next); !onlyNoted(fault) {
			lacks = append(lacks, fault.Error())
		}
	}
	return lacks, nil
}

// shortParts are what the owner reads first on the card, in this order.
var shortParts = map[string][]string{
	"study":  {stillOpen, "What you want", "What matters most", "What follows"},
	"design": {"What was decided", "How you will see it running"},
}

// shortFirst splits a study or a design into its short part and the rest. What
// is still open leads only when something is.
func shortFirst(kind, text string) (short, rest string) {
	names := shortParts[kind]
	lead, at := make([]string, len(names)), -1
	for _, line := range strings.Split(text, "\n") {
		if found := studyLine.FindStringSubmatch(line); found != nil {
			at = slices.IndexFunc(names, func(name string) bool { return strings.EqualFold(name, strings.TrimSpace(found[1])) })
		} else if strings.HasPrefix(line, "## ") {
			at = -1
		}
		if at < 0 {
			rest += line + "\n"
		} else {
			lead[at] += line + "\n"
		}
	}
	if i := slices.Index(names, stillOpen); i >= 0 && saysNone(studyParts(lead[i], names)[stillOpen]) {
		rest, lead[i] = rest+lead[i], ""
	}
	return strings.TrimSpace(strings.Join(lead, "")), strings.TrimSpace(rest)
}

// beginCardLines draws the study or the design as the owner wrote and reads
// it: each part under its heading.
func beginCardLines(text string, inner int) []string {
	var lines []string
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(line, "# "), line == "":
		case strings.HasPrefix(line, "#"):
			if len(lines) > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, "  "+accentBold.Render(plainMarks(strings.Trim(line, "# "))))
		default:
			indent, mark := 0, ""
			if item, ok := strings.CutPrefix(line, "- "); ok {
				line, mark = item, "• "
				indent = min(6, len(raw)-len(strings.TrimLeft(raw, " \t")))
			} else if strings.HasPrefix(raw, " ") {
				indent = 2
			}
			for i, part := range wrapText(plainMarks(line), inner-2-indent) {
				if i > 0 {
					mark = strings.Repeat(" ", len([]rune(mark)))
				}
				lines = append(lines, "   "+strings.Repeat(" ", indent)+mark+part)
			}
		}
	}
	return lines
}

// planningLine says what a /plan request does first.
func (m *model) planningLine() string {
	switch m.beginStage() {
	case "study":
		return "Reading, then saying back what was understood before anything is planned…"
	case "choose":
		return "The study is closed. Next, which plan it needs…"
	case "design":
		return "The map and design comes next, then the plan…"
	}
	return "Reading the project, then writing the plan with its requirements and checks…"
}

// ready is the short line above the prompt while something waits.
func (c specCard) ready() string {
	if c.Kind != "" {
		return beginParts[c.Kind].title + " ready"
	}
	return "Plan ready"
}

func fileReadable(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
