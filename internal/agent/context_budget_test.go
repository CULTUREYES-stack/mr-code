package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// TestContextCeiling checks the promise Mr. Code makes to the provider: what it
// sends stays under ContextBytes, and it always carries the instruction the work
// is for. Sending only the system prompt asked the model to work on nothing.
func TestContextCeiling(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{{{TextDelta: "ok"}}}}
	a := &Agent{Provider: p, Tools: &ToolRegistry{tools: map[string]Tool{}}, ContextBytes: 96 << 10}
	history := []provider.Message{{Role: "user", Content: "work on this"}}
	for i := 0; i < 80; i++ { // tools=82 in the failing real run
		history = append(history,
			provider.Message{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "x", Name: "read_file", Arguments: []byte(`{}`)}}},
			provider.Message{Role: "tool", Content: strings.Repeat("y", 32<<10)},
		)
	}
	if _, err := a.RunTurn(context.Background(), history, ""); err != nil {
		t.Fatal(err)
	}
	request := p.requests[0].Messages
	var sent int
	hasTask := false
	for _, m := range request {
		sent += len(m.Content)
		for _, c := range m.ToolCalls {
			sent += len(c.Name) + len(c.Arguments)
		}
		if m.Role == "user" && m.Content != "" {
			hasTask = true
		}
	}

	if !hasTask {
		t.Fatalf("request carries no user instruction: the model was asked to work on nothing")
	}
	if sent > a.ContextBytes {
		t.Fatalf("sent %d bytes, ceiling is %d", sent, a.ContextBytes)
	}
}

// TestContextKeepsNewestTurn covers a turn cut below the ceiling: the newest
// exchange must survive even when older history is dropped.
func TestContextKeepsNewestTurn(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{{{TextDelta: "ok"}}}}
	a := &Agent{Provider: p, Tools: &ToolRegistry{tools: map[string]Tool{}}, ContextBytes: 4 << 10}
	history := []provider.Message{{Role: "user", Content: strings.Repeat("old ", 4000)}}
	history = append(history, provider.Message{Role: "assistant", Content: "old answer"})
	if _, err := a.RunTurn(context.Background(), history, "the newest instruction"); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, m := range p.requests[0].Messages {
		if strings.Contains(m.Content, "the newest instruction") {
			found = true
		}
	}
	if !found {
		t.Fatal("the newest instruction was dropped from the request")
	}
}
