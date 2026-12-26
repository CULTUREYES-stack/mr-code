package main

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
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
			{ID: "advisor", Reasoning: levelsOf([]string{"low", "high"}, "")},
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
		if got := sent["summary"]; len(got) != 1 || got[0] != tc.owner {
			t.Errorf("%s: a summary was asked for %q", name, got)
		}
	}
}

// Before the plan, a change that needs study can only call for more thought,
// and a level the provider does not list is never asked for.
func TestAStudyIsNeverThoughtAboutLess(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	m.seen, m.modelName = ownRecords(t), "main"
	m.modelCatalog = []openai.Model{{ID: "main", Reasoning: levelsOf([]string{"low", "high"}, "low")}, {ID: "plain", Supports: []string{"tools"}}}
	level := m.effortOf("Main", "main", false)
	for size, want := range map[string]string{smallChange: "", newWork: "", largeChange: "high"} {
		if err := m.keepJudged(changeSize{Size: size}); err != nil {
			t.Fatal(err)
		}
		if got := level(); got != want {
			t.Errorf("%s: %q", size, got)
		}
		if got := m.effortOf("Main", "plain", false)(); got != "" {
			t.Errorf("%s: a model with no levels was asked for %q", size, got)
		}
	}
}

// A small change and one others rely on are recorded as worked on in their own
// ways, and the card, the phone and the plan's record say the same.
func TestTheAllotmentIsShownAndKeptWithThePlan(t *testing.T) {
	said := map[string]string{}
	for _, change := range []changeSize{{Size: smallChange, Changes: true}, {Size: largeChange, Lasting: true}} {
		m, _ := workerModel(t, workerBlueprint)
		m.seen, m.modelName = ownRecords(t), "main"
		m.modelCatalog = []openai.Model{{ID: "main", Reasoning: levelsOf([]string{"low", "high"}, "medium")}}
		data, _ := json.Marshal(change)
		if err := writeState(m.planChangePath(), data, false); err != nil {
			t.Fatal(err)
		}
		m.height = 90
		card := specCard{Size: change.Size, SizeFacts: "Facts.", blueprint: []byte(workerBlueprint)}
		view := strings.Join(m.specCardView(card, 160), "\n")
		m.specCard, m.draftReady = &card, true
		_, phone := m.remoteScreen()
		if err := m.closePlan("test"); err != nil {
			t.Fatal(err)
		}
		record, err := m.lockPlan([]byte(workerBlueprint))
		if err != nil || len(record.Allotted) != 2 || record.Change == nil || record.Change.Lasting != change.Lasting {
			t.Fatalf("%+v %v", record, err)
		}
		for _, line := range record.Allotted {
			if first, _, _ := strings.Cut(line, ","); !strings.Contains(view, first) || phone == nil || !strings.Contains(phone.Text, first) {
				t.Errorf("the card or the phone does not say %q:\n%s\n%+v", line, view, phone)
			}
		}
		said[change.Size] = strings.Join(record.Allotted, "\n")
	}
	if !strings.Contains(said[smallChange], "main at low, because the change is small") || !strings.Contains(said[smallChange], "up to 3 at once") {
		t.Error(said[smallChange])
	}
	if !strings.Contains(said[largeChange], "main at high, because it cannot be undone") || !strings.Contains(said[largeChange], "one at a time, because this change cannot be undone") {
		t.Error(said[largeChange])
	}
}

// What cannot be undone, or is built by a model that struggles, is built one
// task at a time; the owner's own number stands.
func TestTasksAtOnceFollowTheChangeAndTheOwner(t *testing.T) {
	defer func(n int) { parallelTasks = n }(parallelTasks)
	weak := capability{role: "Coder", seen: modelRecord{Steps: "xxxxx"}}
	for _, tc := range []struct {
		set    int
		change changeSize
		who    capability
		want   int
	}{
		{3, changeSize{Size: smallChange}, capability{}, 3},
		{3, changeSize{Lasting: true}, capability{}, 1},
		{3, changeSize{}, weak, 1},
		{5, changeSize{Lasting: true}, weak, 5},
		{0, changeSize{}, capability{}, 1},
	} {
		parallelTasks = tc.set
		if got := tasksAtOnce(tc.change, tc.who); got.most != tc.want || (got.why != "") != (tc.want == 1 && tc.set > 1) {
			t.Errorf("%+v: %+v", tc, got)
		}
	}
	parallelTasks = 3
	m, _ := workerModel(t, "- [ ] **1** a\n      needs —\n      touches a.txt\n      scope: x\n      check: true\n- [ ] **2** b\n      needs —\n      touches b.txt\n      scope: x\n      check: true\n")
	plan := m.readSpec()
	board, err := m.evaluateSpec(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	lasting := tasksAtOnce(changeSize{Lasting: true}, capability{})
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
	defer func() { openai.OnUsage = nil }()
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
				return &scriptStream{events: say("NEEDS_OWNER: which file?")}, nil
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
			return &scriptStream{events: say("NEEDS_OWNER: which file?")}, nil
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
