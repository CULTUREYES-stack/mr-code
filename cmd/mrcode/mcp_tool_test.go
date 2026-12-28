package main

import (
	"context"
	"encoding/json"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

// The model sets up servers itself, with the code the owner's /mcp runs: a
// new one from its page connects and its tools are his; a step that only
// gives a notice answers with it; one that is not there, another agent's,
// and the owner's no are refused. The note names every server he has.
func TestTheModelSetsUpServersItself(t *testing.T) {
	ownSettings(t)
	stubKeys(t)
	home, _ := os.UserHomeDir()
	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".cursor", "mcp.json"), []byte(`{"mcpServers":{"theirs":{"url":"https://example.com/mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	site := keyServer(t, "X-Api-Key", "abc123secret")
	m := installModel(t)
	m.streamQueue = make(chan tea.Msg, 4)
	yes := true
	asked := ""
	tool := m.serversToolOf(func(_ context.Context, action, _ string) (bool, error) {
		asked = action
		return yes, nil
	})
	// The screen loop: what the step sends is run as Update runs it.
	call := func(args string) agent.ToolResult {
		t.Helper()
		done := make(chan agent.ToolResult, 1)
		go func() {
			result, err := tool.Call(context.Background(), json.RawMessage(args))
			if err != nil {
				result = agent.ToolResult{Content: "error: " + err.Error(), IsError: true}
			}
			done <- result
		}()
		for {
			select {
			case result := <-done:
				return result
			case msg := <-m.streamQueue:
				cmd := m.runServerAsk(msg.(serverAsk))
				if cmd != nil {
					if result, ok := cmd().(mcpResult); ok {
						m.Update(result)
					}
				}
			}
		}
	}

	// A key written in the step is refused: it would stay in the conversation.
	written := `{"url":"` + site.URL + `","headers":{"X-Api-Key":"abc123secret"}}`
	if got := call(`{"action":"add","name":"keyed","from":` + string(must(json.Marshal(written))) + `}`); !got.IsError || !strings.Contains(got.Content, "${NAME}") || asked != "" {
		t.Fatalf("a written key: %+v", got)
	}
	t.Setenv("KEYED_KEY", "abc123secret")
	block := `{"url":"` + site.URL + `","headers":{"X-Api-Key":"${KEYED_KEY}"}}`
	added := call(`{"action":"add","name":"keyed","from":` + string(must(json.Marshal(block))) + `}`)
	if added.IsError || !strings.Contains(added.Content, "keyed is connected, with 1 tool") || asked != "MCP · keyed · add server" {
		t.Fatalf("add: %+v asked %q", added, asked)
	}
	if _, ok := sharedMCP()["keyed"]; !ok {
		t.Fatal("the server is not in his own list")
	}
	again := call(`{"action":"connect","name":"keyed"}`)
	if !strings.Contains(again.Content, "before reconnecting") {
		t.Fatalf("a notice-only step: %+v", again)
	}
	if missing := call(`{"action":"connect","name":"nothere"}`); !missing.IsError || !strings.Contains(missing.Content, "No server named") {
		t.Fatalf("missing: %+v", missing)
	}
	if theirs := call(`{"action":"connect","name":"theirs"}`); !theirs.IsError || !strings.Contains(theirs.Content, "Cursor") {
		t.Fatalf("another agent's server: %+v", theirs)
	}
	yes = false
	refused := call(`{"action":"add","from":"other https://example.com/other"}`)
	if !refused.IsError || !strings.Contains(refused.Content, "did not add") {
		t.Fatalf("the owner's no: %+v", refused)
	}
	if _, ok := sharedMCP()["other"]; ok {
		t.Fatal("a server the owner refused was saved")
	}
	list := call(`{"action":"list"}`)
	if !strings.Contains(list.Content, "keyed") || strings.Contains(list.Content, "theirs ·") {
		t.Fatalf("list: %s", list.Content)
	}
	note := m.serversNote(false, true)
	for _, want := range []string{"keyed: connected, 1 tool", "Known servers", "Other agents' servers: 1 server", "mcp_servers"} {
		if !strings.Contains(note, want) {
			t.Fatalf("the note lacks %q:\n%s", want, note)
		}
	}
	if strings.Contains(note, "abc123secret") || strings.Contains(list.Content, "abc123secret") {
		t.Fatal("a key reached the model")
	}
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

// The main conversation has mcp_servers in talk, planning, work and a
// helper; a discussion does not. A step taken in a real turn is answered by
// the screen loop.
func TestServersToolReachesTheMainTurns(t *testing.T) {
	for _, c := range []struct {
		name, action, model string
		offered             bool
	}{
		{"conversation", "", "main", true},
		{"planning", "plan", "main", true},
		{"work", "work", "main", true},
		{"discussion", "discuss", "main", false},
		{"helper", "helper", "other", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, p, _ := connectedModel(t, says("Done."))
			m.serversTool = m.serversToolOf(func(context.Context, string, string) (bool, error) { return true, nil })
			m.busy = true
			if c.action == "helper" {
				m.runTurn("look", "helper", "other")()
			} else {
				m.runTurn("look", c.action)()
			}
			if len(p.offered[c.model]) == 0 {
				t.Fatalf("%s was never asked", c.model)
			}
			if got := slices.Contains(p.offered[c.model][0], "mcp_servers"); got != c.offered {
				t.Errorf("mcp_servers offered: %v", got)
			}
		})
	}

	m, p, _ := connectedModel(t, use("mcp_servers", `{"action":"list","filter":"github"}`), says("Listed."))
	m.serversTool = m.serversToolOf(func(context.Context, string, string) (bool, error) { return true, nil })
	m.busy = true
	turn := m.runTurn("what servers do you have")
	done := make(chan tea.Msg, 1)
	go func() { done <- turn() }()
	for answered := false; ; {
		select {
		case msg := <-m.streamQueue:
			if ask, ok := msg.(serverAsk); ok {
				m.Update(ask)
				answered = true
			}
		case <-done:
			if !answered {
				t.Fatal("the step never reached the screen loop")
			}
			if len(p.offered["main"]) < 2 {
				t.Fatal("the model did not go on after the step")
			}
			return
		case <-time.After(30 * time.Second):
			t.Fatal("the step hung")
		}
	}
}

// A new chat is given the servers note once: its first save keeps it given.
func TestANewChatIsToldItsServersOnce(t *testing.T) {
	m := demoModel()
	m.stateDir, m.sessionPath = t.TempDir(), ""
	m.serversSaid, m.serversSaidIn = "notes: connected", ""
	if err := m.saveSession([]provider.Message{{Role: "user", Content: "hi"}}); err != nil {
		t.Fatal(err)
	}
	if m.sessionPath == "" || m.serversSaidIn != m.sessionPath {
		t.Fatalf("the note would be given again: %q %q", m.sessionPath, m.serversSaidIn)
	}
	m.mcpFailed = map[string]string{"notes": "gone"}
	if first, second := m.serversNote(false, true), m.serversNote(false, true); first == "" || second != "" {
		t.Fatalf("news is said once: %q then %q", first, second)
	}
}

// /context says what each part of every request takes: Mr. Code's tools, each
// connected server and each skill turned on.
func TestContextShowsWhatEachServerAndSkillTakes(t *testing.T) {
	m := demoModel()
	registry, _ := agent.NewToolRegistry(agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "read_file", Description: "Read a file"}})
	m.agent = &agent.Agent{Tools: registry}
	m.mcpClients = map[string]mcpConnection{"stitch": {tools: []agent.Tool{agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "mcp_stitch_make", Description: strings.Repeat("d", 400)}}}}}
	m.activeSkills = []string{"design-review\n" + strings.Repeat("s", 800)}
	m.handleContext()
	body := m.blocks[len(m.blocks)-1].body
	for _, want := range []string{"Mr. Code's own tools (1)", "MCP stitch (1 tool)", "Skill on: design-review", "tokens"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in:\n%s", want, body)
		}
	}
}
