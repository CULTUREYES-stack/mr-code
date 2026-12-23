package agent

import (
	"context"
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
