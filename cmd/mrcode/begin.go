package main

import (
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

func (m *model) beginPath(name string) string {
	return filepath.Join(m.stateDir, "start", name)
}

func (m *model) beginText(name string) string {
	if m.stateDir == "" || m.launch {
		return ""
	}
	data, _ := os.ReadFile(m.beginPath(name))
	return strings.TrimSpace(string(data))
}

// beginStage is what has to be agreed next before a plan can be sent: "study",
// "design", or "" when the way to the plan is open. An open plan is already
// past it, and the owner can skip it.
func (m *model) beginStage() string {
	if m.launch || m.beginText("skipped") != "" {
		return ""
	}
	if _, _, _, open := m.openPlan(); open {
		return ""
	}
	for _, kind := range []string{"study", "design"} {
		if m.beginText(kind+".md") == "" {
			return kind
		}
	}
	return ""
}

// waitingBegin is a study or a design the owner has not answered yet.
func (m *model) waitingBegin() (specCard, bool) {
	for _, kind := range []string{"study", "design"} {
		if text := m.beginText(kind + ".draft.md"); text != "" {
			card := specCard{Kind: kind, blueprint: []byte(text)}
			card.Size, card.SizeFacts, _ = strings.Cut(m.beginText("size"), "\n")
			card.Why = m.beginText(kind + ".why")
			if old := m.designOfPlan(); kind == "design" && old != "" {
				card.Changes = designChanges(old, text)
			}
			if _, _, record, open := m.openPlan(); open {
				card.Replaces = record.Name
			}
			return card, true
		}
	}
	return specCard{}, false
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

// clearBegin files what was agreed at the start once its work has closed. The
// texts stay beside the next start as what it grows from.
func (m *model) clearBegin() {
	for _, kind := range []string{"study", "design"} {
		if text := m.beginText(kind + ".md"); text != "" {
			if writeState(m.beginPath(kind+".before.md"), []byte(text), false) != nil {
				continue
			}
		}
		_ = os.Remove(m.beginPath(kind + ".md"))
	}
	for _, name := range []string{"skipped", "reopened", "talk", "judged.json", "rests.json", "redesigned", "design.kept.md", "views.md"} {
		_ = os.Remove(m.beginPath(name))
	}
	_ = os.Remove(m.advisedPath())
}

// beginNote carries what was agreed at the start into every turn.
func (m *model) beginNote() string {
	var b strings.Builder
	for _, kind := range []string{"study", "design"} {
		name := strings.ToLower(beginParts[kind].title)
		if text := m.beginText(kind + ".md"); text != "" {
			fmt.Fprintf(&b, "\n\nThe %s the owner approved\n- Hold to it in every step.\n\n%s", name, text)
		} else if text := m.beginText(kind + ".before.md"); text != "" && m.beginText("reopened") != "" {
			fmt.Fprintf(&b, "\n\nThe %s the owner approved, open again\n- It no longer holds: %s.\n- Correct what that changes and keep the rest.\n\n%s", name, m.beginText("reopened"), text)
		} else if text != "" && m.beginStage() != "" {
			fmt.Fprintf(&b, "\n\nThe %s of the work before this, now finished\n- Build the next one on it and correct what changed.\n\n%s", name, text)
		}
	}
	return b.String()
}

// beginRule tells the model where the start stands and what comes next.
func (m *model) beginRule() string {
	stage := m.beginStage()
	if stage == "" {
		if m.launch {
			return "\n- New work starts in its own folder: open the project first. There you study it, talk it through with the owner and design it before any plan."
		}
		rule := "\n- When the goal is clear, send the plan with propose_plan, written in the format below. The owner can revise or approve it before work starts."
		if m.beginText("study.md") == "" {
			rule += "\n- Nobody studied it yet, so judge_change says what a study must find out." + shortStudy +
				"\n- The seven: " + strings.Join(beginParts["study"].sections, ", ") + "."
		}
		return rule
	}
	rule := "\n\nProject facts, read from the folder" +
		"\n- Decide the project kind from them, or with no facts from the owner's request, and record it with set_project_kind. If it is not clear, ask them." +
		"\n- " + m.factsForPrompt() + "\n"
	if m.projectKind() != "" {
		rule += "- Kind already recorded: " + m.projectKind() + ".\n"
	} else {
		rule += "- No kind recorded yet.\n"
	}
	rule += "\nHow new work starts" +
		"\n- Talk first. The study sums up what was settled; it, then the map and design, get the owner's yes in a card, and only then the plan.\n"
	if stage == "study" {
		rule += "Nothing is agreed yet, so begin with the owner.\n" +
			"1. Say back in plain words what you understood: what it is, who it is for and what must be true when it is done.\n" +
			"   - Ask the few questions whose answers would change it, and end your reply there.\n" +
			"2. Name what it would change with judge_change. It answers with what this study must find out: begin with what would cost most if it were wrong.\n" +
			"   - See it for yourself: read the place, run it with try_in_copy, open the page. A search line or your memory is no source.\n" +
			"3. Tell the owner in the chat what you found and what is still open, ask, and end your reply there. Talk as often as it takes.\n" +
			"4. Once they are satisfied, in any words, sum it up with propose_study, in this shape:\n" + studyShape
	} else {
		rule += "The study is approved (above). Now the map and design, with the owner.\n"
		if visualKind(m.projectKind()) {
			rule += "- People meet screens here: load the skill " + appDesign + " first, and any design skill the owner gave you: theirs wins where the two differ. Its direction and its way through the screens are part of this design.\n"
		}
		rule += "1. Ask what the map needs from them, a few short questions at a time, and end your reply there.\n" +
			"2. Work out the whole way through before any task: what may change, what must not, and what each decision rests on.\n" +
			"3. Send it with propose_design, in this shape:\n" + designShape(m.projectKind())
	}
	return rule + "\n\nWhen none of this is needed" +
		"\n- A fix or a small edit to something that already exists needs none of this: it goes the way below." +
		"\n- The same when the owner tells you, in any words, to go straight to the plan." + fixWay
}

// fixWay is a fix or an edit: the same blueprint, card, proof and live test,
// only smaller and aimed at one thing.
const fixWay = "\n\nA fix or an edit to what already works" +
	"\n- Find it first: reproduce the bug, or find the exact place of the edit. Read the error, the log or the screen, and name the cause and the files it lives in." +
	"\n- Then send its plan with propose_plan, saying in \"straight\" that it is a fix or an edit, each task touching only those files." + shortStudy +
	"\n- Each check proves the bug is gone or the edit is there, and that the project's own tests still pass." +
	"\n- When a person meets the change, the last task walks only the part it changed, as a user."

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
				Parameters:  json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","description":"The whole ` + kind + `, in the shape from the instructions"}` + more[kind] + `},"required":["text"],"additionalProperties":false}`),
			},
			Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
				refuse := func(why string) (agent.ToolResult, error) {
					return agent.ToolResult{Content: "The " + kind + " was not saved: " + why, IsError: true}, nil
				}
				var args struct{ Text, Why string }
				if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.Text) == "" {
					return refuse("send it whole as {\"text\": \"...\"}")
				}
				if m.launch {
					return refuse("no project is open. Open the folder the work will be made in with open_project first")
				}
				text := strings.TrimSpace(args.Text)
				if kind == "study" {
					lacks, err := m.talkLacks(text, heard)
					if err != nil {
						return agent.ToolResult{}, err
					}
					if len(lacks) > 0 {
						return refuse(strings.Join(lacks, ".\n- And "))
					}
				}
				if kind == "design" && m.beginText("study.md") == "" && m.beginText("skipped") == "" {
					return refuse("the owner has not approved a study yet. Send it with propose_study first")
				}
				if kind == "design" && m.projectKind() == "" {
					return refuse("no project kind is recorded yet. Record it with set_project_kind first; a design does not go out without one, so an app cannot pass without screens")
				}
				if err := m.beginFault(part, text); err != nil {
					return refuse(err.Error())
				}
				if kind == "design" {
					if err := m.redesignFault(text, args.Why); err != nil {
						return refuse(err.Error())
					}
				}
				own := ""
				if kind == "design" {
					own = m.ownViews(ctx)
				}
				if said := own + m.adviseOnce(ctx, kind, text); said != "" {
					ask := ""
					if heard != nil {
						ask = "\n- What only the owner can settle, ask in the chat and end your reply there; send it after they answer."
					}
					return agent.ToolResult{Content: "Not shown to the owner yet. Their advisors read the whole " + kind + " first:\n" + said + "\n\n- Verify what they say, look up what is missing, then send the whole " + kind + " again with propose_" + kind + ".\n- The owner reads that version." + ask, NotRun: true}, nil
				}
				if err := writeState(m.beginPath(kind+".draft.md"), []byte(text), false); err != nil {
					return refuse(err.Error())
				}
				if err := writeState(m.beginPath(kind+".why"), []byte(strings.TrimSpace(m.project.Hide(args.Why))), false); err != nil {
					return refuse(err.Error())
				}
				saved(kind)
				return agent.ToolResult{Content: part.title + " saved. Its card opens under your reply, where the owner approves it or keeps talking. End your reply now with two or three plain sentences: what matters most in it."}, nil
			},
		})
	}
	out = append(out, m.judgeChangeTool(), m.tryInCopyTool(), agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "set_project_kind",
			Description: "Record what kind of project this is, one of: " + strings.Join(projectKinds, ", ") + ".",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"kind":{"type":"string"},"why":{"type":"string","description":"One sentence naming the facts it rests on"}},"required":["kind"],"additionalProperties":false}`),
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct{ Kind, Why string }
			if err := json.Unmarshal(raw, &args); err != nil || !validKind(strings.TrimSpace(args.Kind)) {
				return agent.ToolResult{Content: "The kind was not saved. Give one of: " + strings.Join(projectKinds, ", "), IsError: true}, nil
			}
			if err := m.setProjectKind(strings.TrimSpace(args.Kind), "main", args.Why); err != nil {
				return agent.ToolResult{Content: "The kind was not saved: " + err.Error(), IsError: true}, nil
			}
			return agent.ToolResult{Content: "Project kind recorded as " + m.projectKind() + ". The owner sees it, and why, on the card and can correct it." + m.needsNow()}, nil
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
func (m *model) beginFault(part beginPart, text string) error {
	if part.kind != "study" {
		return part.complete(text, m.projectKind())
	}
	judged, _ := m.judgedChange()
	if err := studyFault(text, studyNeeds(judged, m.projectKind())); err != nil {
		return fmt.Errorf("%w. The whole shape:\n%s", err, studyShape)
	}
	return nil
}

// needsNow lists what the study of the judged change must find out.
func (m *model) needsNow() string {
	judged, found := m.judgedChange()
	if !found {
		return ""
	}
	return needsText(studyNeeds(judged, m.projectKind()))
}

// studyPart is what a plan says under its own "## Study".
func studyPart(body string) string {
	_, after, found := strings.Cut("\n"+body, "\n## Study\n")
	if !found {
		return ""
	}
	part, _, _ := strings.Cut(after, "\n## ")
	return part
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

// straightAction asks the owner whether new work may go without a study.
const straightAction = "Skip the study"

// wayToPlan reports why a plan cannot be sent yet, or "" when it can. straight
// is the model's one-line reason for going without a study and a design.
func (m *model) wayToPlan(ctx context.Context, straight string, plan spec.Spec, body string, judged changeSize) (string, error) {
	if _, waiting := m.waitingBegin(); waiting {
		return "the owner has not answered what you already sent them. End your reply and let them read it in its card", nil
	}
	if m.beginStage() == "" {
		if why, err := m.studyHolds(body, judged); why != "" || err != nil {
			return why, err
		}
		if m.beginText("skipped") == "" && !m.launch {
			gap := m.planGap(body)
			if err := m.liveTestFault(body, plan); err != nil {
				gap = strings.TrimPrefix(gap+". Also, "+err.Error(), ". Also, ")
			}
			return gap, nil
		}
		return "", nil
	}
	if why := m.beginText("reopened"); why != "" && m.beginText("study.md") == "" {
		return "the approved study is open again: " + why + ". Send the corrected one with propose_study first", nil
	}
	// The next plan for the work just finished builds on its approved study.
	if name := planName(body, plan); straight == "" && name == m.beginText("plan.before") && m.beginText("study.before.md") != "" {
		straight = "More work on \"" + name + "\", built on its approved study and design"
	}
	if straight == "" {
		return "the owner has not approved a " + m.beginStage() + " yet. Say back what you understood, study it and talk it through first (propose_study, then propose_design). Only a small change to something that exists, or the owner's own word to go straight to the plan, goes without: then say which in \"straight\"", nil
	}
	if why, err := m.studyHolds(body, judged); why != "" || err != nil {
		return why, err
	}
	// An edit whose facts are all known goes on; its card says who uses it,
	// and offers the study.
	if !judged.Study {
		return "", nil
	}
	// A run without a screen has only the owner's standing yes to go on.
	if m.headless {
		if m.decide(straightAction, "") == "allow" {
			return "", nil
		}
		return "this change is " + judged.Size + ", and nobody is here to say it may go without a study:\n" + judged.Facts + "\nSend the study with propose_study, with your questions for the owner in it. It waits for them", nil
	}
	if m.project == nil || m.project.ApproveCommand == nil {
		return "only the owner can skip the study, and there is no one to ask here", nil
	}
	ok, err := m.project.ApproveCommand(ctx, straightAction, "Mr. Code wants to go straight to a plan with "+tasksWord(len(plan.Tasks))+":\n"+straight+"\n\nThis change is "+judged.Size+":\n"+judged.Facts+"\n\nWithout a study and a design it builds from what you said so far. Nobody has looked at the people who will use it, at similar products or at the screens.")
	if err != nil {
		return "", err
	}
	if !ok {
		return "the owner wants it studied and designed first. Begin with the study: say back what you understood and ask what you need to know", nil
	}
	return "", writeState(m.beginPath("skipped"), []byte(straight), false)
}

// approveBegin records the owner's yes to the study or the design on the card
// and goes on with the next step.
func (m *model) approveBegin(straight bool) tea.Cmd {
	card := *m.specCard
	fail := func(err error) tea.Cmd {
		m.specReview = false
		m.addBlock("notice", beginParts[card.Kind].title, err.Error())
		return nil
	}
	// The kind can have been corrected on the card after the draft was sent;
	// the design must still fit the kind the owner is approving under.
	if card.Kind == "design" && m.projectKind() == "" {
		m.specReview = false
		m.addBlock("notice", beginParts[card.Kind].title, "This design is not approved because no project kind is recorded. Mr. Code will fix it.")
		return m.goOn("The owner tried to approve the design, and it was refused: no project kind is recorded, so nobody knows whether screens are needed. Record the kind from the facts with set_project_kind, then send the design again with propose_design.")
	}
	if err := m.beginFault(beginParts[card.Kind], string(card.blueprint)); err != nil {
		m.specReview = false
		missing := err.Error()
		if at := strings.Index(missing, ","); at > 0 {
			missing = missing[:at]
		}
		if at := strings.Index(missing, ". The whole shape"); at > 0 {
			missing = missing[:at]
		}
		m.addBlock("notice", beginParts[card.Kind].title, "This "+card.Kind+" is not approved because "+missing+". Mr. Code will fix it.")
		return m.goOn("The owner tried to approve the " + card.Kind + ", and it was refused: " + err.Error() + " Fix it and send it again with propose_" + card.Kind + ".")
	}
	if card.Kind == "design" {
		if err := m.holdForDesign(); err != nil {
			return fail(err)
		}
	}
	if err := writeState(m.beginPath(card.Kind+".md"), card.blueprint, false); err != nil {
		return fail(err)
	}
	if err := os.Remove(m.beginPath(card.Kind + ".draft.md")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(err)
	}
	m.forgetAdvised(card.Kind)
	was := ""
	if card.Kind == "study" {
		_ = os.Remove(m.beginPath("reopened"))
		_ = os.Remove(m.beginPath("talk"))     // the next study has a talk of its own
		_ = os.Remove(m.beginPath("views.md")) // said of the study before this one
		// The facts the owner approved it on; judging again never moves them.
		if err := writeState(m.beginPath("rests.json"), []byte(m.beginText("judged.json")), false); err != nil {
			return fail(err)
		}
		// A design drawn for an earlier study no longer holds.
		if was = m.beginText("design.md"); was != "" {
			if _, _, _, open := m.openPlan(); open && !m.planOutdated() {
				if err := writeState(m.beginPath("design.kept.md"), []byte(was), false); err != nil {
					return fail(err)
				}
			}
			if err := os.Rename(m.beginPath("design.md"), m.beginPath("design.before.md")); err != nil {
				return fail(err)
			}
			was = "\n\nThe design approved before this study. Correct what the new study changes:\n" + was
		}
	}
	m.specCard, m.draftReady, m.specReview, m.specChoice = nil, false, false, 0
	said, next := "Saved. It stays with every step from here. Next: the map and design, with you.", "The owner approved the study. Now the map and design: begin with what you need from them for it."
	switch {
	case straight:
		if err := m.skipBegin("The owner chose to go straight to the plan after the study."); err != nil {
			return fail(err)
		}
		said, next = "Saved. It stays with every step from here. Next: the plan.", "The owner approved the study and wants the plan now, without a separate design. Ask only what would change the plan, then send it with propose_plan."
	case card.Kind == "design":
		said, next = "Saved. It stays with every step from here. Next: the plan.", "The owner approved the map and design. Now write the plan that builds all of it and send it with propose_plan."+namesToPlan(string(card.blueprint))
	}
	m.addBlock("notice", beginParts[card.Kind].title+" approved", said)
	return m.goOn(next + was)
}

// changedIdea is what to do when the owner's idea outgrows the open plan.
const changedIdea = "\n- But when what they say changes who this is for, how people use it or what it does for them, more tasks on the old plan will not reach it: say back what you understood and ask what you need to know, then send the whole corrected study with propose_study and, after their yes, the map and design with propose_design. The revised plan comes after both."

// setAside is the owner's order to leave what waits and keep the open plan.
func (m *model) setAside() error {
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
		if err := os.Remove(m.beginPath("design.md")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for _, path := range []string{m.beginPath("study.draft.md"), m.beginPath("design.draft.md"), m.sessionPath + ".draft.md", m.whyPath(), m.sizePath(), m.planChangePath(), m.waitingDataPath(), m.beginPath("straight"), m.beginPath("redesigned"), m.beginPath("design.kept.md")} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	m.dropDataCopies()
	m.specCard, m.draftReady, m.specReview, m.specChoice = nil, false, false, 0
	return nil
}

// cancelStart is the owner's order to throw away what is not approved yet:
// the drafted plan, the study and the design waiting for a yes and, when no
// plan is open, the study and design agreed for a plan that never came, so
// none of them steers the next idea. A plan that is open stays; /unlock files
// it. The model is told, so it does not go back to what was cancelled.
func (m *model) cancelStart() (string, string) {
	_, _, _, open := m.openPlan()
	var gone []string
	if card, waiting := m.waitingBegin(); waiting {
		gone = append(gone, strings.ToLower(card.waits()))
	}
	if m.planReviewReady() || m.sessionPath != "" && fileReadable(m.sessionPath+".draft.md") {
		gone = append(gone, "the drafted plan")
	}
	if m.planOutdated() {
		gone = append(gone, "the corrected design")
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
		for _, name := range []string{"study.md", "design.md", "skipped", "reopened", "talk", "judged.json", "rests.json"} {
			if err := os.Remove(m.beginPath(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return "Plan", err.Error()
			}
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

// skipBegin is the owner's own order to go without a study or a design.
func (m *model) skipBegin(why string) error {
	for _, kind := range []string{"study", "design"} {
		if err := os.Remove(m.beginPath(kind + ".draft.md")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Remove(m.beginPath("reopened")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return writeState(m.beginPath("skipped"), []byte(why), false)
}

// goOn runs the next step of the start with Mr. Code's own note.
func (m *model) goOn(note string) tea.Cmd {
	if _, _, _, open := m.openPlan(); open {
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
	kind, size := m.projectKind() != "", m.beginText("size") != ""
	if !kind {
		lacks = append(lacks, "no project kind is recorded yet. Read the facts and record it with set_project_kind first; a study does not go out without one")
	}
	if !size {
		lacks = append(lacks, "nobody has judged this change yet. Name what it would change with judge_change first; the owner sees the facts on the card")
	}
	// What the study must find out follows from both.
	if kind && size {
		if fault := m.beginFault(beginParts["study"], text); fault != nil {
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
	case "design":
		return "The study is approved. Next the map and design, then the plan…"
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
