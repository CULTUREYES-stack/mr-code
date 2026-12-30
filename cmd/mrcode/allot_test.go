package main

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// approvedFor records the change an open plan was approved for.
func approvedFor(t *testing.T, m *model, change changeSize) {
	t.Helper()
	_, _, record, _ := m.openPlan()
	record.Change = &change
	data, err := json.Marshal(record)
	if err == nil {
		err = os.WriteFile(m.planPath(), data, 0600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func levelsOf(efforts []string, own string) *openai.Reasoning {
	return &openai.Reasoning{Listed: true, Efforts: efforts, Default: own}
}

// In a whole job, what is sent for Main, the Coder and an advisor follows the
// change; with the owner's level set it is exactly the owner's, every time.
func TestTheLevelSentFollowsTheChangeAndTheOwnerWins(t *testing.T) {
	defer openai.SetEffort("")
	small := changeSize{Size: smallChange, Changes: true}
	shared := changeSize{Size: largeChange, Changes: true, Uses: []string{"b.go"}}
	for name, tc := range map[string]struct {
		change changeSize
		owner  string
		weak   bool
		want   map[string]string
	}{
		"small":             {change: small, want: map[string]string{"main": "low", "coder": "low", "advisor": ""}},
		"shared":            {change: shared, want: map[string]string{"main": "high", "coder": "", "advisor": "high"}},
		"small, weak":       {change: small, weak: true, want: map[string]string{"main": "low", "coder": "", "advisor": ""}},
		"not judged":        {want: map[string]string{"main": "", "coder": "", "advisor": ""}},
		"small, owner":      {change: small, owner: "high", want: map[string]string{"main": "high", "coder": "high", "advisor": "high"}},
		"shared, own level": {change: shared, owner: "own", want: map[string]string{"main": "", "coder": "", "advisor": ""}},
		"shared, low":       {change: shared, owner: "low", want: map[string]string{"main": "low", "coder": "low", "advisor": "low"}},
		"shared, at medium": {change: shared, owner: "medium", want: map[string]string{"main": "medium", "coder": "medium", "advisor": "medium"}},
	} {
		m, _ := workerModel(t, workerBlueprint)
		approvedFor(t, m, tc.change)
		m.seen = ownRecords(t)
		m.modelName, m.coderModel, m.judgeModels = "main", "coder", []string{"advisor"}
		m.modelCatalog = []openai.Model{
			{ID: "main", Reasoning: levelsOf([]string{"low", "medium", "high"}, "medium")},
			{ID: "coder", Reasoning: levelsOf([]string{"low", "high", "max"}, "max")},
			{ID: "advisor", Reasoning: levelsOf([]string{"low", "high"}, "low")},
		}
		if tc.weak {
			m.seen.change("Coder", m.baseURL, "coder", func(r *modelRecord) { r.Answers, r.Steps, r.Handoffs = 9, "xxxxx", "xx" })
		}
		openai.SetEffort(tc.owner)
		var mu sync.Mutex
		sent, mains := map[string][]string{}, 0
		url := localModel(t, func(_ int, body string) []frame {
			var asked struct {
				Model  string `json:"model"`
				Effort string `json:"reasoning_effort"`
			}
			_ = json.Unmarshal([]byte(body), &asked)
			mu.Lock()
			defer mu.Unlock()
			sent[asked.Model] = append(sent[asked.Model], asked.Effort)
			if asked.Model != "main" {
				return saysText("NEEDS_MAIN: I cannot open the file.")
			}
			mains++
			call := func(name, args string) []frame {
				return []frame{delta(frame{"tool_calls": []any{frame{"index": 0, "id": name, "function": frame{"name": name, "arguments": args}}}}, "tool_calls")}
			}
			switch mains {
			case 1:
				return call("consult_specialist", `{"role":"advisors","question":"What will go wrong?"}`)
			case 2:
				return call("delegate_task", `{"task_id":"1","model_id":"","instructions":"Go on."}`)
			}
			return saysText("NEEDS_OWNER: which file?")
		})
		client, err := openai.New(openai.Config{BaseURL: url, Model: "main"})
		if err != nil {
			t.Fatal(err)
		}
		registry, err := agent.NewToolRegistry(m.project.Tools()...)
		if err != nil {
			t.Fatal(err)
		}
		m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
		work := agent.Agent{Model: "main", Tools: registry, Provider: client}
		m.drivePlan(&work, m.readSpec())
		if _, err := m.runOrchestra(context.Background(), &work, nil, "finish", nil); err != nil {
			t.Fatal(name, err)
		}
		for _, id := range slices.Sorted(maps.Keys(tc.want)) {
			if len(sent[id]) == 0 || slices.ContainsFunc(sent[id], func(level string) bool { return level != tc.want[id] }) {
				t.Errorf("%s: %s was asked for %q, want %q", name, id, sent[id], tc.want[id])
			}
		}
		// A summary or a name is asked for with the owner's level or none.
		stream, err := client.Stream(context.Background(), provider.Request{Model: "summary", Messages: []provider.Message{{Role: "user", Content: "go"}}})
		if err != nil {
			t.Fatal(err)
		}
		stream.Close()
		if got := sent["summary"]; len(got) != 1 || got[0] != strings.TrimPrefix(tc.owner, "own") {
			t.Errorf("%s: a summary was asked for %q", name, got)
		}
	}
}

// Before the plan, a change that needs study can only call for more thought,
// and a level the provider does not list is never asked for.
func TestAStudyIsNeverThoughtAboutLess(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	m.seen, m.modelName = ownRecords(t), "main"
	m.modelCatalog = []openai.Model{{ID: "main", Reasoning: levelsOf([]string{"low", "high"}, "low")}, {ID: "plain", Supports: []string{"tools"}}, {ID: "unsaid", Reasoning: levelsOf([]string{"low", "high", "max"}, "")}}
	level := m.effortOf("Main", "main", false)
	for size, want := range map[string]string{smallChange: "", newWork: "", largeChange: "high"} {
		if err := m.keepJudged(changeSize{Size: size}); err != nil {
			t.Fatal(err)
		}
		if got := level(); got != want {
			t.Errorf("%s: %q", size, got)
		}
		for _, id := range []string{"plain", "unsaid"} {
			if got := m.effortOf("Main", id, false)() + thinking(size, m.capabilityOf("Main", id)); got != "" {
				t.Errorf("%s: a model whose own level is not known was asked for %q", size, got)
			}
		}
	}
}

// A small change and one others rely on are recorded as worked on in their own
// ways, and the plan's record says how.
func TestTheAllotmentIsKeptWithThePlan(t *testing.T) {
	said := map[string]string{}
	for _, change := range []changeSize{{Size: smallChange, Changes: true}, {Size: largeChange, Lasting: true}} {
		m, _ := workerModel(t, workerBlueprint)
		m.seen, m.modelName, m.coderModel = ownRecords(t), "main", "coder"
		m.modelCatalog = []openai.Model{{ID: "main", Reasoning: levelsOf([]string{"low", "high"}, "medium")}}
		data, _ := json.Marshal(change)
		if err := m.closePlan("test"); err != nil {
			t.Fatal(err)
		}
		if err := writeState(m.beginPath("change.json"), data, false); err != nil {
			t.Fatal(err)
		}
		record, err := m.lockPlan([]byte(workerBlueprint), "")
		if err != nil || len(record.Allotted) != 2 || record.Change == nil || record.Change.Lasting != change.Lasting {
			t.Fatalf("%+v %v", record, err)
		}
		said[change.Size] = strings.Join(record.Allotted, "\n")
	}
	if !strings.Contains(said[smallChange], "main at low, the others at their own level, because the change is small") || !strings.Contains(said[smallChange], "up to 3 at once") {
		t.Error(said[smallChange])
	}
	if !strings.Contains(said[largeChange], "main at high, the others at their own level, because it cannot be undone") || !strings.Contains(said[largeChange], "one at a time, because this change cannot be undone") {
		t.Error(said[largeChange])
	}
}

// What cannot be undone, or is built by a model that struggles, is built one
// task at a time; the owner's own number stands.
func TestTasksAtOnceFollowTheChangeAndTheOwner(t *testing.T) {
	defer func(n int) { parallelTasks = n }(parallelTasks)
	ownSettings(t)
	weak := "the Coder"
	for _, tc := range []struct {
		set    int
		change changeSize
		who    string
		want   int
	}{
		{3, changeSize{Size: smallChange}, "", 3},
		{3, changeSize{Lasting: true}, "", 1},
		{3, changeSize{}, weak, 1},
		{5, changeSize{Lasting: true}, weak, 5},
		{0, changeSize{}, "", 1},
	} {
		parallelTasks = tc.set
		if got := tasksAtOnce(tc.change, tc.who); got.most != tc.want || (got.why != "") != (tc.want == 1 && tc.set > 1) {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
	// The standard number is the owner's too once they chose it.
	if err := setSetting("parallel_tasks", 3); err != nil {
		t.Fatal(err)
	}
	if got := tasksAtOnce(changeSize{Lasting: true}, weak); got.most != 3 {
		t.Errorf("the owner's own 3: %+v", got)
	}
	if err := saveSettings(); err != nil {
		t.Fatal(err)
	}
	if kept, _ := os.ReadFile(settingsPath()); !strings.Contains(string(kept), `"parallel_tasks": 3`) {
		t.Errorf("the choice is not kept: %s", kept)
	}
	delete(chosen, "parallel_tasks")
	m, _ := workerModel(t, "- [ ] **1** a\n      needs —\n      touches a.txt\n      scope: x\n      check: true\n- [ ] **2** b\n      needs —\n      touches b.txt\n      scope: x\n      check: true\n")
	plan := m.readSpec()
	board, err := m.evaluateSpec(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	lasting := tasksAtOnce(changeSize{Lasting: true}, "")
	if got := besideNow(plan, board, ownersAtOnce()); !slices.Equal(got, []string{"2"}) || besideNow(plan, board, lasting) != nil {
		t.Fatalf("%v", got)
	}
	if got := sideBySide(plan, board, []string{"1", "2"}, lasting); !strings.Contains(got, "cannot be undone") {
		t.Fatal(got)
	}
}

// When the open tasks would not fit the owner's limit, going by what the
// finished ones cost, the next step asks before it is sent, once; with nobody
// there, or no limit, nothing is held.
func TestWorkThatWouldPassTheLimitAsksFirst(t *testing.T) {
	defer func(a, b int) { spendLimitChat, spendLimitPlan = a, b }(spendLimitChat, spendLimitPlan)
	defer func(was func(string, provider.Usage)) { openai.OnUsage = was }(openai.OnUsage)
	for name, tc := range map[string]struct {
		limit    int
		headless bool
		spent    float64
		done     bool
		asks     bool
	}{
		"would pass it":  {limit: 5, spent: 3, done: true, asks: true},
		"fits":           {limit: 7, spent: 3, done: true},
		"no limit":       {spent: 3, done: true},
		"nothing done":   {limit: 5, spent: 3},
		"nobody to ask":  {limit: 5, spent: 3, done: true, headless: true},
		"cost not known": {limit: 5, done: true},
	} {
		m, _ := workerModel(t, workerBlueprint)
		m.headless, m.spend = tc.headless, newSpendMeter()
		s := m.readSpec()
		if tc.done {
			passTask(t, m, s.ID, "1")
		}
		m.spend.follow(filepath.Join(t.TempDir(), "c.json"), m.planSpendPath(s.ID))
		if tc.spent > 0 {
			openai.OnUsage("x", provider.Usage{Cost: &tc.spent})
		}
		spendLimitChat, spendLimitPlan = 0, tc.limit
		calls := 0
		registry, _ := agent.NewToolRegistry()
		run := func() agent.Turn {
			work := agent.Agent{Model: "x", Tools: registry, SpendOK: m.spendOK, Provider: orchestraScript(func(provider.Request) (provider.Stream, error) {
				calls++
				return &scriptStream{events: says("NEEDS_OWNER: which file?")}, nil
			})}
			m.drivePlan(&work, s)
			turn, err := work.RunTurn(context.Background(), nil, "go on")
			if err != nil {
				t.Fatal(name, err)
			}
			return turn
		}
		turn := run()
		if asked := strings.Contains(turn.AssistantText, "the 1 task left would cost about $3.00, going by the 1 done, and $2.00 of this plan's $5.00 limit is left"); asked != tc.asks || (calls == 0) != tc.asks {
			t.Fatalf("%s: calls %d, said %q", name, calls, turn.AssistantText)
		}
		if !tc.asks {
			continue
		}
		m.spendMenu()
		if m.menu == nil || !strings.HasPrefix(m.menu.items[0].label, "Go on within the $5 limit") || strings.Contains(m.menu.items[1].label, "$5 ") {
			t.Fatalf("%+v", m.menu)
		}
		if run(); calls != 1 {
			t.Fatalf("asked again for the same limit: %d calls", calls)
		}
		// At the limit itself nothing more is sent.
		more := 2.0
		openai.OnUsage("x", provider.Usage{Cost: &more})
		if turn = run(); calls != 1 || !strings.Contains(turn.AssistantText, "spend_limit_plan") {
			t.Fatalf("a call was sent at the limit: %d, %q", calls, turn.AssistantText)
		}
	}
}

// The same work asked for twice sends the same instructions and tools.
func TestAnUnchangedChangeKeepsTheInstructions(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	approvedFor(t, m, changeSize{Size: largeChange, Lasting: true})
	m.seen, m.modelName, m.coderModel = ownRecords(t), "main", "coder"
	var asked []string
	for range 2 {
		registry, _ := agent.NewToolRegistry(m.project.Tools()...)
		work := agent.Agent{Model: "main", Tools: registry, Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
			tools, _ := json.Marshal(r.Tools)
			asked = append(asked, r.Messages[0].Content+string(tools))
			return &scriptStream{events: says("NEEDS_OWNER: which file?")}, nil
		})}
		m.drivePlan(&work, m.readSpec())
		if _, err := m.runOrchestra(context.Background(), &work, nil, "go on", nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(asked) != 2 || asked[0] != asked[1] {
		at := 0
		for len(asked) == 2 && at < min(len(asked[0]), len(asked[1])) && asked[0][at] == asked[1][at] {
			at++
		}
		t.Fatalf("%d requests, apart at %q and %q", len(asked), asked[0][max(0, at-200):min(len(asked[0]), at+200)], asked[1][max(0, at-200):min(len(asked[1]), at+200)])
	}
}

// What the card says of the team is what Main is told, line for line. Alone,
// there is no Coder to speak of, and tasks go one after the other.
func TestTheCardSaysWhatMainIsTold(t *testing.T) {
	ownSettings(t)
	for _, coder := range []string{"coder", ""} {
		m, _ := workerModel(t, workerBlueprint)
		m.seen, m.modelName, m.coderModel = ownRecords(t), "main", coder
		m.modelCatalog = []openai.Model{{ID: "main", ContextLength: 9000}, {ID: "coder", ContextLength: 900}}
		m.seen.change("Coder", m.baseURL, "coder", func(r *modelRecord) { r.Answers, r.Steps = 9, "xxxxx" })
		card, told := strings.Join(m.allotted(changeSize{Size: newWork}), "\n"), m.teamMethod()
		if m.besideNowMost().most != 1 || !strings.Contains(card, "one at a time") {
			t.Errorf("coder %q: card %s", coder, card)
		}
		for _, way := range []string{"one small step at a time", "only the files and lines"} {
			if with := coder != ""; strings.Contains(card, way) != with || strings.Contains(told, way) != with {
				t.Errorf("coder %q, %q: card %s\ntold %s", coder, way, card, told)
			}
		}
		if coder == "" && strings.Contains(card+told, "Coder") {
			t.Errorf("alone, a Coder is spoken of: %s\n%s", card, told)
		}
	}
}

// The whole way with the real program: the plan it proposes, the owner's
// approval, and the level then sent, taken from the list the provider gives.
func TestAnUnwatchedRunFollowsTheApprovedChange(t *testing.T) {
	for _, tc := range []struct{ file, owner, want string }{{"a.txt", "", "low"}, {"a.txt", "medium", "medium"}, {"a.txt", "own", ""}, {"b.txt", "", ""}} {
		ownSettings(t)
		m, root := projectWithPlan(t, "")
		writeFiles(t, root, "a.txt")
		if tc.owner != "" {
			m.setEffort(tc.owner)
			openai.SetEffort("")
		}
		var mu sync.Mutex
		var work []string
		replies := localModel(t, func(_ int, body string) []frame {
			var asked struct {
				Effort string `json:"reasoning_effort"`
			}
			_ = json.Unmarshal([]byte(body), &asked)
			switch {
			case strings.Contains(body, "Current task 1"):
				mu.Lock()
				work = append(work, asked.Effort)
				mu.Unlock()
				return saysText("NEEDS_OWNER: which line?")
			case strings.Contains(body, "Build the plan now"):
				return callsTool("w", "start_work", frame{})
			case strings.Contains(body, "Plan saved with"):
				return saysText("It waits for you.")
			case !strings.Contains(body, "Project kind recorded"):
				return callsTool("k", "set_project_kind", frame{"kind": "data", "why": "one text file"})
			case !strings.Contains(body, "Chosen: Full plan"):
				return callsTool("w", "choose_plan", frame{"kind": "full", "found": "One file.", "why": "The whole way."})
			}
			return callsTool("p", "propose_plan", frame{"plan": fullPlan("- [ ] **1** Edit it\n  serves: R1\n  needs: —\n  touches: " + tc.file + "\n  scope: one file\n  check: git grep --no-index -q corrected " + tc.file + "\n"), "straight": "a small change", "unknown": "none", "can_undo": true, "undo": "take it back"})
		})
		target, err := url.Parse(replies)
		if err != nil {
			t.Fatal(err)
		}
		pass := httputil.NewSingleHostReverseProxy(target)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(`{"data":[{"id":"local","reasoning":{"supported_efforts":["low","medium","high"],"default_effort":"high"}}]}`))
				return
			}
			pass.ServeHTTP(w, r)
		}))
		defer server.Close()
		studied(t, root)
		out := runProgram(t, root, server.URL+target.Path, nil, "run", "--trusted", "change it")
		// The question which plan waits for the owner, who picks the full plan in the window.
		if out.code != 4 || m.chooseQuestionWaiting() == nil {
			t.Fatalf("the question which plan did not wait: %+v", out)
		}
		if err := writeState(m.beginPath(chosenFile), []byte(fullPlanKind), false); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(m.beginPath(chooseQuestionFile))
		out = runProgram(t, root, server.URL+target.Path, nil, "-c", "run", "--trusted", "continue")
		drafts, _ := filepath.Glob(filepath.Join(m.stateDir, "session-*.draft.md"))
		if out.code != 4 || len(drafts) != 1 {
			t.Fatalf("no plan was proposed: %+v", out)
		}
		plan, _ := os.ReadFile(drafts[0])
		m.sessionPath = strings.TrimSuffix(drafts[0], ".draft.md") // the chat it waits in
		m.messages = []provider.Message{{Role: "user", Content: "Make it."}, {Role: "assistant", Content: "Here is the plan."}}
		if err := m.approveSpec(plan); err != nil {
			t.Fatal(err)
		}
		out = runProgram(t, root, server.URL+target.Path, nil, "run", "--trusted", "Build the plan now")
		mu.Lock()
		if len(work) == 0 || slices.ContainsFunc(work, func(level string) bool { return level != tc.want }) {
			t.Errorf("%+v: the work was asked for %q: %+v", tc, work, out)
		}
		mu.Unlock()
	}
}

// Handing over several tasks at once is offered only when more than one may
// be built at once, and says how many.
func TestSeveralTasksAreOfferedOnlyWhenAllowed(t *testing.T) {
	ownSettings(t)
	defer func(was int) { parallelTasks = was }(parallelTasks)
	for _, most := range []int{0, 2, 3} {
		parallelTasks = most
		m, _ := workerModel(t, workerBlueprint)
		m.coderModel = "coder"
		tools, err := agent.NewToolRegistry(m.project.Tools()...)
		if err != nil {
			t.Fatal(err)
		}
		m.reviewTools = tools
		var offered string
		work := agent.Agent{Model: "main", Tools: tools, PlanID: m.readSpec().ID, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
			for _, tool := range request.Tools {
				if tool.Name == "delegate_tasks" {
					offered = tool.Description
				}
			}
			return &scriptStream{events: says("Done.")}, nil
		})}
		if _, err := m.runOrchestra(context.Background(), &work, nil, "go", nil); err != nil {
			t.Fatal(err)
		}
		if most < 2 && offered != "" || most > 1 && !strings.Contains(offered, strconv.Itoa(most)) {
			t.Errorf("%d at once: offered %q", most, offered)
		}
	}
}
