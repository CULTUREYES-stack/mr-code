package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// A server with many tools is reached through one search, in a real turn: its
// tools are not in the list, the search names them, and the call runs.
func TestABigServerIsReachedThroughOneSearch(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	m.streamQueue = make(chan tea.Msg, 1024)
	ran := 0
	var servers []agent.Tool
	for _, name := range []string{"mcp_shop_list_orders", "mcp_shop_refund"} {
		servers = append(servers, agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: name, Description: "Orders of the shop. " + strings.Repeat("Long words. ", 900), Parameters: json.RawMessage(`{"type":"object","properties":{}}`)},
			Run: func(context.Context, json.RawMessage) (agent.ToolResult, error) {
				ran++
				return agent.ToolResult{Content: "three orders"}, nil
			}})
	}
	m.connected = &atomic.Pointer[[]agent.Tool]{}
	m.connected.Store(&servers)
	sent := roleRequests(t, m, "", asks("find_server_tools", `{"query":"orders"}`), asks("call_server_tool", `{"name":"mcp_shop_list_orders","arguments":{}}`), provider.Event{TextDelta: "Three orders."})[m.modelName]
	if len(sent) < 3 || ran != 1 {
		t.Fatalf("%d requests, the tool ran %d times: %+v", len(sent), ran, sent[len(sent)-1].Messages[len(sent[0].Messages)-1:])
	}
	for _, spec := range sent[0].Tools {
		if strings.HasPrefix(spec.Name, "mcp_shop") {
			t.Fatalf("%s was sent whole", spec.Name)
		}
	}
	last := func(r provider.Request) string { return r.Messages[len(r.Messages)-1].Content }
	if !strings.Contains(last(sent[1]), "mcp_shop_list_orders") || !strings.Contains(last(sent[2]), "three orders") {
		t.Fatalf("the search said %.300q, the call %.300q", last(sent[1]), last(sent[2]))
	}
}
