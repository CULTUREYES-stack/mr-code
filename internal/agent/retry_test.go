package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

func TestRetryableStreamErr(t *testing.T) {
	for _, ok := range []error{provider.ErrTransient, io.ErrUnexpectedEOF, errors.New("read tcp: connection reset by peer"), errors.New("context: timeout")} {
		if !retryableStreamErr(ok) {
			t.Fatalf("expected retryable: %v", ok)
		}
	}
	for _, no := range []error{nil, errors.New("provider returned HTTP 401: bad key"), errors.New("provider reported a stream error: invalid request")} {
		if retryableStreamErr(no) {
			t.Fatalf("expected NOT retryable: %v", no)
		}
	}
}

// During work an empty reply never ends the work: Mr. Code says so and asks
// again, as often as it takes, until the owner stops it.
func TestEmptyWorkRepliesAreAskedForAgain(t *testing.T) {
	defer func(before int) { Limits.SameStepPause = before }(Limits.SameStepPause)
	Limits.SameStepPause = 20 // this test is about the corrections, not the pause
	p := &eventProvider{responses: [][]provider.Event{
		{{FinishReason: "stop"}}, {{FinishReason: "stop"}}, {{FinishReason: "stop"}}, {{TextDelta: "Here is the step."}},
	}}
	var said []string
	a := &Agent{Provider: p, Tools: &ToolRegistry{}, Drive: true, OnRecovery: func(reason string) { said = append(said, reason) }}
	turn, err := a.RunTurn(context.Background(), nil, "keep working")
	if err != nil || turn.AssistantText != "Here is the step." || len(said) != 3 || !strings.Contains(said[0], "empty reply") {
		t.Fatalf("model went quiet: %v, said %v", err, said)
	}
}

type busyProvider struct{ busy, calls int }

func (b *busyProvider) Stream(context.Context, provider.Request) (provider.Stream, error) {
	b.calls++
	if b.calls <= b.busy {
		return nil, &provider.Busy{Wait: time.Millisecond, Err: errors.New("provider returned HTTP 429: slow down")}
	}
	return &eventStream{events: []provider.Event{{TextDelta: "answer"}}}, nil
}

// A provider that says "busy" is waited for, even in a plain chat and past
// the few tries a dead connection gets.
func TestBusyProviderIsWaitedFor(t *testing.T) {
	p := &busyProvider{busy: 6}
	var reasons []string
	a := &Agent{Provider: p, Tools: &ToolRegistry{}, OnRetry: func(reason string, _ int) { reasons = append(reasons, reason) }}
	turn, err := a.RunTurn(context.Background(), nil, "hello")
	if err != nil || turn.AssistantText != "answer" || len(reasons) != p.busy || !strings.HasPrefix(reasons[0], "busy:") {
		t.Fatalf("busy provider not waited for: %v %q %v", err, turn.AssistantText, reasons)
	}
}

// A huge tool result is kept small when it is made, with where the rest is.
func TestHugeToolResultIsCappedWhenMade(t *testing.T) {
	var saved string
	a := &Agent{Spill: func(s string) (string, error) { saved = s; return ".mrcode/artifacts/out.txt", nil }}
	big := strings.Repeat("x", 3<<20)
	got := a.capResult(big)
	if len(got) > Limits.ToolResultKB<<10+512 || saved != big || !strings.Contains(got, ".mrcode/artifacts/out.txt") {
		t.Fatalf("result kept %d bytes; saved %d", len(got), len(saved))
	}
	if a.capResult("small") != "small" {
		t.Fatal("a small result changed")
	}
}

// When the conversation outgrows the model, the older part becomes one
// summary message; the next request starts from it, and nothing is deleted.
func TestConversationIsSummarizedNotDropped(t *testing.T) {
	var history []provider.Message
	for i := 0; i < 40; i++ {
		history = append(history, provider.Message{Role: "user", Content: fmt.Sprintf("request %d %s", i, strings.Repeat("x", 1000))},
			provider.Message{Role: "assistant", Content: fmt.Sprintf("answer %d %s", i, strings.Repeat("y", 1000))})
	}
	p := &eventProvider{responses: [][]provider.Event{{{TextDelta: "done"}}}}
	covered := 0
	a := &Agent{Provider: p, Tools: &ToolRegistry{}, ContextBytes: 40 << 10, OnSummary: func(n int) { covered = n }}
	turn, err := a.RunTurn(context.Background(), history, "next")
	if err != nil || covered == 0 {
		t.Fatalf("no summary: %v covered=%d", err, covered)
	}
	if len(turn.Messages) != len(history)+3 {
		t.Fatalf("messages were deleted: %d of %d kept", len(turn.Messages), len(history)+3)
	}
	sent := p.requests[0].Messages
	if !sent[0].Summary || !strings.Contains(sent[0].Content, "all answered") {
		t.Fatalf("the request did not start from the summary: %.200s", sent[0].Content)
	}
	for _, m := range sent {
		if strings.HasPrefix(m.Content, "request 0 ") {
			t.Fatal("a summarized message was still sent")
		}
	}
}

type dropProvider struct{ drops, calls int }

func (d *dropProvider) Stream(context.Context, provider.Request) (provider.Stream, error) {
	d.calls++
	if d.calls <= d.drops {
		return nil, provider.ErrTransient
	}
	return &eventStream{events: []provider.Event{{TextDelta: "answer"}}}, nil
}

// A dropped connection is picked up again in a plain chat too, as in work,
// until it comes back; network_retries can set a number instead.
func TestDroppedConnectionIsPickedUpInChat(t *testing.T) {
	defer func(old func(int) time.Duration) { backoff = old }(backoff)
	backoff = func(int) time.Duration { return 0 }
	p := &dropProvider{drops: 9}
	a := &Agent{Provider: p, Tools: &ToolRegistry{}}
	if turn, err := a.RunTurn(context.Background(), nil, "hello"); err != nil || turn.AssistantText != "answer" {
		t.Fatalf("chat gave up on a dropped connection: %v", err)
	}
	Limits.NetworkRetries = 3
	defer func() { Limits.NetworkRetries = 0 }()
	p = &dropProvider{drops: 9}
	a.Provider = p
	if _, err := a.RunTurn(context.Background(), nil, "hello"); err == nil || p.calls != 4 {
		t.Fatalf("network_retries 3 was not kept: %v after %d calls", err, p.calls)
	}
}
