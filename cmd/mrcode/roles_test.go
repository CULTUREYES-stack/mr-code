package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// roleRequests runs one real turn and returns what each model was sent.
func roleRequests(t *testing.T, m *model, act string, replies ...provider.Event) map[string][]provider.Request {
	t.Helper()
	m.project.ApproveCommand = approveAll
	// The tools as the program sets them up (startup.go).
	all := append(m.project.Tools(), conversationSearchTool(func() []provider.Message { return nil }, m.stateDir, func() string { return "" }, m.askOwner), importedChatTool(m.stateDir), m.skillTool())
	tools, err := agent.NewToolRegistry(all...)
	if err != nil {
		t.Fatal(err)
	}
	var read []agent.Tool
	for _, tool := range all {
		if readTools[tool.Spec().Name] {
			read = append(read, tool)
		}
	}
	if m.reviewTools, err = agent.NewToolRegistry(read...); err != nil {
		t.Fatal(err)
	}
	m.openTool = openProjectTool(t.TempDir(), m.root, nil, func(string, bool) {})
	m.serversTool = m.serversToolOf(nil)
	m.workTool = m.startWorkTool(func() {}, func() {})
	if m.client, err = openai.New(openai.Config{BaseURL: "http://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	sent, n := map[string][]provider.Request{}, 0
	handed := slices.ContainsFunc(replies, func(e provider.Event) bool {
		return len(e.ToolCalls) > 0 && e.ToolCalls[0].Name == "delegate_task"
	})
	m.agent = &agent.Agent{Model: m.modelName, Tools: tools, Connected: m.connectedTools, Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
		// A step put off by an answer that came in first is taken again.
		if r.Model == m.modelName {
			for i := len(r.Messages) - 1; i >= 0 && r.Messages[i].Role != "assistant"; i-- {
				if strings.HasPrefix(r.Messages[i].Content, "Not run: something new came in first") {
					mu.Lock()
					n--
					mu.Unlock()
					break
				}
			}
		}
		// The turn ends only once the Coder it handed the task to was asked.
		for range 2000 {
			mu.Lock()
			wait := handed && r.Model == m.modelName && n >= len(replies) && len(sent["coder"]) == 0
			mu.Unlock()
			if !wait {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		sent[r.Model] = append(sent[r.Model], r)
		reply := provider.Event{TextDelta: "NEEDS_MAIN: which word?"}
		if r.Model == "advisor" {
			reply = provider.Event{TextDelta: "Fine."}
		}
		if r.Model == m.modelName {
			reply = provider.Event{TextDelta: "NEEDS_OWNER: which word?"}
			if n < len(replies) {
				reply = replies[n]
			}
			n++
		}
		return &scriptStream{events: []provider.Event{reply, {FinishReason: "stop"}}}, nil
	})}
	m.busy = true
	m.runTurn("Please make the words right.", act)()
	return sent
}

// toolWord is a tool's name: with an underscore anywhere, a plain word only
// where it starts a line as a name.
var toolWord = regexp.MustCompile(`(?m)\b([a-z]+(?:_[a-z]+)+)\b|^- (browser|computer):`)

// Every role is told only of tools it has, and Main's fixed part and its list
// of tools are the same in talk and in work.
func TestEachRoleHearsOnlyWhatItHas(t *testing.T) {
	known := map[string]bool{}
	for _, name := range everyToolName(t) {
		known[name] = true
	}
	build := func(coder string) *model {
		m, _ := workerModel(t, workerBlueprint)
		m.streamQueue = make(chan tea.Msg, 1024)
		m.coderModel, m.judgeModels, m.modelCatalog = coder, []string{"advisor"}, []openai.Model{{ID: "advisor"}, {ID: "coder"}}
		return m
	}
	check := func(name string, sent map[string][]provider.Request) {
		if len(sent) == 0 {
			t.Fatalf("%s: nothing was sent", name)
		}
		for model, requests := range sent {
			for _, r := range requests {
				var has []string
				for _, spec := range r.Tools {
					has = append(has, spec.Name)
				}
				for _, message := range r.Messages {
					if message.Role != "system" && !message.Note {
						continue
					}
					for _, found := range toolWord.FindAllStringSubmatch(message.Content, -1) {
						word := found[1] + found[2]
						if known[word] && !slices.Contains(has, word) {
							t.Errorf("%s: %s is told of %s and does not have it", name, model, word)
						}
					}
				}
			}
		}
	}
	m := build("coder")
	talk := roleRequests(t, m, "")
	check("talk with an open plan", talk)
	work := roleRequests(t, m, "work", asks("consult_specialist", `{"role":"advisors","question":"Which word?"}`), asks("delegate_task", `{"task_id":"1","model_id":"","instructions":"Look first."}`))
	check("work", work)
	again := roleRequests(t, m, "")
	check("talk after work", again)
	main := m.modelName
	if len(work["coder"]) == 0 || len(work["advisor"]) == 0 {
		t.Fatalf("the Coder or the advisor was never asked: %d, %d", len(work["coder"]), len(work["advisor"]))
	}
	if a, b := talk[main][0].Messages[0].Content, work[main][0].Messages[0].Content; a != b {
		t.Errorf("Main's fixed part changed between talk and work:\n%s\n-----\n%s", a, b)
	}
	names := func(r provider.Request) (out []string) {
		for _, spec := range r.Tools {
			out = append(out, spec.Name)
		}
		return out
	}
	if a, b := names(work[main][0]), names(again[main][0]); !slices.Equal(a, b) {
		t.Errorf("Main's tools changed:\n%v\n%v", a, b)
	}
	check("work alone", roleRequests(t, build(""), "work"))
	check("discussion", roleRequests(t, build(""), "discuss"))
	// The last look asks only for tools Main has then, with a Coder or alone.
	for _, coder := range []string{"coder", ""} {
		m := build(coder)
		last := m.closing(t.Context(), m.readSpec())
		if last == "" {
			t.Fatal("the last look said nothing")
		}
		has := names(roleRequests(t, m, "work")[main][0])
		for _, word := range toolWord.FindAllString(last, -1) {
			if known[word] && !slices.Contains(has, word) {
				t.Errorf("the last look (Coder %q) names %s, which Main does not have", coder, word)
			}
		}
	}
	led := build("")
	led.guided = true
	check("guided", roleRequests(t, led, ""))
	home := build("")
	home.launch, home.blueprintLocked, home.sessionPlan = true, false, ""
	if err := os.Remove(filepath.Join(home.stateDir, "blueprint.md")); err != nil {
		t.Fatal(err)
	}
	check("no project open", roleRequests(t, home, ""))
	fresh := build("")
	if err := os.Remove(filepath.Join(fresh.stateDir, "blueprint.md")); err != nil {
		t.Fatal(err)
	}
	fresh.blueprintLocked, fresh.sessionPlan = false, ""
	check("study", roleRequests(t, fresh, ""))
	fresh.setProjectKind("app", "owner", "")
	for name, text := range map[string]string{"study.md": "# Study\nAn approved study."} {
		if err := os.WriteFile(filepath.Join(fresh.stateDir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check("design", roleRequests(t, fresh, ""))
}
