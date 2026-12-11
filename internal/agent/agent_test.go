package agent

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

type eventProvider struct {
	responses [][]provider.Event
	requests  []provider.Request
}

func (f *eventProvider) Stream(_ context.Context, r provider.Request) (provider.Stream, error) {
	f.requests = append(f.requests, r)
	return &eventStream{events: f.responses[len(f.requests)-1]}, nil
}

type eventStream struct {
	events []provider.Event
	i      int
}

func (s *eventStream) Next(context.Context) (provider.Event, error) {
	if s.i >= len(s.events) {
		return provider.Event{}, io.EOF
	}
	e := s.events[s.i]
	s.i++
	return e, nil
}
func (*eventStream) Close() error { return nil }

func TestModelChoosesToolThenReceivesResult(t *testing.T) {
	idx := 0
	p := &eventProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "call-1", Name: "read_file", Arguments: json.RawMessage(`{"path":"README.md"}`)}}}},
		{{TextDelta: "I read it."}},
	}}
	calls := 0
	tool := ToolFunc{ToolSpec: provider.ToolSpec{Name: "read_file", Description: "read", Parameters: map[string]any{"type": "object"}}, Run: func(_ context.Context, args json.RawMessage) (ToolResult, error) {
		calls++
		if string(args) != `{"path":"README.md"}` {
			t.Fatalf("args=%s", args)
		}
		return ToolResult{Content: "README contents"}, nil
	}}
	registry, err := NewToolRegistry(tool)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := (&Agent{Provider: p, Model: "mock", Tools: registry}).RunTurn(context.Background(), nil, "read README")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || turn.ToolCalls != 1 || turn.AssistantText != "I read it." {
		t.Fatalf("calls=%d turn=%+v", calls, turn)
	}
	if len(p.requests) != 2 {
		t.Fatalf("provider calls=%d", len(p.requests))
	}
	messages := p.requests[1].Messages
	if len(messages) < 3 || messages[len(messages)-1].Role != "tool" || messages[len(messages)-1].ToolCallID != "call-1" || messages[len(messages)-1].Content != "README contents" {
		t.Fatalf("tool result not returned: %+v", messages)
	}
}

func TestSteeringSkipsRemainingToolsAndKeepsCompletedResult(t *testing.T) {
	steer := make(chan string, 1)
	p := &eventProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{
			{ID: "first", Name: "check", Arguments: json.RawMessage(`{}`)},
			{Index: new(int), ID: "second", Name: "check", Arguments: json.RawMessage(`{}`)},
		}}},
		{{TextDelta: "Following the new direction."}},
	}}
	*p.responses[0][0].ToolCalls[1].Index = 1
	var saved []provider.Message
	registry, err := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "check"}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		if len(saved) != 4 || !strings.Contains(saved[2].Content, "Outcome unknown") {
			t.Fatalf("tool started before its checkpoint: %+v", saved)
		}
		steer <- "Change direction"
		return ToolResult{Content: "check passed"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	a := Agent{Provider: p, Tools: registry, Steer: steer, Checkpoint: func(messages []provider.Message) error {
		saved = append([]provider.Message(nil), messages...)
		return nil
	}}
	turn, err := a.RunTurn(context.Background(), nil, "Do the work")
	if err != nil || turn.ToolCalls != 1 || len(p.requests) != 2 {
		t.Fatalf("unexpected result: %+v, %v", turn, err)
	}
	messages := p.requests[1].Messages
	if messages[2].Content != "check passed" || !strings.Contains(messages[3].Content, "Skipped") || messages[4].Content != "Change direction" {
		t.Fatalf("steered request missing context: %+v", messages)
	}
}

func TestStreamingToolCallFragmentsAreAssembled(t *testing.T) {
	idx := 0
	p := &eventProvider{responses: [][]provider.Event{
		{
			{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "call-2", Name: "read_"}}},
			{ToolCalls: []provider.ToolCall{{Index: &idx, Name: "file", Arguments: json.RawMessage(`{"path":`)}}},
			{ToolCalls: []provider.ToolCall{{Index: &idx, Arguments: json.RawMessage(`"README.md"}`)}}},
		},
		{{TextDelta: "done"}},
	}}
	calls := 0
	registry, err := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "read_file"}, Run: func(_ context.Context, args json.RawMessage) (ToolResult, error) {
		calls++
		if string(args) != `{"path":"README.md"}` {
			t.Fatalf("assembled args=%s", args)
		}
		return ToolResult{Content: "ok"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := (&Agent{Provider: p, Tools: registry}).RunTurn(context.Background(), nil, "read")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || turn.AssistantText != "done" {
		t.Fatalf("turn=%+v calls=%d", turn, calls)
	}
}

func TestMalformedArgumentsNeverExecute(t *testing.T) {
	idx := 0
	p := &eventProvider{responses: [][]provider.Event{{{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "bad", Name: "x", Arguments: json.RawMessage(`{`)}}}}}}
	registry, err := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "x"}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		t.Fatal("invalid tool executed")
		return ToolResult{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = (&Agent{Provider: p, Tools: registry}).RunTurn(context.Background(), nil, "go")
	if err == nil {
		t.Fatal("expected malformed arguments error")
	}
}

// TestDriverStopsOnUnprovenCompletion covers the rule the design sets: a turn
// that claims completion while a locked check is unproven does not close, and
// the model is not pushed to try again. Mr. Code shows the gap and stops; the
// owner decides what happens next.
func TestDriverCorrectsUnprovenCompletion(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{
		{{TextDelta: "Everything is finished."}},
		{{TextDelta: "Everything is finished."}},
		{{TextDelta: "Everything is finished."}},
	}}
	registry, err := NewToolRegistry(ToolFunc{
		ToolSpec: provider.ToolSpec{Name: "verify", Parameters: map[string]string{"type": "object"}},
		Run: func(context.Context, json.RawMessage) (ToolResult, error) {
			return ToolResult{Content: "check passed", Execution: &provider.Execution{Status: "passed"}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := Agent{
		Provider: p, Tools: registry, Drive: true, PlanID: "fixture-plan",
		Progress: func(context.Context, []provider.Message) (string, bool, error) {
			return "Locked goal: verify checkout", true, nil
		},
	}
	// The driver sends the model back with the gap (correct, don't refuse), then
	// stops after the bounded corrections so it cannot burn the owner's money.
	_, err = a.RunTurn(context.Background(), nil, "start")
	if err == nil || !strings.Contains(err.Error(), "still open") {
		t.Fatalf("an unproven completion was accepted: %v", err)
	}
	if len(p.requests) < 2 {
		t.Fatalf("the model was asked %d time(s); the driver must send it back with the gap", len(p.requests))
	}
}
