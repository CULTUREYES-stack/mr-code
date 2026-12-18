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
	second := lastNote(p.requests[1])
	if !strings.Contains(second, "as text") || !strings.Contains(second, "real tool call") {
		t.Fatalf("the correction did not say how to send it: %q", second)
	}
	// The rejected reply stays, as plain text, so the model sees what it said.
	kept := false
	for _, message := range p.requests[1].Messages {
		kept = kept || message.Role == "assistant" && strings.Contains(message.Content, "!function_call") && len(message.ToolCalls) == 0
	}
	if !kept {
		t.Fatal("the rejected reply was dropped")
	}
}

func TestRecoveryChangesPastTwoCorrections(t *testing.T) {
	defer func(before int) { Limits.SameStepPause = before }(Limits.SameStepPause)
	Limits.SameStepPause = 20 // this test is about the corrections, not the pause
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
	work := Agent{Provider: p, Tools: registry, Drive: true,
		Progress: func(context.Context, []provider.Message) (string, bool, error) {
			return "Task 1: create a file", !wrote, nil
		}}
	if _, err := work.RunTurn(context.Background(), nil, "create a file"); err != nil || !wrote {
		t.Fatalf("work did not reach proof: %v", err)
	}
	for i := 2; i < len(p.requests); i++ {
		if lastNote(p.requests[i]) == lastNote(p.requests[i-1]) {
			t.Fatal("recovery repeated the same correction")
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
		!strings.Contains(lastNote(p.requests[2]), "Choose a different action") {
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

// lastNote is Mr. Code's latest message to the model in a request.
func lastNote(req provider.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Note {
			return req.Messages[i].Content
		}
	}
	return ""
}

// A reply that shows a file with a "name" in it, or talks about a function
// call, is an answer; a call written as text is still caught.
func TestAnAnswerShowingJSONIsNotACall(t *testing.T) {
	for _, answer := range []string{
		"Here is the package.json:\n```json\n{\"name\": \"shop\", \"version\": \"1.0.0\"}\n```",
		"{\"name\": \"shop\", \"private\": true}",
		"The API returns function_call: {\"name\": \"x\"} when it wants a tool.",
		"In the OpenAI format a call looks like this, which is why the client parses it before running anything; the server sends it in pieces, so the client joins them first, then reads the name and the arguments, and only then calls the tool:\n```json\n{\"name\": \"get_weather\", \"arguments\": {\"city\": \"Dubai\"}}\n```\nThat is all the client needs. The rest of the reply carries the text, and the client shows it as it arrives, piece by piece, while the call waits until it is whole.",
	} {
		if name, ok := writtenToolCall(answer); ok {
			t.Errorf("taken for the call %q: %s", name, answer)
		}
	}
	for _, call := range []string{
		`!function_call:{"call": "write_file", "arguments": {"path": "a.go"}}`,
		"function_call: {\"name\": \"read_file\"}",
		"```json\n{\"name\": \"read_file\", \"arguments\": {\"path\": \"a.go\"}}\n```",
		`{"name": "run_command", "arguments": {"command": "ls"}}`,
	} {
		if _, ok := writtenToolCall(call); !ok {
			t.Errorf("missed: %s", call)
		}
	}
}
