package agent

import (
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/mohamedhajeri/mr-code/internal/provider"
)

type fakeProvider struct {
	requests []provider.Request
	streams  [][]provider.Event
}

func (f *fakeProvider) Stream(_ context.Context, req provider.Request) (provider.Stream, error) {
	f.requests = append(f.requests, req)
	return &fakeStream{events: f.streams[len(f.requests)-1]}, nil
}

type fakeStream struct {
	events []provider.Event
	i      int
}

func (s *fakeStream) Next(context.Context) (provider.Event, error) {
	if s.i >= len(s.events) {
		return provider.Event{}, io.EOF
	}
	e := s.events[s.i]
	s.i++
	return e, nil
}
func (*fakeStream) Close() error { return nil }

func TestRunTurnStreamsToolCallAndReturnsResultToModel(t *testing.T) {
	index := 0
	p := &fakeProvider{streams: [][]provider.Event{
		{
			{ToolCall: &provider.ToolCall{Index: &index, ID: "call-1", Name: "read_"}},
			{ToolCall: &provider.ToolCall{Index: &index, Name: "file", Arguments: json.RawMessage(`{"path":`)}},
			{ToolCall: &provider.ToolCall{Index: &index, Arguments: json.RawMessage(`"README.md"}`)}},
		},
		{{TextDelta: "Done"}},
	}}
	calls := 0
	tool := ToolFunc{ToolSpec: provider.ToolSpec{Name: "read_file", Description: "read", Parameters: map[string]any{"type": "object"}}, Run: func(_ context.Context, args json.RawMessage) (ToolResult, error) {
		calls++
		var got map[string]string
		if err := json.Unmarshal(args, &got); err != nil {
			return ToolResult{}, err
		}
		if got["path"] != "README.md" {
			t.Fatalf("args=%s", args)
		}
		return ToolResult{Content: "file contents"}, nil
	}}
	registry, err := NewToolRegistry(tool)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := (&Agent{Provider: p, Model: "mock", Tools: registry}).RunTurn(context.Background(), nil, "inspect readme")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || turn.ToolCalls != 1 || turn.AssistantText != "Done" {
		t.Fatalf("calls=%d turn=%+v", calls, turn)
	}
	if len(p.requests) != 2 {
		t.Fatalf("requests=%d", len(p.requests))
	}
	last := p.requests[1].Messages
	if len(last) < 3 || last[len(last)-1].Role != "tool" || last[len(last)-1].ToolCallID != "call-1" || last[len(last)-1].Content != "file contents" {
		t.Fatalf("tool result not returned: %+v", last)
	}
	if len(p.requests[0].Tools) != 1 || p.requests[0].Tools[0].Name != "read_file" {
		t.Fatal("tool schema not sent")
	}
}

func TestRunTurnRejectsInvalidToolArguments(t *testing.T) {
	index := 0
	p := &fakeProvider{streams: [][]provider.Event{{{ToolCall: &provider.ToolCall{Index: &index, ID: "c", Name: "x", Arguments: json.RawMessage(`{`)}}}}}
	registry, err := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "x"}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		t.Fatal("invalid tool call executed")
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
