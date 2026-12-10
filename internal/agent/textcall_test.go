package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// TestToolCallWrittenAsTextIsRefused covers the worst failure seen in a real run:
// a model wrote `!function_call:{...}` as text, nothing ran, and the reply said
// the file had been created. The owner would believe a file existed that did not.
func TestToolCallWrittenAsTextIsRefused(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{
		{{TextDelta: `!function_call:{"call": "write_file", "arguments": {"path": "greet.go"}}`}},
	}}
	a := &Agent{Provider: p, Tools: &ToolRegistry{tools: map[string]Tool{}}}
	_, err := a.RunTurn(context.Background(), nil, "create a file")
	if err == nil {
		t.Fatal("a tool call written as text was accepted as an answer")
	}
	if !strings.Contains(err.Error(), "write_file") {
		t.Fatalf("the refusal does not name the tool: %v", err)
	}
	if !strings.Contains(err.Error(), "nothing ran") {
		t.Fatalf("the refusal does not say nothing ran: %v", err)
	}
	// It must not be asked again: that would be a nudge.
	if len(p.requests) != 1 {
		t.Fatalf("the model was asked %d times", len(p.requests))
	}
}

// TestPlainAnswerStillWorks covers the other side: an ordinary answer is not
// mistaken for a tool call.
func TestPlainAnswerStillWorks(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{{{TextDelta: `I read the file. It says hello.`}}}}
	a := &Agent{Provider: p, Tools: &ToolRegistry{tools: map[string]Tool{}}}
	turn, err := a.RunTurn(context.Background(), nil, "read it")
	if err != nil {
		t.Fatalf("a plain answer was refused: %v", err)
	}
	if !strings.Contains(turn.AssistantText, "hello") {
		t.Fatalf("the answer was lost: %q", turn.AssistantText)
	}
}

// TestWrittenToolCallShapes covers the shapes that appear in practice, because a
// check that only recognises one of them misses the others.
func TestWrittenToolCallShapes(t *testing.T) {
	for _, c := range []struct {
		text string
		name string
	}{
		{`!function_call:{"call": "write_file", "arguments": {}}`, "write_file"},
		{"```json\n" + `{"name": "run_command", "arguments": {"command": "ls"}}` + "\n```", "run_command"},
		{`{"name": "read_file", "arguments": {"path": "a"}}`, "read_file"},
	} {
		name, ok := writtenToolCall(c.text)
		if !ok || name != c.name {
			t.Fatalf("%q gave %q, %v; want %q", c.text, name, ok, c.name)
		}
	}
	if _, ok := writtenToolCall("just some words"); ok {
		t.Fatal("ordinary prose was read as a tool call")
	}
}
