package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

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
		"The people who will use it",
		"Their pains, and how each is solved",
		"Similar products",
		"What the services already give",
		"Versions today",
		"Still open for you",
	}},
	"design": {"design", "Map and design", []string{
		"People and their way through",
		"Screens",
		"Languages and reading",
		"Look",
		"Behind the screens",
		"How you will see it running",
		"Live test as a user",
	}},
}

const studyFormat = "# Short name of what is being made\n" +
	"## What you want\nWhat you understood, in the owner's own terms, and what must be true when it is done.\n" +
	"## The people who will use it\nEach kind of person, where and how they will use it, and what they should see, feel and get at each moment: their whole experience, not only the features.\n" +
	"## Their pains, and how each is solved\n- What hurts them today, where you found it, and how it can be solved here.\n" +
	"## Similar products\n- Each one, its address, what it does well and what its users miss.\n" +
	"## What the services already give\n- Each service, account or connected product this will use, and what it already does, so nothing is built twice. For a copy of a product found on this computer: how old it is, and whether the running one is newer.\n" +
	"## Versions today\n- Each language, framework and model it would stand on: the current version and the address or command you read it from. Write None when it stands on nothing.\n" +
	"## Still open for you\n- The questions only the owner can answer, or None."

const designFormat = "# Short name of what is being made\n" +
	"## People and their way through\n- Each kind of person and their path, screen by screen: S1 → S2 → S4.\n" +
	"## Screens\n- **S1** name: what is on it, the exact words a person reads there, and what each part does.\n  states: first time, loading, empty, working, something went wrong, no connection\n" +
	"(one for every screen a person meets, with its states; for something without screens, every command or page they meet)\n" +
	"## Languages and reading\nWhich languages, which direction they read, text size and what is spoken aloud.\n" +
	"## Look\nColours, type, spacing and the feeling, in exact values.\n" +
	"## Behind the screens\nWhat is stored and where, the services it calls, and what happens when one fails.\n" +
	"## How you will see it running\nThe exact way the owner opens it and tries it, and when during the work they first can. You see each screen yourself with look_at_app while it is built; plan for that, not for a browser started by a command. For a phone app, plan a web version of the same screens from the first one on when its framework can make it, since that is the only way you see them; when it cannot, say here that nobody will have seen a screen before the owner holds it on a real phone.\n" +
	"## Live test as a user\nThe finished product as a real person gets it, ready to publish: how they get it (the install, the link, the store), their whole way through from the first screen to the main thing they came for, what they meet when something fails, and what each step must show them. What must be ready for it to be published, and what only the owner can do (an account, a key, a listing). Once it passes, nothing the work made for itself is left (scratch files, test data, servers and shells it started). This becomes the plan's last task."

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
	_ = os.Remove(m.beginPath("skipped"))
	_ = os.Remove(m.advisedPath())
}

// beginNote carries what was agreed at the start into every turn.
func (m *model) beginNote() string {
	var b strings.Builder
	for _, kind := range []string{"study", "design"} {
		name := strings.ToLower(beginParts[kind].title)
		if text := m.beginText(kind + ".md"); text != "" {
			fmt.Fprintf(&b, "\n\nThe %s the owner approved\n- Hold to it in every step.\n\n%s", name, text)
		} else if text := m.beginText(kind + ".before.md"); text != "" && m.beginStage() != "" {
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
		return "\n- When the goal is clear, send the plan with propose_plan, written in the format below. The owner can revise or approve it before work starts."
	}
	rule := "\n\nProject facts, read from the folder" +
		"\n- The software read these files and gives no label. Decide the project kind from them and record it with set_project_kind." +
		"\n- Kinds: " + strings.Join(projectKinds, ", ") + ". If there are no facts, take the kind from the owner's request; if that is not clear, ask them and do not guess." +
		"\n- " + m.factsForPrompt() + "\n"
	if m.projectKind() != "" {
		rule += "- Kind already recorded: " + m.projectKind() + (func() string {
			if visualKind(m.projectKind()) {
				return ". It has screens, so the design keeps the Screens heading."
			}
			return ". It has no screens, so the design does not need the Screens heading; cover every command or page a person meets instead. The live test as a user stays."
		})() + "\n"
	} else {
		rule += "- No kind recorded yet. Record it with set_project_kind before sending the study.\n"
	}
	rule += "\nHow new work starts" +
		"\n- Understand, say it back, study, talk, map and design, and only then the plan." +
		"\n- The owner approves the study and the design each in its own card.\n"
	if stage == "study" {
		rule += "Nothing is agreed yet, so begin with the owner.\n" +
			"1. Say back in plain words what you understood: what it is, who it is for and what must be true when it is done.\n" +
			"   - Ask the few questions whose answers would change it, and end your reply there.\n" +
			"   - Talk as often as it takes: they know these people and you do not.\n" +
			"2. Name what it would change with judge_change, then study it with the reading tools and the web:\n" +
			"   - The people who will use it, what hurts them today, and how each pain can be solved.\n" +
			"   - Similar products, and what their users miss.\n" +
			"   - What the services and products it connects to already give.\n" +
			"   - Today's versions of what it would stand on, looked up now and never from memory.\n" +
			"   - Open the pages; a search line is not a study.\n" +
			"3. Tell the owner what you found that they may not expect, and ask what it opens. Then send the study with propose_study, in this shape:\n" + studyFormat
	} else {
		rule += "The study is approved (above). Now the map and design, with the owner.\n" +
			"1. Ask what the study left open and what the map needs from them, a few short questions at a time, and end your reply there.\n" +
			"2. Draw the whole way through for each person: every screen, every state, every language, the look, and how the owner will see it running.\n" +
			"3. Send it with propose_design, in this shape:\n" + designFormat
	}
	return rule + "\n\nWhen none of this is needed" +
		"\n- A fix or a small edit to something that already exists needs none of this: it goes the way below." +
		"\n- The same when the owner tells you, in any words, to go straight to the plan." + fixWay
}

// fixWay is a fix or an edit: the same blueprint, card, proof and live test,
// only smaller and aimed at one thing.
const fixWay = "\n\nA fix or an edit to what already works" +
	"\n- Find it first: reproduce the bug, or find the exact place of the edit. Read the error, the log or the screen, and name the cause and the files it lives in." +
	"\n- Then send its plan with propose_plan, saying in \"straight\" that it is a fix or an edit, each task touching only those files." +
	"\n- Each check proves the bug is gone or the edit is there, and that the project's own tests still pass." +
	"\n- When a person meets the change, the last task walks only the part it changed, as a user."

// proposeBeginTools hand the owner the study and the design, each in its own
// card. spoken is how many times the owner has answered in this conversation.
func (m *model) proposeBeginTools(spoken func() int, saved func(kind string)) []agent.Tool {
	about := map[string]string{
		"study":  "Send the study for the owner to read and approve in its card: what they want, the people, their pains and how each is solved, similar products, what the services already give, and today's versions. Say back what you understood and hear the owner's answer first.",
		"design": "Send the map and design for the owner to read and approve in its card: the people's way through, every screen with its states and words, languages, the look, what is behind it, how the owner will see it running, and the live test as a user that proves it is ready to publish. It comes after the approved study.",
	}
	var out []agent.Tool
	for _, kind := range []string{"study", "design"} {
		part := beginParts[kind]
		out = append(out, agent.ToolFunc{
			ToolSpec: provider.ToolSpec{
				Name:        "propose_" + kind,
				Description: about[kind],
				Parameters:  json.RawMessage(`{"type":"object","properties":{"text":{"type":"string","description":"The whole ` + kind + `, in the shape from the instructions"}},"required":["text"],"additionalProperties":false}`),
			},
			Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
				refuse := func(why string) (agent.ToolResult, error) {
					return agent.ToolResult{Content: "The " + kind + " was not saved: " + why, IsError: true}, nil
				}
				var args struct{ Text string }
				if err := json.Unmarshal(raw, &args); err != nil || strings.TrimSpace(args.Text) == "" {
					return refuse("send it whole as {\"text\": \"...\"}")
				}
				if m.launch {
					return refuse("no project is open. Open the folder the work will be made in with open_project first")
				}
				if kind == "study" && !m.headless && spoken() < 2 {
					return refuse("the owner has not heard you yet. Say back in plain words what you understood, ask what you need to know, and end your reply there; send the study after they answer")
				}
				if kind == "study" && m.projectKind() == "" {
					return refuse("no project kind is recorded yet. Read the facts and record it with set_project_kind first; a study does not go out without one")
				}
				if kind == "study" && m.beginText("size") == "" {
					return refuse("nobody has judged this change yet. Name what it would change with judge_change first; the owner sees the facts on the card")
				}
				if kind == "design" && m.beginText("study.md") == "" && m.beginText("skipped") == "" {
					return refuse("the owner has not approved a study yet. Send it with propose_study first")
				}
				if kind == "design" && m.projectKind() == "" {
					return refuse("no project kind is recorded yet. Record it with set_project_kind first; a design does not go out without one, so an app cannot pass without screens")
				}
				text := strings.TrimSpace(args.Text)
				if err := part.complete(text, m.projectKind()); err != nil {
					return refuse(err.Error())
				}
				if said := m.adviseOnce(ctx, kind, text); said != "" {
					return agent.ToolResult{Content: "Not shown to the owner yet. Their advisors read the whole " + kind + " first:\n" + said + "\n\n- Verify what they say, look up what is missing, then send the whole " + kind + " again with propose_" + kind + ".\n- The owner reads that version.", NotRun: true}, nil
				}
				if err := writeState(m.beginPath(kind+".draft.md"), []byte(text), false); err != nil {
					return refuse(err.Error())
				}
				saved(kind)
				return agent.ToolResult{Content: part.title + " saved. Its card opens under your reply, where the owner approves it or keeps talking. End your reply now with two or three plain sentences: what matters most in it, and what you still need from them."}, nil
			},
		})
	}
	out = append(out, m.judgeChangeTool(), agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "set_project_kind",
			Description: "Record what kind of project this is, decided from the facts read from the folder (or, in an empty folder, from the owner's request). Kinds: " + strings.Join(projectKinds, ", ") + ". The owner can correct it on the card.",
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
			return agent.ToolResult{Content: "Project kind recorded as " + m.projectKind() + ". The owner sees it, and why, on the card and can correct it."}, nil
		},
	})
	return out
}

var (
	screenLine = regexp.MustCompile(`(?m)^\s*[-*]\s+\*\*(S\d+)\*\*`)
	sourceMark = regexp.MustCompile("https?://|`[^`]+`")
)

// sectionsFor is the headings this piece needs for the project kind. A design
// for a project without screens does not ask for "Screens"; the live test as
// a user stays for every project.
func (p beginPart) sectionsFor(kind string) []string {
	if p.kind != "design" || visualKind(kind) {
		return p.sections
	}
	var out []string
	for _, name := range p.sections {
		if name != "Screens" {
			out = append(out, name)
		}
	}
	return out
}

// complete says what the piece still lacks, so the next version adds that.
func (p beginPart) complete(text, kind string) error {
	found := p.read(text)
	var missing []string
	for _, name := range p.sectionsFor(kind) {
		if strings.TrimSpace(found[name]) == "" {
			missing = append(missing, "\"## "+name+"\"")
		}
	}
	if len(missing) > 0 {
		shape := studyFormat
		if p.kind == "design" {
			shape = designFormat
		}
		return errors.New("it lacks " + strings.Join(missing, ", ") + ", each a heading with its text under it. The whole shape:\n" + shape)
	}
	if p.kind == "study" {
		for _, name := range []string{"Similar products", "Versions today"} {
			if body := strings.TrimSpace(found[name]); !sourceMark.MatchString(body) && !strings.HasPrefix(strings.ToLower(strings.TrimLeft(body, "-* ")), "none") {
				return fmt.Errorf("\"%s\" names no source. Look it up now and give the address or the command you read it from, or begin it with None and say why", name)
			}
		}
		return nil
	}
	screens := screenLine.FindAllStringSubmatchIndex(found["Screens"], -1)
	if len(screens) == 0 {
		// Without screens in the project, no screen list is required; when
		// the designer wrote screens anyway, they are still held to the shape.
		if !visualKind(kind) {
			return nil
		}
		return errors.New("\"Screens\" lists none. Begin each with \"- **S1** name: what is on it\", so the plan can be held to it")
	}
	for i, at := range screens {
		end := len(found["Screens"])
		if i+1 < len(screens) {
			end = screens[i+1][0]
		}
		if !strings.Contains(strings.ToLower(found["Screens"][at[0]:end]), "states:") {
			return fmt.Errorf("%s has no \"states:\" line: what the person sees the first time, while it loads, when it is empty and when something goes wrong", found["Screens"][at[2]:at[3]])
		}
	}
	return nil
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

// missingScreens are the approved design's screens the plan never names.
func (m *model) missingScreens(plan string) []string {
	var out []string
	for _, match := range screenLine.FindAllStringSubmatch(m.beginText("design.md"), -1) {
		if !regexp.MustCompile(`\b` + match[1] + `\b`).MatchString(plan) {
			out = append(out, match[1])
		}
	}
	return out
}

// straightAction asks the owner whether new work may go without a study.
const straightAction = "Skip the study"

// wayToPlan reports why a plan cannot be sent yet, or "" when it can. straight
// is the model's one-line reason for going without a study and a design.
func (m *model) wayToPlan(ctx context.Context, straight string, plan spec.Spec, body, size, facts string) (string, error) {
	if _, waiting := m.waitingBegin(); waiting {
		return "the owner has not answered what you already sent them. End your reply and let them read it in its card", nil
	}
	if m.beginStage() == "" {
		if m.beginText("skipped") == "" && !m.launch {
			if missing := m.missingScreens(body); len(missing) > 0 {
				return "it never names " + strings.Join(missing, ", ") + " from the approved design. Name each one in the requirement or task that makes it, or under \"Not in this plan\" with the reason", nil
			}
			if err := m.liveTestFault(body, plan); err != nil {
				return err.Error(), nil
			}
		}
		return "", nil
	}
	// The next plan for the work just finished builds on its approved study.
	if name := planName(body, plan); straight == "" && name == m.beginText("plan.before") && m.beginText("study.before.md") != "" {
		straight = "More work on \"" + name + "\", built on its approved study and design"
	}
	if straight == "" {
		return "the owner has not approved a " + m.beginStage() + " yet. Say back what you understood, study it and talk it through first (propose_study, then propose_design). Only a small change to something that exists, or the owner's own word to go straight to the plan, goes without: then say which in \"straight\"", nil
	}
	if size == smallChange {
		return "", nil
	}
	// A run without a screen has only the owner's standing yes to go on.
	if m.headless {
		if m.decide(straightAction, "") == "allow" {
			return "", nil
		}
		return "this change is " + size + ", and nobody is here to say it may go without a study:\n" + facts + "\nSend the study with propose_study, with your questions for the owner in it. It waits for them", nil
	}
	if m.project == nil || m.project.ApproveCommand == nil {
		return "only the owner can skip the study, and there is no one to ask here", nil
	}
	ok, err := m.project.ApproveCommand(ctx, straightAction, "Mr. Code wants to go straight to a plan with "+tasksWord(len(plan.Tasks))+":\n"+straight+"\n\nThis change is "+size+":\n"+facts+"\n\nWithout a study and a design it builds from what you said so far. Nobody has looked at the people who will use it, at similar products or at the screens.")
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
	if err := beginParts[card.Kind].complete(string(card.blueprint), m.projectKind()); err != nil {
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
	if err := writeState(m.beginPath(card.Kind+".md"), card.blueprint, false); err != nil {
		return fail(err)
	}
	if err := os.Remove(m.beginPath(card.Kind + ".draft.md")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(err)
	}
	m.forgetAdvised(card.Kind)
	was := ""
	if card.Kind == "study" {
		// A design drawn for an earlier study no longer holds.
		if was = m.beginText("design.md"); was != "" {
			if err := os.Rename(m.beginPath("design.md"), m.beginPath("design.before.md")); err != nil {
				return fail(err)
			}
			was = "\n\nThe design approved before this study. Correct what the new study changes:\n" + was
		}
	}
	m.specCard, m.draftReady, m.specReview, m.specChoice = nil, false, false, 0
	said, next := "Saved. It stays with every step from here. Next: the map and design, with you.", "The owner approved the study. Now the map and design: begin with what the study left open for them."
	switch {
	case straight:
		if err := m.skipBegin("The owner chose to go straight to the plan after the study."); err != nil {
			return fail(err)
		}
		said, next = "Saved. It stays with every step from here. Next: the plan.", "The owner approved the study and wants the plan now, without a separate design. Ask only what would change the plan, then send it with propose_plan."
	case card.Kind == "design":
		said, next = "Saved. It stays with every step from here. Next: the plan.", "The owner approved the map and design. Now write the plan that builds all of it and send it with propose_plan. Name each screen (S1, S2 …) where it is made."
	}
	m.addBlock("notice", beginParts[card.Kind].title+" approved", said)
	return m.goOn(next + was)
}

// changedIdea is what to do when the owner's idea outgrows the open plan.
const changedIdea = "\n- But when what they say changes who this is for, how people use it or what it does for them, more tasks on the old plan will not reach it: say back what you understood and ask what you need to know, then send the whole corrected study with propose_study and, after their yes, the map and design with propose_design. The revised plan comes after both."

// setAside is the owner's order to leave what waits and keep the open plan.
func (m *model) setAside() error {
	for _, path := range []string{m.beginPath("study.draft.md"), m.beginPath("design.draft.md"), m.sessionPath + ".draft.md", m.whyPath(), m.sizePath(), m.beginPath("straight")} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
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
		for _, name := range []string{"study.md", "design.md", "skipped"} {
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

// ownerSpoke counts the owner's messages, this one included.
func ownerSpoke(history []provider.Message, text string) int {
	n := 0
	for _, message := range append(history[:len(history):len(history)], provider.Message{Role: "user", Content: text}) {
		if message.Role == "user" && !message.Note && !strings.HasPrefix(message.Content, agent.NotePrefix) && strings.TrimSpace(message.Content) != "" {
			n++
		}
	}
	return n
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
