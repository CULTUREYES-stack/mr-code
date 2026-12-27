package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// A model that goes in circles in its thinking is stopped early and asked
// again; one that wrote its step there is told so. Long honest thinking is
// left alone.
func TestAModelLostInItsThinkingIsAskedAgain(t *testing.T) {
	for name, c := range map[string]struct{ piece, want string }{
		"circles":     {"invoke call\nwrite the file now\n", "repeated itself"},
		"one line":    {"I will write it now. ", "repeated itself"},
		"wrong place": {`function_call:{"call": "write_file"}`, "inside your thinking"},
	} {
		times := 4000
		if name == "wrong place" {
			times = 1
		}
		var events []provider.Event
		for range times {
			events = append(events, provider.Event{ThinkingDelta: c.piece, ServedBy: "Somewhere"})
		}
		events = append(events, provider.Event{FinishReason: "stop"})
		p := &eventProvider{responses: [][]provider.Event{events, {{TextDelta: "Done."}, {FinishReason: "stop"}}}}
		var ends []ReplyEnd
		registry, _ := NewToolRegistry()
		a := Agent{Provider: p, Model: "m", Tools: registry, OnReply: func(r ReplyEnd) { ends = append(ends, r) }}
		turn, err := a.RunTurn(context.Background(), nil, "go")
		if err != nil || turn.AssistantText != "Done." || len(ends) != 2 || ends[0].ServedBy != "Somewhere" {
			t.Fatalf("%s: %v %q %+v", name, err, turn.AssistantText, ends)
		}
		if name != "wrong place" && ends[0].Thinking > 20000 {
			t.Errorf("%s: paid for %d bytes of it", name, ends[0].Thinking)
		}
		last := p.requests[1].Messages
		if note := last[len(last)-1].Content; !strings.Contains(note, c.want) {
			t.Errorf("%s: %q", name, note)
		}
	}
	var honest strings.Builder
	for i := range 400 {
		honest.WriteString("\tcase " + strings.Repeat("x", i%37) + ": return value, nil\n\t}\n")
	}
	p := &eventProvider{responses: [][]provider.Event{{{ThinkingDelta: honest.String()}, {TextDelta: "Done."}, {FinishReason: "stop"}}}}
	registry, _ := NewToolRegistry()
	turn, err := (&Agent{Provider: p, Model: "m", Tools: registry}).RunTurn(context.Background(), nil, "go")
	if err != nil || turn.AssistantText != "Done." || len(p.requests) != 1 || honest.Len() < repeatWindow {
		t.Errorf("ordinary thinking was called a loop: %v, %d requests", err, len(p.requests))
	}
}
