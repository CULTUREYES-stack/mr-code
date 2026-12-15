package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// Compact folds the whole conversation, one long work turn included, into a
// summary that follows the owner's words, and drops no message. A second
// Compact folds the first.
func TestCompact(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{{{TextDelta: "Kept the API decisions."}}, {{TextDelta: "Second summary."}}}}
	a := Agent{Provider: p, Model: "m"}
	messages := []provider.Message{
		{Role: "user", Content: "Use REST for the API."},
		{Role: "assistant", Content: "REST it is."},
		{Role: "user", Content: "Build it."},
		{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "1", Name: "read_file", Arguments: []byte(`{"path":"api.go"}`)}}},
		{Role: "tool", ToolCallID: "1", Content: "package api"},
		{Role: "assistant", Content: "Built."},
	}
	out, covered, err := a.Compact(context.Background(), messages, "keep the API decisions")
	if err != nil {
		t.Fatal(err)
	}
	if covered != 6 || len(out) != 7 || !out[6].Summary {
		t.Fatalf("covered %d, out %+v", covered, out)
	}
	if !strings.Contains(p.requests[0].Messages[0].Content, "keep the API decisions") || !strings.Contains(p.requests[0].Messages[1].Content, "Use REST") {
		t.Fatalf("summary request %+v", p.requests[0].Messages)
	}
	out = append(out, provider.Message{Role: "user", Content: "Now the docs."}, provider.Message{Role: "assistant", Content: "Docs done."})
	out, covered, err = a.Compact(context.Background(), out, "keep it short")
	if err != nil || covered != 2 {
		t.Fatalf("second compact covered %d: %v", covered, err)
	}
	if !strings.Contains(p.requests[1].Messages[1].Content, "[earlier summary]") {
		t.Fatalf("the first summary was not folded in: %s", p.requests[1].Messages[1].Content)
	}
	if _, _, err := a.Compact(context.Background(), messages[:1], ""); err == nil {
		t.Fatal("nothing to summarize was not said")
	}
}
