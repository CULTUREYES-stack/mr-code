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
	"unicode"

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

func (m *model) beginPath(name string) string {
	return filepath.Join(m.stateDir, "start", filepath.FromSlash(name))
}

func (m *model) beginText(name string) string {
	if m.stateDir == "" || m.launch {
		return ""
	}
	data, _ := os.ReadFile(m.beginPath(name))
	return strings.TrimSpace(string(data))
}

// removeState removes these; one that is not there is no error.
func removeState(paths ...string) error {
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// chooseQuestionFile keeps the "which plan" question until the owner answers.
const chooseQuestionFile = "choose.q"

type chooseQuestion struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
}

// chooseQuestionWaiting is the unanswered "which plan" question, or nil.
func (m *model) chooseQuestionWaiting() *chooseQuestion {
	var q chooseQuestion
	if json.Unmarshal([]byte(m.beginText(chooseQuestionFile)), &q) != nil || q.Question == "" {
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
		question += fmt.Sprintf("\n%q is open. A full plan and a fix both go into it, and what is built stays. Open leaves it as it is.", record.Name)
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
			guard, err := m.lockWork()
			if err == nil {
				_, err = m.choose(kind)
				_ = guard.Close()
			}
			if err != nil {
				m.addBlock("notice", "Plan", err.Error())
				return nil
			}
		}
		_ = os.Remove(m.beginPath(chooseQuestionFile))
		return m.sayWords(answer)
	})
}

// beginStage is what comes next before a plan can be sent: "study", "choose"
// once the study is closed, "design", or "" when the way to the plan is open.
func (m *model) beginStage() string {
	_, _, _, open := m.openPlan()
	way := m.stageWay()
	if open {
		way = m.newWay()
	}
	switch {
	case m.launch || m.beginText("skipped") != "" || !open && m.beginText("design.md") != "":
		return ""
	case way == studiedWay && m.judgedSince():
		return "study"
	case way == studiedWay:
		return "choose"
	case way == fullPlanKind && m.beginText("design.md") == "":
		return "design"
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
	for _, kind := range []string{"study", "design"} {
		text := m.beginText(kind + ".draft.md")
		if text == "" {
			continue
		}
		card := specCard{Kind: kind, blueprint: []byte(text), Why: m.beginText(kind + ".why")}
		card.Size, card.SizeFacts, _ = strings.Cut(m.beginText("size"), "\n")
		if kind == "design" {
			if old := m.designOfPlan(); old != "" {
				card.Changes = designChanges(old, text)
			}
			if open { // a study belongs to no plan
				card.Replaces = record.Name
			}
		}
		return card, true
	}
	return specCard{}, false
}

// beginWaits is whether a study or a design waits that holds the plan sent now.
// A study never holds what the open plan's work corrects.
func (m *model) beginWaits() bool {
	card, waiting := m.waitingBegin()
	return waiting && !(card.Kind == "study" && m.working)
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

// clearBegin files the design of the work that closed beside its blueprint in
// dir. A study that belongs to no plan yet stays, for a build of its own.
func (m *model) clearBegin(dir string) error {
	if m.beginText("design.md") != "" {
		if err := os.Rename(m.beginPath("design.md"), filepath.Join(dir, "design.md")); err != nil {
			return err
		}
	}
	for _, what := range []string{"design", "design-changed", "plan", "plan-changed"} {
		m.forgetAdvised(what)
	}
	if m.stageWay() == "" && m.beginText("study.draft.md") == "" {
		return m.emptyBegin("talk") // nothing new was judged: what ran was the plan's
	}
	return m.emptyBegin(unplanned...)
}

// outlives are the files of the start that belong to the project, not to one
// piece of work.
var outlives = []string{"kind", "kind.by", "kind.why", "study.before.md", "plan.before", closingFile}

// unplanned are the files of something new, from its judgement to the choice of
// its plan. Approving a plan clears them, so beside an open plan they are never
// that plan's own.
var unplanned = []string{"judged.json", "size", "talk", "ran.json", "study.draft.md", "study.why", "study.md", studyPlace, chosenFile, chooseQuestionFile, "skipped", cancelled, "advised", "read.study", "rounds.study", "noted.study", "unread.study"}

// emptyBegin removes everything kept for the work at hand but these.
func (m *model) emptyBegin(but ...string) error {
	m.keepSent("", sentPiece{})
	files, err := os.ReadDir(m.beginPath(""))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, file := range files {
		if !slices.Contains(outlives, file.Name()) && !slices.Contains(but, file.Name()) {
			if err := removeState(m.beginPath(file.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// settleStart ends the start of a plan the owner approved: its study is filed,
// and what was judged and chosen for it is done with. While something new is
// studied, what was judged and said for it stays.
func (m *model) settleStart(studying bool) error {
	if err := m.fileOldStudy(); err != nil {
		return err
	}
	if studying {
		return removeState(m.beginPath(chosenFile), m.beginPath("skipped"), m.beginPath(studyPlace))
	}
	m.forgetAdvised("study")
	for _, name := range unplanned {
		if name != "advised" {
			if err := removeState(m.beginPath(name)); err != nil {
				return err
			}
		}
	}
	return nil
}

// fileOldStudy keeps the study of the work before for the next one to build on.
func (m *model) fileOldStudy() error {
	if m.beginText("study.md") == "" {
		return nil
	}
	return os.Rename(m.beginPath("study.md"), m.beginPath("study.before.md"))
}

// studyPlace names the document an approved study is kept in.
const studyPlace = "study.at"

const studiesDir = ".mrcode/studies"

// notInProject stands for the place of a study that has no document.
const notInProject = "/plan study"

// fileStudy keeps an approved study as a document of the project. It belongs to
// no plan, and nothing removes it. Git leaves it out unless the owner says so.
func (m *model) fileStudy(text string) (string, error) {
	// Opened as a root, so no link in the project leads it out.
	root, err := os.OpenRoot(m.root)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := root.MkdirAll(studiesDir, 0o755); err != nil {
		return "", err
	}
	if _, err := root.Stat(studiesDir + "/.gitignore"); errors.Is(err, os.ErrNotExist) {
		err = root.WriteFile(studiesDir+"/.gitignore", []byte("*\n"), 0o644)
		if err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	name := studiesDir + "/" + time.Now().Format("2006-01-02") + "-" + studySlug(text)
	for n := 1; ; n++ {
		file := name + ".md"
		if n > 1 {
			file = fmt.Sprintf("%s-%d.md", name, n)
		}
		out, err := root.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = out.WriteString(strings.TrimSpace(text) + "\n")
		return file, errors.Join(err, out.Close())
	}
}

// keepStudy gives an approved study its document and notes where it is. With
// none written, the study is closed all the same.
func (m *model) keepStudy(text string) (place string, failed, err error) {
	if place, failed = m.fileStudy(text); failed != nil {
		place = notInProject
	}
	return place, failed, writeState(m.beginPath(studyPlace), []byte(place), false)
}

// studySlug is a short file name from what the study is about.
func studySlug(text string) string {
	about := studyParts(text, beginParts["study"].sections)["What you want"]
	for _, line := range strings.Split(text, "\n") {
		if title, ok := strings.CutPrefix(line, "# "); ok {
			about = title
			break
		}
	}
	words := strings.FieldsFunc(strings.ToLower(about), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	name := []rune(cmp.Or(strings.Join(words[:min(6, len(words))], "-"), "study"))
	return string(name[:min(60, len(name))])
}

// beginNote carries what was agreed at the start into every turn. An open plan
// holds by its own words: its study is named, not repeated.
func (m *model) beginNote() string {
	note := m.beginPart("study") + m.beginPart("design")
	if _, _, record, open := m.openPlan(); open && record.Study != "" {
		note = "\n\nThe study before the open plan: " + record.Study + ". It is research; the plan is what holds." + note
	}
	return note
}

// beginPart is the study or the design in it.
func (m *model) beginPart(kind string) string {
	name := strings.ToLower(beginParts[kind].title)
	if text := m.beginText(kind + ".md"); kind == "study" && text != "" {
		return "\n\nThe study the owner closed\n- It is research, for the plan that comes from it. A plan holds what its own requirements say.\n\n" + text
	} else if text != "" {
		return fmt.Sprintf("\n\nThe %s the owner approved\n- Hold to it in every step.\n\n%s", name, text)
	}
	if text := m.beginText(replacedDesign); kind == "design" && text != "" {
		return "\n\nThe design approved before the study\n- Correct what the study changes.\n\n" + text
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
	if _, judged := m.judgedChange(); judged && m.projectKind() != "" {
		shape = "whole, every line of this shape filled:\n" + m.studyShape()
	}
	stage := m.beginStage()
	if stage == "" {
		if m.launch {
			return "" // launchNote says it
		}
		switch m.beginText(chosenFile) {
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
	case m.beginText(chosenFile) == fixPlanKind:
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

// stageWay reads how far the work has come from what is kept of it: judged,
// studied, the kind the owner chose, or "".
func (m *model) stageWay() string {
	switch {
	case m.beginText(chosenFile) != "":
		return m.beginText(chosenFile)
	case m.beginText("study.md") != "":
		return studiedWay
	case m.beginText("judged.json") != "":
		return judgedWay
	}
	return ""
}

// newWay is how far something new has come while a plan is open, or "" while
// that plan is worked on or corrected.
func (m *model) newWay() string {
	if _, _, _, open := m.openPlan(); !open || m.working || m.correcting() {
		return ""
	}
	return m.stageWay()
}

// correcting is whether the open plan's own design or plan is being corrected:
// a fault was named in it, its card waits, or the plan must still follow it.
func (m *model) correcting() bool {
	_, plan, _, open := m.openPlan()
	if !open {
		return false
	}
	if m.beginText("design.draft.md") != "" || m.planOutdated() {
		return true
	}
	if path, work := m.ownDraft(); work && fileReadable(path) {
		return true
	}
	_, held := m.openCause(plan.ID, time.Now()) // a question to the owner corrects nothing
	return held
}

// cancelled marks a closed study whose plan the owner cancelled: only their
// choice takes it into another one.
const cancelled = "cancelled"

// leaveStudy ends the way from a closed study to a plan. Its document stays.
func (m *model) leaveStudy() error {
	return errors.Join(m.fileOldStudy(), removeState(m.beginPath(studyPlace), m.beginPath(cancelled)))
}

// setSkipped is the owner's leave to go without a study or a design.
func (m *model) setSkipped(why string) error {
	if fileReadable(m.beginPath(cancelled)) {
		if err := m.leaveStudy(); err != nil {
			return err
		}
	}
	return errors.Join(writeState(m.beginPath(chosenFile), []byte(fullPlanKind), false), writeState(m.beginPath("skipped"), []byte(why), false))
}

// fullIntoPlan and fixIntoPlan are what Main is told when one is chosen while a
// plan is open: there is one plan, and what is new goes into it.
const fullIntoPlan = "\n- Chosen: a full plan. It goes into the open plan: the design first where this changes it (propose_design, with why), then propose_plan with changes: its requirements and tasks. What is built stays, and the work goes on after their yes."

const fixIntoPlan = "\n- Chosen: a fix. It goes into the open plan: propose_plan with changes. What was found, where it is, what must stay as it is, and the task that changes only those lines and checks both. The rest stays, and the work goes on after their yes."

// choose keeps the owner's choice and says what follows from it. While a plan
// is open a full one and a fix go into it, and open leaves it as it is.
func (m *model) choose(kind string) (string, error) {
	if err := writeState(m.beginPath(chosenFile), []byte(kind), false); err != nil {
		return "", err
	}
	_ = os.Remove(m.beginPath(chooseQuestionFile))
	_ = os.Remove(m.beginPath(cancelled))
	_, _, _, open := m.openPlan()
	switch {
	case open:
		return m.intoPlan(), nil
	case kind == fixPlanKind:
		return fixPlanShape, nil
	}
	return m.beginRule(), nil
}

// intoPlan is how what the owner chose goes on while a plan is open.
func (m *model) intoPlan() string {
	switch m.beginText(chosenFile) {
	case fixPlanKind:
		return fixIntoPlan
	case fullPlanKind:
		if m.beginStage() == "design" {
			return fullIntoPlan + m.beginRule()
		}
		return fullIntoPlan
	}
	return m.beginRule()
}

// closingFile names the plan that is closing, its folder in closed/ and its
// waiting revision, until every step is done.
const closingFile = "closing"

// finishClosing does the rest of a close, also one that a stop cut short.
func (m *model) finishClosing() error {
	closing := m.beginText(closingFile)
	if closing == "" {
		return nil
	}
	dir, rest, _ := strings.Cut(closing, "\n")
	revision, name, _ := strings.Cut(rest, "\n")
	dir = filepath.Join(m.stateDir, "closed", filepath.Base(dir))
	if _, plan, _, open := m.openPlan(); open {
		if !strings.HasSuffix(dir, "-"+plan.ID[:min(12, len(plan.ID))]) {
			return removeState(m.beginPath(closingFile)) // it closed, and another was opened since
		}
		// Stopped before it closed: it is still open.
		return errors.Join(os.RemoveAll(dir), removeState(m.beginPath(closingFile)))
	}
	if path := filepath.Join(m.stateDir, filepath.Base(revision)); revision != "" && fileReadable(path) {
		// A correction of a plan that is closed corrects nothing any more.
		if err := os.Rename(path, filepath.Join(dir, "revision.md")); err != nil {
			return err
		}
	}
	if err := m.clearBegin(dir); err != nil {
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
	return nil
}

// planFacts are what the card of a waiting plan shows beside it.
var planFacts = []string{"why", judgedFor, planFrom, planSize, "change.json", "straight", "approved-data"}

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
const notTheirWords = "owner_said is not a whole sentence the owner wrote in this chat. Give the whole sentence, exactly as they wrote it, or leave it out and they are asked."

// choosePlanTool puts the kind of plan to the owner, with what Mr. Code
// proposes first. Where nobody is there his proposal stands, and the plan's
// own card waits for them.
func (m *model) choosePlanTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "choose_plan",
			Description: "Once the owner closed the study, and apart from it: propose which kind of plan this needs. The owner has the last word.\n- full: new or large. Requirements, design, tasks.\n- fix: debugging or a fast fix. Findings, located, tasks that change only those lines.\n- open: no plan. Go on together here, back and forth.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string","enum":["full","fix","open"]},"found":{"type":"string","description":"For the owner: what the study found and what you recommend, one or two plain lines"},"why":{"type":"string","description":"Why this kind, one plain line"},"owner_said":{"type":"string","description":"Only when the owner already chose: the whole sentence of theirs that says it, exactly as they wrote it"}},"required":["kind","found","why"],"additionalProperties":false}`),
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
			said := strings.TrimSpace(args.OwnerSaid) != ""
			if m.beginText(chosenFile) == kind && !said {
				return keep() // the owner already chose, and is not asked again
			}
			// What a full plan must show follows from what the project is.
			if kind == fullPlanKind && m.projectKind() == "" {
				return refuse("no project kind is recorded yet: read the facts and record it with set_project_kind.")
			}
			options := []string{planLabel(kind) + recommendedPlan}
			for _, one := range planKinds {
				if one.kind != kind {
					options = append(options, one.label)
				}
			}
			question := args.Found + "\n\nMr. Code recommends the first: " + args.Why
			// The question waits for the owner until it is answered, also when
			// Mr. Code closes with it open.
			wait := func() error {
				data, err := json.Marshal(chooseQuestion{Question: question, Options: options})
				if err != nil {
					return err
				}
				return writeState(m.beginPath(chooseQuestionFile), data, false)
			}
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
					if err := wait(); err != nil {
						return refuse(err.Error())
					}
					return agent.ToolResult{Content: "The owner chooses which plan: the question waits for them in the window. End your reply now and wait for their answer.", AwaitOwner: true}, nil
				}
			default:
				if err := wait(); err != nil {
					return refuse(err.Error())
				}
				answer, err := m.project.AskOwner(ctx, m.whichPlan(question), options)
				if err != nil {
					return agent.ToolResult{}, err
				}
				if answer == "" {
					return agent.ToolResult{Content: "The owner closed the question without choosing. End your reply now, and let them say how to go on.", AwaitOwner: true}, nil
				}
				if kind = planKindOf(answer); kind == "" {
					_ = os.Remove(m.beginPath(chooseQuestionFile))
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
	if (m.beginText("study.md") != "" || m.beginText("skipped") != "") && !m.judgedSince() {
		return ""
	}
	if m.advised("study") || slices.ContainsFunc(m.lanesActive(), func(l *bgLane) bool { return l.label == advisorsOn("study") }) {
		return "the study is not closed. What the advisors say goes into it first; then propose_study, and the owner closes it."
	}
	judged, found := m.judgedChange()
	if !found {
		return "the way here is judge_change, set_project_kind, propose_study, and the owner closes the study. Nobody has judged this change yet."
	}
	if allowed, _ := m.checkRule(straightAction, ""); judged.Study && allowed != "allow" {
		return "this change is " + judged.Size + ", and its study is not closed: propose_study, and the owner closes it. Only the owner decides to skip it, with /plan skip."
	}
	return ""
}

// judgedSince reports something else judged after the study was closed, or
// after open or a fix was chosen: that study says nothing about it.
func (m *model) judgedSince() bool {
	after := map[string]string{studiedWay: "study.md", openPlanKind: chosenFile, fixPlanKind: chosenFile}[m.stageWay()]
	if after == "" {
		return false
	}
	closed, err := os.Stat(m.beginPath(after))
	judged, none := os.Stat(m.beginPath("judged.json"))
	return err == nil && none == nil && judged.ModTime().After(closed.ModTime())
}

func planLabel(kind string) string {
	for _, one := range planKinds {
		if one.kind == kind {
			return one.label
		}
	}
	return ""
}

// recommendedPlan marks the choice Mr. Code recommends, on the choice itself.
const recommendedPlan = " (recommended)"

func planKindOf(label string) string {
	label = strings.TrimSuffix(strings.TrimSpace(label), recommendedPlan)
	for _, one := range planKinds {
		if one.label == label {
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
			if !namedWhole(located, file) {
				faults = append(faults, "task "+task.ID+" may change "+file+", which Located does not name")
			}
		}
	}
	return strings.Join(faults, ". Also, "), notes
}

// namedWhole says whether text names this file, and not only one whose name
// holds it. A folder is named by anything in it.
func namedWhole(text, file string) bool {
	if strings.HasSuffix(file, "/") {
		return strings.Contains(text, file)
	}
	return regexp.MustCompile(`(?:^|[^\w./-]|\./)` + regexp.QuoteMeta(file) + `(?:$|[^\w./-]|\.(?:\W|$))`).MatchString(text)
}

const cardOpens = "\n- Only its answer says whether the card is open. Until then, do not tell the owner it is in their card."

// proposeBeginTools hand the owner the study and the design, each in its own
// card. heard says whether the owner has answered since the change was judged; it
// is nil where nobody can, and the card itself carries what is open to them.
func (m *model) proposeBeginTools(heard func() bool, saved func(kind string)) []agent.Tool {
	about := map[string]string{
		"study":  "Sum up what you and the owner settled in the chat, for their yes in its card. Never to ask them something." + cardOpens,
		"design": "Send the map and design for the owner to approve in its card, after the approved study." + cardOpens,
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
				text := strings.TrimSpace(args.Text)
				form, note := m.beginFault(part, text), ""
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
				if stage := m.beginStage(); kind == "design" && !m.working && (stage == "study" || stage == "choose" || m.newWay() == judgedWay) {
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
					beside := apartFromStudy(m.beginText("study.md"), text)
					told := beside == m.beginText("apart.design") && m.advised(kind) // with what the advisors said
					if err := writeState(m.beginPath("apart.design"), []byte(beside), false); err != nil {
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
				if card, waits := m.waitingBegin(); waits && card.Kind == kind && strings.TrimSpace(string(card.blueprint)) != text && !m.advised(kind+"-changed") {
					m.forgetAdvised(kind)
					m.markAdvised(kind + "-changed")
				}
				if result, waits := m.advisorsFirst(ctx, kind, text, args.Answer, "- Clear: you close it. propose_"+kind+" without \"answer\", "+again+ask+apart); waits {
					result.Content += m.notesFor(kind, note)
					return result, nil
				}
				if kind == "study" && m.advised(kind) && strings.TrimSpace(studyParts(text, append([]string{advisorsSaid}, part.sections...))[advisorsSaid]) == "" {
					return refuse("what the advisors said is not in it. Under What was found, **" + advisorsSaid + ":** each point: taken, checked, or left and why.\nCorrect only that: propose_study with changes.")
				}
				if err := writeState(m.beginPath(kind+".draft.md"), []byte(text), false); err != nil {
					return refuse(err.Error())
				}
				if err := writeState(m.beginPath(kind+".why"), []byte(strings.TrimSpace(m.project.Hide(args.Why))), false); err != nil {
					return refuse(err.Error())
				}
				m.forgetAdvised(kind + "-changed")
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
			Parameters:  json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string"},"why":{"type":"string","description":"One sentence naming the facts it rests on"},"owner_said":{"type":"string","description":"The whole sentence of the owner's that says it, exactly as they wrote it"}},"required":["kind"],"additionalProperties":false}`),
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
					return agent.ToolResult{Content: "The kind was not saved: " + notTheirWords, IsError: true}, nil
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
	sourceMark = regexp.MustCompile("(?i)https?://|`[^`]+`|\\b[a-z0-9][\\w-]*(\\.[\\w-]+)*\\.[a-z]{2,}\\b")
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
func (m *model) beginFault(part beginPart, text string) error {
	if part.kind != "study" {
		return part.complete(text, m.projectKind())
	}
	judged, _ := m.judgedChange()
	return studyFault(text, studyNeeds(judged, m.projectKind()), m.ran())
}

// needsNow lists what the study of the judged change must find out.
func (m *model) needsNow() string {
	judged, found := m.judgedChange()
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
		return "More work on \"" + name + "\", which was studied before"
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
	openText, openNow, _, open := m.openPlan()
	switch {
	case stage == "study" || stage == "choose":
		if open {
			return notChosen + ". A change to the open plan keeps its title: " + planName(openText, openNow), nil
		}
		return notChosen, nil
	case stage == "" && !open && m.beginText(chosenFile) == openPlanKind:
		return "open was chosen, which has no plan. When it grew into one: choose_plan again", nil
	}
	if !open && !m.launch {
		switch fix := spec.ReadBlueprint(body).IsFix(); {
		case fix && m.beginText(chosenFile) != fixPlanKind:
			return "the plan of a fix was not chosen. A full plan begins with its requirements; for a fix: choose_plan again", nil
		case !fix && m.beginText(chosenFile) == fixPlanKind:
			return "a fix was chosen." + fixPlanShape, nil
		}
	}
	// A plan from before the study was apart may keep the one it has.
	if len(spec.ReadBlueprint(body).Study) > 0 && !m.launch && len(spec.ReadBlueprint(openText).Study) == 0 {
		return "the study is no part of a plan. Take \"## Study\" out: a full plan begins with its requirements", nil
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
	if err := m.beginFault(beginParts[card.Kind], string(card.blueprint)); !onlyNoted(err) {
		m.specReview = false
		missing := err.Error()
		if at := strings.Index(missing, ". The whole shape"); at > 0 {
			missing = missing[:at]
		}
		m.addBlock("notice", beginParts[card.Kind].title, "Not approved yet; Mr. Code is fixing it: "+missing+".")
		return m.goOn("The owner tried to approve the " + card.Kind + ", and it was refused: " + err.Error() + " Correct only that: propose_" + card.Kind + " with changes.")
	}
	guard, err := m.lockWork()
	if err != nil {
		return fail(err)
	}
	defer guard.Close()
	if err := m.finishClosing(); err != nil {
		return fail(err)
	}
	_, _, _, open := m.openPlan()
	if card.Kind == "design" {
		if err := m.holdForDesign(); err != nil {
			return fail(err)
		}
	}
	if err := writeState(m.beginPath(card.Kind+".md"), card.blueprint, false); err != nil {
		return fail(err)
	}
	if err := removeState(m.beginPath(card.Kind + ".draft.md")); err != nil {
		return fail(err)
	}
	m.forgetAdvised(card.Kind)
	was := ""
	said, next := "Saved. Next: the plan.", "The owner approved the map and design. The plan that builds all of it comes next (propose_plan)."+namesToPlan(string(card.blueprint))
	if card.Kind == "study" {
		said, next = "Next: which plan it needs.", "The owner approved the study, and it is closed. Next, apart from it: propose which plan it needs (choose_plan)."
		place, failed, err := m.keepStudy(string(card.blueprint))
		if err != nil {
			return fail(err)
		}
		if failed != nil {
			said = "Its document could not be written in the project: " + failed.Error() + "\n/plan study shows it. " + said
		} else {
			said = "Kept as a document of the project: " + place + ". " + said
		}
		// The next study has a talk of its own, and the early points were about
		// the one before.
		for _, name := range []string{chooseQuestionFile, "talk", "views.md", "read.study", chosenFile, "skipped", cancelled} {
			if err := removeState(m.beginPath(name)); err != nil {
				return fail(err)
			}
		}
		// A design drawn for an earlier study no longer holds; an open plan's does.
		if was = m.beginText("design.md"); was != "" && !open {
			if err := os.Rename(m.beginPath("design.md"), m.beginPath(replacedDesign)); err != nil {
				return fail(err)
			}
			was = "\n\nThe design approved before this study. Correct what the new study changes:\n" + was
		} else {
			was = ""
		}
	} else if err := removeState(m.beginPath(replacedDesign)); err != nil {
		return fail(err)
	}
	m.specCard, m.draftReady, m.specReview, m.specChoice = nil, false, false, 0
	m.addBlock("notice", beginParts[card.Kind].title+" approved", said)
	return m.goOn(next + was)
}

// changedIdea is what to do when the owner's idea outgrows the open plan.
const changedIdea = "\n- It changes who this is for, how it is used or what it does: say that back, ask, then judge_change, then a study of its own (propose_study, whole), then choose_plan."

// setAside is the owner's order to leave what waits: "study" leaves only that,
// "design" and "plan" what was sent for the plan, and "" everything. An open
// plan stays, and so does a study they closed.
func (m *model) setAside(what string) error {
	closed := []string{"study.md", studyPlace, cancelled}
	if what == "study" {
		m.forgetAdvised("study")
		for _, name := range unplanned {
			if name != "advised" && !slices.Contains(closed, name) {
				if err := removeState(m.beginPath(name)); err != nil {
					return err
				}
			}
		}
		m.asideDone()
		return nil
	}
	_, plan, _, open := m.openPlan()
	draft, _ := m.ownDraft()
	keep := closed
	if what != "" && m.beginText("study.draft.md") != "" {
		keep = slices.DeleteFunc(slices.Clone(unplanned), func(name string) bool { return name == chosenFile })
	}
	if open {
		keep = append(slices.Clone(keep), "design.md")
		if err := m.settleCauses(plan.ID, plan.ID); err != nil {
			return err
		}
		// The plan goes on with the design it was made for, or none.
		if kept := m.beginText("design.kept.md"); kept != "" {
			if err := writeState(m.beginPath("design.md"), []byte(kept), false); err != nil {
				return err
			}
		} else if m.planOutdated() {
			if err := removeState(m.beginPath("design.md")); err != nil {
				return err
			}
		}
	}
	if draft != "" {
		if err := removeState(draft); err != nil {
			return err
		}
	}
	if err := m.emptyBegin(keep...); err != nil {
		return err
	}
	m.asideDone()
	return nil
}

// studyStays says where the study the owner closed is.
func (m *model) studyStays() string {
	if m.beginText("study.md") == "" {
		return ""
	}
	if place := m.beginText(studyPlace); place != "" {
		return " The study stays: " + place + "."
	}
	return " The study stays: /plan study shows it."
}

// asideDone clears the card and the data kept for it.
func (m *model) asideDone() {
	m.dropDataCopies()
	m.specCard, m.draftReady, m.specReview, m.specChoice = nil, false, false, 0
}

// cancelStart drops the way to a plan: what waits, the choice and, with no plan
// open, the design. An open plan stays, and so does a closed study: another plan
// can still be chosen for it, until that choice is cancelled too. It returns
// what the owner reads and what the model is told.
func (m *model) cancelStart() (string, string) {
	_, _, _, open := m.openPlan()
	gone := m.toCancel()
	if len(gone) == 0 {
		if open {
			return "Plan", "Nothing waits to be cancelled. The open plan stays; /unlock files it unfinished."
		}
		return "Plan", "Nothing waits to be cancelled." + m.studyStays()
	}
	stays, ends := m.studyStays(), m.stageWay() == studiedWay && slices.Equal(gone, []string{choiceLeft})
	err := m.setAside("")
	if err == nil && ends {
		err = m.leaveStudy()
	} else if err == nil && m.beginText("study.md") != "" {
		err = writeState(m.beginPath(cancelled), []byte("yes"), false)
	}
	if err != nil {
		return "Plan", err.Error()
	}
	m.messages = append(m.messages, provider.Message{Role: "user", Note: true, Content: agent.NotePrefix + "The owner cancelled " + strings.Join(gone, ", ") + ". Do not go back to it or build on it; start from what the owner says next." + stays})
	said := "Thrown away: " + strings.Join(gone, ", ") + "." + stays + " Say what you want next."
	if open {
		said += " The open plan stays as it was."
	}
	if err := m.saveSession(m.messages); err != nil {
		said += "\nThe note to Mr. Code could not be saved: " + err.Error()
	}
	return "Cancelled", said
}

const choiceLeft = "the choice of a plan"

// toCancel names what /plan cancel throws away now.
func (m *model) toCancel() []string {
	_, plan, _, open := m.openPlan()
	var gone []string
	if card, waiting := m.waitingBegin(); waiting {
		gone = append(gone, strings.ToLower(card.waits()))
	}
	if draft, _ := m.ownDraft(); !open && m.planReviewReady() || fileReadable(draft) {
		gone = append(gone, "the drafted plan")
	}
	if m.planOutdated() {
		gone = append(gone, "the corrected design")
	} else if !open && m.beginText("design.md")+m.beginText(replacedDesign) != "" {
		gone = append(gone, "the map and design you approved for it")
	}
	if cause, held := m.openCause(plan.ID, time.Time{}); open && held {
		gone = append(gone, "the fault Mr. Code named in "+faultPlaces[cause.Where].named)
	}
	if name := map[string]string{fullPlanKind: "a full plan", fixPlanKind: "a fix", openPlanKind: "going on without a plan"}[m.beginText(chosenFile)]; name != "" {
		gone = append(gone, "the choice of "+name)
	} else if m.chooseQuestionWaiting() != nil {
		gone = append(gone, choiceLeft)
	}
	way := m.newWay()
	if !open {
		way = m.stageWay()
	}
	if way == judgedWay && m.beginText("study.draft.md") == "" {
		gone = append(gone, "the study under way")
	}
	if len(gone) == 0 && m.stageWay() == studiedWay {
		gone = append(gone, choiceLeft)
	}
	return gone
}

// toSkip says what /plan skip does now, or nothing where there is nothing to skip.
func (m *model) toSkip() string {
	_, _, _, open := m.openPlan()
	card, waiting := m.waitingBegin()
	stage := m.beginStage()
	switch {
	case waiting && open:
		aside := strings.ToLower(card.waits())
		if draft, _ := m.ownDraft(); card.Kind == "design" && fileReadable(draft) {
			aside += ", the drafted plan"
		}
		return "Set aside: " + aside + ". The open plan stays as it was."
	case !open && m.beginText(chosenFile) == openPlanKind:
		return "Go from no plan straight to a full plan."
	case stage == "study" || m.newWay() == judgedWay:
		return "Skip the study and the design and go straight to a full plan."
	case stage != "" || waiting:
		does := "Skip the design and go straight to a full plan."
		if m.beginText("study.md") != "" {
			does += " The study you approved stays."
		}
		return does
	}
	return ""
}

// asideNow is what /plan cancel or /plan skip does now, and what it does it to.
func (m *model) asideNow(what string) (does, to string) {
	if what == "skip" {
		does = m.toSkip()
	} else if gone := m.toCancel(); len(gone) > 0 {
		does = "Throw away: " + strings.Join(gone, ", ") + "."
	}
	card, _ := m.waitingDraft()
	begun, _ := m.waitingBegin()
	return does, does + "\n" + string(card.blueprint) + "\n" + string(begun.blueprint)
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
	if _, to := m.asideNow(agreed.what); to == agreed.to {
		return "What the owner agreed to set aside is still there: " + m.blocks[len(m.blocks)-1].body
	}
	return "What the owner agreed to is done (/plan " + agreed.what + "). Go on from there with what they want."
}

// setAsideTool lets Mr. Code suggest what the owner can type as /plan cancel
// and /plan skip. Their yes runs that same command as the turn ends.
func (m *model) setAsideTool(agreed func(agreedAside)) agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "set_aside",
			Description: "Suggest to the owner what is no longer needed on the way to a plan. They decide.\n- cancel: drop what waits and the way to a plan, when it no longer fits what they want. A closed study stays.\n- skip: go straight to the plan, when a study or design would add nothing.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"what":{"type":"string","enum":["cancel","skip"]},"why":{"type":"string","description":"For the owner: why, one plain line"},"owner_said":{"type":"string","description":"Only when the owner already asked for it: the whole sentence of theirs that says it, exactly as they wrote it"}},"required":["what","why"],"additionalProperties":false}`),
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
	if err := removeState(m.beginPath("study.draft.md"), m.beginPath("design.draft.md"), m.beginPath(chooseQuestionFile)); err != nil {
		return err
	}
	return m.setSkipped(why)
}

// goOn runs the next step of the start with Mr. Code's own note.
func (m *model) goOn(note string) tea.Cmd {
	if m.planOutdated() {
		note += "\n\nThe open plan was made for the design before. Leave its work until the owner approves the revised plan."
	} else if _, _, _, open := m.openPlan(); open {
		note += "\n\nThe open plan stays as it is until the owner approves a change to it."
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
	_ = json.Unmarshal([]byte(m.beginText("talk")), &t)
	return t
}

func (m *model) keepTalk(t talk) error {
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return writeState(m.beginPath("talk"), data, false)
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

// ownerPicks notes the owner's answer to a question he asked them. It counts
// for the change it is about, also when that is judged only after it.
func (m *model) ownerPicks() {
	if err := m.keepTalk(talk{Chat: filepath.Base(m.sessionPath), Heard: true}); err != nil {
		logEvent("study", "cannot keep that the owner answered", err)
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
	kind, size := m.projectKind() != "", fileReadable(m.beginPath("size"))
	if !kind {
		lacks = append(lacks, "no project kind is recorded yet. Read the facts and record it with set_project_kind first; a study does not go out without one")
	}
	if !size {
		lacks = append(lacks, "nobody has judged this change yet. Name what it would change with judge_change first")
	}
	// What the study must find out follows from both.
	if kind && size {
		if fault := m.beginFault(beginParts["study"], text); !onlyNoted(fault) {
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
	headed := false // the part stands under a heading: a bold line in it is its own
	for _, line := range strings.Split(text, "\n") {
		heading := strings.HasPrefix(line, "## ")
		if found := studyLine.FindStringSubmatch(line); found != nil {
			named := slices.IndexFunc(names, func(name string) bool { return strings.EqualFold(name, strings.TrimSpace(found[1])) })
			if heading || named >= 0 || !headed {
				at, headed = named, heading
			}
		} else if heading {
			at, headed = -1, true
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
