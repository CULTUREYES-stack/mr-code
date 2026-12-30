package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/charmbracelet/x/ansi"
)

const serviceDesign = `# Default language
## The way through
A request comes in; the user's own choice, then the default, answers it.
## When something fails
- **F1** the file is missing: callers get en. test: start it without the file
## What may change
locale.json and nothing else.
## What must stay true
- **K1** whoever chose a language keeps it. test: a user with a choice asks again
## What was decided
- **D1** the default is read at each request, as api/users.py does. instead of: writing it to every account. wrong if: a caller keeps its own copy
## How you will see it running
Ask the service for a page.
## Live test as a user
Sign up, read the first page and the first mail.`

// carry adds lines of the approved design to a plan the way a model sends
// them: the name and the proof.
func carry(plan string, names ...string) string {
	for _, name := range names {
		plan = strings.Replace(plan, "\n\n## Design", "\n  - **"+name+"** proof: 1\n\n## Design", 1)
	}
	return plan
}

// A condition the owner accepted leaves a plan only in their sight: named with
// the reason, and shown as gone on the card. Without that it is refused, in
// the open plan's revision and in the draft in front of them alike.
func TestAConditionNeverLeavesInSilence(t *testing.T) {
	tasks := "- [ ] **1** Note a\n  touches: a.txt\n  scope: the first note\n  check: git hash-object a.txt\n"
	one := fullPlan(tasks)
	two := strings.Replace(one, "\n\n## Design", "\n  - **C2** WHEN it is read THEN it is plain text. because: you print it. proof: 1\n\n## Design", 1)
	left := strings.Replace(one, "\n## Tasks", "\n### Not in this plan\n- C2: you no longer print it.\n\n## Tasks", 1)
	for _, open := range []bool{true, false} {
		m, _ := workerModel(t, "")
		m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
		m.width, m.height = 110, 60
		m.setProjectKind("service", "owner", "")
		if err := writeState(m.beginPath("skipped"), []byte("the owner said so"), false); err != nil {
			t.Fatal(err)
		}
		if open {
			if err := m.approveSpec([]byte(two)); err != nil {
				t.Fatal(err)
			}
		} else if err := writeState(m.sessionPath+".draft.md", []byte(two), false); err != nil {
			t.Fatal(err)
		}
		if got := proposeFor(t, m, one, "Simpler."); !got.IsError || !strings.Contains(got.Content, "it drops C2 (WHEN it is read") {
			t.Fatalf("open %t: a condition was lost: %+v", open, got)
		}
		if err := m.approveSpec([]byte(one)); open && (err == nil || !strings.Contains(err.Error(), "it drops C2")) {
			t.Fatalf("a plan without it was locked: %v", err)
		}
		if !open {
			continue
		}
		if got := proposeFor(t, m, left, "You no longer print it."); got.IsError {
			t.Fatal(got.Content)
		}
		card, _ := m.waitingPlan()
		view := strings.Join(strings.Fields(strings.Join(m.specCardView(card, 160), " ")), " ")
		if !strings.Contains(view, "Gone: C2 WHEN it is read THEN it is plain text.") {
			t.Fatalf("the card does not show it go:\n%s", view)
		}
		m.specCard, m.draftReady, m.specReview = &card, true, true
		_, ask := m.remoteScreen()
		for _, want := range []string{"Gone: C2 WHEN it is read", "C1 WHEN the work ends", "because you asked for it", "proof: task 1"} {
			if ask == nil || !strings.Contains(ask.Text, want) {
				t.Fatalf("the phone lacks %q: %+v", want, ask)
			}
		}
		if err := m.approveSpec(card.blueprint); err != nil {
			t.Fatal(err)
		}
	}

	// Another idea in place of a draft nobody approved owes it nothing.
	m, _ := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.setProjectKind("service", "owner", "")
	for path, text := range map[string]string{m.beginPath("skipped"): "the owner said so", m.sessionPath + ".draft.md": two} {
		if err := writeState(path, []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}
	if got := proposeFor(t, m, strings.Replace(one, "# Test plan", "# Something else", 1), ""); got.IsError {
		t.Fatal(got.Content)
	}
}

// The lines a plan must carry are shown while it is written, not only when it
// is sent back.
func TestThePlansShapeNamesTheDesignsLines(t *testing.T) {
	m, _ := workerModel(t, "")
	if m.planShape() != planFormat {
		t.Fatal("a plan without a design got more to read")
	}
	if err := writeState(m.beginPath("design.md"), []byte(serviceDesign), false); err != nil {
		t.Fatal(err)
	}
	if names, _ := designLines("- **S1 — The day** opens first\n- **D2** one table"); !slices.Equal(names, []string{"S1", "D2"}) {
		t.Fatalf("a titled line is not read: %v", names)
	}
	names, _ := designLines(serviceDesign)
	for _, name := range names {
		if held := name[0] == 'K' || name[0] == 'F'; held != regexp.MustCompile(`\b`+name+`\b`).MatchString(strings.TrimPrefix(m.planShape(), planFormat)) {
			t.Fatalf("%s: %s", name, m.planShape())
		}
	}
}

// Writing in the approved words touches that one line, whatever follows it.
func TestTheApprovedWordsTakeNothingWithThem(t *testing.T) {
	m, _ := workerModel(t, "")
	if err := writeState(m.beginPath("design.md"), []byte(strings.Replace(serviceDesign, "keeps it. test:", "keeps the latest: theirs. test:", 1)), false); err != nil {
		t.Fatal(err)
	}
	const want = "  - **K1** whoever chose a language keeps the latest: theirs. because: the approved design. proof: 1 (a user with a choice asks again)"
	for _, next := range []string{"2. **C2** WHEN a THEN b", "R2. More", "Design:", "WHEN a THEN b", "## Design", "", "- **R2** More", "plain words"} {
		for _, sent := range []string{"- **K1** proof: 1", "- **K1**\n  proof: 1", "1. **K1** other words because: x\nproof: 1"} {
			if got := m.fromDesign(sent + "\n" + next); got != want+"\n"+next {
				t.Fatalf("%q then %q became %q", sent, next, got)
			}
		}
	}
}

// A plan from before conditions had numbers reads on the card as it did.
func TestAPlanFromBeforeReadsTheSame(t *testing.T) {
	m, _ := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	if err := writeState(m.sessionPath+".draft.md", []byte("# Old\n\n## Requirements\n- **R1** One\n  - WHEN a THEN b\n  - WHEN c THEN d\n\n## Design\n- d\n\n## Tasks\n- [ ] **1** x\n  serves: R1\n  touches: a.txt\n  scope: s\n  check: git --version\n"), false); err != nil {
		t.Fatal(err)
	}
	card, _ := m.waitingPlan()
	m.width, m.height = 100, 200
	view := ansi.Strip(strings.Join(m.specCardView(card, 100), "\n"))
	if !regexp.MustCompile(`· WHEN a THEN b\s*│?\n[│ ]*· WHEN c THEN d`).MatchString(view) {
		t.Fatalf("the card changed:\n%s", view)
	}
	if err := m.approveSpec(card.blueprint); err != nil {
		t.Fatal(err)
	}
}

// Nothing about screens is asked of a project without them, at any point on
// the way; one with both is held to both.
func TestADesignIsShapedByWhatIsMade(t *testing.T) {
	for _, kind := range projectKinds {
		m, _ := workerModel(t, "")
		m.setProjectKind(kind, "owner", "")
		if err := writeState(m.beginPath("study.md"), []byte(sampleStudy), false); err != nil {
			t.Fatal(err)
		}
		chose(t, m, fullPlanKind)
		rule := m.beginRule()
		if start := strings.Index(rule, "How new work starts"); start >= 0 {
			rule, _, _ = strings.Cut(rule[start:], "When none of this is needed")
		}
		screens := strings.Contains(rule, "S1") && strings.Contains(rule, "## Look") && strings.Contains(rule, "text size")
		talk := strings.Contains(strings.ToLower(rule), "screen") || strings.Contains(rule, "Colours")
		if screens != visualKind(kind) || talk != visualKind(kind) {
			t.Fatalf("%s: screens %t, talk of them %t\n%s", kind, screens, talk, rule)
		}
		for _, want := range []string{"## What must stay true", "## What was decided", "wrong if:", staysFor[kind]} {
			if !strings.Contains(rule, want) {
				t.Fatalf("%s: the design is not asked for %q", kind, want)
			}
		}
		design := beginParts["design"]
		if err := design.complete(serviceDesign, kind); (err == nil) == visualKind(kind) {
			t.Fatalf("%s: a design without screens: %v", kind, err)
		}
	}
	for name, cut := range map[string][2]string{
		"K1 does not say \"test:\"":     {" test: a user with a choice asks again", ""},
		"F1 does not say \"test:\"":     {" test: start it without the file", ""},
		"D1 does not say \"wrong if:\"": {" wrong if: a caller keeps its own copy", ""},
		"D1 does not say \"instead of:": {" instead of: writing it to every account.", ""},
		"\"What must stay true\" lists": {"- **K1** ", "- "},
	} {
		if err := beginParts["design"].complete(strings.Replace(serviceDesign, cut[0], cut[1], 1), "service"); err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("want %q, got %v", name, err)
		}
	}
}

// What must stay true and what may fail each need a task that tests them;
// saying one is left out is not enough.
func TestThePlanTestsWhatTheDesignPromised(t *testing.T) {
	m, _ := workerModel(t, "")
	m.setProjectKind("service", "owner", "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"study.md": sampleStudy, "design.md": serviceDesign} {
		if err := writeState(m.beginPath(name), []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}
	plan := func(scope, left string) string {
		text := fullPlan("- [ ] **1** Change it\n      needs: —\n      touches: locale.json\n      scope: " + scope + "\n      check: git hash-object locale.json\n      as a user: sign up and read the first page")
		return strings.Replace(text, "### Not in this plan\n", "### Not in this plan\n- "+left+"\n", 1)
	}
	send := func(text string) agent.ToolResult {
		return callTool(t, m.proposePlanTool(func(int) {}), map[string]any{"plan": text, "unknown": []string{}, "can_undo": true, "undo": "edit it back"})
	}
	if got := send(plan("Arabic by default; K1 and F1", "K1 and F1 wait")); !got.IsError || !strings.Contains(got.Content, "no condition for F1, K1") {
		t.Fatalf("a promise was dropped: %+v", got)
	}
	good := carry(plan("Arabic by default", "nothing"), "K1", "F1")
	if got := send(good); got.IsError {
		t.Fatal(got.Content)
	}
	card, _ := m.waitingPlan()
	for _, want := range []string{"**K1** whoever chose a language keeps it. because: the approved design. proof: 1 (a user with a choice asks again)", "**F1** the file is missing: callers get en. because"} {
		if !strings.Contains(string(card.blueprint), want) {
			t.Fatalf("the approved words are not in the plan: %q\n%s", want, card.blueprint)
		}
	}
	// Reworded by the model, they are the owner's again.
	if got := send(strings.Replace(good, "**K1** proof: 1", "**K1** most people keep it because: easier proof: 1", 1)); got.IsError {
		t.Fatal(got.Content)
	}
	if card, _ = m.waitingPlan(); strings.Contains(string(card.blueprint), "most people") {
		t.Fatal("the model's words replaced the owner's")
	}

	// Nothing accepted is missing at the lock, whatever road the text took.
	whole := string(card.blueprint)
	for want, broken := range map[string]string{
		"no condition for K1":                regexp.MustCompile(`(?m)^.*\*\*K1\*\*.*\n`).ReplaceAllString(whole, ""),
		"words a line":                       strings.Replace(whole, "keeps it.", "may keep it.", 1),
		"K9 is not in an approved":           strings.Replace(whole, "- **K1**", "- **K9** nobody approved this because: x proof: 1\n  - **K1**", 1),
		"of the approved design differently": strings.Replace(whole, "proof: 1 (a user", "(a user", 1),
	} {
		if broken == whole {
			t.Fatalf("%s: nothing was taken away", want)
		}
		if err := m.approveSpec([]byte(broken)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %q, got %v", want, err)
		}
		if _, _, _, open := m.openPlan(); open {
			t.Fatal("it was locked")
		}
	}
	// What is only its form was Main's to weigh: the owner's yes is taken.
	for form, broken := range map[string]string{
		"rests on D9":            strings.Replace(whole, "because: you asked for it", "because: D9", 1),
		"task 4, which K1 names": strings.Replace(whole, "proof: 1 (a user", "proof: 4 (a user", 1),
		"because:' and the fact": strings.Replace(whole, "because: you asked for it.", "", 1),
	} {
		if broken == whole {
			t.Fatalf("%s: nothing was taken away", form)
		}
		if fault := m.lockFault(broken, ""); fault != "" {
			t.Fatalf("the yes was refused for form: %q", fault)
		}
	}
	// On the card the owner is told, and Mr. Code mends it.
	card.blueprint = []byte(strings.Replace(whole, "keeps it.", "may keep it.", 1))
	m.specCard, m.draftReady = &card, true
	m.approvePlanCard(false)
	said := ""
	for _, b := range m.blocks {
		said += b.body
	}
	if _, _, _, open := m.openPlan(); open || !strings.Contains(said, "Not approved yet") {
		t.Fatalf("open=%v %s", open, said)
	}
	if err := m.approveSpec([]byte(whole)); err != nil {
		t.Fatal(err)
	}
}

// A decision the work shows wrong opens the design, not only another try: the
// work stops, the owner reads which decision fell and why, and the revised
// plan is held to the design that replaces it.
func TestAWrongDecisionOpensTheDesign(t *testing.T) {
	m, root := workerModel(t, fullPlan("- [ ] **1** Change it\n  touches: locale.json\n  scope: K1, F1\n  check: git hash-object locale.json\n"))
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.width, m.height = 110, 60
	m.project.ApproveCommand = approveAll
	m.setProjectKind("service", "owner", "")
	for name, text := range map[string]string{"study.before.md": sampleStudy, "design.md": serviceDesign} {
		if err := writeState(m.beginPath(name), []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}
	registry, err := agent.NewToolRegistry(m.workToolset()...)
	if err != nil {
		t.Fatal(err)
	}
	design := registry.Lookup("propose_design")
	if design == nil {
		t.Fatal("the work cannot send a corrected design")
	}
	redone := strings.Replace(serviceDesign, "**D1** the default is read at each request, as api/users.py does. instead of: writing it to every account. wrong if: a caller keeps its own copy", "**D1** the default is sent to every caller. instead of: reading it at each request. wrong if: a caller does not listen", 1)
	redone = strings.Replace(redone, "**F1** the file is missing: callers get en. test: start it without the file", "**F2** a caller is away: it hears later. test: stop one caller", 1)
	for _, tc := range []struct{ text, why, want string }{
		{redone, "", "say in \"why\""},
		{serviceDesign, "D1: jobs/mail.py keeps its own copy", "still says the same"},
		{redone, "D7: jobs/mail.py keeps its own copy", "has no D7"},
	} {
		if got := callTool(t, design, map[string]string{"text": tc.text, "why": tc.why}); !got.IsError || !strings.Contains(got.Content, tc.want) {
			t.Fatalf("want %q, got %+v", tc.want, got)
		}
	}
	args, _ := json.Marshal(map[string]string{"text": redone, "why": "D1: jobs/mail.py keeps its own copy, so it still sends en."})
	built := false
	p := &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "d", Name: "propose_design", Arguments: args}}}},
		{{ToolCalls: []provider.ToolCall{{ID: "w", Name: "write_file", Arguments: []byte(`{"path":"locale.json","content":"{}"}`)}}}},
		{{TextDelta: "NEEDS_OWNER: a decision fell."}},
	}}
	work := agent.Agent{Provider: p, Tools: registry}
	m.drivePlan(&work, m.readSpec())
	turn, runErr := work.RunTurn(context.Background(), nil, "go on")
	_, err = os.Stat(filepath.Join(root, "locale.json"))
	built = err == nil
	if built || !m.revisedPlanWaits() || runErr != nil && !errors.Is(runErr, errRevisedPlan) {
		t.Fatalf("the work went on under a design that fell: built %t, %v", built, runErr)
	}
	m.working = true
	next, _ := m.Update(turnDoneMsg{turn: turn, err: errRevisedPlan})
	after := next.(*model)
	if after.specCard == nil || after.specCard.Kind != "design" {
		t.Fatalf("the design's card did not open: %+v", after.specCard)
	}
	after.height = 0
	view := strings.Join(strings.Fields(strings.Join(after.specCardView(*after.specCard, 160), " ")), " ")
	_, ask := after.remoteScreen()
	for _, want := range []string{"What changed, and why", "jobs/mail.py keeps its own copy", "Gone: F1 the file is missing", "Changed: D1 was: the default is read", "New: F2 a caller is away"} {
		if !strings.Contains(view, want) || ask == nil || !strings.Contains(ask.Text, want) {
			t.Fatalf("a card lacks %q:\n%s", want, view)
		}
	}
	after.approveBegin()
	if _, waiting := after.waitingDraft(); waiting || !strings.Contains(after.beginText("design.md"), "sent to every caller") {
		t.Fatal("the corrected design was not taken")
	}

	// The plan made for the design before it builds nothing more.
	after.busy = false
	after.modelName = "main"
	after.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "main"})
	after.startWork("")
	after.busy = false
	if after.working || !strings.Contains(after.blocks[len(after.blocks)-1].body+after.blocks[max(0, len(after.blocks)-2)].body, "the plan is revised first") {
		t.Fatalf("/work went on under the old plan: %+v", after.blocks[len(after.blocks)-1])
	}
	started := false
	if got := callTool(t, after.startWorkTool(func() { started = true }, func() {}), map[string]string{}); !got.IsError || started {
		t.Fatalf("the model started the old plan: %+v", got)
	}
	p = &scriptProvider{responses: [][]provider.Event{{{ToolCalls: []provider.ToolCall{{ID: "w", Name: "write_file", Arguments: []byte(`{"path":"locale.json","content":"{}"}`)}}}}, {{TextDelta: "Done."}}}}
	again := agent.Agent{Provider: p, Tools: registry}
	after.drivePlan(&again, after.readSpec())
	if _, err := again.RunTurn(context.Background(), nil, "go on"); !errors.Is(err, errRevisedPlan) {
		t.Fatalf("the drive went on: %v", err)
	}
	// Main revises the plan himself: nobody is asked to say continue.
	after.working, after.busy = true, false
	if _, cmd := after.Update(turnDoneMsg{err: errRevisedPlan}); cmd == nil || !after.busy || after.working {
		t.Fatalf("the work stopped and waits to be told to go on: busy %t", after.busy)
	}
	after.busy = false
	if _, err := os.Stat(filepath.Join(root, "locale.json")); err == nil {
		t.Fatal("something was built")
	}
	revise := func(names ...string) agent.ToolResult {
		text := carry(fullPlan("- [ ] **1** Change it\n  touches: locale.json\n  scope: more\n  check: git hash-object locale.json\n  as a user: sign up\n"), names...)
		return callTool(t, after.proposePlanTool(func(int) {}), map[string]any{"plan": text, "why": "The design changed.", "unknown": []string{}, "can_undo": true, "undo": "edit it back"})
	}
	if got := revise("K1", "F1"); !got.IsError || !strings.Contains(got.Content, "no condition for F2") {
		t.Fatalf("the plan for the old design passed: %+v", got)
	}
	if got := revise("K1", "F2"); got.IsError {
		t.Fatal(got.Content)
	}
	// Cancelled, the open plan goes on with the design it was made for.
	draft, _ := os.ReadFile(after.sessionPath + ".draft.md")
	after.cancelStart()
	if after.planOutdated() || after.revisedPlanWaits() || after.beginText("design.md") != strings.TrimSpace(serviceDesign) {
		t.Fatalf("cancelling did not bring back the design of the open plan:\n%s", after.beginText("design.md"))
	}
	if err := errors.Join(after.keepDraft(string(draft)), writeState(after.beginPath("design.draft.md"), []byte(redone), false)); err != nil {
		t.Fatal(err)
	}
	begin, _ := after.waitingBegin()
	after.specCard, after.draftReady = &begin, true
	after.approveBegin()
	card, _ := after.waitingPlan()
	if err := after.approveSpec(card.blueprint); err != nil {
		t.Fatal(err)
	}
	if after.planOutdated() || after.revisedPlanWaits() {
		t.Fatal("the revised plan is held too")
	}
}

// A corrected study takes the design away from an open plan: the next design
// is still read against the one the plan was made for, and cancelling brings
// that one back. A plan made without a design goes on without one.
func TestTheDesignOfAnOpenPlanIsNeverLost(t *testing.T) {
	for _, first := range []string{serviceDesign, ""} {
		m, _ := workerModel(t, fullPlan("- [ ] **1** Change it\n  touches: locale.json\n  scope: K1, F1\n  check: git hash-object locale.json\n"))
		m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
		m.setProjectKind("service", "owner", "")
		put := func(name, text string) {
			t.Helper()
			if err := writeState(m.beginPath(name), []byte(text), false); err != nil {
				t.Fatal(err)
			}
		}
		if first != "" {
			put("study.md", sampleStudy)
			put("design.md", first)
		}
		approve := func() {
			t.Helper()
			card, waiting := m.waitingBegin()
			if !waiting {
				t.Fatal("no card waits")
			}
			if strings.Contains(card.Changes, "K9") || card.Kind == "design" && (first != "") != strings.Contains(card.Changes, "Gone: F1") {
				t.Fatalf("the card compares with the wrong design: %q", card.Changes)
			}
			m.specCard, m.draftReady = &card, true
			m.approveBegin()
		}
		put("study.draft.md", sampleStudy)
		approve()
		put("design.draft.md", strings.Replace(serviceDesign, "**F1**", "**F2**", 1))
		approve()
		if !m.planOutdated() {
			t.Fatal("the plan is not held")
		}
		m.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "test-model"})
		if m.startWork("also keep the old export"); !m.busy || m.working {
			t.Fatal("the owner's words did not go to Main")
		}
		m.busy = false
		m.cancelStart()
		if m.planOutdated() || m.beginText("design.md") != strings.TrimSpace(first) {
			t.Fatalf("the plan goes on with another design: %q", m.beginText("design.md"))
		}
	}
}
