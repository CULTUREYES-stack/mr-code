package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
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
	// The owner's network_retries counts a busy provider too.
	Limits.NetworkRetries = 3
	defer func() { Limits.NetworkRetries = 0 }()
	reasons = nil
	a.Provider = &busyProvider{busy: 6}
	if _, err := a.RunTurn(context.Background(), nil, "hello"); err == nil || len(reasons) != 3 {
		t.Fatalf("network_retries 3 did not stop a busy provider: %v %v", err, reasons)
	}
}

// A huge tool result is kept small when it is made, with where the rest is.
func TestHugeToolResultIsCappedWhenMade(t *testing.T) {
	var saved string
	a := &Agent{Spill: func(s string) (string, error) { saved = s; return ".mrcode/artifacts/out.txt", nil }}
	big := strings.Repeat("x", 3<<20)
	got := a.capResult(big)
	if len(got) > a.resultRoom()+512 || saved != big || !strings.Contains(got, ".mrcode/artifacts/out.txt") {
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

// The provider's own count decides when a conversation is full, for the model
// that answered: text it counts light is not summarized early.
func TestTheProvidersCountSaysWhenItIsFull(t *testing.T) {
	var history []provider.Message
	for i := 0; i < 40; i++ {
		history = append(history, provider.Message{Role: "user", Content: fmt.Sprintf("request %d %s", i, strings.Repeat("x", 1000))},
			provider.Message{Role: "assistant", Content: fmt.Sprintf("answer %d %s", i, strings.Repeat("y", 1000))})
	}
	size := requestBytes(history)
	for model, want := range map[string]bool{"counted-light": false, "counted-heavy": true} {
		weight := map[bool]int{false: 5, true: 2}[want]
		// As if just asked something shorter: the provider counted it.
		first := &eventProvider{responses: [][]provider.Event{{{TextDelta: "done", Usage: &provider.Usage{PromptTokens: size / 2 / weight}}}}}
		a := &Agent{Provider: first, Model: model, Tools: &ToolRegistry{}, ContextBytes: size}
		if _, err := a.RunTurn(context.Background(), history[40:], "short"); err != nil {
			t.Fatal(err)
		}
		covered := 0
		a.Provider, a.OnSummary = &eventProvider{responses: [][]provider.Event{{{TextDelta: "done"}}}}, func(n int) { covered = n }
		if _, err := a.RunTurn(context.Background(), history, "next"); err != nil || (covered > 0) != want {
			t.Errorf("%s: summarized %d, %v", model, covered, err)
		}
	}
}

// backedProvider answers by turns as the model asked for and as a backup.
type backedProvider struct {
	*eventProvider
	serving []string
	rooms   map[string]int
	step    int
}

func (p *backedProvider) now() string { return p.serving[min(p.step, len(p.serving)-1)] }
func (p *backedProvider) Room(model string, own int) (string, int) {
	if who := p.now(); who != model {
		return who, p.rooms[who]
	}
	return model, own
}
func (p *backedProvider) Stream(ctx context.Context, r provider.Request) (provider.Stream, error) {
	defer func() { p.step++ }()
	return p.eventProvider.Stream(ctx, r)
}

// Each step goes by the size and the count of the model that answers it: a
// learned size is not stretched, a backup's does not stay with the first one.
func TestEachModelKeepsItsOwnSize(t *testing.T) {
	Weigh("own-size", 5)
	Weigh("its-backup", 2)
	LearnRoom("learned-size", 60000)
	Weigh("learned-size", 5)
	t.Cleanup(func() { LearnRoom("learned-size", 0) })
	call := []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "c", Name: "none", Arguments: json.RawMessage("{}")}}}}
	done := []provider.Event{{TextDelta: "done"}}
	for _, c := range []struct {
		model    string
		declared int
		serving  []string
		want     []int
	}{
		{"own-size", 90000, []string{"own-size", "its-backup", "own-size"}, []int{150000, 32000, 150000}},
		{"no-size", 0, []string{"no-size", "its-backup", "no-size"}, []int{0, 32000, 0}},
		{"learned-size", 60000, []string{"learned-size"}, []int{60000, 60000, 60000}},
	} {
		p := &backedProvider{eventProvider: &eventProvider{responses: [][]provider.Event{call, call, done}}, serving: c.serving, rooms: map[string]int{"its-backup": 48000}}
		a := &Agent{Provider: p, Model: c.model, Tools: &ToolRegistry{}, ContextBytes: c.declared}
		var got []int
		a.SpendOK = func() error { got = append(got, a.ContextBytes); return nil }
		if _, err := a.RunTurn(context.Background(), nil, "go"); err != nil {
			t.Fatal(c.model, err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: rooms %v, want %v", c.model, got, c.want)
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

type cutProvider struct {
	requests []provider.Request
	why      error
}

func (c *cutProvider) Stream(_ context.Context, req provider.Request) (provider.Stream, error) {
	c.requests = append(c.requests, req)
	if len(c.requests) == 1 {
		return &cutStream{why: c.why}, nil
	}
	return &eventStream{events: []provider.Event{{TextDelta: "whole answer"}}}, nil
}

type cutStream struct {
	sent bool
	why  error
}

func (c *cutStream) Next(context.Context) (provider.Event, error) {
	if !c.sent {
		c.sent = true
		return provider.Event{TextDelta: "half of an ans"}, nil
	}
	return provider.Event{}, c.why
}
func (c *cutStream) Close() error { return nil }

// A model that runs out inside a reply hands the same step to the next one:
// the half reply leaves the screen and is in nothing that is sent or kept.
func TestAReplyCutByALimitIsGivenWholeByTheNextModel(t *testing.T) {
	for _, why := range []string{"provider returned HTTP 429: day used up", "provider returned HTTP 402: no credit"} {
		p := &cutProvider{why: errors.New(why)}
		backups := &provider.Backups{}
		backups.Set([]provider.Backup{{Place: "b", Model: "next", Open: func() (provider.Provider, error) { return p, nil }}})
		if strings.Contains(why, "429") {
			p.why = &provider.Busy{Wait: time.Hour, Err: p.why}
		}
		resets, retries := 0, 0
		a := &Agent{Provider: backups.Through(p, "a"), Model: "first", Tools: &ToolRegistry{}, OnReset: func() { resets++ }, OnRetry: func(string, int) { retries++ }}
		turn, err := a.RunTurn(context.Background(), nil, "hello")
		if err != nil || turn.AssistantText != "whole answer" || resets != 1 || retries != 0 || len(p.requests) != 2 || p.requests[1].Model != "next" {
			t.Fatalf("%s: err=%v text=%q resets=%d retries=%d requests=%d", why, err, turn.AssistantText, resets, retries, len(p.requests))
		}
		for _, m := range append(turn.Messages, p.requests[1].Messages...) {
			if strings.Contains(m.Content, "half of an ans") {
				t.Fatalf("the half reply was kept: %+v", m)
			}
		}
	}
}

// Each provider's own words for a conversation that is too long are known.
func TestTooLongIsKnownInEachProvidersWords(t *testing.T) {
	for _, said := range []string{
		"The input token count (1200000) exceeds the maximum number of tokens allowed (1048576).",
		`{"error":{"type":"exceed_context_size_error","message":"the request exceeds the available context size"}}`,
		"Please reduce the length of the messages or completion.",
		"This model's maximum context length is 128000 tokens.",
		"prompt is too long: 210000 tokens > 200000 maximum",
	} {
		if !modelContextError(errors.New(said)) {
			t.Errorf("not known: %s", said)
		}
	}
	if modelContextError(errors.New("rate limit reached, try again in 20s")) {
		t.Error("a rate limit was taken for a full conversation")
	}
}

// A provider that goes silent, before it answers or in the middle of a
// reply, is asked again after silence_minutes; a keep-alive is not silence.
type silentProvider struct {
	calls  int
	before bool
}

func (s *silentProvider) Stream(ctx context.Context, _ provider.Request) (provider.Stream, error) {
	s.calls++
	if s.calls > 1 {
		return &eventStream{events: []provider.Event{{TextDelta: "answer"}}}, nil
	}
	if s.before {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &silentStream{}, nil
}

type silentStream struct{}

func (silentStream) Next(ctx context.Context) (provider.Event, error) {
	<-ctx.Done()
	return provider.Event{}, ctx.Err()
}
func (silentStream) Close() error { return nil }

type pingingStream struct{ pings int }

func (p *pingingStream) Next(ctx context.Context) (provider.Event, error) {
	if p.pings == 4 {
		return provider.Event{}, io.EOF
	}
	time.Sleep(150 * time.Millisecond)
	p.pings++
	provider.Heard(ctx)()
	if p.pings == 4 {
		return provider.Event{TextDelta: "thought long"}, nil
	}
	return provider.Event{}, nil
}
func (p *pingingStream) Close() error { return nil }

type pingingProvider struct{ calls int }

func (p *pingingProvider) Stream(context.Context, provider.Request) (provider.Stream, error) {
	p.calls++
	return &pingingStream{}, nil
}

func TestASilentReplyIsAskedForAgain(t *testing.T) {
	defer func(unit time.Duration, minutes int) { silenceUnit, Limits.SilenceMinutes = unit, minutes }(silenceUnit, Limits.SilenceMinutes)
	silenceUnit, Limits.SilenceMinutes = 400*time.Millisecond, 1
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, before := range []bool{true, false} {
		p := &silentProvider{before: before}
		a := &Agent{Provider: p, Model: "m", Tools: &ToolRegistry{}}
		turn, err := a.RunTurn(ctx, nil, "hello")
		if err != nil || turn.AssistantText != "answer" || p.calls != 2 {
			t.Fatalf("before=%t: err=%v text=%q calls=%d", before, err, turn.AssistantText, p.calls)
		}
	}
	// Keep-alives every 150ms over 600ms, with a 400ms limit: never cut.
	p := &pingingProvider{}
	turn, err := (&Agent{Provider: p, Model: "m", Tools: &ToolRegistry{}}).RunTurn(ctx, nil, "hello")
	if err != nil || turn.AssistantText != "thought long" || p.calls != 1 {
		t.Fatalf("a provider sending keep-alives was cut: err=%v text=%q calls=%d", err, turn.AssistantText, p.calls)
	}
}

// The owner can end a long wait for a busy provider and try again at once.
func TestTheOwnerCanRetryNow(t *testing.T) {
	now := make(chan struct{}, 1)
	p := &slowBusyProvider{}
	a := &Agent{Provider: p, Tools: &ToolRegistry{}, RetryNow: now, OnRetry: func(string, int) { now <- struct{}{} }}
	began := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	turn, err := a.RunTurn(ctx, nil, "hello")
	if err != nil || turn.AssistantText != "answer" {
		t.Fatalf("the wait was not ended: %v %q %s", err, turn.AssistantText, time.Since(began))
	}
}

type slowBusyProvider struct{ calls int }

func (b *slowBusyProvider) Stream(context.Context, provider.Request) (provider.Stream, error) {
	b.calls++
	if b.calls == 1 {
		return nil, &provider.Busy{Wait: 4 * time.Minute, Err: errors.New("provider returned HTTP 429: slow down")}
	}
	return &eventStream{events: []provider.Event{{TextDelta: "answer"}}}, nil
}

// In a chat, a model that only sends empty replies costs money each time: it
// pauses for the owner in the end.
func TestEmptyChatRepliesPauseInTheEnd(t *testing.T) {
	defer func(before int, wait func(int) time.Duration) { Limits.SameStepPause, backoff = before, wait }(Limits.SameStepPause, backoff)
	Limits.SameStepPause, backoff = 1, func(int) time.Duration { return time.Millisecond }
	empty := [][]provider.Event{}
	for range 9 {
		empty = append(empty, []provider.Event{{FinishReason: "stop"}})
	}
	p := &eventProvider{responses: empty}
	turn, err := (&Agent{Provider: p, Tools: &ToolRegistry{}}).RunTurn(context.Background(), nil, "hello")
	if err != nil || !turn.Paused || len(p.requests) != 4 {
		t.Fatalf("%v, paused %t after %d calls", err, turn.Paused, len(p.requests))
	}
}
