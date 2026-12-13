package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// TestFaultIsCorrectedAndWorkGetsDone covers the driver's real job: when a model
// sends a tool call as text, Mr. Code says what arrived wrongly and the model
// sends it properly. Refusing would end the work; correcting gets it done.
func TestFaultIsCorrectedAndWorkGetsDone(t *testing.T) {
	idx := 0
	p := &eventProvider{responses: [][]provider.Event{
		// First: the fault. The call arrives as words.
		{{TextDelta: `!function_call:{"call": "write_file", "arguments": {"path": "a.go"}}`}},
		// Second: corrected. A real tool call this time.
		{{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "w", Name: "write_file", Arguments: []byte(`{"path":"a.go","content":"x"}`)}}}},
		{{TextDelta: "The file `a.go` has been created."}},
	}}
	registry, err := NewToolRegistry(ToolFunc{
		ToolSpec: provider.ToolSpec{Name: "write_file", Parameters: map[string]string{"type": "object"}},
		Run: func(context.Context, json.RawMessage) (ToolResult, error) {
			return ToolResult{Content: "Wrote a.go"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Provider: p, Tools: registry, Drive: true}
	turn, err := a.RunTurn(context.Background(), nil, "create a.go")
	if err != nil {
		t.Fatalf("the work did not get done after a correction: %v", err)
	}
	if turn.ToolCalls != 1 {
		t.Fatalf("the tool never ran: %+v", turn)
	}
	if len(p.requests) != 3 {
		t.Fatalf("the model was asked %d times; want the fault corrected and the work done", len(p.requests))
	}
	// The correction said what arrived and how to fix it.
	second := p.requests[1].Messages[0].Content
	if !strings.Contains(second, "as text") || !strings.Contains(second, "real tool call") {
		t.Fatalf("the correction did not say how to send it: %q", second)
	}
	for _, message := range p.requests[1].Messages {
		if message.Role == "assistant" && strings.Contains(message.Content, "!function_call") {
			t.Fatal("the rejected reply was replayed back as conversation history")
		}
	}
}

// TestAClaimIsCorrectedAndWorkGetsDone covers the same rule for a claim of work
// with no tool behind it.
func TestAClaimIsCorrectedAndWorkGetsDone(t *testing.T) {
	idx := 0
	p := &eventProvider{responses: [][]provider.Event{
		{{TextDelta: "The file `b.go` has been created."}},
		{{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "w", Name: "write_file", Arguments: []byte(`{"path":"b.go","content":"x"}`)}}}},
		{{TextDelta: "Wrote it with the tool."}},
	}}
	registry, err := NewToolRegistry(ToolFunc{
		ToolSpec: provider.ToolSpec{Name: "write_file", Parameters: map[string]string{"type": "object"}},
		Run: func(context.Context, json.RawMessage) (ToolResult, error) {
			return ToolResult{Content: "Wrote b.go"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Provider: p, Tools: registry, Drive: true}
	turn, err := a.RunTurn(context.Background(), nil, "create b.go")
	if err != nil {
		t.Fatalf("a claim was refused instead of corrected: %v", err)
	}
	if turn.ToolCalls != 1 {
		t.Fatalf("the tool never ran: %+v", turn)
	}
	if !strings.Contains(p.requests[1].Messages[0].Content, "no tool ran") {
		t.Fatalf("the correction did not name the fault:\n%s", p.requests[1].Messages[0].Content)
	}
}

func TestRecoveryChangesInstructionsPastTwoCorrections(t *testing.T) {
	var wrote bool
	registry, err := NewToolRegistry(ToolFunc{
		ToolSpec: provider.ToolSpec{Name: "write_file"},
		Run: func(context.Context, json.RawMessage) (ToolResult, error) {
			wrote = true
			return ToolResult{Content: "saved"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	fault := provider.Event{TextDelta: `!function_call:{"call":"write_file","arguments":{}}`}
	p := &eventProvider{responses: [][]provider.Event{
		{fault}, {fault}, {fault}, {fault},
		{{ToolCalls: []provider.ToolCall{{ID: "edit", Name: "write_file", Arguments: []byte("{}")}}}},
	}}
	work := Agent{Provider: p, Tools: registry, Drive: true, MaxToolRounds: 1,
		Progress: func(context.Context, []provider.Message) (string, bool, error) {
			return "Task 1: create a file", !wrote, nil
		}}
	if _, err := work.RunTurn(context.Background(), nil, "create a file"); err != nil || !wrote {
		t.Fatalf("work did not reach proof: %v", err)
	}
	for i := 2; i < len(p.requests); i++ {
		if p.requests[i].Messages[0].Content == p.requests[i-1].Messages[0].Content {
			t.Fatal("recovery repeated the same instructions")
		}
	}
}

func TestRepeatedActionFindsAnotherWayWithoutExecutingTwice(t *testing.T) {
	calls := 0
	registry, err := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "check"},
		Run: func(_ context.Context, args json.RawMessage) (ToolResult, error) {
			calls++
			return ToolResult{Content: string(args)}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	p := &eventProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "a", Name: "check", Arguments: []byte(`{"a":1,"b":2}`)}}}},
		{{ToolCalls: []provider.ToolCall{{ID: "b", Name: "check", Arguments: []byte(`{"b":2,"a":1}`)}}}},
		{{ToolCalls: []provider.ToolCall{{ID: "c", Name: "check", Arguments: []byte(`{"a":3}`)}}}},
	}}
	work := Agent{Provider: p, Tools: registry, Drive: true,
		Progress: func(context.Context, []provider.Message) (string, bool, error) {
			return "Open check", calls < 2, nil
		}}
	if _, err := work.RunTurn(context.Background(), nil, "finish"); err != nil || calls != 2 ||
		!strings.Contains(p.requests[2].Messages[0].Content, "Choose a different action") {
		t.Fatalf("did not recover from duplicate action: calls=%d err=%v", calls, err)
	}
}

// TestAPlainAnswerIsNotAFault covers the false positive that would break real
// work: an ordinary answer claims nothing and must pass.
func TestAPlainAnswerIsNotAFault(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{{{TextDelta: "The total is wrong because the discount is subtracted twice."}}}}
	a := &Agent{Provider: p, Tools: &ToolRegistry{tools: map[string]Tool{}}, Drive: true}
	if _, err := a.RunTurn(context.Background(), nil, "why is the total wrong?"); err != nil {
		t.Fatalf("an ordinary answer was treated as a fault: %v", err)
	}
	if len(p.requests) != 1 {
		t.Fatalf("an ordinary answer was sent back: %d requests", len(p.requests))
	}
}
