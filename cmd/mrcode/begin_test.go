package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	tea "github.com/charmbracelet/bubbletea"
)

const sampleStudy = `# Days for my mother
## What you want
A page that says today's day out loud.
## What it is made of
One page, met by one woman of 80, and its voice.
## What matters most
That she can hear it: a silent page is no use to her.
## How it was looked into
- Opened https://example.com/clock.
## What was found
- **What was discussed:** the slow voice was settled, a second page dropped.
- **The people and their pains:** she is alone at home and mixes up the days.
- **Similar products:** a day clock, https://example.com/clock: silent.
- **What already exists:** the browser speaks text, https://example.com/speech.
- **Versions today:** None, plain HTML.
- **Who calls it:** None, it is new.
- **When a part fails:** the day still shows.
- **The data itself:** None yet.
- **Who reads the result:** she does.
## What follows
Go on; if her browser has no voice, look for another.
## Still open for you
None: she likes the slow voice.`

const sampleDesign = `# Days for my mother
## People and their way through
- She opens S1. Her son sets it up in S2.
## Screens
- **S1** Today: the day, very large.
  states: loading, no sound
- **S2** Setup: choose the voice.
  states: first time, saved
## Languages and reading
Arabic and English.
## Look
Black on white.
## Behind the screens
Nothing is stored online.
## The way through
The day goes in, and is shown and spoken.
## When something fails
- **F1** no voice: the day still shows. test: open it with the sound off
## What may change
The one page.
## What must stay true
- **K1** the day is right at midnight. test: set the clock
## What was decided
- **D1** one page, since she opens one thing. instead of: an app. wrong if: her browser cannot speak
## How you will see it running
Open index.html.
## Live test as a user
Open index.html in a browser, write a note, close it, open it again and read the note.`

func callTool(t *testing.T, tool agent.Tool, args any) agent.ToolResult {
	t.Helper()
	raw, _ := json.Marshal(args)
	result, err := tool.Call(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// New work is understood, said back, studied and designed, each with the
// owner's yes, before a plan can be sent. What was agreed rides every turn and
// is filed when the work closes.
func TestNewWorkIsStudiedAndDesignedBeforeItIsPlanned(t *testing.T) {
	m, _ := workerModel(t, "")
	m.setProjectKind("app", "owner", "")
	judged(t, m)
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	heard, sent := false, ""
	begin := m.proposeBeginTools(func() bool { return heard }, func(kind string) { sent = kind })
	study, design, plan := begin[0], begin[1], m.proposePlanTool(func(int) {})
	refused := func(tool agent.Tool, args map[string]string, want string) {
		t.Helper()
		if got := callTool(t, tool, args); !got.IsError || !strings.Contains(got.Content, want) {
			t.Fatalf("want a refusal with %q, got %+v", want, got)
		}
	}
	refused(plan, map[string]string{"plan": sampleDraft}, "no plan is chosen yet")
	refused(study, map[string]string{"text": sampleStudy}, "has not answered what you found")
	heard = true
	refused(study, map[string]string{"text": strings.Replace(sampleStudy, "- **Versions today:** None, plain HTML.", "", 1)}, "Versions today")
	// A finding with no source stops nothing: Main is told, once, and decides.
	unsourced := map[string]string{"text": strings.Replace(sampleStudy, "None, plain HTML.", "React 18", 1)}
	if got := callTool(t, study, unsourced); got.IsError || !strings.Contains(got.Content, "you decide") || !strings.Contains(got.Content, "names no source") {
		t.Fatalf("%+v", got)
	}
	if got := callTool(t, study, unsourced); got.IsError || strings.Contains(got.Content, "names no source") {
		t.Fatalf("told again what it had decided: %+v", got)
	}
	refused(design, map[string]string{"text": sampleDesign}, "no plan is chosen yet")

	if got := callTool(t, study, map[string]string{"text": sampleStudy}); got.IsError || sent != "study" {
		t.Fatalf("%+v %q", got, sent)
	}
	refused(plan, map[string]string{"plan": sampleDraft, "straight": "small"}, "has not answered")
	m.width, m.height = 100, 60
	m.Update(turnDoneMsg{taskStatus: "Study ready. " + waitsForYes})
	view := m.View()
	for _, want := range []string{"Days for my mother", "a silent page is no use to her", "Yes, that is it", "Not yet, keep talking"} {
		if !strings.Contains(view, want) {
			t.Fatalf("the study card lacks %q:\n%s", want, view)
		}
	}
	m.specSelfOpened = m.specSelfOpened.Add(-cardGrace)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	if m.beginStage() != "choose" {
		t.Fatalf("the owner's yes did not close the study: %q", m.beginStage())
	}
	// The study is one thing and the plan another: nothing is planned or
	// designed before the owner chose which plan.
	refused(plan, map[string]string{"plan": sampleDraft}, "no plan is chosen yet")
	refused(design, map[string]string{"text": sampleDesign}, "no plan is chosen yet")
	m.project.AskOwner = func(_ context.Context, question string, options []string) (string, error) {
		if !strings.Contains(question, "Days, in order.") || len(options) != 3 || options[0] != planLabel(fixPlanKind)+recommendedPlan {
			t.Fatalf("%q %q", question, options)
		}
		if m.chooseQuestionWaiting() == nil {
			t.Fatal("closing Mr. Code now would lose the question")
		}
		if _, err := m.buildPlanCard(); err == nil || !strings.Contains(err.Error(), "which plan waits") {
			t.Fatal(err)
		}
		return planLabel(fullPlanKind), nil // the owner has the last word
	}
	if got, bad := beginTool(t, m, "choose_plan")(map[string]string{"kind": "fix", "found": "Days, in order.", "why": "It is little."}); bad || m.beginStage() != "design" || m.chooseQuestionWaiting() != nil {
		t.Fatalf("%s %q", got, m.beginStage())
	}
	refused(plan, map[string]string{"plan": sampleDraft}, "has not approved a design")
	if got := callTool(t, design, map[string]string{"text": strings.Replace(sampleDesign, "  states: first time, saved\n", "", 1)}); got.IsError || !strings.Contains(got.Content, "S2 does not say") {
		t.Fatalf("Main is not told what the design leaves unsaid: %+v", got)
	}
	if got := callTool(t, design, map[string]string{"text": sampleDesign}); got.IsError {
		t.Fatal(got.Content)
	}
	card, waiting := m.waitingDraft()
	if !waiting || card.Kind != "design" {
		t.Fatalf("%+v", card)
	}
	m.specCard, m.draftReady, m.busy = &card, true, false
	m.approvePlanCard(false)

	refused(plan, map[string]string{"plan": sampleDraft}, "S1, S2")
	whole := strings.NewReplacer("because: you start from any day. proof: 2\n", "because: you start from any day. proof: 2\n  - **K1** proof: 2\n  - **F1** proof: 2\n", "print the days", "print the days (S1)", "- Time zones", "- S2 waits for the next plan.\n- Time zones").Replace(sampleDraft)
	refused(plan, map[string]string{"plan": whole}, "as a user")
	whole += "\n- [ ] **9** live test as a user\n      serves: R1, R2\n      touches: days.go\n      scope: run it the way a person does\n      as a user: open the terminal, run it, read the days\n      check: go run . | grep -c Monday\n"
	if got := callTool(t, plan, map[string]string{"plan": whole}); got.IsError {
		t.Fatal(got.Content)
	}
	drafted, _ := m.waitingPlan()
	if err := m.approveSpec(drafted.blueprint); err != nil {
		t.Fatal(err)
	}
	note, _, err := m.turnInstructions(context.Background(), nil, true)
	_, _, record, _ := m.openPlan()
	if err != nil || strings.Contains(note, "mixes up the days") || record.Study == "" || !strings.Contains(note, record.Study) || !strings.Contains(note, "**S2** Setup") {
		t.Fatalf("work does not carry the design and where the study is, or carries the study: %v", err)
	}
	if err := m.closePlan("test"); err != nil {
		t.Fatal(err)
	}
	if m.beginStage() != "study" || m.beginNote() != "" {
		t.Fatalf("the next work should begin anew, with nothing of the closed one: %q %s", m.beginStage(), m.beginNote())
	}
}

// The talk comes first: a study waits until the owner answered after the change
// was judged, holds no question for them, and says at once all it lacks.
func TestTheStudyIsWrittenAfterTheTalk(t *testing.T) {
	m, _ := workerModel(t, "")
	m.setProjectKind("app", "owner", "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	study := m.proposeBeginTools(m.ownerHeard, func(string) {})[0]
	send := func(text string) string {
		t.Helper()
		if got := callTool(t, study, map[string]string{"text": text}); got.IsError {
			return got.Content
		}
		return ""
	}
	says := func(text string) { t.Helper(); m.busy = false; m.queueEnter(text) }
	says("hi")
	says("ok, go on")
	judged(t, m)
	asks := strings.Replace(sampleStudy, "None: she likes the slow voice.", "- Which voice does she like?", 1)
	first := send(strings.Replace(asks, "- **Versions today:** None, plain HTML.", "", 1))
	for _, want := range []string{"has not answered what you found", "Which voice does she like?", "Versions today"} {
		if !strings.Contains(first, want) {
			t.Fatalf("the refusal leaves out %q:\n%s", want, first)
		}
	}
	m.runTurn(agent.NotePrefix + "go on")
	m.runTurn("go on", "work")
	m.runTurn(initBrief)
	m.busy = true
	m.queueEnter("and make it blue") // typed before he told what he found
	if got := send(sampleStudy); !strings.Contains(got, "has not answered") {
		t.Fatalf("a step of Mr. Code's own passed for the owner: %q", got)
	}
	says("the slow one")
	judged(t, m) // judging again asks for no second round
	if got := send(asks); !strings.Contains(got, "Which voice") || strings.Contains(got, "has not answered") {
		t.Fatalf("a question went out inside the study: %q", got)
	}
	was := m.sessionPath
	m.sessionPath = filepath.Join(m.stateDir, "session-other.json")
	if got := send(sampleStudy); !strings.Contains(got, "has not answered") {
		t.Fatalf("an answer in one chat counted in another: %q", got)
	}
	says("yes, that one")
	if got := callTool(t, m.judgeChangeTool(), map[string]any{"files": []string{"other/idea.txt"}, "unknown": []string{}, "can_undo": true, "undo": "delete it"}); got.IsError {
		t.Fatal(got.Content)
	}
	if got := send(sampleStudy); !strings.Contains(got, "has not answered") {
		t.Fatalf("the answer to one idea counted for another: %q", got)
	}
	says("yes, that one")
	if got := send(sampleStudy); got != "" {
		t.Fatalf("another chat never gets through: %s", got)
	}
	m.sessionPath = was
	card, _ := m.waitingDraft()
	m.specCard, m.draftReady, m.busy = &card, true, false
	m.approvePlanCard(false)
	if m.ownerHeard() {
		t.Fatal("the next study needs no talk of its own")
	}
	// Picked on his question before the change was judged: asked once is enough.
	m.ownerPicks()
	judged(t, m)
	if !m.ownerHeard() {
		t.Fatal("the owner's pick did not count, and he asks again")
	}
	if got := callTool(t, m.judgeChangeTool(), map[string]any{"files": []string{"other/idea.txt"}, "unknown": []string{}, "can_undo": true, "undo": "delete it"}); got.IsError || m.ownerHeard() {
		t.Fatalf("the pick for one idea counted for another: %s", got.Content)
	}
}

// The card opens with the few lines the owner reads, anything open first, on
// the terminal and the phone.
func TestTheCardOpensWithTheShortPart(t *testing.T) {
	m, _ := workerModel(t, "")
	m.setProjectKind("app", "owner", "")
	judged(t, m)
	m.width, m.height = 100, 0 // the whole card
	for kind, c := range map[string]struct {
		text  string
		order []string
	}{
		"study":          {strings.Replace(sampleStudy, "None: she likes the slow voice.", "- Which voice does she like?", 1), []string{"Still open for you", "Which voice", "What you want", "What matters most", "What follows", "What it is made of"}},
		"study in lines": {"# Days\n- **What it is made of:** one page.\n- **What you want:** a page.\n- **Still open for you:** Which voice?", []string{"Still open for you", "Which voice", "What you want", "What it is made of"}},
		"design":         {sampleDesign, []string{"What was decided", "How you will see it running", "People and their way through"}},
	} {
		kind, _, _ := strings.Cut(kind, " ")
		if err := writeState(m.beginPath(kind+".draft.md"), []byte(c.text), false); err != nil {
			t.Fatal(err)
		}
		card, _ := m.waitingDraft()
		m.specCard, m.draftReady, m.specReview = &card, true, true
		_, ask := m.remoteScreen()
		for where, shown := range map[string]string{"terminal": strings.Join(m.specCardView(card, 100), "\n"), "phone": ask.Text} {
			at := 0
			for _, want := range c.order {
				next := strings.Index(shown[at:], want)
				if next < 0 {
					t.Fatalf("%s, %s: %q is not in its place:\n%s", kind, where, want, shown)
				}
				at += next
			}
			if strings.Count(shown, c.order[len(c.order)-1]) != 1 {
				t.Fatalf("%s, %s: a part is shown twice", kind, where)
			}
		}
		if err := os.Remove(m.beginPath(kind + ".draft.md")); err != nil {
			t.Fatal(err)
		}
	}
}

// When the idea changes under an open plan, the study and the design are done
// again with the owner, and the revised plan is held to the new design.
func TestAChangedIdeaGoesBackToTheStudy(t *testing.T) {
	m, _ := workerModel(t, fullPlan(twoTasks))
	m.setProjectKind("app", "owner", "")
	judged(t, m)
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	if err := writeState(m.beginPath("design.md"), []byte(strings.Replace(sampleDesign, "S2", "S9", -1)), false); err != nil {
		t.Fatal(err)
	}
	begin := m.proposeBeginTools(nil, func(string) {})
	plan := m.proposePlanTool(func(int) {})
	revised := map[string]string{"plan": strings.Replace(fullPlan(twoTasks), "the second note", "a spoken note", 1), "why": "She speaks and does not type."}
	if _, _, _, open := m.openPlan(); !open || m.beginStage() != "" {
		t.Fatal("this test needs an open plan")
	}
	if got := callTool(t, begin[0], map[string]string{"text": "# Days"}); !got.IsError || !strings.Contains(got.Content, "The people and their pains (each kind") {
		t.Fatalf("the shape was not given: %+v", got)
	}
	if got := callTool(t, begin[0], map[string]string{"text": sampleStudy}); got.IsError {
		t.Fatal(got.Content)
	}
	if got := callTool(t, plan, revised); !got.IsError || !strings.Contains(got.Content, "has not answered") {
		t.Fatalf("a plan passed the waiting study: %+v", got)
	}
	card, waiting := m.waitingDraft()
	if !waiting || card.Kind != "study" {
		t.Fatalf("%+v", card)
	}
	m.specCard, m.draftReady = &card, true
	m.approvePlanCard(false)
	if !strings.Contains(m.beginText("design.md"), "S9") {
		t.Fatal("the open plan lost its design before anything took its place")
	}
	if got := callTool(t, begin[1], map[string]string{"text": sampleDesign}); !got.IsError || !strings.Contains(got.Content, "choose_plan") {
		t.Fatalf("a design went out before the owner chose: %+v", got)
	}
	if _, err := m.choose(fullPlanKind); err != nil {
		t.Fatal(err)
	}
	if got := callTool(t, begin[1], map[string]string{"text": sampleDesign, "why": "The owner changed it: she speaks."}); got.IsError {
		t.Fatal(got.Content)
	}
	card, _ = m.waitingDraft()
	m.specCard, m.draftReady, m.busy = &card, true, false
	m.approvePlanCard(false)
	if got := callTool(t, plan, revised); !got.IsError || !strings.Contains(got.Content, "S1, S2") {
		t.Fatalf("the revised plan is not held to the new design: %+v", got)
	}
}

// A study, a design or a revised plan the owner does not want never stands
// between them and the plan that is open.
func TestTheOwnerCanSetAsideWhatWaitsBesideAnOpenPlan(t *testing.T) {
	for _, way := range []string{"card", "command", "plan"} {
		m, _ := workerModel(t, fullPlan(twoTasks))
		m.setProjectKind("app", "owner", "")
		judged(t, m)
		if err := m.saveSession(nil); err != nil {
			t.Fatal(err)
		}
		m.width, m.height, m.blueprintLocked = 100, 60, true
		open := m.readSpec().ID
		if way == "plan" {
			revised := map[string]string{"plan": strings.Replace(fullPlan(twoTasks), "the second note", "a spoken note", 1), "why": "She speaks."}
			if got := callTool(t, m.proposePlanTool(func(int) {}), revised); got.IsError {
				t.Fatal(got.Content)
			}
		} else if got := callTool(t, m.proposeBeginTools(nil, func(string) {})[0], map[string]string{"text": sampleStudy}); got.IsError {
			t.Fatal(got.Content)
		}
		card, waiting := m.waitingDraft()
		if !waiting {
			t.Fatal("nothing waits")
		}
		if way == "command" {
			m.runCommand("/plan skip")
		} else {
			m.specCard, m.draftReady, m.specReview = &card, true, true
			if view := m.View(); !strings.Contains(view, "set this aside and go on with the open plan") {
				t.Fatal(view)
			}
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{rune('0' + len(m.planChoices()))}})
		}
		if _, waiting := m.waitingDraft(); waiting || m.specCard != nil || m.readSpec().ID != open || m.beginText("skipped") != "" {
			t.Fatalf("%s: the open plan is not free to go on", way)
		}
	}
}

// The owner's yes to a study never starts the work of the plan made before it.
func TestApprovingAStudyLeavesTheOpenPlanAlone(t *testing.T) {
	m, _ := workerModel(t, fullPlan(twoTasks))
	m.setProjectKind("app", "owner", "")
	judged(t, m)
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	registry, _ := agent.NewToolRegistry(m.project.Tools()...)
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
	m.workTool = m.startWorkTool(func() { m.workAfterTurn = true }, func() { m.reviewAfterTurn = true })
	m.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "test-model"})
	m.modelName, m.blueprintLocked = "test-model", true
	m.agent = &agent.Agent{Tools: registry, Provider: &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "go", Name: "start_work", Arguments: []byte(`{}`)}}}},
		{{TextDelta: "Which tablet does she have?"}},
	}}}
	if got := callTool(t, m.proposeBeginTools(nil, func(string) {})[0], map[string]string{"text": sampleStudy}); got.IsError {
		t.Fatal(got.Content)
	}
	card, _ := m.waitingDraft()
	m.specCard, m.draftReady = &card, true
	m.approvePlanCard(false)()
	done := (<-m.streamQueue).(turnDoneMsg)
	if done.err != nil || m.workAfterTurn || !strings.Contains(done.turn.AssistantText, "Which tablet") {
		t.Fatalf("the old plan's work started: %v %+v", done.err, done.turn)
	}
}

// Only the owner lets new work go without a map and design. A small change says
// on its own card that it has none, and the owner can send it back.
func TestOnlyTheOwnerSkipsTheStudy(t *testing.T) {
	m, root := workerModel(t, "")
	m.setProjectKind("app", "owner", "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"days.go", "main.go"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("package main\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	chose(t, m, fullPlanKind)
	plan := m.proposePlanTool(func(int) {})
	args := map[string]any{"plan": sampleDraft, "straight": "two small tasks", "unknown": []string{}, "can_undo": true, "undo": "undo the edit"}
	if got := callTool(t, plan, args); got.IsError {
		t.Fatal(got.Content)
	}
	card, _ := m.waitingPlan()
	m.specCard, m.draftReady = &card, true
	m.height = 0
	if view := strings.Join(m.specCardView(card, 100), "\n"); !strings.Contains(view, "no map and design of its own") || !strings.Contains(view, "design it with me first") {
		t.Fatal(view)
	}
	m.studyFirst()
	if _, waiting := m.waitingDraft(); waiting || m.beginStage() != "study" {
		t.Fatal("the plan was not set aside")
	}
	chose(t, m, fullPlanKind)

	// Files that are not there yet are something new, so the owner is asked.
	for _, name := range []string{"days.go", "main.go"} {
		if err := os.Remove(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	answer, asked := false, 0
	m.project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) {
		asked++
		if action != straightAction {
			t.Fatalf("asked about %q", action)
		}
		return answer, nil
	}
	if got := callTool(t, plan, args); !got.IsError || asked != 1 {
		t.Fatalf("%+v asked=%d", got, asked)
	}
	answer = true
	if got := callTool(t, plan, args); got.IsError || m.beginText("skipped") == "" {
		t.Fatalf("%+v", got)
	}
	m.permissionMode = "auto"
	if m.modeAllows(straightAction, "") {
		t.Fatal("a level below trusted answered for the owner")
	}
}

// More work on the product just finished keeps its approved study: no new one.
func TestMoreWorkOnTheSameProductNeedsNoNewStudy(t *testing.T) {
	m, _ := workerModel(t, "")
	m.setProjectKind("app", "owner", "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	plan := m.proposePlanTool(func(int) {})
	args := map[string]string{"plan": sampleDraft}
	if got := callTool(t, plan, args); !got.IsError || !strings.Contains(got.Content, "no plan is chosen") {
		t.Fatalf("new work went without a study: %+v", got)
	}
	chose(t, m, fullPlanKind)
	if err := writeState(m.beginPath("study.before.md"), []byte("the study"), false); err != nil {
		t.Fatal(err)
	}
	if err := writeState(m.beginPath("plan.before"), []byte(planName(sampleDraft, spec.Parse(sampleDraft))), false); err != nil {
		t.Fatal(err)
	}
	if got := callTool(t, plan, args); got.IsError {
		t.Fatalf("more work on the same product asked for a new study: %s", got.Content)
	}
	// Nothing new or unknown in it: nobody is asked, so its card says why.
	_ = os.Remove(m.beginPath("skipped"))
	for _, task := range spec.Parse(sampleDraft).Tasks {
		for _, name := range task.Touches {
			full := filepath.Join(m.root, name)
			if err := errors.Join(os.MkdirAll(filepath.Dir(full), 0700), os.WriteFile(full, []byte("x\n"), 0600)); err != nil {
				t.Fatal(err)
			}
		}
	}
	got := callTool(t, plan, map[string]any{"plan": sampleDraft, "unknown": []string{}, "can_undo": true, "undo": "git"})
	if card, _ := m.waitingPlan(); got.IsError || !strings.Contains(card.Straight, "which was studied before") {
		t.Errorf("the card does not say why there is no new study: %q\n%s", card.Straight, got.Content)
	}
}

// judged records the facts on a small new page, as Main does before a study.
func judged(t *testing.T, m *model) {
	t.Helper()
	if got := callTool(t, m.judgeChangeTool(), map[string]any{"files": []string{"pages/days.html"}, "unknown": []string{}, "can_undo": true, "undo": "delete the page"}); got.IsError {
		t.Fatal(got.Content)
	}
}

// A fix has a plan of its own: what was found, where it is, and tasks that
// change nothing else. It is locked and driven like any plan.
func TestAFixIsFoundLocatedAndOnlyThatChanged(t *testing.T) {
	m, root := workerModel(t, "")
	m.setProjectKind("app", "owner", "")
	writeTree(t, root, map[string]string{"days.go": "package main\n", "main.go": "package main\n"})
	fix := "# Tuesday is missing\n\n## Findings\n- The list skips Tuesday: `days.go` holds six names.\n\n## Located\n- `days.go:4` the list itself. Nothing else changes.\n\n## Stays as it is\n- The order of the days, which `main.go` reads.\n\n## Tasks\n- [ ] **1** put Tuesday back\n      needs: \u2014\n      touches: days.go\n      scope: line 4 gets its missing name\n      check: grep -c Tuesday days.go\n"
	send := func(body string) agent.ToolResult {
		return callTool(t, m.proposePlanTool(func(int) {}), map[string]any{"plan": body, "unknown": []string{}, "can_undo": true, "undo": "git"})
	}
	chose(t, m, fullPlanKind)
	if got := send(fix); !got.IsError || !strings.Contains(got.Content, "was not chosen") {
		t.Fatalf("a fix nobody chose: %+v", got)
	}
	chose(t, m, openPlanKind)
	if got := send(fix); !got.IsError || !strings.Contains(got.Content, "open was chosen") {
		t.Fatalf("a plan where none was chosen: %+v", got)
	}
	chose(t, m, fixPlanKind)
	for body, want := range map[string]string{
		sampleDraft: "a fix was chosen",
		strings.Replace(fix, "touches: days.go", "touches: main.go", 1): "Located does not name",
	} {
		if got := send(body); !got.IsError || !strings.Contains(got.Content, want) {
			t.Fatalf("want a refusal with %q, got %+v", want, got)
		}
	}
	for body, want := range map[string]string{
		strings.Replace(fix, "`days.go` holds six names", "it holds six names", 1):                          "nothing that showed the fault",
		strings.Replace(fix, "## Located\n- `days.go:4` the list itself. Nothing else changes.", "", 1):     "a Located part",
		strings.Replace(fix, "## Stays as it is\n- The order of the days, which `main.go` reads.\n", "", 1): "a Stays as it is part",
	} {
		if got := send(body); got.IsError || !strings.Contains(got.Content, want) {
			t.Fatalf("Main is not told %q: %+v", want, got)
		}
	}
	if got := send(fix); got.IsError {
		t.Fatal(got.Content)
	}
	card, _ := m.waitingPlan()
	m.specCard, m.draftReady, m.height = &card, true, 0
	_, ask := m.remoteScreen()
	view := strings.Join(m.specCardView(card, 160), "\n")
	for _, want := range []string{"Findings", "Located", "skips Tuesday", "days.go:4", "Stays as it is", "The order of the days"} {
		if !strings.Contains(view, want) || ask == nil || !strings.Contains(ask.Text, want) {
			t.Fatalf("a card lacks %q:\n%s\n%+v", want, view, ask)
		}
	}
	if strings.Contains(view, "no map and design") {
		t.Fatalf("a fix is said to lack a design:\n%s", view)
	}
	if err := m.approveSpec(card.blueprint); err != nil {
		t.Fatal(err)
	}
	if _, plan, _, open := m.openPlan(); !open || len(plan.Tasks) != 1 {
		t.Fatal("the fix is not locked")
	}
	// Built, proved and closed the way every plan is.
	m.project.ApproveCommand = approveAll
	writeTree(t, root, map[string]string{"days.go": "package main\n\n// Tuesday\n"})
	if passed, out, err := m.checkTask(context.Background(), m.readSpec(), m.readSpec().Tasks[0], "mrcode"); err != nil || !passed {
		t.Fatalf("%s %v", out, err)
	}
	closed, why, _ := workToTheEnd(t, m, tryCall("It is there twice.", "test $(grep -c Tuesday days.go) -eq 1"), says("It is finished."), says("It is finished."))
	if !closed || m.beginText(chosenFile) != "" || m.beginStage() != "study" {
		t.Fatalf("the fix did not close, or the next work begins on its choice: closed %t, %q, stage %q", closed, why, m.beginStage())
	}
}

// A study under way is closed by the owner, with the advisors' words in it,
// before any plan is chosen.
func TestTheStudyHoldsWhatTheAdvisorsSaid(t *testing.T) {
	m, _ := workerModel(t, "")
	m.setProjectKind("app", "owner", "")
	judged(t, m)
	choose, study := beginTool(t, m, "choose_plan"), beginTool(t, m, "propose_study")
	m.markAdvised("study") // they read it, and it was not sent again yet
	if got, bad := choose(map[string]string{"kind": "fix", "found": "x", "why": "y"}); !bad || !strings.Contains(got, "not closed") {
		t.Fatal(got)
	}
	if got, bad := study(map[string]string{"text": sampleStudy}); !bad || !strings.Contains(got, advisorsSaid) {
		t.Fatal(got)
	}
	if got, bad := study(map[string]string{"text": strings.Replace(sampleStudy, "## What follows", "- **"+advisorsSaid+":** the order was asked, and checked with `ls`.\n## What follows", 1)}); bad {
		t.Fatal(got)
	}
	if card, waits := m.waitingBegin(); !waits || !strings.Contains(string(card.blueprint), "the order was asked") {
		t.Fatal("their words are not on the owner's card")
	}
}

// With nobody there, new work is never chosen past its study.
func TestNobodyThereMeansTheStudyWaits(t *testing.T) {
	m, _ := workerModel(t, "")
	m.setProjectKind("app", "owner", "")
	judged(t, m)
	args := map[string]string{"kind": "full", "found": "x", "why": "y"}
	choose := beginTool(t, m, "choose_plan")
	if got, bad := choose(args); !bad || !strings.Contains(got, "propose_study") {
		t.Fatal(got)
	}
	m.permissionMode = "trusted"
	if got, bad := choose(args); !bad {
		t.Fatalf("trusted goes past the study: %s", got)
	}
	if err := writeState(m.beginPath("study.md"), []byte(sampleStudy), false); err != nil {
		t.Fatal(err)
	}
	if got, bad := choose(args); bad || m.beginStage() != "design" {
		t.Fatalf("%s %q", got, m.beginStage())
	}
	if got, bad := choose(map[string]string{"kind": "open", "found": "x", "why": "y"}); !bad {
		t.Fatal(got)
	}
}

// A run without a screen stops at choose_plan with the question which plan;
// the window's card puts it to the owner, and their pick is kept as the choice.
func TestTheQuestionWhichPlanIsAnsweredInTheWindow(t *testing.T) {
	m, _ := workerModel(t, "")
	m.approvalQueue = make(chan approvalMsg, 1)
	q := &chooseQuestion{Question: "Mr. Code proposes the first.\nWhich plan?", Options: []string{planKinds[0].label, planKinds[1].label, planKinds[2].label}}
	data, _ := json.Marshal(q)
	if err := writeState(m.beginPath(chooseQuestionFile), data, false); err != nil {
		t.Fatal(err)
	}
	waiting := m.chooseQuestionWaiting()
	if waiting == nil || waiting.Question != q.Question || len(waiting.Options) != 3 {
		t.Fatalf("the question which plan is not waiting: %+v", waiting)
	}
	m.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "test-model"})
	m.askChooseQuestion(waiting)()
	m.Update(<-m.approvalQueue)
	if m.pending == nil || m.pending.prompt != q.Question || len(m.pending.options) != 3 {
		t.Fatalf("the window was not asked the question: %+v", m.pending)
	}
	m.pending.opened = time.Now().Add(-time.Second)
	m.questionInput.SetValue(planKinds[1].label)
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.busy {
		t.Error("the talk did not go on with the pick")
	}
	if got := m.beginText(chosenFile); got != fixPlanKind {
		t.Fatalf("the owner's pick was not kept: %q", got)
	}
	if m.chooseQuestionWaiting() != nil {
		t.Error("the question still waits after the answer")
	}
}

// besideOpen is a project with a plan open, with a design of its own. answer is what the owner picks when asked which plan.
func besideOpen(t *testing.T, answer *string) *model {
	t.Helper()
	m, _ := workerModel(t, fullPlan(twoTasks))
	m.setProjectKind("app", "owner", "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	_, _, record, _ := m.openPlan()
	record.Settled = true
	settled, _ := json.Marshal(record)
	for name, text := range map[string]string{"design.md": "# Its own design\n- **K9** hers", "../plan.json": string(settled)} {
		if err := writeState(m.beginPath(name), []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}
	m.project.AskOwner = func(_ context.Context, question string, _ []string) (string, error) {
		if !strings.Contains(question, "is open") {
			t.Errorf("the question does not say what becomes of the open plan: %s", question)
		}
		return planLabel(*answer), nil
	}
	return m
}

// waitsFor saves a study or a design for its card, where the tool that sends one does.
func waitsFor(t *testing.T, m *model, kind, text string) {
	t.Helper()
	if err := writeState(m.beginPath(kind+".draft.md"), []byte(text), false); err != nil {
		t.Fatal(err)
	}
}

// yes is the owner's yes to a study or a design on its card.
func yes(t *testing.T, m *model, kind, text string) {
	t.Helper()
	waitsFor(t, m, kind, text)
	card, _ := m.waitingBegin()
	m.specCard, m.draftReady = &card, true
	m.approveBegin()
	if left, waits := m.waitingBegin(); waits && left.Kind == kind {
		t.Fatalf("the %s was not approved: %+v", kind, m.blocks[len(m.blocks)-1])
	}
}

func ownKept(t *testing.T, m *model, when string) {
	t.Helper()
	if _, _, _, open := m.openPlan(); !open || !strings.Contains(m.beginText("design.md"), "K9") || m.planOutdated() {
		t.Fatalf("%s, the open plan lost what is its own: %q", when, m.beginText("design.md"))
	}
}

var chooseFull = map[string]string{"kind": "full", "found": "She speaks.", "why": "It is new."}

// There is one plan. Something new while it is open is studied and chosen like
// any work, and a full plan and a fix both go into it.
func TestSomethingNewGoesIntoTheOpenPlan(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	choose, open := beginTool(t, m, "choose_plan"), m.readSpec().ID
	if got, bad := choose(chooseFull); !bad {
		t.Fatalf("chosen with nothing studied: %s", got)
	}
	judged(t, m)
	if got, bad := choose(chooseFull); !bad || !strings.Contains(got, "propose_study") {
		t.Fatalf("chosen before its study closed: %s", got)
	}
	yes(t, m, "study", sampleStudy)
	ownKept(t, m, "after the study")
	if m.beginStage() != "choose" || !strings.Contains(m.openPlanWay(), "choose_plan") {
		t.Fatalf("nobody is told to choose: %q", m.beginStage())
	}
	for _, one := range []struct{ kind, said string }{{fullPlanKind, "It goes into the open plan"}, {openPlanKind, "Go on together"}, {fixPlanKind, "It goes into the open plan"}} {
		answer = one.kind
		if got, bad := choose(map[string]string{"kind": one.kind, "found": "x", "why": "y"}); bad || !strings.Contains(got, one.said) || !strings.Contains(m.openPlanWay(), one.said) {
			t.Fatalf("%s: %s\nthen told: %s", one.kind, got, m.openPlanWay())
		}
		ownKept(t, m, "after "+one.kind)
		started := false
		if got := callTool(t, m.startWorkTool(func() { started = true }, func() {}), map[string]string{}); got.IsError || !started || m.readSpec().ID != open {
			t.Fatalf("%s holds the open plan's work: %s", one.kind, got.Content)
		}
	}
	// The yes: one plan, what is built stays, and nothing new is left over.
	passTask(t, m, open, "1")
	if err := os.Remove(m.beginPath("design.md")); err != nil { // its conditions are not what this looks at
		t.Fatal(err)
	}
	if err := m.keepDraft(fullPlan(twoTasks) + "- [ ] **3** The new part\n  touches: c.txt\n  scope: more\n  check: git hash-object c.txt\n"); err != nil {
		t.Fatal(err)
	}
	card, _ := m.waitingPlan()
	if !strings.Contains(card.Changes, "stay finished: 1") {
		t.Fatalf("the card hides what stays: %s", card.Changes)
	}
	place := m.beginText(studyPlace)
	if err := m.approveSpec(card.blueprint); err != nil {
		t.Fatal(err)
	}
	_, _, record, _ := m.openPlan()
	if filed, _ := filepath.Glob(filepath.Join(m.stateDir, "closed", "*", "blueprint.md")); len(filed) != 1 || !m.board.Rows[0].Passed || len(m.readSpec().Tasks) != 3 {
		t.Fatalf("not one plan with its proof: filed %v, %+v", filed, m.board.Rows)
	}
	if m.stageWay() != "" || m.beginText("study.md") != "" || record.Study != place || place == "" {
		t.Fatalf("something new is left over: way %q, study at %q", m.stageWay(), record.Study)
	}
	if note := m.beginNote(); !strings.Contains(note, place) || strings.Contains(note, "What was found") {
		t.Fatalf("the open plan carries its study: %s", note)
	}
}

// A study is a document of the project. Cancelling the way to a plan never
// touches it, and each has a file of its own.
func TestAStudyIsADocumentOfItsOwn(t *testing.T) {
	m, _ := workerModel(t, "")
	m.setProjectKind("app", "owner", "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	judged(t, m)
	yes(t, m, "study", sampleStudy)
	place := m.beginText(studyPlace)
	kept, err := os.ReadFile(filepath.Join(m.root, filepath.FromSlash(place)))
	if err != nil || strings.TrimSpace(string(kept)) != strings.TrimSpace(sampleStudy) {
		t.Fatalf("no document of the study at %q: %v", place, err)
	}
	told := func() (said string) {
		for _, b := range m.blocks {
			said += b.body + "\n"
		}
		return said
	}
	if !strings.Contains(told(), place) {
		t.Fatalf("the owner is not told where it is: %s", told())
	}
	if _, err := m.choose(fullPlanKind); err != nil {
		t.Fatal(err)
	}
	yes(t, m, "design", sampleDesign)
	if title, said := m.cancelStart(); title != "Cancelled" || !strings.Contains(said, "The study stays: "+place) || strings.Contains(said, "away: the study") {
		t.Fatalf("%s: %s", title, said)
	}
	if m.beginStage() != "choose" || m.beginText("design.md") != "" || !fileReadable(filepath.Join(m.root, filepath.FromSlash(place))) {
		t.Fatalf("cancelling the plan took the study with it, or left the design: %q", m.beginStage())
	}
	// Once more drops the choice itself; the document still stays.
	if title, said := m.cancelStart(); title != "Cancelled" || !strings.Contains(said, "the choice of a plan") || !strings.Contains(said, place) || !fileReadable(filepath.Join(m.root, filepath.FromSlash(place))) {
		t.Fatalf("%s %s", title, said)
	}
	if title, _ := m.cancelStart(); title != "Plan" || m.beginStage() != "study" {
		t.Fatalf("the choice still waits after it was cancelled: %q", m.beginStage())
	}
	// Something else is judged: the closed study says nothing about it.
	judged(t, m)
	if m.beginStage() != "study" || m.studyOpen() == "" {
		t.Fatal("another idea goes on from a study that is not about it")
	}
	yes(t, m, "study", sampleStudy)
	if next := m.beginText(studyPlace); next == place || !fileReadable(filepath.Join(m.root, filepath.FromSlash(next))) {
		t.Fatalf("the second study has no document of its own: %q", next)
	}
	// Nothing of it can be written: the study is closed all the same, and it is said.
	m.root = filepath.Join(m.root, filepath.FromSlash(place))
	yes(t, m, "study", sampleStudy)
	if !strings.Contains(told(), "could not be written") || m.beginText("study.md") == "" {
		t.Fatal(told())
	}
}

// What 1.7.0 kept for the plan it opened is never taken for something new.
func TestAnEarlierVersionsPlanIsPutInOrder(t *testing.T) {
	for name, later := range map[string]time.Duration{"its own study": -time.Hour, "a study closed since": time.Hour} {
		answer := fullPlanKind
		m := besideOpen(t, &answer)
		_, _, record, _ := m.openPlan()
		record.Settled = false
		record.Approved = time.Now().UTC().Format(time.RFC3339)
		data, _ := json.Marshal(record)
		if err := errors.Join(writeState(m.planPath(), data, false), writeState(m.beginPath("study.md"), []byte("# A study"), false), writeState(m.beginPath(chosenFile), []byte(fixPlanKind), false),
			os.Chtimes(m.beginPath("study.md"), time.Now().Add(later), time.Now().Add(later))); err != nil {
			t.Fatal(err)
		}
		m.resumeClosing()
		m.resumeClosing()
		want := map[bool]string{true: studiedWay}[later > 0]
		if m.stageWay() != want || m.beginText("study.md")+m.beginText("study.before.md") != "# A study" {
			t.Fatalf("%s: way %q, study %q, before %q", name, m.stageWay(), m.beginText("study.md"), m.beginText("study.before.md"))
		}
		ownKept(t, m, name)
	}
}

// The plan is proven while something new is studied: that becomes a build of its
// own, with a new blueprint.
func TestSomethingNewOutlivesTheProvenPlan(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	judged(t, m)
	yes(t, m, "study", sampleStudy)
	if err := m.closePlan("proven"); err != nil {
		t.Fatal(err)
	}
	if m.beginStage() != "choose" || m.beginText("study.md") != strings.TrimSpace(sampleStudy) || m.beginText("design.md") != "" {
		t.Fatalf("the study was lost with the plan, or its design hangs on: %q", m.beginStage())
	}
	filed, _ := filepath.Glob(filepath.Join(m.stateDir, "closed", "*", "design.md"))
	if len(filed) != 1 || strings.Contains(m.beginNote(), "K9") {
		t.Fatalf("the finished plan's design was not filed with it, or still follows: %v", filed)
	}
}

// Mr. Code can suggest what /plan cancel and /plan skip do: the owner reads
// exactly what goes, and only their yes, or their own words, does it.
func TestSettingAsideCanBeSuggested(t *testing.T) {
	answer := fullPlanKind
	for _, one := range []struct{ what, names string }{{"cancel", "study"}, {"skip", "design"}} {
		m := besideOpen(t, &answer)
		judged(t, m)
		agreed, asked, says := agreedAside{}, "", "No, keep it"
		tool := m.setAsideTool(func(a agreedAside) { agreed = a })
		args := map[string]string{"what": one.what, "why": "It no longer fits."}
		if one.what == "cancel" {
			waitsFor(t, m, "study", sampleStudy)
		} else {
			yes(t, m, "study", sampleStudy)
			if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
				t.Fatal(got)
			}
			waitsFor(t, m, "design", sampleDesign)
		}
		m.project.AskOwner = func(_ context.Context, question string, _ []string) (string, error) {
			asked = question
			return says, nil
		}
		if got := callTool(t, tool, args); agreed.what != "" || got.EndTurn || !strings.Contains(asked, one.names) || !strings.Contains(asked, "It no longer fits.") {
			t.Fatalf("%s: a no was taken for a yes, or the question hides what goes: %q %q", one.what, asked, got.Content)
		}
		if got := callTool(t, tool, map[string]string{"what": one.what, "why": "x", "owner_said": "never said"}); !got.IsError || agreed.what != "" {
			t.Fatalf("%s: words the owner never wrote were taken: %s", one.what, got.Content)
		}
		if _, waits := m.waitingBegin(); !waits {
			t.Fatalf("%s: it was gone before the yes", one.what)
		}
		says = "Yes, do it"
		if got := callTool(t, tool, args); agreed.what != one.what || !got.EndTurn {
			t.Fatalf("%s: the yes was not taken: %s", one.what, got.Content)
		}
		// The window runs the owner's own command as the turn ends.
		m.asideAfterTurn = agreed
		m.Update(turnDoneMsg{})
		if _, waits := m.waitingBegin(); waits || m.asideAfterTurn.what != "" {
			t.Fatalf("%s: it still waits after the yes", one.what)
		}
		ownKept(t, m, "after "+one.what)
	}
	m, _ := workerModel(t, "")
	if got := callTool(t, m.setAsideTool(func(agreedAside) {}), map[string]string{"what": "cancel", "why": "x"}); !got.IsError {
		t.Fatalf("nothing waits, and it was offered: %s", got.Content)
	}
}

// A fix that goes into the open plan is held to its place like any fix.
func TestAFixInTheOpenPlanStaysInItsPlace(t *testing.T) {
	body := fullPlan(twoTasks)
	before := spec.Parse(body)
	added := body + "- [ ] **3** Mend it\n  touches: other.go\n  scope: one line\n  check: git hash-object other.go\n"
	fault, notes := fixFault(added, spec.Parse(added), before)
	if fault != "" || len(notes) != 3 {
		t.Fatalf("what is missing is not told: %q %q", fault, notes)
	}
	placed := strings.Replace(added, "## Requirements", "## Findings\n- `go test` fails\n## Located\n- `mend.go:3`\n## Stays as it is\n- `go vet` passes\n## Requirements", 1)
	if fault, notes = fixFault(placed, spec.Parse(placed), before); !strings.Contains(fault, "task 3 may change other.go") || strings.Contains(fault, "task 1") || len(notes) != 0 {
		t.Fatalf("a fix outside its place: %q %q", fault, notes)
	}
	if card := (specCard{Parts: spec.ReadBlueprint("## Findings\n- x\n## Located\n- `a.go:1`\n")}); len(card.staysAsIs()) != 1 {
		t.Fatal("the card of a fix hides that nothing says what stays")
	}
}

// A yes, a question and a suggestion each hold only for what they showed.
func TestAnAnswerIsForWhatWasShown(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	judged(t, m)
	waitsFor(t, m, "study", sampleStudy)
	card, _ := m.waitingBegin()
	m.specCard, m.draftReady, m.specReview = &card, true, true
	waitsFor(t, m, "study", sampleStudy+"\nnewer")
	m.choosePlan()
	if m.beginText("study.md") != "" || m.specCard == nil || !strings.HasSuffix(string(m.specCard.blueprint), "newer") {
		t.Fatal("a yes to an older card was taken, or what waits now is not shown")
	}
	// Agreed to, then something else waits.
	_, to := m.asideNow("cancel")
	waitsFor(t, m, "study", sampleStudy+"\nnewest")
	if note := m.runAside(agreedAside{"cancel", to}); !strings.Contains(note, "nothing was") || m.beginText("study.draft.md") == "" {
		t.Fatalf("more went than the owner agreed to: %s", note)
	}
	// The question's work is cancelled elsewhere before it is answered.
	data, _ := json.Marshal(chooseQuestion{Question: "Which plan?", Options: []string{planLabel(fullPlanKind)}})
	if err := writeState(m.beginPath(chooseQuestionFile), data, false); err != nil {
		t.Fatal(err)
	}
	m.approvalQueue = make(chan approvalMsg, 1)
	m.askChooseQuestion(m.chooseQuestionWaiting())()
	asked := <-m.approvalQueue
	m.cancelStart()
	asked.then(m, planLabel(fullPlanKind))
	if m.stageWay() != "" {
		t.Fatal("an answer chose a plan for work that was cancelled")
	}
	// A first plan an earlier talk left is no change to the plan opened since.
	if err := writeState(m.sessionPath+".draft.md", []byte(strings.Replace(fullPlan(twoTasks), "the second note", "an old idea", 1)), false); err != nil {
		t.Fatal(err)
	}
	if _, waits := m.waitingDraft(); waits || m.correcting() {
		t.Fatal("an old first draft holds the open plan's work")
	}
}

// What the owner approved stays when they skip or set aside what follows it.
func TestSkippingKeepsWhatWasApproved(t *testing.T) {
	m, _ := workerModel(t, "")
	m.setProjectKind("app", "owner", "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"study.md": sampleStudy, chosenFile: fullPlanKind, "straight": "small"} {
		if err := writeState(m.beginPath(name), []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.keepDraft(fullPlan(twoTasks)); err != nil {
		t.Fatal(err)
	}
	card, _ := m.waitingPlan()
	m.specCard, m.draftReady = &card, true
	if m.studyFirst(); m.beginStage() != "design" || m.beginText("study.md") == "" {
		t.Fatalf("the approved study is asked for again: %q", m.beginStage())
	}
	if says := m.toSkip(); !strings.Contains(says, "study you approved stays") || strings.Contains(says, "the study and") {
		t.Fatal(says)
	}
	m.runCommand("/plan skip")
	if said := m.blocks[len(m.blocks)-1].body; !strings.Contains(said, "study you approved stays") || m.beginText(chosenFile) != fullPlanKind || m.beginStage() != "" {
		t.Fatal(said)
	}
}

// What advisors read in the background can be cancelled before they end: what
// they say then reaches nothing.
func TestAReadingFollowsItsPiece(t *testing.T) {
	answer := fullPlanKind
	for name, meanwhile := range map[string]func(*model) error{
		"cancelled": func(m *model) error { return m.setAside("") },
		"closed":    func(m *model) error { return m.closePlan("proven") },
	} {
		m := besideOpen(t, &answer)
		judged(t, m)
		if err := writeState(m.beginPath("read.study"), []byte("corrected"), false); err != nil {
			t.Fatal(err)
		}
		ctx := context.WithValue(t.Context(), pieceKey{}, readPiece{"study", "corrected"})
		ctx = context.WithValue(ctx, wholeReviewKey{}, func(context.Context, string, string) agent.Reading {
			if err := meanwhile(m); err != nil {
				t.Error(err)
			}
			return agent.Reading{Read: 1, Said: "advice"}
		})
		said := m.adviseOnce(ctx, "study", "corrected")
		if (said != "") != (name == "closed") || m.advised("study") != (name == "closed") || len(m.rounds("study")) != len(said)/len("advice") {
			t.Fatalf("%s: said %q, kept %v", name, said, m.advised("study"))
		}
	}
}

// Stopped at any step of a close, the next start ends it: nothing of the closed
// plan is left, and something new is whole.
func TestACloseCutShortIsFinished(t *testing.T) {
	answer := fullPlanKind
	for step := range 3 {
		m := besideOpen(t, &answer)
		judged(t, m)
		yes(t, m, "study", sampleStudy)
		if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
			t.Fatal(got)
		}
		_, plan, _, _ := m.openPlan()
		folder := "20261229T000000-" + plan.ID[:min(12, len(plan.ID))]
		filed := filepath.Join(m.stateDir, "closed", folder)
		errs := []error{os.MkdirAll(filed, 0o700), writeState(m.beginPath(closingFile), []byte(folder+"\n\nThe old plan"), false)}
		if step > 0 {
			errs = append(errs, os.Remove(m.blueprintPath()), removeState(m.planPath()))
		}
		if step > 1 {
			errs = append(errs, m.clearBegin(t.TempDir()))
		}
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		m.restoreSessionPlan()
		if m.beginText(closingFile) != "" || m.beginText("study.md") != strings.TrimSpace(sampleStudy) || m.beginText(chosenFile) != fullPlanKind {
			t.Fatalf("step %d: the close is not finished, or what is new was lost", step)
		}
		if step == 0 { // it never closed
			if ownKept(t, m, "after a stop"); fileReadable(filed) {
				t.Fatal("a plan still open is filed as closed")
			}
		} else if m.beginText("design.md") != "" || m.beginText("plan.before") != "The old plan" {
			t.Fatalf("step %d: design %q", step, m.beginText("design.md"))
		}
	}
}

// A design a later study put aside is what the next one corrects.
func TestAReplacedDesignIsCorrected(t *testing.T) {
	m, _ := workerModel(t, "")
	m.setProjectKind("app", "owner", "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	judged(t, m)
	yes(t, m, "study", sampleStudy)
	yes(t, m, "design", sampleDesign)
	yes(t, m, "study", sampleStudy+"\nmore")
	if m.lastPiece("design", "") != strings.TrimSpace(sampleDesign) {
		t.Fatal("a change to the replaced design has nothing to start from")
	}
	if _, err := m.choose(fullPlanKind); err != nil {
		t.Fatal(err)
	}
	if note := m.beginNote(); !strings.Contains(note, "The design approved before the study") {
		t.Fatalf("Main is told the work's own design is another's: %s", note)
	}
	yes(t, m, "design", sampleDesign)
	if m.beginText(replacedDesign) != "" {
		t.Fatal("a design that was replaced outlives the new one")
	}
}

// revised is an open plan with a revision and the study of something new, both
// waiting.
func revised(t *testing.T) (*model, string) {
	t.Helper()
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	if err := m.keepDraft(fullPlan(twoTasks) + "- [ ] **3** Added\n  touches: c.txt\n  scope: more\n  check: git hash-object c.txt\n"); err != nil {
		t.Fatal(err)
	}
	judged(t, m)
	waitsFor(t, m, "study", sampleStudy)
	draft, _ := m.ownDraft()
	return m, draft
}

// answerWith opens the card of what waits and gives it this choice.
func answerWith(t *testing.T, m *model, kind, choice string) {
	t.Helper()
	m.runTaskCommand("plan", "/plan review")
	if m.specCard == nil || m.specCard.Kind != kind {
		t.Fatalf("the card shown is %+v, not %q", m.specCard, kind)
	}
	if m.specChoice = slices.Index(m.planChoices(), choice); m.specChoice < 0 {
		t.Fatalf("no %q in %v", choice, m.planChoices())
	}
	m.choosePlan()
}

// The card shown is the one answered, and an answer reaches only that.
func TestAnAnswerReachesOnlyItsOwnCard(t *testing.T) {
	first, _ := workerModel(t, "")
	first.setProjectKind("app", "owner", "")
	if err := first.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	if err := first.keepDraft(fullPlan(twoTasks)); err != nil {
		t.Fatal(err)
	}
	judged(t, first)
	waitsFor(t, first, "study", sampleStudy)
	answerWith(t, first, "study", "start")
	if first.beginText("study.md") == "" {
		t.Fatal("the study shown was not approved")
	}

	m, draft := revised(t)
	answerWith(t, m, "", "back")
	if m.beginText("study.draft.md") == "" || fileReadable(draft) {
		t.Fatal("back on the revision did not leave only the study")
	}

	m, draft = revised(t)
	m.runTaskCommand("plan", "/plan skip")
	if m.beginText("study.draft.md") != "" || !fileReadable(draft) {
		t.Fatal("setting the study aside did not leave the revision")
	}

	m, _ = revised(t)
	if err := removeState(m.beginPath("design.md")); err != nil {
		t.Fatal(err)
	}
	card, _ := m.waitingDraft()
	if err := m.approveSpec(card.blueprint); err != nil {
		t.Fatal(err)
	}
	if m.beginText("study.draft.md") == "" {
		t.Fatal("approving the revision dropped the waiting study")
	}
}

// What a command drops or shows is what it says.
func TestPlanCommandsSayWhatTheyDo(t *testing.T) {
	last := func(m *model) string { return m.blocks[len(m.blocks)-1].body }
	m, _ := workerModel(t, "")
	m.runCommand("/unlock")
	if !strings.Contains(last(m), "No plan is open") {
		t.Fatal(last(m))
	}
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{replacedDesign: sampleDesign, chosenFile: fullPlanKind, "study.before.md": sampleStudy} {
		if err := writeState(m.beginPath(name), []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}
	m.runTaskCommand("plan", "/plan cancel")
	if !strings.Contains(last(m), "design you approved") {
		t.Fatal(last(m))
	}
	if err := m.approveSpec([]byte(fullPlan(twoTasks))); err != nil {
		t.Fatal(err)
	}
	m.runTaskCommand("plan", "/plan study")
	if !strings.Contains(last(m), "None is approved yet") {
		t.Fatalf("the study of an earlier build is shown as this one's: %s", last(m))
	}
	body := strings.Replace(fullPlan(twoTasks), "\n## ", "\n## Study\n- notes\n\n## ", 1)
	if got := callTool(t, m.proposePlanTool(func(int) {}), map[string]any{"plan": body, "why": "adds a study", "unknown": []string{}, "can_undo": true, "undo": "git"}); !got.IsError || !strings.Contains(got.Content, "no part of a plan") {
		t.Fatalf("a study was taken into the open plan: %s", got.Content)
	}
}

// The card of a plan that waits keeps what was judged for it.
func TestAWaitingPlanKeepsItsOwnFacts(t *testing.T) {
	const facts = "Cannot be undone: the rows are gone for good."
	shows := func(m *model, when string) {
		t.Helper()
		if card, _ := m.waitingPlan(); card.SizeFacts != facts {
			t.Fatalf("%s: the card says %q", when, card.SizeFacts)
		}
	}
	keep := func(m *model, name string) {
		t.Helper()
		if err := writeState(m.beginPath(name), []byte("large\n"+facts), false); err != nil {
			t.Fatal(err)
		}
	}
	m, _ := revised(t)
	keep(m, planSize)
	judged(t, m)
	shows(m, "something else was judged")
	m.runTaskCommand("plan", "/plan skip")
	shows(m, "the study beside it was set aside")

	m, _ = revised(t) // as 1.7.0 left it: one file for both
	keep(m, "size")
	_, _, record, _ := m.openPlan()
	record.Settled, record.Approved = false, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	data, _ := json.Marshal(record)
	if err := errors.Join(removeState(m.beginPath("study.draft.md"), m.beginPath(planSize)), writeState(m.planPath(), data, false)); err != nil {
		t.Fatal(err)
	}
	m.resumeClosing()
	shows(m, "an upgrade")
}

// A study closed for something new is not the open plan's.
func TestACorrectionKeepsThePlansOwnStudy(t *testing.T) {
	m, _ := revised(t)
	if err := errors.Join(removeState(m.beginPath("design.md"), m.beginPath("study.draft.md")), writeState(m.beginPath("study.md"), []byte(sampleStudy), false), writeState(m.beginPath(studyPlace), []byte("studies/new.md"), false)); err != nil {
		t.Fatal(err)
	}
	card, _ := m.waitingPlan()
	if err := m.approveSpec(card.blueprint); err != nil {
		t.Fatal(err)
	}
	if _, _, record, _ := m.openPlan(); record.Study != "" || m.beginText("study.md") == "" {
		t.Fatalf("the plan took the study of something new: %+v", record)
	}
}

// While another window is at work nothing is dropped or approved, and nobody is
// told that it was.
func TestAnotherWindowAtWorkHoldsTheAnswers(t *testing.T) {
	m, draft := revised(t)
	_, to := m.asideNow("cancel")
	guard, err := m.lockWork()
	if err != nil {
		t.Fatal(err)
	}
	if said := m.runAside(agreedAside{"cancel", to}); !strings.Contains(said, "still there") {
		t.Fatal(said)
	}
	answerWith(t, m, "", "back")
	if !fileReadable(draft) || m.beginText("study.draft.md") == "" {
		t.Fatal("what waits was dropped under another window's work")
	}
	guard.Close()
	if said := m.runAside(agreedAside{"cancel", to}); !strings.Contains(said, "is done") || fileReadable(draft) {
		t.Fatal(said)
	}
}

// There is always a way on: out of a study under way, and from no plan to one.
func TestThereIsAWayOutOfEachStart(t *testing.T) {
	m, _ := workerModel(t, "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	judged(t, m)
	if m.runTaskCommand("plan", "/plan cancel"); m.beginText("judged.json") != "" {
		t.Fatal(m.blocks[len(m.blocks)-1].body)
	}
	if _, err := m.choose(openPlanKind); err != nil {
		t.Fatal(err)
	}
	if m.runTaskCommand("plan", "/plan skip"); m.beginText(chosenFile) != fullPlanKind {
		t.Fatal(m.blocks[len(m.blocks)-1].body)
	}
}

// A close that failed is finished before the next plan, whose own files stay.
func TestAFailedCloseNeverReachesTheNextPlan(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	blocked := filepath.Join(m.beginPath("held"), "x")
	if err := writeState(blocked, []byte("x"), false); err != nil {
		t.Fatal(err)
	}
	if err := m.closePlan("unlocked by the owner"); err == nil {
		t.Fatal("the close did not fail")
	}
	if err := m.approveSpec([]byte(fullPlan(twoTasks))); err == nil {
		t.Fatal("a plan began on the design of the one before")
	}
	if err := os.RemoveAll(filepath.Dir(blocked)); err != nil {
		t.Fatal(err)
	}
	if err := m.approveSpec([]byte(fullPlan(twoTasks))); err != nil {
		t.Fatal(err)
	}
	filed, _ := filepath.Glob(filepath.Join(m.stateDir, "closed", "*", "blueprint.md"))
	if len(filed) != 1 || m.beginText("design.md") != "" {
		t.Fatalf("filed %v, design %q", filed, m.beginText("design.md"))
	}
}

// Two chats can each have a first plan waiting; neither shows the other's facts.
func TestTwoChatsNeverShareAPlansFacts(t *testing.T) {
	m, _ := workerModel(t, "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	send := func(facts string) {
		t.Helper()
		if err := errors.Join(m.showJudged(t.Context(), fullPlan(twoTasks), "", changeSize{Size: "large", Facts: facts}, nil), m.keepDraft(fullPlan(twoTasks))); err != nil {
			t.Fatal(err)
		}
	}
	send("Cannot be undone.")
	first := m.sessionPath
	m.sessionPath = filepath.Join(filepath.Dir(first), "second.json")
	send("Can be undone.")
	m.noteUnread(m.beginPath("unread.plan"), []string{"ada: no credit"})
	if card, _ := m.buildSpecCard(); !strings.Contains(card.SizeFacts, "Can be undone") || card.Unread == "" {
		t.Fatalf("its own facts are not shown: %q %q", card.SizeFacts, card.Unread)
	}
	m.sessionPath = first
	if card, _ := m.buildSpecCard(); !strings.Contains(card.SizeFacts, "not kept any more") || card.Unread != "" {
		t.Fatalf("the other chat's facts are shown: %q", card.SizeFacts)
	}
	if err := m.approveSpec([]byte(fullPlan(twoTasks))); err != nil {
		t.Fatal(err)
	}
	if _, _, record, _ := m.openPlan(); record.SizeFacts != "" {
		t.Fatalf("the other chat's facts are recorded: %q", record.SizeFacts)
	}
}

// A plan is approved with the study it was made from. Another idea studied
// meanwhile stays where it is, to be chosen for.
func TestAPlanTakesOnlyItsOwnStudy(t *testing.T) {
	for _, first := range []bool{true, false} {
		m, _ := workerModel(t, "")
		if err := m.saveSession(nil); err != nil {
			t.Fatal(err)
		}
		m.setProjectKind("app", "owner", "")
		own := ""
		if first {
			judged(t, m)
			yes(t, m, "study", sampleStudy)
			own = m.beginText(studyPlace)
		}
		chose(t, m, fullPlanKind)
		plan := fullPlan(twoTasks)
		if err := errors.Join(m.showJudged(t.Context(), plan, "", changeSize{Size: "large"}, nil), m.keepDraft(plan)); err != nil {
			t.Fatal(err)
		}
		judged(t, m)
		yes(t, m, "study", sampleStudy+"\nanother")
		other := m.beginText(studyPlace)
		if err := m.approveSpec([]byte(plan)); err != nil {
			t.Fatal(err)
		}
		if _, _, record, _ := m.openPlan(); record.Study != own || other == own {
			t.Errorf("the plan has %q, not its own %q", record.Study, own)
		}
		if m.beginStage() != "choose" || m.beginText(studyPlace) != other || !strings.HasSuffix(m.beginText("study.md"), "another") {
			t.Errorf("the other idea was lost: %q %q", m.beginStage(), m.beginText(studyPlace))
		}
	}
}

// After the owner cancelled, a plan they skip to is not made from that study.
func TestACancelledStudyGoesIntoNoOtherPlan(t *testing.T) {
	m, _ := workerModel(t, "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	m.setProjectKind("app", "owner", "")
	judged(t, m)
	yes(t, m, "study", sampleStudy)
	chose(t, m, fullPlanKind)
	m.cancelStart()
	m.runTaskCommand("plan", "/plan skip")
	plan := fullPlan(twoTasks)
	if err := errors.Join(m.showJudged(t.Context(), plan, "", changeSize{Size: "large"}, nil), m.keepDraft(plan), m.approveSpec([]byte(plan))); err != nil {
		t.Fatal(err)
	}
	if _, _, record, open := m.openPlan(); !open || record.Study != "" {
		t.Fatalf("another plan carries the cancelled one's study: %q", record.Study)
	}
}

// A study 1.7.0 closed gets its document before any plan is approved on it.
func TestAnEarlierVersionsStudyIsKept(t *testing.T) {
	m, _ := workerModel(t, "")
	if err := errors.Join(m.saveSession(nil), writeState(m.beginPath("study.md"), []byte(sampleStudy), false), writeState(m.beginPath(chosenFile), []byte(fullPlanKind), false), m.keepDraft(fullPlan(twoTasks))); err != nil {
		t.Fatal(err)
	}
	m.restoreSessionPlan()
	if err := m.approveSpec([]byte(fullPlan(twoTasks))); err != nil {
		t.Fatal(err)
	}
	_, _, record, _ := m.openPlan()
	if kept, err := os.ReadFile(filepath.Join(m.root, filepath.FromSlash(record.Study))); err != nil || strings.TrimSpace(string(kept)) != strings.TrimSpace(sampleStudy) {
		t.Fatalf("%q: %v", record.Study, err)
	}
	// Reopened with a change waiting, its card counts what is built.
	if err := m.keepDraft(strings.Replace(fullPlan(twoTasks), "scope: ", "scope: now ", 1)); err != nil {
		t.Fatal(err)
	}
	m.board = taskBoard{}
	m.restoreSessionPlan()
	if m.specCard == nil || strings.Contains(m.specCard.Replaces, "0/0") {
		t.Fatalf("%+v", m.specCard)
	}
}

// The saved question goes with the choice: nothing asks it again.
func TestCancelTakesTheSavedQuestion(t *testing.T) {
	m, _ := workerModel(t, "")
	m.setProjectKind("app", "owner", "")
	judged(t, m)
	yes(t, m, "study", sampleStudy)
	data, _ := json.Marshal(chooseQuestion{Question: "Which plan?", Options: []string{"Full plan"}})
	if err := writeState(m.beginPath(chooseQuestionFile), data, false); err != nil {
		t.Fatal(err)
	}
	if title, said := m.cancelStart(); title != "Cancelled" || !strings.Contains(said, choiceLeft) || m.chooseQuestionWaiting() != nil || m.beginStage() == "choose" {
		t.Fatalf("%s: %s %q", title, said, m.beginStage())
	}
}

// A decision stays under its heading in the card's first part.
func TestTheDesignCardKeepsItsDecisions(t *testing.T) {
	short, rest := shortFirst("design", "# X\n## What must stay true\n- **K1** it holds.\n## What was decided\n- **D1** one file.\n- **D2** no page.\n## Live test as a user\n- Open it.")
	if !strings.Contains(short, "D1") || !strings.Contains(short, "D2") || strings.Contains(rest, "D1") || !strings.Contains(rest, "K1") || !strings.Contains(rest, "Open it") {
		t.Fatalf("%s\n---\n%s", short, rest)
	}
}

// Something new goes into the open plan: it never takes the plan's place, and
// what is built is not taken out.
func TestNewWorkLeavesWhatIsBuilt(t *testing.T) {
	m, root := workerModel(t, fullPlan(twoTasks))
	m.setProjectKind("app", "owner", "")
	m.project.ApproveCommand = approveAll
	_, plan, _, _ := m.openPlan()
	putFile(t, root, "a.txt", "corrected\n")
	if err := m.recordExecution(provider.Execution{Plan: plan.ID, Task: plan.Tasks[0].ID, Command: plan.Tasks[0].Check, Status: "passed", ProofVersion: currentProofVersion}); err != nil {
		t.Fatal(err)
	}
	chose(t, m, fixPlanKind)
	if m.newWay() != fixPlanKind {
		t.Fatalf("way %q", m.newWay())
	}
	send := func(args map[string]any) string {
		raw, _ := json.Marshal(args)
		got, err := m.proposePlanTool(func(int) {}).Call(t.Context(), raw)
		if err != nil {
			t.Fatal(err)
		}
		return got.Content
	}
	whole := map[string]any{"plan": sampleDraft, "why": "new", "unknown": []string{}, "can_undo": true, "undo": "git"}
	if said := send(whole); !strings.Contains(said, "Send changes") {
		t.Fatal(said)
	}
	text, _, _, _ := m.openPlan()
	at := strings.Index(text, "- [ ] **1**")
	next := strings.Index(text, "- [ ] **2**")
	if at < 0 || next < at {
		t.Fatal(text)
	}
	other := strings.ReplaceAll(text[at:next], "a.txt", "other.txt")
	if said := send(map[string]any{"changes": []map[string]string{{"old": text[at:next], "new": other}}, "why": "new", "unknown": []string{}, "can_undo": true, "undo": "git"}); !strings.Contains(said, "task 1 is built and stays") {
		t.Fatalf("another task took its number: %s", said)
	}
	if said := send(map[string]any{"changes": []map[string]string{{"old": other, "new": ""}}, "why": "new", "unknown": []string{}, "can_undo": true, "undo": "git"}); !strings.Contains(said, "task 1 is built and stays") {
		t.Fatal(said)
	}
}

// A link in the project does not lead the study out of it.
func TestAStudyStaysInTheProject(t *testing.T) {
	m, root := workerModel(t, "")
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".mrcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, ".mrcode", "studies")); err != nil {
		t.Skip("no links here")
	}
	place, err := m.fileStudy(sampleStudy)
	if left, _ := os.ReadDir(outside); err == nil || len(left) != 0 {
		t.Fatalf("%q %v: %v", place, err, left)
	}
}

// With the plan filed, no line calls the owner to a card that is gone.
func TestUnlockTakesTheCardWithIt(t *testing.T) {
	m, _ := workerModel(t, fullPlan(twoTasks))
	if err := errors.Join(m.saveSession(nil), m.keepDraft(strings.Replace(fullPlan(twoTasks), "scope: ", "scope: now ", 1))); err != nil {
		t.Fatal(err)
	}
	m.restoreSessionPlan()
	m.specReview = false
	if !m.planReviewReady() {
		t.Fatal("no change waits")
	}
	m.runCommand("/unlock")
	if m.planReviewReady() || strings.Contains(m.panel(), "/plan review") {
		t.Fatal(m.panel())
	}
}

// A file is located by its whole name: one inside another's name is another
// file.
func TestAFileIsLocatedByItsWholeName(t *testing.T) {
	for _, c := range []struct {
		text, file string
		named      bool
	}{
		{"in `a.go`, line 3", "a.go", true},
		{"./a.go:12", "a.go", true},
		{"The fault is in a.go.", "a.go", true},
		{"data.go:12", "a.go", false},
		{"web/a.go", "a.go", false},
		{"a.go.bak", "a.go", false},
		{"web/a.go:3", "web/", true},
	} {
		if namedWhole(c.text, c.file) != c.named {
			t.Errorf("%q names %s: %t", c.text, c.file, !c.named)
		}
	}
}
