package agent

import (
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/mohamedhajeri/mr-code/internal/provider"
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
		{{ToolCall: &provider.ToolCall{Index: &idx, ID: "call-1", Name: "read_file", Arguments: json.RawMessage(`{"path":"README.md"}`)}}},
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

func TestStreamingToolCallFragmentsAreAssembled(t *testing.T) {
	idx := 0
	p := &eventProvider{responses: [][]provider.Event{
		{
			{ToolCall: &provider.ToolCall{Index: &idx, ID: "call-2", Name: "read_"}},
			{ToolCall: &provider.ToolCall{Index: &idx, Name: "file", Arguments: json.RawMessage(`{"path":`)}},
			{ToolCall: &provider.ToolCall{Index: &idx, Arguments: json.RawMessage(`"README.md"}`)}},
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
	p := &eventProvider{responses: [][]provider.Event{{{ToolCall: &provider.ToolCall{Index: &idx, ID: "bad", Name: "x", Arguments: json.RawMessage(`{`)}}}}}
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
