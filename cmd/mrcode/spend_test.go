package main

import (
	"context"
	"encoding/json"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// Every call is counted at its own model's price, or at the cost the
// provider reports; chat and plan spend are kept per chat and per plan.
func TestSpendCountsEveryCall(t *testing.T) {
	dir := t.TempDir()
	s := newSpendMeter()
	defer func(was func(string, provider.Usage)) { openai.OnUsage = was }(openai.OnUsage)
	var catalog []openai.Model
	for _, p := range []struct{ id, in, out string }{{"main", "0.000001", "0.000002"}, {"coder", "0.000003", "0.000004"}} {
		var entry openai.Model
		entry.ID = p.id
		entry.Pricing.Prompt, entry.Pricing.Completion = json.Number(p.in), json.Number(p.out)
		catalog = append(catalog, entry)
	}
	s.setPrices(catalog)
	chat, plan := filepath.Join(dir, "chat.json"), filepath.Join(dir, "spend")
	s.follow(chat, plan)
	openai.OnUsage("main", provider.Usage{PromptTokens: 1_000_000, CompletionTokens: 1_000_000})
	openai.OnUsage("coder", provider.Usage{PromptTokens: 1_000_000})
	reported := 0.5
	openai.OnUsage("naming", provider.Usage{PromptTokens: 10, Cost: &reported})
	if s.chatSpent != 6.5 || s.planSpent != 6.5 || !s.estimated {
		t.Fatalf("chat %.2f plan %.2f est %t", s.chatSpent, s.planSpent, s.estimated)
	}
	s2 := newSpendMeter()
	s2.follow(chat, plan)
	if s2.chatSpent != 6.5 || s2.planSpent != 6.5 {
		t.Fatalf("not kept across runs: %.2f %.2f", s2.chatSpent, s2.planSpent)
	}
	if _, err := os.Stat(chatSpendPath(chat)); err != nil {
		t.Fatal(err)
	}
}

// A new chat has no file until its first save: what it spent before that
// stays with it, and /clear starts again at zero.
func TestSpendOfAChatsFirstTurn(t *testing.T) {
	s := newSpendMeter()
	defer func(was func(string, provider.Usage)) { openai.OnUsage = was }(openai.OnUsage)
	chat, cost := filepath.Join(t.TempDir(), "chat.json"), 0.75
	s.follow("", "")
	openai.OnUsage("x", provider.Usage{Cost: &cost})
	s.saved(chat)
	openai.OnUsage("x", provider.Usage{Cost: &cost})
	s.follow(chat, "")
	if s.chatSpent != 1.5 || readSpend(chatSpendPath(chat)) != 1.5 {
		t.Fatalf("chat %.2f, kept %.2f", s.chatSpent, readSpend(chatSpendPath(chat)))
	}
	again := newSpendMeter()
	again.saved(chat)
	again.follow(chat, "")
	openai.OnUsage("x", provider.Usage{Cost: &cost})
	if again.chatSpent != 2.25 || readSpend(chatSpendPath(chat)) != 2.25 {
		t.Fatalf("a chat opened again went on from %.2f", again.chatSpent)
	}
	if s.follow("", ""); s.chatSpent != 0 {
		t.Fatalf("a new chat starts at %.2f", s.chatSpent)
	}
}

// Over a limit the work pauses before the next model call, says why, and
// the limit list offers higher limits, no limit, or stop.
func TestSpendLimitPausesTheWork(t *testing.T) {
	defer func(a, b int) { spendLimitChat, spendLimitPlan = a, b }(spendLimitChat, spendLimitPlan)
	m := testModel()
	m.spend = newSpendMeter()
	defer func(was func(string, provider.Usage)) { openai.OnUsage = was }(openai.OnUsage)
	m.spend.follow(filepath.Join(t.TempDir(), "c.json"), "")
	spendLimitChat = 1
	cost := 1.25
	openai.OnUsage("x", provider.Usage{Cost: &cost})
	p := &scriptProvider{responses: [][]provider.Event{{{TextDelta: "never sent"}}}}
	registry, _ := agent.NewToolRegistry()
	work := agent.Agent{Provider: p, Tools: registry, SpendOK: m.spendOK}
	turn, err := work.RunTurn(context.Background(), nil, "go on")
	if err != nil || !turn.NeedsOwner || !strings.Contains(turn.AssistantText, "spend_limit_chat") || p.i != 0 {
		t.Fatalf("turn %+v err %v calls %d", turn, err, p.i)
	}
	if line, _ := m.spendLine(); line != "$1.25 / $1.00" {
		t.Fatalf("footer %q", line)
	}
	m.spendMenu()
	if m.menu == nil {
		t.Fatal("no limit list")
	}
	var labels []string
	for _, item := range m.menu.items {
		labels = append(labels, item.label)
	}
	got := strings.Join(labels, "|")
	if strings.Contains(got, "$1 limit") || !strings.Contains(got, "$2 limit") || !strings.Contains(got, "no limit") || !strings.Contains(got, "Stop here") {
		t.Fatalf("limit list %s", got)
	}
}

// Summaries and chat names are model calls too: at a limit none is sent, and
// a summary that uses up the rest stops the call after it.
func TestSpendGuardsAuxiliaryCalls(t *testing.T) {
	defer func(a, b int) { spendLimitChat, spendLimitPlan = a, b }(spendLimitChat, spendLimitPlan)
	defer func(was func(string, provider.Usage)) { openai.OnUsage = was }(openai.OnUsage)
	var calls atomic.Int32
	url := localModel(t, func(int, string) []frame {
		calls.Add(1)
		reply := delta(frame{"content": "Garden planner"}, "stop")
		reply["usage"] = frame{"prompt_tokens": 1, "completion_tokens": 1, "cost": 0.5}
		return []frame{reply}
	})
	client, err := openai.New(openai.Config{BaseURL: url, Model: "local"})
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("a long talk about the garden. ", 400)
	// start is a chat that has spent this much, with its plan's spend.
	start := func(chat, plan string) *model {
		t.Helper()
		m := testModel()
		m.client, m.stateDir, m.spend, m.sessionPlan = client, t.TempDir(), newSpendMeter(), "p1"
		m.sessionPath = filepath.Join(m.stateDir, "session-1.json")
		for path, spent := range map[string]string{chatSpendPath(m.sessionPath): chat, m.planSpendPath("p1"): plan} {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(spent), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		m.messages = []provider.Message{{Role: "user", Content: long}, {Role: "assistant", Content: long}}
		m.agent = &agent.Agent{Provider: client, Model: "local"}
		calls.Store(0)
		return &m
	}
	turn := func(m *model) agent.Turn {
		t.Helper()
		m.spend.follow(m.sessionPath, m.planSpendPath("p1"))
		registry, _ := agent.NewToolRegistry()
		work := agent.Agent{Provider: client, Model: "local", Tools: registry, SpendOK: m.spendOK, ContextBytes: 24 << 10}
		talk := append(append([]provider.Message{}, m.messages...), m.messages...)
		result, err := work.RunTurn(context.Background(), talk, "go on")
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	compact := func(m *model) compactMsg {
		t.Helper()
		return m.compact("")().(compactMsg)
	}
	named := func(m *model) string {
		for range 100 {
			if name, _ := readName(strings.TrimSuffix(m.sessionPath, ".json") + ".name"); name != "" {
				return name
			}
			time.Sleep(5 * time.Millisecond)
		}
		return ""
	}

	for which, spent := range map[string][2]string{"chat": {"1", "0"}, "plan": {"0", "1"}} {
		spendLimitChat, spendLimitPlan = 0, 0
		if which == "chat" {
			spendLimitChat = 1
		} else {
			spendLimitPlan = 1
		}
		if got := turn(start(spent[0], spent[1])); !got.NeedsOwner || !strings.Contains(got.AssistantText, "spend_limit_"+which) || calls.Load() != 0 {
			t.Errorf("%s limit: a long conversation sent %d calls: %s", which, calls.Load(), got.AssistantText)
		}
		m := start(spent[0], spent[1])
		msg := compact(m)
		if msg.err == nil || !strings.Contains(msg.err.Error(), "spend_limit_"+which) || calls.Load() != 0 {
			t.Errorf("%s limit: /compact sent %d calls: %v", which, calls.Load(), msg.err)
		}
		if m.Update(msg); m.spend.hit != "" || m.busy {
			t.Errorf("%s limit: /compact left a pause behind", which)
		}
		m = start(spent[0], spent[1])
		m.spend.follow(m.sessionPath, m.planSpendPath("p1"))
		m.maybeName()
		if name := named(m); name != "" || calls.Load() != 0 {
			t.Errorf("%s limit: naming sent %d calls: %q", which, calls.Load(), name)
		}
		m.nameFromPlan([]byte("# Water the beds\n"))
		if name := named(m); name != "Water the beds" || calls.Load() != 0 {
			t.Errorf("%s limit: a plan's name sent %d calls: %q", which, calls.Load(), name)
		}
	}

	// The summary spends what was left, once; the main call waits.
	spendLimitChat, spendLimitPlan = 1, 0
	m := start("0.75", "0")
	if got := turn(m); !got.NeedsOwner || calls.Load() != 1 || m.spend.chatSpent != 1.25 {
		t.Errorf("after the summary: %d calls, $%.2f, %+v", calls.Load(), m.spend.chatSpent, got.AssistantText)
	}

	spendLimitChat, spendLimitPlan = 100, 100
	if got := turn(start("1", "1")); got.NeedsOwner || calls.Load() != 2 {
		t.Errorf("with room: %d calls, %+v", calls.Load(), got.AssistantText)
	}
	if msg := compact(start("1", "1")); msg.err != nil || calls.Load() != 1 {
		t.Errorf("with room: /compact: %d calls, %v", calls.Load(), msg.err)
	}
	m = start("1", "1")
	m.maybeName()
	if name := named(m); name != "Garden planner" || calls.Load() != 1 {
		t.Errorf("with room: named %q in %d calls", name, calls.Load())
	}
}

// A name asked for in one chat is paid by that chat and its plan, also when
// the owner is in another chat by the time the answer comes.
func TestNamingIsPaidByItsOwnChat(t *testing.T) {
	defer func(was func(string, provider.Usage)) { openai.OnUsage = was }(openai.OnUsage)
	asked, answer := make(chan struct{}), make(chan struct{})
	url := localModel(t, func(int, string) []frame {
		close(asked)
		<-answer
		reply := delta(frame{"content": "Garden planner"}, "stop")
		reply["usage"] = frame{"prompt_tokens": 1, "completion_tokens": 1, "cost": 0.5}
		return []frame{reply}
	})
	client, err := openai.New(openai.Config{BaseURL: url, Model: "local"})
	if err != nil {
		t.Fatal(err)
	}
	m := testModel()
	m.client, m.stateDir, m.spend = client, t.TempDir(), newSpendMeter()
	first, second := filepath.Join(m.stateDir, "session-1.json"), filepath.Join(m.stateDir, "session-2.json")
	firstPlan, secondPlan := filepath.Join(m.stateDir, "plan-1"), filepath.Join(m.stateDir, "plan-2")
	m.sessionPath = first
	m.messages = []provider.Message{{Role: "user", Content: "a garden"}}
	m.spend.follow(first, firstPlan)
	m.maybeName()
	<-asked
	m.sessionPath = second
	m.spend.follow(second, secondPlan)
	close(answer)
	for range 400 {
		if name, _ := readName(filepath.Join(m.stateDir, "session-1.name")); name != "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	m.spend.mu.Lock()
	chat, plan := m.spend.chatSpent, m.spend.planSpent
	m.spend.mu.Unlock()
	if chat != 0 || plan != 0 || readSpend(chatSpendPath(second)) != 0 || readSpend(secondPlan) != 0 {
		t.Errorf("the other chat paid %.2f, its plan %.2f", chat, plan)
	}
	if readSpend(chatSpendPath(first)) != 0.5 || readSpend(firstPlan) != 0.5 {
		t.Errorf("its own chat paid %.2f, its plan %.2f", readSpend(chatSpendPath(first)), readSpend(firstPlan))
	}
}

// Nearing a limit the owner set is told once at 70% and once at 85%; the
// work goes on.
func TestSpendWarnsNearItsLimit(t *testing.T) {
	defer func(a, b, c int) { spendLimitChat, spendLimitPlan, spendNotice = a, b, c }(spendLimitChat, spendLimitPlan, spendNotice)
	spendLimitChat, spendNotice = 10, 0
	m := testModel()
	m.spend = newSpendMeter()
	defer func(was func(string, provider.Usage)) { openai.OnUsage = was }(openai.OnUsage)
	m.spend.follow(filepath.Join(t.TempDir(), "c.json"), "")
	pay := func(dollars float64) string {
		openai.OnUsage("x", provider.Usage{Cost: &dollars})
		return m.spend.notice()
	}
	if said := pay(6); said != "" {
		t.Fatalf("told at 60%%: %s", said)
	}
	if said := pay(1.2); !strings.Contains(said, "70%") || !strings.Contains(said, "pauses and asks you") {
		t.Fatalf("70%%: %q", said)
	}
	if said := pay(0.1); said != "" {
		t.Fatalf("told again: %s", said)
	}
	if said := pay(1.5); !strings.Contains(said, "85%") {
		t.Fatalf("85%%: %q", said)
	}
	if which, _, _ := m.spend.over(); which != "" {
		t.Fatal("a warning paused the work")
	}
}

// A revised plan goes on from what the job has cost, so its limit still holds;
// going back to an earlier plan never counts the same money twice.
func TestAPlansSpendGoesOnThroughARevision(t *testing.T) {
	m, _ := workerModel(t, "")
	first := spec.Parse("- [ ] **1** first\n  touches a.txt\n  scope: simple\n  check: git hash-object a.txt\n")
	second := spec.Parse("- [ ] **1** first\n  touches a.txt\n  scope: simpler\n  check: git hash-object a.txt\n")
	addSpend(m.planSpendPath(first.ID), 3)
	m.carryProof(first, second, nil)
	if got := readSpend(m.planSpendPath(second.ID)); got != 3 {
		t.Fatalf("the revised plan starts from %v", got)
	}
	addSpend(m.planSpendPath(second.ID), 1)
	m.carryProof(second, first, nil)
	if got := readSpend(m.planSpendPath(first.ID)); got != 4 {
		t.Fatalf("back on the first plan it counts %v", got)
	}
}

// Without a screen the limit alone decides, and the owner is told it may stop
// the work: once, and only when the rest does not fit.
func TestTheRestOfThePlanIsWeighedAgainstTheLimit(t *testing.T) {
	defer func(a, b int) { spendLimitChat, spendLimitPlan = a, b }(spendLimitChat, spendLimitPlan)
	spendLimitChat, spendLimitPlan = 0, 10
	m, _ := workerModel(t, workerBlueprint)
	m.headless, m.streamQueue = true, make(chan tea.Msg, 64)
	m.spend = newSpendMeter()
	defer func(was func(string, provider.Usage)) { openai.OnUsage = was }(openai.OnUsage)
	plan := m.readSpec()
	passTask(t, m, plan.ID, "1")
	board, err := m.evaluateSpec(context.Background(), plan)
	if err != nil || !board.Pending {
		t.Fatal(board, err)
	}
	weighed := func(spent float64) bool {
		m.spend.plan, m.spend.planSpent = plan.ID, spent
		m.weighRest(plan, board)
		_, err := os.Stat(filepath.Join(m.stateDir, "jobs", plan.ID, "weighed"))
		return err == nil
	}
	if weighed(4) {
		t.Fatal("told although the rest fits")
	}
	if !weighed(6) {
		t.Fatal("not told that the rest does not fit")
	}
	if m.spend.short != "" {
		t.Fatal("a run without a screen paused to ask")
	}
}

// What is not counted is said once, the footer shows the limit reached first,
// and a cost that comes after the owner moved on still adds up by model.
func TestTheMeterSaysWhatItCannotCount(t *testing.T) {
	defer func(chat, plan int) { spendLimitChat, spendLimitPlan = chat, plan }(spendLimitChat, spendLimitPlan)
	spendLimitChat, spendLimitPlan = 10, 100
	dir := t.TempDir()
	first, second, plan := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json"), filepath.Join(dir, "plan")
	if err := os.WriteFile(chatSpendPath(second), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	s := &spendMeter{}
	s.follow(first, plan)
	pay, cost := s.payer(), 8.0
	pay("m", provider.Usage{Cost: &cost})
	if line, _ := (&model{spend: s}).spendLine(); !strings.Contains(line, "10") || strings.Contains(line, "100") {
		t.Errorf("the nearer limit is not shown: %s", line)
	}
	pay("nameless", provider.Usage{PromptTokens: 5})
	pay("nameless", provider.Usage{PromptTokens: 5})
	s.follow(second, plan)
	pay("m", provider.Usage{Cost: &cost})
	if got := readModelSpend(first)["m"]; got != 16 {
		t.Errorf("the first chat's model cost is %v", got)
	}
	var said []string
	for line := s.notice(); line != ""; line = s.notice() {
		said = append(said, line)
	}
	all := strings.Join(said, "\n")
	if strings.Count(all, "nameless gives no price") != 1 || !strings.Contains(all, "could not be read (b.spend)") {
		t.Errorf("told: %s", all)
	}
}

// Helpers that work at once call their models together while the limit is far.
// Near it they take turns, so together they pass it by one call at most.
func TestHelpersAtOncePassALimitByOneCallAtMost(t *testing.T) {
	defer func(a, b int) { spendLimitChat, spendLimitPlan = a, b }(spendLimitChat, spendLimitPlan)
	defer func(was func(string, provider.Usage)) { openai.OnUsage = was }(openai.OnUsage)
	const each = 0.25
	run := func(limit int) (spent float64, together int) {
		m := testModel()
		m.spend = newSpendMeter()
		m.spend.follow(filepath.Join(t.TempDir(), "c.json"), "")
		spendLimitChat, spendLimitPlan = limit, 0
		cost := each
		openai.OnUsage("x", provider.Usage{Cost: &cost})
		openai.OnUsage("x", provider.Usage{Cost: &cost})
		var mu sync.Mutex
		now := 0
		registry, _ := agent.NewToolRegistry()
		var all sync.WaitGroup
		for range 6 {
			all.Add(1)
			go func() {
				defer all.Done()
				work := agent.Agent{Model: "x", Tools: registry, SpendOK: m.spendOK, SpendTurn: m.spend.turn, Provider: orchestraScript(func(provider.Request) (provider.Stream, error) {
					mu.Lock()
					now++
					together = max(together, now)
					mu.Unlock()
					time.Sleep(50 * time.Millisecond)
					mu.Lock()
					now--
					mu.Unlock()
					openai.OnUsage("x", provider.Usage{Cost: &cost})
					return &scriptStream{events: says("done")}, nil
				})}
				_, _ = work.RunTurn(context.Background(), nil, "go on")
			}()
		}
		all.Wait()
		return m.spend.chatSpent, together
	}
	if spent, _ := run(1); spent > 1+each {
		t.Errorf("a $1 limit was passed by more than one call: %v", spent)
	}
	if spent, together := run(100); together < 2 || spent != 8*each {
		t.Errorf("far from the limit: %d at once, %v spent", together, spent)
	}
	// One that is stopped while it waits does not hold the others.
	m := testModel()
	m.spend = newSpendMeter()
	spendLimitChat, m.spend.chatSpent, m.spend.dearest = 1, 0.9, 0.5
	first := m.spend.turn(context.Background())
	stopped, stop := context.WithCancel(context.Background())
	stop()
	m.spend.turn(stopped)()
	first()
	if m.spend.flying != 0 {
		t.Errorf("%d calls are still counted as under way", m.spend.flying)
	}
}

// What the provider remembers from the request before counts at its own price,
// and a long request at the price of its length.
func TestRereadTextCountsAtItsOwnPrice(t *testing.T) {
	price := func(in, out, cached string) openai.Price {
		return openai.Price{Prompt: json.Number(in), Completion: json.Number(out), Cached: json.Number(cached)}
	}
	entry := openai.Model{ID: "deepseek"}
	entry.Pricing.Price = price("3e-07", "1.2e-06", "6e-09")
	long := openai.Model{ID: "coder"}
	long.Pricing.Price = price("3e-07", "1.5e-06", "")
	long.Pricing.Above = []openai.PriceAbove{{Price: price("5e-07", "2.5e-06", ""), Over: 32000}, {Price: price("1.6e-06", "9.6e-06", ""), Over: 256000}}
	for name, c := range map[string]struct {
		model string
		use   provider.Usage
		want  float64
	}{
		"mostly reread":           {"deepseek", provider.Usage{PromptTokens: 1000000, CachedTokens: 900000, CompletionTokens: 1000}, 0.03 + 0.0054 + 0.0012},
		"no price for the reread": {"coder", provider.Usage{PromptTokens: 10000, CachedTokens: 9000}, 0.003},
		"a longer request":        {"coder", provider.Usage{PromptTokens: 100000}, 0.05},
		"the longest":             {"coder", provider.Usage{PromptTokens: 300000}, 0.48},
	} {
		s := &spendMeter{}
		s.setPrices([]openai.Model{entry, long})
		s.charge("", "", c.model, c.use)
		if math.Abs(s.chatSpent-c.want) > 1e-9 {
			t.Errorf("%s: %v, want %v", name, s.chatSpent, c.want)
		}
	}
}

// The makers and clouds come first, the services that pass requests on last.
func TestTheProvidersOrder(t *testing.T) {
	at := map[string]int{}
	for i, item := range pickerProviders {
		at[item.id] = i
	}
	for _, maker := range []string{"openai", "anthropic", "alibaba", "groq", "bedrock", "azure", "ollama"} {
		for _, passes := range []string{"together", "requesty", "openrouter"} {
			if at[maker] >= at[passes] {
				t.Errorf("%s stands below %s", maker, passes)
			}
		}
	}
	m := testModel()
	m.baseURL = "https://ws-abc.ap-southeast-1.maas.aliyuncs.com/compatible-mode/v1"
	if got := pickerProviders[m.activePickerProvider()].id; got != "alibaba" {
		t.Errorf("a workspace's own address is shown as %s", got)
	}
}

// A long request costs its own price also at another provider.
func TestABackupsLongRequestCostsItsOwnPrice(t *testing.T) {
	s := newSpendMeter()
	s.backupPrices([]backupModel{{Model: "z", In: "1", Out: "0", Above: []openai.PriceAbove{{Price: openai.Price{Prompt: "3", Completion: "0"}, Over: 100}}}})
	for tokens, cost := range map[int]float64{100: 100, 101: 303} {
		if got := s.backups["z"].of(provider.Usage{PromptTokens: tokens}); got != cost {
			t.Errorf("%d tokens cost %v, not %v", tokens, got, cost)
		}
	}
}
