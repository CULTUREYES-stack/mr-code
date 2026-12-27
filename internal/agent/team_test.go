package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// Every advisor's outcome reaches Main, a failure included.
func TestEveryAdvisorOutcomeReachesMain(t *testing.T) {
	registry, _ := NewToolRegistry()
	says := &Agent{Model: "a", Tools: registry, Provider: &eventProvider{responses: [][]provider.Event{{{TextDelta: "this deletes the receipts table"}}}}}
	silent := &Agent{Model: "b", Tools: registry, Provider: failingProvider{}}
	team := &Team{Judges: []*Agent{says, silent}}
	reading := team.Consult(context.Background(), nil, "review")
	findings := reading.Said
	if reading.Read != 1 || len(reading.Unread) != 1 || !strings.HasPrefix(reading.Unread[0], "b (") {
		t.Errorf("one read it and one could not: %+v", reading)
	}
	if !strings.Contains(findings, "a: this deletes the receipts table") || !strings.Contains(findings, "b could not answer") {
		t.Fatalf("an outcome was lost: %q", findings)
	}
}

type failingProvider struct{}

func (failingProvider) Stream(context.Context, provider.Request) (provider.Stream, error) {
	return nil, errors.New("provider returned HTTP 401: bad key")
}

// A paused or empty turn, and an answer about files nobody opened, is not a
// reading, whatever text came with it.
func TestOnlyAReadingCountsAsOne(t *testing.T) {
	registry, _ := NewToolRegistry()
	say := func(text string) *Agent {
		return &Agent{Model: "a", Tools: registry, Provider: &eventProvider{responses: [][]provider.Event{{{TextDelta: text}}}}}
	}
	if got := (&Team{Judges: []*Agent{say("It looks right.")}}).Consult(context.Background(), nil, "q"); got.Read != 1 {
		t.Errorf("an answer: %+v", got)
	}
	if got := (&Team{MustOpen: true, Judges: []*Agent{say("It looks right.")}}).Consult(context.Background(), nil, "q"); got.Read != 0 || !strings.Contains(got.Unread[0], "without opening") {
		t.Errorf("an answer that opened nothing: %+v", got)
	}
	unknown := []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "x", Name: "nothing", Arguments: []byte(`{}`)}}}}
	stuck := &Agent{Model: "a", Tools: registry, Provider: &eventProvider{responses: [][]provider.Event{unknown, unknown, unknown, unknown, unknown, unknown}}}
	if got := (&Team{Judges: []*Agent{stuck}}).Consult(context.Background(), nil, "q"); got.Read != 0 || !strings.Contains(got.Said, "Paused") {
		t.Errorf("a paused turn: %+v", got)
	}
}

// An advisor that opened a file is a reading, each one's start and end is
// told, and what an answer lacks sends it back.
func TestAReadingThatOpenedAFile(t *testing.T) {
	registry, _ := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "read_file"}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		return ToolResult{Content: "the file", ReadFile: true}, nil
	}})
	open := []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "x", Name: "read_file", Arguments: []byte(`{}`)}}}}
	p := &eventProvider{responses: [][]provider.Event{open, {{TextDelta: "OK"}}, {{TextDelta: "It holds. POINTS: none"}}}}
	rounds, heard := 0, 0
	judge := &Agent{Model: "a", Tools: registry, Provider: p, OnHeard: func() { heard++ }, OnRoundComplete: func([]provider.Message) { rounds++ }, CheckResponse: func(reply string) error {
		if !strings.Contains(reply, "POINTS") {
			return errors.New("say your points")
		}
		return nil
	}}
	var kinds []string
	got := (&Team{MustOpen: true, Judges: []*Agent{judge}, OnJudgeEvent: func(e JudgeEvent) { kinds = append(kinds, e.Kind) }}).Consult(context.Background(), nil, "q")
	if got.Read != 1 || !strings.Contains(got.Said, "It holds.") || len(p.requests) != 3 {
		t.Fatalf("%+v after %d requests", got, len(p.requests))
	}
	if len(kinds) < 2 || kinds[0] != "start" || rounds == 0 || heard == 0 {
		t.Fatalf("told %v, %d rounds, heard %d", kinds, rounds, heard)
	}
}

// What a command did is kept for the plan it ran under.
func TestACommandsResultIsKeptForItsPlan(t *testing.T) {
	registry, _ := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "run"}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		return ToolResult{Content: "it broke", Execution: &provider.Execution{Status: "failed"}}, nil
	}})
	call := []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "x", Name: "run", Arguments: []byte(`{}`)}}}}
	var kept []provider.Execution
	a := &Agent{Model: "a", PlanID: "p1", Tools: registry, Provider: &eventProvider{responses: [][]provider.Event{call, {{TextDelta: "done"}}}},
		RecordExecution: func(e provider.Execution) error { kept = append(kept, e); return nil }}
	if _, err := a.RunTurn(context.Background(), nil, "go"); err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 || kept[0].Plan != "p1" || kept[0].Said != "it broke" {
		t.Fatalf("kept %+v", kept)
	}
}

// An advisor without tools and one with nothing to add are both told.
func TestAnAdvisorWithNothingToAddOrNoTools(t *testing.T) {
	registry, _ := NewToolRegistry()
	fine := &Agent{Model: "a", Tools: registry, Provider: &eventProvider{responses: [][]provider.Event{{{TextDelta: "OK"}}}}}
	got := (&Team{Judges: []*Agent{fine, {Model: "b"}}}).Consult(context.Background(), nil, "q")
	if got.Read != 1 || !strings.Contains(got.Said, "a: no issue to add.") || !strings.Contains(got.Said, "b could not answer: No read-only tools") {
		t.Fatalf("%+v", got)
	}
}
