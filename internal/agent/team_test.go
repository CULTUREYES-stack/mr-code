package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// TestJudgeStopReachesTheWorker covers the difference between a comment and a
// judge: when a judge says stop, the worker is told why before it continues.
// The old code fired the judges into the dark, so the stop arrived after the
// worker had already moved on.
func TestJudgeStopReachesTheWorker(t *testing.T) {
	registry, err := NewToolRegistry(ToolFunc{
		ToolSpec: provider.ToolSpec{Name: "verify", Parameters: map[string]string{"type": "object"}},
		Run:      func(context.Context, json.RawMessage) (ToolResult, error) { return ToolResult{Content: "ok"}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	idx := 0
	worker := &Agent{Provider: &eventProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "a", Name: "verify", Arguments: []byte(`{}`)}}}},
		{{TextDelta: "done"}},
	}}, Tools: registry}

	// A judge reads the project with read-only tools; without them it cannot
	// verify anything, and the code now says so instead of failing silently.
	judge := &Agent{Tools: registry, Provider: &eventProvider{responses: [][]provider.Event{
		{{TextDelta: "stop: this deletes the receipts table"}},
	}}}
	var events []JudgeEvent
	team := &Team{Worker: worker, Judges: []*Agent{judge}, OnJudgeEvent: func(e JudgeEvent) { events = append(events, e) }}

	if _, err := RunTeam(context.Background(), team, nil, "go"); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Kind != "stop" {
		t.Fatalf("the stop never reached the owner: %+v", events)
	}
	if !strings.Contains(events[0].Text, "receipts") {
		t.Fatalf("the stop carried no reason: %q", events[0].Text)
	}
}
