package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"os"
	"path/filepath"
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
		if !strings.Contains(question, "Days, in order.") || len(options) != 3 || options[0] != planLabel(fixPlanKind) {
			t.Fatalf("%q %q", question, options)
		}
		return planLabel(fullPlanKind), nil // the owner has the last word
	}
	if got, bad := beginTool(t, m, "choose_plan")(map[string]string{"kind": "fix", "found": "Days, in order.", "why": "It is little."}); bad || m.beginStage() != "design" {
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
	if err != nil || !strings.Contains(note, "mixes up the days") || !strings.Contains(note, "**S2** Setup") {
		t.Fatalf("work does not carry the study and the design: %v", err)
	}
	if err := m.closePlan("test"); err != nil {
		t.Fatal(err)
	}
	if m.beginStage() != "study" || !strings.Contains(m.beginNote(), "work before this") {
		t.Fatalf("the next work should begin anew on the old study: %q", m.beginStage())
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
	if got := callTool(t, begin[1], map[string]string{"text": sampleDesign}); got.IsError {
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
	if card, _ := m.waitingPlan(); got.IsError || !strings.Contains(card.Straight, "built on its approved study") {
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
	m.markAdvised("study", false) // they read it, and it was not sent again yet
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

// besideOpen is a project with a plan open, made as a fix, with a study and a
// design of its own. answer is what the owner picks when asked which plan.
func besideOpen(t *testing.T, answer *string) *model {
	t.Helper()
	m, _ := workerModel(t, fullPlan(twoTasks))
	m.setProjectKind("app", "owner", "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"study.md": "# Its own study", "design.md": "# Its own design\n- **K9** hers", chosenFile: fixPlanKind} {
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
	if err := writeState(m.workPath(kind+".draft.md", m.forNext(kind)), []byte(text), false); err != nil {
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
	if m.beginText("study.md") != "# Its own study" || !strings.Contains(m.beginText("design.md"), "K9") || m.beginText(chosenFile) != fixPlanKind || m.planOutdated() {
		t.Fatalf("%s, the open plan lost what is its own: %q, %q, %q", when, m.beginText("study.md"), m.beginText("design.md"), m.beginText(chosenFile))
	}
}

var chooseFull = map[string]string{"kind": "full", "found": "She speaks.", "why": "It is new."}

// With a plan open, something new is studied and chosen like any work, as often
// as the owner changes their mind, and the open plan keeps what is its own.
func TestWhatIsNewBesideAnOpenPlanIsChosenToo(t *testing.T) {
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
	if m.beginStage() != "choose" || !strings.Contains(m.openPlanWay(), "choose_plan") || !strings.Contains(m.beginNote(), "for what comes next") {
		t.Fatalf("nobody is told to choose: %q", m.beginStage())
	}
	for _, one := range []struct{ kind, stage, said string }{
		{fullPlanKind, "design", "propose_design"}, {openPlanKind, "", "Go on together"}, {fixPlanKind, "", "into the open plan"}, {fixPlanKind, "", "into the open plan"}, {fullPlanKind, "design", "propose_design"},
	} {
		answer = one.kind
		if got, bad := choose(map[string]string{"kind": one.kind, "found": "x", "why": "y"}); bad || !strings.Contains(got, one.said) || !strings.Contains(m.openPlanWay(), one.said) {
			t.Fatalf("%s: %s\nthen told: %s", one.kind, got, m.openPlanWay())
		}
		ownKept(t, m, "after "+one.kind)
		if m.beginStage() != one.stage || m.readSpec().ID != open {
			t.Fatalf("%s: stage %q", one.kind, m.beginStage())
		}
		// The owner can always have the open plan's work.
		started := false
		if got := callTool(t, m.startWorkTool(func() { started = true }, func() {}), map[string]string{}); got.IsError || !started {
			t.Fatalf("%s holds the open plan's work: %s", one.kind, got.Content)
		}
		m.working = true
		if m.beginStage() != "" || m.heldDesign() != m.beginText("design.md") || m.planBefore() == "" {
			t.Fatalf("%s: the work rests on what comes next", one.kind)
		}
		m.working = false
	}

	// The full plan has a design of its own, and is held to nothing of the open one.
	yes(t, m, "design", sampleDesign)
	ownKept(t, m, "after the new design")
	if m.heldDesign() != strings.TrimSpace(sampleDesign) || m.beginStage() != "" {
		t.Fatalf("the new plan does not rest on its own design: stage %q", m.beginStage())
	}
	if m.planBefore() != "" {
		t.Fatal("another plan is held to the conditions of the one it replaces")
	}
	if title, said := m.cancelStart(); title != "Cancelled" || !strings.Contains(said, "in place of the open one") || m.nextWay() != "" {
		t.Fatalf("%s: %s", title, said)
	}
	ownKept(t, m, "after cancelling")
}

// The approved full plan takes the open one's place, which is filed; a change
// to the open plan leaves its study and design with it.
func TestThePlanChosenBesideAnOpenOne(t *testing.T) {
	other := strings.Replace(fullPlan(twoTasks), "the second note", "a spoken note", 1)
	for _, way := range []string{fullPlanKind, openPlanKind, fixPlanKind, "own"} {
		answer := way
		m := besideOpen(t, &answer)
		if err := os.Remove(m.beginPath("design.md")); err != nil { // its conditions are not what this looks at
			t.Fatal(err)
		}
		open := m.readSpec().ID
		judged(t, m)
		yes(t, m, "study", sampleStudy)
		if way == "own" {
			answer = fullPlanKind
		}
		if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
			t.Fatal(got)
		}
		if way == "own" { // sent by the open plan's work, while a new plan is on its way
			m.working = true
			if err := m.keepDraft(other); err != nil {
				t.Fatal(err)
			}
			m.working = false
		}
		if err := m.approveSpec([]byte(other)); err != nil {
			t.Fatalf("%s: %v", way, err)
		}
		if filed, _ := filepath.Glob(filepath.Join(m.stateDir, "closed", "*", "blueprint.md")); len(filed) != 1 || m.readSpec().ID == open {
			t.Fatalf("%s: the plan before was not filed: %v", way, filed)
		}
		study, chosen, left := "# Its own study", fixPlanKind, ""
		if way == fullPlanKind {
			study, chosen = strings.TrimSpace(sampleStudy), fullPlanKind
		} else if way == "own" {
			left = fullPlanKind
		} else if way == openPlanKind {
			left = openPlanKind // the study they approved for what comes next stays
		}
		if m.beginText("study.md") != study || m.beginText(chosenFile) != chosen || m.nextWay() != left {
			t.Fatalf("%s: %q, %q, still waits: %q", way, firstLineOf(m.beginText("study.md")), m.beginText(chosenFile), m.nextWay())
		}
	}
}

// The open plan closes before what comes next: that is then the work at hand.
func TestWhatComesNextOutlivesTheOpenPlan(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	judged(t, m)
	yes(t, m, "study", sampleStudy)
	if err := m.closePlan("proven"); err != nil {
		t.Fatal(err)
	}
	if m.beginStage() != "choose" || m.beginText("study.md") != strings.TrimSpace(sampleStudy) {
		t.Fatalf("the study was lost with the plan: %q", m.beginStage())
	}
	if m.beginText("study.before.md") != "# Its own study" {
		t.Fatal("the finished plan's study was not kept as the one before")
	}
}

// The owner's skip is for what comes next; a question about it ends with it.
func TestSkippingBesideAnOpenPlan(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	judged(t, m)
	if err := writeState(m.workPath(chooseQuestionFile, true), []byte(`{"question":"Which plan?","options":["x"]}`), false); err != nil {
		t.Fatal(err)
	}
	if m.chooseQuestionWaiting() == nil {
		t.Fatal("the question does not wait")
	}
	m.runCommand("/plan skip")
	if m.beginStage() != "" || m.chosen() != fullPlanKind || m.beginText("skipped") != "" || m.chooseQuestionWaiting() != nil {
		t.Fatalf("not skipped: %q %q", m.beginStage(), m.chosen())
	}
	ownKept(t, m, "after a skip")
	m.cancelStart()
	if m.chooseQuestionWaiting() != nil || m.skipped() != "" {
		t.Fatal("something of what was cancelled still waits")
	}
}

// A study made again and a change to what was sent each keep to their own plan.
func TestNothingOfTheNextPlanLandsOnTheOpenOne(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	judged(t, m)
	yes(t, m, "study", sampleStudy)
	if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
		t.Fatal(got)
	}
	// Judged again, the choice stays.
	if judged(t, m); m.nextWay() != fullPlanKind {
		t.Fatalf("judging again undid the owner's choice: %q", m.nextWay())
	}
	// A change is made in what comes next, also in a chat that never sent it.
	if m.lastPiece("design", "") != "" || m.lastPiece("plan", "") != "" || m.lastPiece("study", "") != strings.TrimSpace(sampleStudy) {
		t.Fatal("a change would be made in the open plan's own words")
	}
	// The study is made again while the design for the first one still waits.
	waitsFor(t, m, "design", sampleDesign)
	yes(t, m, "study", sampleStudy+"\n")
	ownKept(t, m, "after a second study")
	if _, waits := m.waitingBegin(); waits || m.beginStage() != "choose" {
		t.Fatalf("the design for the first study still waits: %v, stage %q", waits, m.beginStage())
	}
	// Open or a fix is over once something else is judged: it has its own study.
	answer = openPlanKind
	if got, bad := beginTool(t, m, "choose_plan")(map[string]string{"kind": "open", "found": "x", "why": "y"}); bad {
		t.Fatal(got)
	}
	judged(t, m)
	if got, bad := beginTool(t, m, "choose_plan")(chooseFull); !bad {
		t.Fatalf("something else was chosen on the study before it: %s", got)
	}
	ownKept(t, m, "after something else")
}

// The work corrects its own plan while what comes next waits on its card: each
// answer reaches the plan its card is of.
func TestTheWorksCorrectionBesideWhatComesNext(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	if err := os.Remove(m.beginPath("design.md")); err != nil { // its conditions are not what this looks at
		t.Fatal(err)
	}
	judged(t, m)
	if _, err := m.pieceSent("study", "a study of what comes next", false, nil); err != nil {
		t.Fatal(err)
	}
	waitsFor(t, m, "study", sampleStudy)
	changed := strings.Replace(fullPlan(twoTasks), "the second note", "a longer note", 1)
	m.working = true
	if text, _ := m.pieceSent("study", "", false, wordChanges{{Old: "Its own", New: "Its corrected"}}); text != "# Its corrected study" {
		t.Fatalf("the work corrects another plan's study: %q", text)
	}
	if err := m.keepDraft(changed); err != nil {
		t.Fatal(err)
	}
	m.working = false
	if card, _ := m.waitingDraft(); card.Next || card.Kind != "" {
		t.Fatalf("the open plan's own does not come first: %q", card.Kind)
	}
	// The study's card is answered first all the same.
	card, _ := m.waitingBegin()
	m.specCard, m.draftReady = &card, true
	m.approveBegin()
	if m.beginText("study.md") != "# Its own study" || m.workText("study.md", true) != strings.TrimSpace(sampleStudy) {
		t.Fatalf("the next study landed on the open plan: %q", m.beginText("study.md"))
	}
	if got, bad := beginTool(t, m, "choose_plan")(chooseFull); !bad {
		t.Fatalf("chosen while the open plan is corrected: %s", got)
	}
	// A refused study from the talk changes nothing of the correction.
	beginTool(t, m, "propose_study")(map[string]string{"text": "no"})
	if err := m.approveSpec([]byte(changed)); err != nil {
		t.Fatal(err)
	}
	if m.beginText("study.md") != "# Its own study" || m.nextWay() != studiedWay || m.workText("study.md", true) == "" {
		t.Fatalf("the correction took what comes next with it: %q, way %q", m.beginText("study.md"), m.nextWay())
	}
}

// What waits for the next plan never holds the open one's work, nor its end.
func TestWhatComesNextNeverHoldsTheOpenWork(t *testing.T) {
	for _, kind := range []string{"design", "plan"} {
		answer := fullPlanKind
		m := besideOpen(t, &answer)
		judged(t, m)
		yes(t, m, "study", sampleStudy)
		if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
			t.Fatal(got)
		}
		other := strings.Replace(fullPlan(twoTasks), "the second note", "a spoken note", 1)
		if kind == "plan" {
			yes(t, m, "design", sampleDesign)
			if err := m.keepDraft(other); err != nil {
				t.Fatal(err)
			}
		} else {
			waitsFor(t, m, "design", sampleDesign)
		}
		if card, waits := m.waitingDraft(); !waits || !card.Next || m.revisedPlanWaits() || m.ownWaits() {
			t.Fatalf("%s: waits %v, next %v, holds the work %v", kind, waits, card.Next, m.revisedPlanWaits())
		}
		// A plain yes opens the card; asked for by name, the open plan's work starts.
		started, opened := false, false
		start := m.startWorkTool(func() { started = true }, func() { opened = true })
		if callTool(t, start, map[string]string{}); started || !opened {
			t.Fatalf("%s: a yes to its card started the open plan's work", kind)
		}
		if got := callTool(t, start, map[string]bool{"open_plan": true}); got.IsError || !started {
			t.Fatalf("%s holds the open plan's work: %s", kind, got.Content)
		}
		ownKept(t, m, "with a "+kind+" waiting")
		if err := m.closePlan("proven"); err != nil {
			t.Fatal(err)
		}
		card, waits := m.waitingDraft()
		if want := map[string]string{"design": "design", "plan": ""}[kind]; !waits || card.Next || card.Kind != want {
			t.Fatalf("%s: lost as the open plan closed: %v %+v", kind, waits, card.Kind)
		}
	}
}

// A study for the next plan leaves the open one free to be corrected, and the
// open plan's conditions are not asked of the one that takes its place.
func TestTheNextPlanAndTheOpenOneAreHeldApart(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	judged(t, m)
	yes(t, m, "study", sampleStudy)
	// What waits for the next plan leaves the open one free to change.
	waitsFor(t, m, "study", sampleStudy+"\n- more")
	changed := map[string]string{"plan": strings.Replace(fullPlan(twoTasks), "the second note", "a longer note", 1), "why": "It is longer."}
	m.working = true
	if got := callTool(t, m.proposePlanTool(func(int) {}), changed); strings.Contains(got.Content, "has not answered") {
		t.Fatalf("a study for the next plan holds the open one's correction: %s", got.Content)
	}
	m.working = false
	m.cancelStart()
	m.cancelStart()
	judged(t, m)
	yes(t, m, "study", sampleStudy)
	if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
		t.Fatal(got)
	}
	other := []byte(strings.Replace(fullPlan(twoTasks), "the second note", "a spoken note", 1))
	if err := m.keepDraft(string(other)); err != nil {
		t.Fatal(err)
	}
	if !m.isNext(other) || m.replacedBy(other) != "" {
		t.Fatal("the next plan is held to the open one")
	}
	if err := m.approveSpec(other); err != nil {
		t.Fatal(err)
	}
}

// While the open plan is corrected, an answer about what comes next leaves the
// correction alone, and nobody is sent to a step that is refused.
func TestAnswersForTheNextPlanLeaveTheCorrection(t *testing.T) {
	answer := fullPlanKind
	fresh := func() *model {
		m := besideOpen(t, &answer)
		judged(t, m)
		waitsFor(t, m, "study", sampleStudy)
		if err := errors.Join(m.holdForDesign(), writeState(m.beginPath("design.md"), []byte("# Corrected\n- **K9** hers"), false)); err != nil {
			t.Fatal(err)
		}
		if !m.correcting() || !m.planOutdated() {
			t.Fatal("no correction is under way")
		}
		card, _ := m.waitingDraft()
		m.specCard, m.draftReady, m.specReview = &card, true, true
		return m
	}
	for _, way := range []string{"card", "command"} {
		m := fresh()
		if way == "command" {
			m.runCommand("/plan skip")
		} else {
			m.specChoice = len(m.planChoices()) - 1
			m.choosePlan()
		}
		if _, waits := m.waitingBegin(); waits || !m.planOutdated() || !strings.Contains(m.beginText("design.md"), "Corrected") {
			t.Fatalf("%s: the correction went with the card: waits %v, design %q", way, waits, m.beginText("design.md"))
		}
	}
	m := fresh()
	m.approveBegin()
	if got, bad := beginTool(t, m, "choose_plan")(chooseFull); !bad || !strings.Contains(got, "comes first") {
		t.Fatalf("the reason is not the correction: %s", got)
	}
	m.cancelStart()
	if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
		t.Fatalf("the choice is lost with the correction: %s", got)
	}
}

// Designed first, on the new plan's card: what the owner approved for it stays.
func TestDesignedFirstKeepsTheNextStudy(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	judged(t, m)
	yes(t, m, "study", sampleStudy)
	if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
		t.Fatal(got)
	}
	if err := errors.Join(m.keepDraft(strings.Replace(fullPlan(twoTasks), "the second note", "a spoken note", 1)), writeState(m.beginPath("straight"), []byte("small"), false)); err != nil {
		t.Fatal(err)
	}
	card, _ := m.waitingDraft()
	m.specCard, m.draftReady = &card, true
	m.studyFirst()
	if _, waits := m.waitingDraft(); waits || m.beginStage() != "design" || m.workText("study.md", true) == "" {
		t.Fatalf("what they approved is gone: waits %v, stage %q", waits, m.beginStage())
	}
	ownKept(t, m, "after designing first")
}

// Skipping the next plan's design keeps its study; another design needs no
// reason about the open plan; and a fault the open plan's work named does not
// turn what is written for the next plan into a correction.
func TestTheNextDesignIsItsOwn(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	judged(t, m)
	yes(t, m, "study", sampleStudy)

	// The owner adds to the open plan before choosing the next.
	added := fullPlan(twoTasks) + "\n"
	if m.beginStage() != "choose" || m.stageOf(added, spec.Parse(added)) != "" || m.stageOf("# Another\n", spec.Spec{}) != "choose" {
		t.Fatal("an addition to the open plan is held for the next one's choice")
	}
	if way, err := m.wayToPlan(t.Context(), "", spec.Spec{}, "# Another\n", changeSize{}, false); err != nil || !strings.Contains(way, "keeps its title: ") {
		t.Fatalf("a renamed change to the open plan is not told how to go: %q %v", way, err)
	}
	if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
		t.Fatal(got)
	}
	if err := m.keepCause(m.readSpec().ID, faultCause{Task: "1", Where: "plan", Shown: "x", At: time.Now().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	if m.forNext("design") || m.forNext("plan") || !m.correcting() || !strings.Contains(m.openPlanWay(), "/plan cancel") {
		t.Fatalf("the open plan's correction would go to the next one: %s", m.openPlanWay())
	}
	if err := m.settleCauses(m.readSpec().ID, m.readSpec().ID); err != nil {
		t.Fatal(err)
	}
	if !m.forNext("design") || !m.forNext("plan") || m.correcting() {
		t.Fatal("what is written for the next plan would correct the open one")
	}
	yes(t, m, "design", sampleDesign)
	if err := m.redesignFault(sampleDesign+"\n- more", ""); err != nil {
		t.Fatalf("the next design is held to the open plan: %v", err)
	}
	if err := m.keepDraft(strings.Replace(fullPlan(twoTasks), "the second note", "a spoken note", 1)); err != nil {
		t.Fatal(err)
	}
	yes(t, m, "design", sampleDesign+"\n- more")
	if card, waits := m.waitingDraft(); waits {
		t.Fatalf("a plan for the design before still waits: %+v", card.Next)
	}

	_ = os.Remove(m.workPath("design.md", true))
	waitsFor(t, m, "design", sampleDesign)
	m.runCommand("/plan skip")
	if _, waits := m.waitingBegin(); waits || m.beginStage() != "" || m.nextWay() != fullPlanKind || m.workText("study.md", true) == "" {
		t.Fatalf("skipping the design took more with it: waits %v, stage %q, way %q", waits, m.beginStage(), m.nextWay())
	}
	ownKept(t, m, "after skipping the next design")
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

// A plan for other work that takes the open one's place starts clean: the old
// one is closed with its proof, and its spending, notes and answers stay with it.
func TestAnotherPlanInItsPlaceStartsClean(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	was := m.readSpec().ID
	addSpend(m.planSpendPath(was), 3)
	for _, name := range []string{"notes", "weighed", "decided"} {
		if err := writeState(filepath.Join(m.stateDir, "jobs", was, name), []byte("of the old plan"), false); err != nil {
			t.Fatal(err)
		}
	}
	judged(t, m)
	yes(t, m, "study", sampleStudy)
	if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
		t.Fatal(got)
	}
	m.runCommand("/plan skip")
	other := strings.Replace(fullPlan(twoTasks), "the second note", "a spoken note", 1)
	if err := m.keepDraft(other); err != nil {
		t.Fatal(err)
	}
	// Approved from another chat than the one that sent it.
	m.sessionPath = ""
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	if err := m.approveSpec([]byte(other)); err != nil {
		t.Fatal(err)
	}
	now := m.readSpec().ID
	if now == "" || now == was {
		t.Fatal("the new plan is not open")
	}
	if spent := readSpend(m.planSpendPath(now)); spent != 0 {
		t.Fatalf("it starts with the old plan's spending: %v", spent)
	}
	for _, name := range []string{"notes", "weighed", "decided"} {
		if _, err := os.Stat(filepath.Join(m.stateDir, "jobs", now, name)); err == nil {
			t.Fatalf("it starts with the old plan's %s", name)
		}
		if _, err := os.Stat(filepath.Join(m.stateDir, "jobs", was, name)); err != nil {
			t.Fatalf("the old plan lost its %s", name)
		}
	}
	filed, _ := filepath.Glob(filepath.Join(m.stateDir, "closed", "*", "plan.json"))
	drafts, _ := filepath.Glob(filepath.Join(filepath.Dir(m.sessionPath), "*.draft.md"))
	if card, waits := m.waitingDraft(); len(filed) != 1 || len(drafts) != 0 || waits || m.nextWay() != "" {
		t.Fatalf("something was left behind: filed %d, drafts %v, waits %v %s, way %q", len(filed), drafts, waits, card.Kind, m.nextWay())
	}
	if !strings.Contains(m.beginText("study.md"), strings.TrimSpace(sampleStudy)) || m.beginText("design.md") != "" {
		t.Fatal("its own study is not in place, or the old design stayed")
	}
}

// The open plan and the next one each keep what their own card shows, and an
// answer about the open plan never takes what the owner approved for the next.
func TestTheNextPlanKeepsItsOwnFacts(t *testing.T) {
	answer := fullPlanKind
	setup := func() *model {
		m := besideOpen(t, &answer)
		if err := writeState(m.beginPath("design.md"), []byte("# Its own design"), false); err != nil {
			t.Fatal(err)
		}
		judged(t, m)
		yes(t, m, "study", sampleStudy)
		return m
	}
	added := strings.Replace(fullPlan(twoTasks), "the second note", "a longer note", 1)

	// What was judged for the next work stays once its study is approved, and a
	// design for it waits for the choice.
	m := setup()
	if m.workText("size", true) == "" || m.beginText("size") != "" {
		t.Fatal("the next work's size went with its study, or became the open plan's")
	}
	m = besideOpen(t, &answer)
	judged(t, m)
	if got, bad := beginTool(t, m, "propose_design")(map[string]string{"text": sampleDesign}); !bad || !strings.Contains(got, "Study first") || m.beginText("design.draft.md") != "" {
		t.Fatalf("a design for new work was taken as the open plan's: %s", got)
	}

	// Each card has its own reason; the open plan's approval leaves the next one's.
	m = setup()
	if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
		t.Fatal(got)
	}
	next := strings.Replace(fullPlan(twoTasks), "the second note", "a spoken note", 1)
	if err := errors.Join(writeState(m.workPath("why", m.forNext("plan")), []byte("the next one's reason"), false),
		m.showJudged(t.Context(), next, "", changeSize{Size: largeChange, Unknown: true}, nil), m.keepDraft(next)); err != nil {
		t.Fatal(err)
	}
	m.working = true
	if err := errors.Join(writeState(m.workPath("why", m.forNext("plan")), []byte("the correction's reason"), false), m.keepDraft(added)); err != nil {
		t.Fatal(err)
	}
	m.working = false
	if card, _ := m.waitingDraft(); card.Next || card.Why != "the correction's reason" {
		t.Fatalf("the open plan's correction shows another reason: %+v", card.Why)
	}
	if err := m.approveSpec([]byte(added)); err != nil {
		t.Fatal(err)
	}
	if card, waits := m.waitingDraft(); !waits || !card.Next || card.Why != "the next one's reason" || card.Size == "" {
		t.Fatalf("the next plan's card lost its facts: %v %q %q", waits, card.Why, card.Size)
	}
	if err := m.approveSpec([]byte(next)); err != nil {
		t.Fatal(err)
	}
	if _, _, record, _ := m.openPlan(); record.Size != largeChange || record.Change == nil || !record.Change.Unknown {
		t.Fatalf("the next plan was locked without its own facts: %+v", record)
	}
	if left, _ := filepath.Glob(m.beginPath(besideDir)); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}

	// An addition set aside, and a fault cancelled, leave the next study.
	for _, own := range []string{"addition", "fault"} {
		m := setup()
		if own == "addition" {
			if err := m.keepDraft(added); err != nil {
				t.Fatal(err)
			}
		} else if err := m.keepCause(m.readSpec().ID, faultCause{Task: "1", Where: "plan", Shown: "x", At: time.Now().Format(time.RFC3339Nano)}); err != nil {
			t.Fatal(err)
		}
		if _, said := m.cancelStart(); m.nextWay() != studiedWay || m.workText("study.md", true) == "" || strings.Contains(said, "comes next") || len(m.toCancel()) == 0 {
			t.Fatalf("%s: cancelling it took the next study: %s", own, said)
		}
		if m.cancelStart(); m.nextWay() != "" {
			t.Fatalf("%s: the next study cannot be cancelled", own)
		}
	}

	// A correction of a plan that is closed corrects nothing any more.
	m = setup()
	if err := writeState(m.beginPath("study.draft.md"), []byte("# An old correction"), false); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(writeState(m.beginPath("why"), []byte("an old reason"), false), m.keepDraft(added)); err != nil {
		t.Fatal(err)
	}
	if err := m.closePlan("unlocked by the owner"); err != nil {
		t.Fatal(err)
	}
	filed, _ := filepath.Glob(filepath.Join(m.stateDir, "closed", "*", "revision.md"))
	if _, waits := m.waitingDraft(); waits || len(filed) != 1 || m.beginText("why") != "" || m.beginText("size") == "" {
		t.Fatalf("the closed plan's change still waits, was lost, or left its reason: %v %v", waits, filed)
	}
	if _, waits := m.waitingBegin(); waits || !strings.Contains(m.beginText("study.md"), strings.TrimSpace(sampleStudy)) {
		t.Fatal("the closed plan's correction still waits")
	}
}

// Closed from a window with no conversation yet, the next plan still waits in
// the one that sent it.
func TestTheNextPlanIsNotLostWithoutAConversation(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	if err := errors.Join(writeState(m.workPath(chosenFile, true), []byte(fullPlanKind), false), writeState(m.workPath("chat", true), []byte("another.json"), false),
		writeState(m.workPath("plan.draft.md", true), []byte(fullPlan(twoTasks)), false)); err != nil {
		t.Fatal(err)
	}
	m.sessionPath = ""
	if err := m.closePlan("unlocked by the owner"); err != nil {
		t.Fatal(err)
	}
	if !fileReadable(filepath.Join(m.stateDir, "another.json.draft.md")) || fileReadable(m.workPath("plan.draft.md", true)) {
		t.Fatal("the next plan was stranded")
	}
}

// Every piece of work has its own notes: what is judged, tried, said and read
// for the next one never reaches the open plan, and outlives it.
func TestEachWorkKeepsItsOwnNotes(t *testing.T) {
	answer := openPlanKind
	m := besideOpen(t, &answer)
	m.working = true
	if err := errors.Join(m.keepJudged(changeSize{Size: smallChange, Facts: "the open plan's"}), m.keepRan(ranCommand{Command: "own", Ended: "exit 0"})); err != nil {
		t.Fatal(err)
	}
	m.markAdvised("design", m.forNext("design"))
	m.working = false
	if err := writeState(m.beginPath("views.md"), []byte("early points"), false); err != nil {
		t.Fatal(err)
	}
	own := func(when string) {
		t.Helper()
		got, _ := m.judgedChange(false)
		if got.Facts != "the open plan's" || len(m.ran(false)) != 1 || !m.advised("design", false) || m.beginText("views.md") != "early points" {
			t.Fatalf("%s, the open plan lost its notes: %+v %v", when, got, m.ran(false))
		}
	}
	judged(t, m)
	if err := m.keepRan(ranCommand{Command: "next", Ended: "exit 0"}); err != nil {
		t.Fatal(err)
	}
	own("after judging the next")
	yes(t, m, "study", sampleStudy)
	own("after approving the next study")

	// Chosen open, then judged again: nothing they approved goes, and what is
	// new still needs a study of its own.
	if got, bad := beginTool(t, m, "choose_plan")(map[string]string{"kind": "open", "found": "x", "why": "y"}); bad {
		t.Fatal(got)
	}
	judged(t, m)
	if m.workText("study.md", true) == "" || m.nextWay() != openPlanKind {
		t.Fatal("judging took the approved study or the choice")
	}
	// The owner adds to the open plan: the next study stays.
	if err := os.Remove(m.beginPath("design.md")); err != nil {
		t.Fatal(err)
	}
	if err := m.approveSpec([]byte(strings.Replace(fullPlan(twoTasks), "the second note", "a longer note", 1))); err != nil {
		t.Fatal(err)
	}
	if m.workText("study.md", true) == "" || m.nextWay() != openPlanKind {
		t.Fatal("an addition to the open plan took the next study")
	}

	// The open plan closes: its notes go, and the next one's come along.
	if err := errors.Join(writeState(m.beginPath("noted.plan"), []byte("told"), false), m.closePlan("proven")); err != nil {
		t.Fatal(err)
	}
	got, found := m.judgedChange(false)
	if ran := m.ran(false); !found || got.Facts == "the open plan's" || len(ran) != 1 || ran[0].Command != "next" || m.beginText("views.md")+m.beginText("noted.plan") != "" || m.advised("design", false) {
		t.Fatalf("after the close: %+v %v", got, ran)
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
	if m.workText("study.md", true) != "" || m.specCard == nil || !strings.HasSuffix(string(m.specCard.blueprint), "newer") {
		t.Fatal("a yes to an older card was taken, or what waits now is not shown")
	}
	// Agreed to, then something else waits.
	_, to := m.asideNow("cancel")
	waitsFor(t, m, "study", sampleStudy+"\nnewest")
	if note := m.runAside(agreedAside{"cancel", to}); !strings.Contains(note, "nothing was") || m.workText("study.draft.md", true) == "" {
		t.Fatalf("more went than the owner agreed to: %s", note)
	}
	// The question's work is cancelled elsewhere before it is answered.
	data, _ := json.Marshal(chooseQuestion{Question: "Which plan?", Options: []string{planLabel(fullPlanKind)}})
	if err := writeState(m.workPath(chooseQuestionFile, true), data, false); err != nil {
		t.Fatal(err)
	}
	m.approvalQueue = make(chan approvalMsg, 1)
	m.askChooseQuestion(m.chooseQuestionWaiting())()
	asked := <-m.approvalQueue
	m.cancelStart()
	asked.then(m, planLabel(fullPlanKind))
	if m.wayBeside() != "" {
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
	if said := m.blocks[len(m.blocks)-1].body; !strings.Contains(said, "study you approved stays") || m.chosen() != fullPlanKind || m.beginStage() != "" {
		t.Fatal(said)
	}
}

// What advisors read in the background can be cancelled, or become the work at
// hand, before they end: what they say follows it, and never reaches another.
func TestAReadingFollowsItsPiece(t *testing.T) {
	answer := fullPlanKind
	for name, meanwhile := range map[string]func(*model) error{
		"cancelled": func(m *model) error { m.cancelStart(); return nil },
		"closed":    func(m *model) error { return m.closePlan("proven") },
	} {
		m := besideOpen(t, &answer)
		judged(t, m)
		yes(t, m, "study", sampleStudy)
		if err := writeState(m.workPath("read.study", true), []byte("corrected"), false); err != nil {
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
		if m.advised("study", true) || (said != "") != (name == "closed") || m.advised("study", false) != (name == "closed") || len(m.rounds("study", false)) != len(said)/len("advice") {
			t.Fatalf("%s: said %q, next %v, at hand %v", name, said, m.advised("study", true), m.advised("study", false))
		}
	}
}

// Stopped at any step of a close, the next start ends it: nothing of the closed
// plan is left, and what comes next is whole.
func TestACloseCutShortIsFinished(t *testing.T) {
	answer := fullPlanKind
	for step := range 5 {
		m := besideOpen(t, &answer)
		judged(t, m)
		yes(t, m, "study", sampleStudy)
		if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
			t.Fatal(got)
		}
		record := []byte("20261229T000000-x\n\nThe old plan")
		filed := filepath.Join(m.stateDir, "closed", "20261229T000000-x")
		errs := []error{os.MkdirAll(filed, 0o700), writeState(m.beginPath(closingFile), record, false)}
		if step > 0 {
			errs = append(errs, os.Remove(m.blueprintPath()), removeState(m.planPath()))
		}
		if step > 1 {
			errs = append(errs, m.clearBegin())
		}
		if step > 2 {
			errs = append(errs, os.Rename(m.beginPath(besideDir), m.beginPath(movingDir)))
		}
		if step > 3 { // one file is over already
			errs = append(errs, os.Rename(filepath.Join(m.beginPath(movingDir), "study.md"), m.beginPath("study.md")))
		}
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		m.restoreSessionPlan()
		if m.beginText(closingFile) != "" || fileReadable(m.beginPath(movingDir)) {
			t.Fatalf("step %d: the close is not finished", step)
		}
		if step == 0 { // it never closed
			if ownKept(t, m, "after a stop"); fileReadable(filed) || m.workText("study.md", true) == "" {
				t.Fatal("a plan still open is filed as closed, or lost what comes next")
			}
			continue
		}
		if m.beginText("study.md") != strings.TrimSpace(sampleStudy) || m.chosen() != fullPlanKind || m.beginText("design.md") != "" || m.beginText("study.before.md") != "# Its own study" || m.beginText("plan.before") != "The old plan" {
			t.Fatalf("step %d: study %q, chosen %q, design %q", step, firstLineOf(m.beginText("study.md")), m.chosen(), m.beginText("design.md"))
		}
	}
}

// Setting a card aside keeps what the owner approved before it; cancelling
// drops that too, and names it.
func TestWhatWasApprovedNextIsKeptOrNamed(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	judged(t, m)
	yes(t, m, "study", sampleStudy)
	if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
		t.Fatal(got)
	}
	waitsFor(t, m, "design", sampleDesign)
	card, _ := m.waitingBegin()
	if err := m.setCardAside(card); err != nil {
		t.Fatal(err)
	}
	if _, waits := m.waitingBegin(); waits || m.workText("study.md", true) == "" || m.beginStage() != "choose" {
		t.Fatalf("the approved study went with the design: waits %v, stage %q", waits, m.beginStage())
	}
	waitsFor(t, m, "study", sampleStudy+"\ncorrected")
	if m.runCommand("/plan skip"); m.workText("study.md", true) == "" || m.workText("study.draft.md", true) != "" {
		t.Fatal("setting a correction aside took the approved study")
	}
	if said := m.blocks[len(m.blocks)-1].body; !strings.Contains(said, "study you approved for what comes next") {
		t.Fatal(said)
	}
	if _, said := m.cancelStart(); !strings.Contains(said, "study you approved for what comes next") || m.workText("study.md", true) != "" {
		t.Fatalf("an approved study is thrown away unsaid: %s", said)
	}
	ownKept(t, m, "after all of it")
}

// An addition the owner approves for the open plan leaves another idea that is
// on its way, and a corrected design is taken while that idea waits.
func TestAnotherIdeaIsNotTheAddition(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	if err := errors.Join(os.Remove(m.beginPath("design.md")), writeState(m.workPath("judged.json", true), []byte(`{"study":true,"size":"large"}`), false), writeState(m.workPath("read.study", true), []byte("with the advisors"), false)); err != nil {
		t.Fatal(err)
	}
	if err := m.approveSpec([]byte(strings.Replace(fullPlan(twoTasks), "the second note", "a longer note", 1))); err != nil {
		t.Fatal(err)
	}
	if m.workText("judged.json", true) == "" || m.workText("read.study", true) == "" {
		t.Fatal("the other idea went with the addition")
	}
	if err := m.keepCause(m.readSpec().ID, faultCause{Task: "1", Where: "design", Line: "D1", Shown: "x", At: time.Now().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	if got, _ := beginTool(t, m, "propose_design")(map[string]string{"text": sampleDesign, "why": "D1: x"}); strings.Contains(got, "no plan is chosen yet") {
		t.Fatalf("the open plan's own design waits for the other idea: %s", got)
	}
}

// A fault named in the open plan is corrected in the open plan, also in the
// talk and with the next one chosen and designed. What comes next stays whole.
func TestTheOpenPlanIsCorrectedFirst(t *testing.T) {
	answer := fullPlanKind
	for _, where := range []string{"plan", "design"} {
		m := besideOpen(t, &answer)
		judged(t, m)
		yes(t, m, "study", sampleStudy)
		if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
			t.Fatal(got)
		}
		yes(t, m, "design", sampleDesign)
		if err := m.keepCause(m.readSpec().ID, faultCause{Task: "1", Where: where, Line: "K9", Shown: "x"}); err != nil {
			t.Fatal(err)
		}
		if where == "plan" {
			if err := m.keepDraft(strings.Replace(fullPlan(twoTasks), "the second note", "a longer note", 1)); err != nil {
				t.Fatal(err)
			}
			if card, waits := m.waitingPlan(); !waits || card.Next {
				t.Fatalf("the open plan's correction waits as the next plan: %v %v", waits, card.Next)
			}
		} else {
			waitsFor(t, m, "design", strings.Replace(sampleDesign, "very large", "in huge letters", 1))
			card, _ := m.waitingBegin()
			if card.Next {
				t.Fatal("the open plan's corrected design waits as the next one's")
			}
			m.specCard, m.draftReady = &card, true
			if m.approveBegin(); !strings.Contains(m.beginText("design.md"), "in huge letters") {
				t.Fatalf("the open plan's design is not corrected: %s", m.beginText("design.md"))
			}
		}
		if m.workText("design.md", true) != strings.TrimSpace(sampleDesign) || m.workText("study.md", true) == "" {
			t.Fatalf("%s: the correction took the next work's own", where)
		}
	}
}

// A design a later study put aside is the same work's. It never takes the
// place of the closed work's design, and a change to it starts from its text.
func TestAReplacedDesignIsNotTheWorkBefore(t *testing.T) {
	answer := fullPlanKind
	m := besideOpen(t, &answer)
	judged(t, m)
	yes(t, m, "study", sampleStudy)
	if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
		t.Fatal(got)
	}
	yes(t, m, "design", sampleDesign)
	yes(t, m, "study", sampleStudy+"\nmore")
	if got, bad := beginTool(t, m, "choose_plan")(chooseFull); bad {
		t.Fatal(got)
	}
	if m.lastPiece("design", "") != strings.TrimSpace(sampleDesign) {
		t.Fatal("a change to the replaced design has nothing to start from")
	}
	// The question which plan never says a closed plan is open.
	data, _ := json.Marshal(chooseQuestion{Question: "Found.", Options: []string{planLabel(fullPlanKind)}})
	if err := errors.Join(removeState(m.workPath(chosenFile, true)), writeState(m.workPath(chooseQuestionFile, true), data, false)); err != nil {
		t.Fatal(err)
	}
	if q := m.chooseQuestionWaiting(); q == nil || !strings.Contains(q.Question, "is open") {
		t.Fatalf("the owner is not told what the choice does to the open plan: %+v", q)
	}
	if err := m.closePlan("unlocked by the owner"); err != nil {
		t.Fatal(err)
	}
	if q := m.chooseQuestionWaiting(); q == nil || q.Question != "Found.\nWhich plan?" {
		t.Fatalf("no plan is open, and the owner is asked: %+v", q)
	}
	if !strings.Contains(m.beginText("design.before.md"), "Its own design") || m.beginText(replacedDesign) != strings.TrimSpace(sampleDesign) {
		t.Fatalf("the closed work's design is gone: %.60q", m.beginText("design.before.md"))
	}
	if err := writeState(m.beginPath(chosenFile), []byte(fullPlanKind), false); err != nil {
		t.Fatal(err)
	}
	if note := m.beginNote(); !strings.Contains(note, "The design approved before the study") || strings.Contains(note, "design of the work before") {
		t.Fatalf("Main is told the work's own design is another's: %s", note)
	}
	yes(t, m, "design", sampleDesign)
	if m.beginText(replacedDesign) != "" {
		t.Fatal("a design that was replaced outlives the new one")
	}
}
