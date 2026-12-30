package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// TestContextCeiling checks the promise Mr. Code makes to the provider: what it
// sends stays under ContextBytes, and it always carries the instruction the work
// is for. Sending only the system prompt asked the model to work on nothing.
func TestContextCeiling(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{{{TextDelta: "ok"}}}}
	a := &Agent{Provider: p, Tools: &ToolRegistry{tools: map[string]Tool{}}, ContextBytes: 96 << 10}
	history := []provider.Message{{Role: "user", Content: "work on this"}}
	for i := 0; i < 80; i++ { // tools=82 in the failing real run
		history = append(history,
			provider.Message{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "x", Name: "read_file", Arguments: []byte(`{}`)}}},
			provider.Message{Role: "tool", Content: strings.Repeat("y", 32<<10)},
		)
	}
	if _, err := a.RunTurn(context.Background(), history, ""); err != nil {
		t.Fatal(err)
	}
	request := p.requests[0].Messages
	var sent int
	hasTask := false
	for _, m := range request {
		sent += len(m.Content)
		for _, c := range m.ToolCalls {
			sent += len(c.Name) + len(c.Arguments)
		}
		if m.Role == "user" && m.Content != "" {
			hasTask = true
		}
	}

	if !hasTask {
		t.Fatalf("request carries no user instruction: the model was asked to work on nothing")
	}
	if len(request) >= len(history) {
		t.Fatal("nothing was cut: the ceiling was not tried")
	}
	if sent > a.ContextBytes {
		t.Fatalf("sent %d bytes, ceiling is %d", sent, a.ContextBytes)
	}
}

// TestContextKeepsNewestTurn covers a turn cut below the ceiling: the newest
// exchange must survive even when older history is dropped.
func TestContextKeepsNewestTurn(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{{{TextDelta: "ok"}}}}
	a := &Agent{Provider: p, Tools: &ToolRegistry{tools: map[string]Tool{}}, ContextBytes: 4 << 10}
	history := []provider.Message{{Role: "user", Content: strings.Repeat("old ", 4000)}}
	history = append(history, provider.Message{Role: "assistant", Content: "old answer"})
	if _, err := a.RunTurn(context.Background(), history, "the newest instruction"); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, m := range p.requests[0].Messages {
		if strings.Contains(m.Content, "the newest instruction") {
			found = true
		}
	}
	if size := provider.Size(p.requests[0].Messages); size > a.ContextBytes {
		t.Fatalf("%d bytes went out, the limit is %d", size, a.ContextBytes)
	}
	if !found {
		t.Fatal("the newest instruction was dropped from the request")
	}
}

func TestContextCarriesEarlierRequestsWhenHistoryIsTrimmed(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{{{TextDelta: "ok"}}}}
	a := &Agent{Provider: p, Tools: &ToolRegistry{tools: map[string]Tool{}}, ContextBytes: 4 << 10}
	history := []provider.Message{
		{Role: "user", Content: "Keep the original account mapping. " + strings.Repeat("old detail ", 700)},
		{Role: "assistant", Content: "I will preserve that mapping."},
	}
	turn, err := a.RunTurn(context.Background(), history, "Continue with the new request")
	if err != nil {
		t.Fatal(err)
	}
	var carried, current bool
	for _, message := range p.requests[0].Messages {
		carried = carried || strings.Contains(message.Content, "Keep the original account mapping")
		current = current || strings.Contains(message.Content, "Continue with the new request")
	}
	if size := provider.Size(p.requests[0].Messages); size > a.ContextBytes {
		t.Fatalf("%d bytes went out, the limit is %d", size, a.ContextBytes)
	}
	if !carried || !current || len(turn.Messages) < len(history) {
		t.Fatalf("request lost prior context or current ask (carried=%t current=%t); saved messages=%d", carried, current, len(turn.Messages))
	}
}

type overflowProvider struct {
	eventProvider
}

func (p *overflowProvider) Stream(ctx context.Context, request provider.Request) (provider.Stream, error) {
	if len(p.requests) == 0 {
		p.requests = append(p.requests, request)
		return nil, errors.New("context_length_exceeded")
	}
	return p.eventProvider.Stream(ctx, request)
}

func TestOverflowRetryKeepsLockedInstructions(t *testing.T) {
	p := &overflowProvider{eventProvider{responses: [][]provider.Event{nil, {{TextDelta: "ok"}}}}}
	a := &Agent{Provider: p, Tools: &ToolRegistry{}, ContextBytes: 16 << 10, Instructions: "Locked blueprint", Lock: "Locked blueprint"}
	history := []provider.Message{
		{Role: "user", Content: strings.Repeat("older ", 1700)},
		{Role: "assistant", Content: "old reply"},
	}
	if _, err := a.RunTurn(context.Background(), history, "current request"); err != nil {
		t.Fatal(err)
	}
	if len(p.requests) != 2 || len(p.requests[0].Messages) <= len(p.requests[1].Messages) {
		t.Fatalf("expected a retry with less history: %+v", p.requests)
	}
	for _, r := range p.requests {
		if got := r.Messages; got[0].Role != "system" || got[0].Content != "Locked blueprint" || got[len(got)-1].Content != "current request" {
			t.Fatal("request lost the locked blueprint or current instruction")
		}
	}
}

func TestProviderContextLimitRetriesThenExplainsStop(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{
		{{FinishReason: "context_limit"}},
		{{FinishReason: "context_limit"}},
	}}
	var retries []string
	a := &Agent{Provider: p, Tools: &ToolRegistry{}, ContextBytes: 16 << 10, Instructions: "Keep the locked scope",
		OnRetry: func(reason string, _ int) { retries = append(retries, reason) }}
	turn, err := a.RunTurn(context.Background(), nil, "work on the project")
	if !errors.Is(err, ErrModelContext) || len(retries) != 1 || retries[0] != "context" ||
		len(turn.Messages) != 1 || turn.Messages[0].Content != "work on the project" {
		t.Fatalf("err=%v retries=%v saved=%+v", err, retries, turn.Messages)
	}
}

// With no declared limit nothing is cut until the model says it is full; then
// less goes, and that room is kept for the model.
func TestNoDeclaredLimitLetsTheModelSay(t *testing.T) {
	p := &overflowProvider{eventProvider{responses: [][]provider.Event{nil, {{TextDelta: "ok"}}, {{TextDelta: "ok"}}}}}
	a := &Agent{Provider: p, Tools: &ToolRegistry{}, Model: "undeclared/model", Instructions: "Locked blueprint"}
	t.Cleanup(func() { learnedRoom.Delete("undeclared/model") })
	history := []provider.Message{
		{Role: "user", Content: strings.Repeat("older ", 20000)},
		{Role: "assistant", Content: "old reply"},
	}
	if _, err := a.RunTurn(context.Background(), history, "current request"); err != nil {
		t.Fatal(err)
	}
	if len(p.requests) != 2 || len(p.requests[0].Messages) != 4 || len(p.requests[1].Messages) >= 4 {
		t.Fatalf("expected the whole conversation first, then less: %d requests", len(p.requests))
	}
	if room, ok := learnedRoom.Load("undeclared/model"); !ok || room.(int) <= 0 || a.ContextBytes != 0 {
		t.Fatal("the room the model showed was not kept for it")
	}
}

// A request that never started is logged too.
func TestARequestThatNeverStartedIsHeard(t *testing.T) {
	var ends []ReplyEnd
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &Agent{Provider: refusing{errors.New("provider returned HTTP 401: no")}, Model: "m", Tools: &ToolRegistry{}, OnReply: func(r ReplyEnd) { ends = append(ends, r); cancel() }}
	if _, err := a.RunTurn(ctx, nil, "go"); err == nil || len(ends) != 1 || ends[0].Err == nil {
		t.Fatalf("%v, heard %+v", err, ends)
	}
}

type refusing struct{ err error }

func (r refusing) Stream(context.Context, provider.Request) (provider.Stream, error) {
	return nil, r.err
}

// Less is sent after each refusal, down to 8 KB; then the refusal is told.
func TestLessIsSentDownToAFloor(t *testing.T) {
	a := &Agent{}
	budget, tries := 100<<10, 0
	for retry := true; retry; tries++ {
		before := budget
		if budget, retry = a.handleContextLimit("m", budget, 0, "context_limit", nil); retry && (budget >= before || budget < 8192) {
			t.Fatalf("%d after %d", budget, before)
		}
	}
	if budget != 8192 || tries != 5 {
		t.Fatalf("ended at %d after %d", budget, tries)
	}
}
