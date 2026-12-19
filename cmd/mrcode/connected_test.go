package main

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	tea "github.com/charmbracelet/bubbletea"
)

// offeredProvider keeps the names of the tools each request offered, by model.
type offeredProvider struct {
	scriptProvider
	offered map[string][][]string
}

func (p *offeredProvider) Stream(ctx context.Context, req provider.Request) (provider.Stream, error) {
	var names []string
	for _, spec := range req.Tools {
		names = append(names, spec.Name)
	}
	p.offered[req.Model] = append(p.offered[req.Model], names)
	return p.scriptProvider.Stream(ctx, req)
}

func say(text string) []provider.Event { return []provider.Event{{TextDelta: text}} }

func use(name, args string) []provider.Event {
	return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: name, Name: name, Arguments: json.RawMessage(args)}}}}
}

// connectedModel is a project with an open plan and a real server that can be
// connected with the returned function.
func connectedModel(t *testing.T, replies ...[]provider.Event) (*model, *offeredProvider, func()) {
	ownSettings(t)
	t.Setenv("MR_CODE_TEST_STDIO", "1")
	m, _ := workerModel(t, workerBlueprint)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	m.mcpContext, m.mcpClients = ctx, map[string]mcpConnection{}
	m.streamQueue = make(chan tea.Msg, 512)
	m.shareConnected()
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
	m.modelName = "main"
	m.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "main"})
	p := &offeredProvider{scriptProvider{responses: replies}, map[string][][]string{}}
	m.agent = &agent.Agent{Provider: p, Model: "main", Tools: registry, Connected: m.connectedTools}
	return m, p, func() {
		executable, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		result := m.connectMCP("helper", mcpProfile{Command: []string{executable, "-test.run=^TestMCPStdioServer$"}})
		if result.err != nil {
			t.Fatal(result.err)
		}
		m.Update(result)
		t.Cleanup(func() { _ = result.connection.session.Close() })
	}
}

const connectedTool = "mcp_helper_lookup"

// A connected server's tools reach the model in conversation, while a plan is
// drafted, and in work with and without a Coder; what only reads goes without.
func TestAConnectedServerReachesEveryTurn(t *testing.T) {
	for _, c := range []struct {
		name, action, coder string
		replies             [][]provider.Event
		offered, withheld   []string
	}{
		{name: "conversation", replies: [][]provider.Event{say("Hello.")}, offered: []string{"main"}},
		{name: "planning", action: "plan", replies: [][]provider.Event{say("Which folder?")}, offered: []string{"main"}},
		{name: "work alone", action: "work", replies: [][]provider.Event{say("NEEDS_OWNER: which word?")}, offered: []string{"main"}},
		{name: "work with a Coder", action: "work", coder: "coder", replies: [][]provider.Event{
			use("delegate_task", `{"task_id":"1","model_id":"","instructions":"Look first."}`), say("NEEDS_MAIN: which word?"), say("NEEDS_OWNER: which word?"),
		}, offered: []string{"main", "coder"}},
		{name: "discussion", action: "discuss", replies: [][]provider.Event{say("It depends.")}, withheld: []string{"main"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, p, connect := connectedModel(t, c.replies...)
			m.coderModel = c.coder
			connect()
			m.busy = true
			m.runTurn("look it up", c.action)()
			for _, model := range append(c.offered, c.withheld...) {
				if len(p.offered[model]) == 0 {
					t.Fatalf("%s was never asked", model)
				}
				if got := slices.Contains(p.offered[model][0], connectedTool); got != slices.Contains(c.offered, model) {
					t.Errorf("%s offered %s: %v", model, connectedTool, got)
				}
			}
			if c.name == "conversation" && !slices.Contains(p.offered["main"][0], "look_at_app") {
				t.Error("conversation cannot look at the app")
			}
		})
	}
}

// A server connected while a turn runs is there for its next step, asks the
// owner before it is used, and is gone once switched off.
func TestAServerConnectedDuringATurnIsThereForTheNextStep(t *testing.T) {
	m, p, connect := connectedModel(t, use("read_file", `{"path":"a.txt"}`), use(connectedTool, `{}`), say("Done."))
	m.agent.OnToolResult = func(call provider.ToolCall, _ agent.ToolResult, _ error) {
		if call.Name == "read_file" {
			connect()
		}
	}
	var asked []string
	m.project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) {
		asked = append(asked, action)
		return true, nil
	}
	m.busy = true
	m.runTurn("read it, then look it up")()
	steps := p.offered["main"]
	if len(steps) != 3 || slices.Contains(steps[0], connectedTool) || !slices.Contains(steps[1], connectedTool) {
		t.Fatalf("offered at each step: %v", steps)
	}
	if !slices.Equal(asked, []string{"MCP · helper · lookup"}) {
		t.Fatalf("asked %v", asked)
	}
	for {
		done, ok := (<-m.streamQueue).(turnDoneMsg)
		if !ok {
			continue
		}
		if done.err != nil || !slices.ContainsFunc(done.turn.Messages, func(msg provider.Message) bool { return strings.Contains(msg.Content, "stdio connected") }) {
			t.Fatalf("the server's answer is missing: %v", done.err)
		}
		break
	}
	m.mcpToggle([]string{"disable", "helper", "lookup"}, false)
	if left := m.connectedTools(); len(left) != 0 {
		t.Fatalf("a tool switched off is still offered: %d", len(left))
	}
}
