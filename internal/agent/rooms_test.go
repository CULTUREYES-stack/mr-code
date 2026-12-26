package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

func roomTool(name, about string, ran *[]string) Tool {
	return ToolFunc{ToolSpec: provider.ToolSpec{Name: name, Description: about, Parameters: json.RawMessage(`{"type":"object"}`)}, Run: func(_ context.Context, raw json.RawMessage) (ToolResult, error) {
		*ran = append(*ran, name+string(raw))
		return ToolResult{Content: name + " ran"}, nil
	}}
}

func sentNames(a *Agent) (names []string) {
	for _, spec := range a.toolsSent() {
		names = append(names, spec.Name)
	}
	return names
}

// A few server tools go in full. Many are found and called through two fixed
// tools, and the call is seen, asked about and run as the real one.
func TestManyServerToolsAreFoundAndCalled(t *testing.T) {
	was := Limits.ServerToolsKB
	defer func() { Limits.ServerToolsKB = was }()
	var ran, gated, shown []string
	own, _ := NewToolRegistry(roomTool("write_file", "own", &ran))
	servers := []Tool{roomTool("mcp_mail_send", "Send a letter", &ran), roomTool("mcp_maps_find", "Find a place", &ran)}
	a := &Agent{Tools: own, Connected: func() []Tool { return servers },
		BeforeTool: func(_ context.Context, call provider.ToolCall) error { gated = append(gated, call.Name); return nil },
		OnToolCall: func(call provider.ToolCall) { shown = append(shown, call.Name) }}
	if got := sentNames(a); !slices.Equal(got, []string{"mcp_mail_send", "mcp_maps_find", "write_file"}) {
		t.Fatal(got)
	}
	Limits.ServerToolsKB = 0
	fixed := []string{callServerTool, findServerTools, "write_file"}
	if got := sentNames(a); !slices.Equal(got, fixed) {
		t.Fatal(got)
	}
	found, err, _ := a.executeTool(t.Context(), provider.ToolCall{Name: findServerTools, Arguments: json.RawMessage(`{"query":"send letter"}`)})
	if err != nil || !strings.HasPrefix(found.Content, "mcp_mail_send: Send a letter\n  takes: ") || strings.Contains(found.Content, "maps") {
		t.Fatalf("%v %s", err, found.Content)
	}
	for _, args := range []string{`{"name":"mcp_mail_send","arguments":{"to":"x"}}`, `{"name":"mcp_mail_send","arguments":"{\"to\":\"x\"}"}`} {
		if result, err, _ := a.executeTool(t.Context(), provider.ToolCall{Name: callServerTool, Arguments: json.RawMessage(args)}); err != nil || result.Content != "mcp_mail_send ran" {
			t.Fatalf("%v %s", err, result.Content)
		}
	}
	if !slices.Equal(gated, []string{"mcp_mail_send", "mcp_mail_send"}) || shown[1] != "mcp_mail_send" || ran[0] != ran[1] || ran[0] != `mcp_mail_send{"to":"x"}` {
		t.Fatalf("gated %v, shown %v, ran %v", gated, shown, ran)
	}
	// It opens nothing but the servers' own tools.
	if _, err, _ := a.executeTool(t.Context(), provider.ToolCall{Name: callServerTool, Arguments: json.RawMessage(`{"name":"write_file","arguments":{}}`)}); err == nil || len(ran) != 2 {
		t.Fatal("a tool of his own ran through a server's door")
	}
	// Another server connecting does not change the list.
	servers = append(servers, roomTool("mcp_new_one", "New", &ran))
	if got := sentNames(a); !slices.Equal(got, fixed) {
		t.Fatal(got)
	}
}

// A closed tool is in the list and does nothing: nobody is asked, nothing runs.
func TestAClosedToolOnlySaysWhatOpensIt(t *testing.T) {
	var ran []string
	asked := false
	own, _ := NewToolRegistry(roomTool("read_file", "own", &ran))
	a := &Agent{Tools: own, BeforeTool: func(context.Context, provider.ToolCall) error { asked = true; return nil },
		Closed: map[string]ClosedTool{"write_file": {Spec: provider.ToolSpec{Name: "write_file"}, Why: "The Coder changes files"}, "read_file": {Why: "stale"}}}
	if got := sentNames(a); !slices.Equal(got, []string{"read_file", "write_file"}) {
		t.Fatal(got)
	}
	if _, err, _ := a.executeTool(t.Context(), provider.ToolCall{Name: "write_file"}); err == nil || err.Error() != "The Coder changes files" || asked {
		t.Fatalf("%v, asked %t", err, asked)
	}
	if result, err, _ := a.executeTool(t.Context(), provider.ToolCall{Name: "read_file"}); err != nil || result.Content != "read_file ran" {
		t.Fatalf("an open tool was held: %v", err)
	}
}
