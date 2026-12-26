package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

func TestARequestHoldsOnlyTheTaskAtHand(t *testing.T) {
	step := func(id string) []provider.Message {
		return []provider.Message{
			{Role: "assistant", Content: "looking " + id, ToolCalls: []provider.ToolCall{{ID: id, Name: "read_file", Arguments: json.RawMessage(`{}`)}}},
			{Role: "tool", ToolCallID: id, Content: "result " + id},
		}
	}
	note := func(part string) provider.Message {
		return provider.Message{Role: "user", Note: true, Part: part, Content: NotePrefix + "board " + part}
	}
	all := append([]provider.Message{{Role: "user", Content: "build it"}}, step("plan")...)
	all = append(all, provider.Message{Role: "assistant", Content: "Here is the plan."})
	if got := onlyThisPart(all); !reflect.DeepEqual(got, all) {
		t.Fatal("a chat without work was changed")
	}
	all = append(append(all, note("1")), step("one")...)
	all = append(all, provider.Message{Role: "user", Content: "keep it blue"})
	all = append(append(all, note("2")), step("two")...)
	saved, _ := json.Marshal(all)

	read := func(messages []provider.Message) string {
		var out []string
		calls := map[string]bool{}
		for _, m := range messages {
			for _, c := range m.ToolCalls {
				calls[c.ID] = true
			}
			if m.Role == "tool" && !calls[m.ToolCallID] {
				t.Fatalf("a result without its call: %+v", messages)
			}
			out = append(out, strings.TrimPrefix(m.Content, NotePrefix))
		}
		return strings.Join(out, " | ")
	}
	left := strings.TrimPrefix(otherParts, NotePrefix)
	if got, want := read(onlyThisPart(all)), "build it | "+left+" | Here is the plan. | keep it blue | board 2 | looking two | result two"; got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	// More steps of the same task only add to the end, so the cache holds.
	more := onlyThisPart(append(append([]provider.Message(nil), all...), step("more")...))
	if before := onlyThisPart(all); !reflect.DeepEqual(more[:len(before)], before) {
		t.Fatal("the start of the request changed inside one task")
	}
	// A task taken up again has its own steps back.
	if got := read(onlyThisPart(append(append([]provider.Message(nil), all...), note("1")))); !strings.Contains(got, "result one") || strings.Contains(got, "result two") {
		t.Fatal(got)
	}
	if now, _ := json.Marshal(all); string(now) != string(saved) {
		t.Fatal("the saved conversation changed")
	}
}

func TestAPlanThatDoesNotFitIsNeverSent(t *testing.T) {
	plan := strings.Repeat("a locked line\n", 1000)
	for name, a := range map[string]*Agent{
		"small model": {Instructions: "rules\n" + plan, ContextBytes: 16 << 10},
		"plan cut":    {Instructions: "rules\n" + plan[:9000], ContextBytes: 1 << 20},
	} {
		p := &eventProvider{responses: [][]provider.Event{{{TextDelta: "ok"}}}}
		a.Provider, a.Model, a.Lock, a.Tools = p, "small", plan, &ToolRegistry{tools: map[string]Tool{}}
		_, err := a.RunTurn(context.Background(), nil, "work")
		var room *LockRoom
		if !errors.As(err, &room) || len(p.requests) != 0 {
			t.Fatalf("%s: %v, %d requests", name, err, len(p.requests))
		}
	}
	// Room nobody declared: the provider's own no ends in the same question.
	p := &eventProvider{responses: [][]provider.Event{{{FinishReason: "context_limit"}}, {{FinishReason: "context_limit"}}, {{FinishReason: "context_limit"}}}}
	a := &Agent{Provider: p, Model: "undeclared-room", Lock: plan, Instructions: plan, Tools: &ToolRegistry{tools: map[string]Tool{}}}
	_, err := a.RunTurn(context.Background(), nil, "work")
	var room *LockRoom
	if !errors.As(err, &room) || !strings.Contains(err.Error(), "Which model with more room") {
		t.Fatalf("%v after %d requests", err, len(p.requests))
	}
	for _, r := range p.requests {
		if !strings.Contains(r.Messages[0].Content, plan) {
			t.Fatal("the plan was cut")
		}
	}
}
