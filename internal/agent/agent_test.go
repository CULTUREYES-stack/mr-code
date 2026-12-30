package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

type eventProvider struct {
	responses [][]provider.Event
	requests  []provider.Request
	summaries int
}

func (f *eventProvider) Stream(_ context.Context, r provider.Request) (provider.Stream, error) {
	if len(r.Messages) > 0 && r.Messages[0].Content == summaryPrompt {
		// Mr. Code's own summary request is answered aside from the script.
		f.summaries++
		return &eventStream{events: []provider.Event{{TextDelta: "The owner asked for 40 things; all answered."}}}, nil
	}
	f.requests = append(f.requests, r)
	return &eventStream{events: f.responses[len(f.requests)-1]}, nil
}

type eventStream struct {
	events []provider.Event
	i      int
}

func (s *eventStream) Next(context.Context) (provider.Event, error) {
	if s.i >= len(s.events) {
		return provider.Event{}, io.EOF
	}
	e := s.events[s.i]
	s.i++
	return e, nil
}
func (*eventStream) Close() error { return nil }

func TestModelChoosesToolThenReceivesResult(t *testing.T) {
	idx := 0
	p := &eventProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "call-1", Name: "read_file", Arguments: json.RawMessage(`{"path":"README.md"}`)}}}},
		{{TextDelta: "I read it."}},
	}}
	calls := 0
	tool := ToolFunc{ToolSpec: provider.ToolSpec{Name: "read_file", Description: "read", Parameters: map[string]any{"type": "object"}}, Run: func(_ context.Context, args json.RawMessage) (ToolResult, error) {
		calls++
		if string(args) != `{"path":"README.md"}` {
			t.Fatalf("args=%s", args)
		}
		return ToolResult{Content: "README contents"}, nil
	}}
	registry, err := NewToolRegistry(tool)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := (&Agent{Provider: p, Model: "mock", Tools: registry}).RunTurn(context.Background(), nil, "read README")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || turn.ToolCalls != 1 || turn.AssistantText != "I read it." {
		t.Fatalf("calls=%d turn=%+v", calls, turn)
	}
	if len(p.requests) != 2 {
		t.Fatalf("provider calls=%d", len(p.requests))
	}
	messages := p.requests[1].Messages
	if len(messages) < 3 || messages[len(messages)-1].Role != "tool" || messages[len(messages)-1].ToolCallID != "call-1" || messages[len(messages)-1].Content != "README contents" {
		t.Fatalf("tool result not returned: %+v", messages)
	}
}

func TestSteeringSkipsRemainingToolsAndKeepsCompletedResult(t *testing.T) {
	steer := make(chan string, 1)
	p := &eventProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{
			{ID: "first", Name: "check", Arguments: json.RawMessage(`{}`)},
			{Index: new(int), ID: "second", Name: "check", Arguments: json.RawMessage(`{}`)},
		}}},
		{{TextDelta: "Following the new direction."}},
	}}
	*p.responses[0][0].ToolCalls[1].Index = 1
	var saved []provider.Message
	registry, err := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "check"}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		if len(saved) != 4 || !strings.Contains(saved[2].Content, "Outcome unknown") {
			t.Fatalf("tool started before its checkpoint: %+v", saved)
		}
		steer <- "Change direction"
		return ToolResult{Content: "check passed"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	a := Agent{Provider: p, Tools: registry, Steer: steer, Checkpoint: func(messages []provider.Message) error {
		saved = append([]provider.Message(nil), messages...)
		return nil
	}}
	turn, err := a.RunTurn(context.Background(), nil, "Do the work")
	if err != nil || turn.ToolCalls != 1 || len(p.requests) != 2 {
		t.Fatalf("unexpected result: %+v, %v", turn, err)
	}
	messages := p.requests[1].Messages
	if messages[2].Content != "check passed" || !strings.Contains(messages[3].Content, "Not run") || messages[4].Content != "Change direction" {
		t.Fatalf("steered request missing context: %+v", messages)
	}
}

func TestStreamingToolCallFragmentsAreAssembled(t *testing.T) {
	idx := 0
	p := &eventProvider{responses: [][]provider.Event{
		{
			{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "call-2", Name: "read_"}}},
			{ToolCalls: []provider.ToolCall{{Index: &idx, Name: "file", Arguments: json.RawMessage(`{"path":`)}}},
			{ToolCalls: []provider.ToolCall{{Index: &idx, Arguments: json.RawMessage(`"README.md"}`)}}},
		},
		{{TextDelta: "done"}},
	}}
	calls := 0
	registry, err := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "read_file"}, Run: func(_ context.Context, args json.RawMessage) (ToolResult, error) {
		calls++
		if string(args) != `{"path":"README.md"}` {
			t.Fatalf("assembled args=%s", args)
		}
		return ToolResult{Content: "ok"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := (&Agent{Provider: p, Tools: registry}).RunTurn(context.Background(), nil, "read")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || turn.AssistantText != "done" {
		t.Fatalf("turn=%+v calls=%d", turn, calls)
	}
}

func TestMalformedArgumentsNeverExecute(t *testing.T) {
	idx := 0
	p := &eventProvider{responses: [][]provider.Event{{{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "bad", Name: "x", Arguments: json.RawMessage(`{`)}}}}, {{TextDelta: "done"}}}}
	registry, err := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "x"}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		t.Fatal("invalid tool executed")
		return ToolResult{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	// A broken step never runs; the model is asked again and goes on.
	turn, err := (&Agent{Provider: p, Tools: registry}).RunTurn(context.Background(), nil, "go")
	if err != nil || turn.AssistantText != "done" || len(p.requests) != 2 {
		t.Fatalf("a broken step was not asked again: %v %q", err, turn.AssistantText)
	}
}

// A reply cut at the output limit is kept and goes on from where it stopped.
func TestCutReplyContinues(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{{{TextDelta: "First half,", FinishReason: "length"}}, {{TextDelta: " second half."}}}}
	turn, err := (&Agent{Provider: p, Tools: &ToolRegistry{}}).RunTurn(context.Background(), nil, "write")
	if err != nil || len(p.requests) != 2 {
		t.Fatalf("the cut reply did not continue: %v", err)
	}
	last := p.requests[1].Messages
	kept := false
	for _, m := range last {
		kept = kept || m.Role == "assistant" && m.Content == "First half,"
	}
	if !kept || turn.AssistantText != "First half, second half." {
		t.Fatalf("kept=%v text=%q", kept, turn.AssistantText)
	}

	// Only the parts of this answer are joined: not a reply that was refused,
	// what was said before a step, or an earlier answer.
	registry, err := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "look", Parameters: map[string]string{"type": "object"}},
		Run: func(context.Context, json.RawMessage) (ToolResult, error) { return ToolResult{Content: "seen"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	look := provider.ToolCall{ID: "1", Name: "look", Arguments: json.RawMessage("{}")}
	p = &eventProvider{responses: [][]provider.Event{
		{{TextDelta: "I will look ", FinishReason: "length"}}, {{TextDelta: "first."}, {ToolCalls: []provider.ToolCall{look}}},
		{{TextDelta: "One  ", FinishReason: "length"}},
		{{TextDelta: "refused"}, {ToolCalls: []provider.ToolCall{{ID: "2", Name: "look", Arguments: json.RawMessage(`{"a":`)}}, FinishReason: "length"}},
		{{TextDelta: "two\n", FinishReason: "length"}}, {{TextDelta: "\n three"}},
		{{TextDelta: "Another answer."}},
	}}
	a := &Agent{Provider: p, Tools: registry}
	turn, err = a.RunTurn(context.Background(), nil, "look and write")
	if err != nil || turn.AssistantText != "One  two\n\n three" {
		t.Fatalf("text=%q err=%v", turn.AssistantText, err)
	}
	if turn, err = a.RunTurn(context.Background(), turn.Messages, "and now?"); err != nil || turn.AssistantText != "Another answer." {
		t.Fatalf("a later answer: %q %v", turn.AssistantText, err)
	}
}

func TestDriverCorrectsUnprovenCompletion(t *testing.T) {
	defer func(before int) { Limits.SameStepPause = before }(Limits.SameStepPause)
	Limits.SameStepPause = 20 // this test is about the corrections, not the pause
	verified := false
	p := &eventProvider{responses: [][]provider.Event{
		{{TextDelta: "Everything is finished."}},
		{{ToolCalls: []provider.ToolCall{{ID: "prove", Name: "verify", Arguments: json.RawMessage("{}")}}}},
	}}
	registry, err := NewToolRegistry(ToolFunc{
		ToolSpec: provider.ToolSpec{Name: "verify", Parameters: map[string]string{"type": "object"}},
		Run: func(context.Context, json.RawMessage) (ToolResult, error) {
			verified = true
			return ToolResult{Content: "check passed", Execution: &provider.Execution{Status: "passed"}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := Agent{
		Provider: p, Tools: registry, Drive: true, PlanID: "fixture-plan",
		Progress: func(context.Context, []provider.Message) (string, bool, error) {
			return "Locked goal: verify checkout", !verified, nil
		},
	}
	_, err = a.RunTurn(context.Background(), nil, "start")
	if err != nil || !verified || len(p.requests) != 2 {
		t.Fatalf("driver did not keep going until proof: calls=%d verified=%t err=%v", len(p.requests), verified, err)
	}
	if !strings.Contains(lastNote(p.requests[1]), "The task is not proven yet.") {
		t.Fatal("the next request does not say the task is open")
	}
}

// The owner closed a question: the model says what it needs, and nothing else
// runs, however much of the plan is open.
func TestWorkWaitsForTheOwnersAnswer(t *testing.T) {
	ran := 0
	tool := func(name string, result ToolResult) Tool {
		return ToolFunc{ToolSpec: provider.ToolSpec{Name: name, Parameters: map[string]string{"type": "object"}},
			Run: func(context.Context, json.RawMessage) (ToolResult, error) { ran++; return result, nil }}
	}
	call := func(names ...string) []provider.Event {
		var calls []provider.ToolCall
		for i, name := range names {
			at := i
			calls = append(calls, provider.ToolCall{Index: &at, ID: name, Name: name, Arguments: json.RawMessage("{}")})
		}
		return []provider.Event{{ToolCalls: calls}}
	}
	registry, err := NewToolRegistry(tool("ask", ToolResult{Content: "closed", AwaitOwner: true}), tool("build", ToolResult{Content: "built"}))
	if err != nil {
		t.Fatal(err)
	}
	p := &eventProvider{responses: [][]provider.Event{
		call("ask", "build"),
		call("build"),
		{{TextDelta: "I need your key to test the voice. Give it now, or I go on with the screens?"}},
	}}
	a := Agent{Provider: p, Tools: registry, Drive: true, PlanID: "p", Progress: func(context.Context, []provider.Message) (string, bool, error) { return "board", true, nil }}
	turn, err := a.RunTurn(context.Background(), nil, "start")
	if err != nil || !turn.NeedsOwner || ran != 1 || len(p.requests) != 3 || !strings.Contains(turn.AssistantText, "your key") {
		t.Fatalf("the work went on without the owner: ran=%d calls=%d needs=%t text=%q err=%v", ran, len(p.requests), turn.NeedsOwner, turn.AssistantText, err)
	}
}

// Words again and again with nothing done between them are for the owner.
func TestWordsWithoutAStepPauseForTheOwner(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{
		{{TextDelta: "Shall I use your account or a new one?"}},
		{{TextDelta: "Which account?"}},
		{{TextDelta: "Please choose: your account, or a new one."}},
	}}
	registry, _ := NewToolRegistry()
	a := Agent{Provider: p, Tools: registry, Drive: true, PlanID: "p", Progress: func(context.Context, []provider.Message) (string, bool, error) { return "board", true, nil }}
	turn, err := a.RunTurn(context.Background(), nil, "start")
	if err != nil || !turn.NeedsOwner || turn.AssistantText != "Please choose: your account, or a new one." {
		t.Fatalf("the question was not left for the owner: %+v %v", turn, err)
	}
}

func TestDeepSeekTrailerDoesNotLeakAcrossStreamChunks(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{{{TextDelta: "测试已通过。<ds_"},
		{TextDelta: "safety>metadata"}, {TextDelta: "</ds_safety>Safe"}}}}
	var visible strings.Builder
	tools, err := NewToolRegistry()
	if err != nil {
		t.Fatal(err)
	}
	a := Agent{Provider: p, Tools: tools, Model: "deepseek/test", OnText: func(text string) { visible.WriteString(text) }}
	turn, err := a.RunTurn(context.Background(), nil, "check")
	if err != nil || turn.AssistantText != "测试已通过。" || visible.String() != turn.AssistantText {
		t.Fatalf("visible=%q response=%q err=%v", visible.String(), turn.AssistantText, err)
	}
}

// A tool that hands the conversation elsewhere ends the turn: the model is not
// asked again in the same place.
func TestToolCanEndTheTurn(t *testing.T) {
	idx, next := 0, 1
	p := &eventProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "call-1", Name: "open_project", Arguments: json.RawMessage(`{"path":"shop"}`)}, {Index: &next, ID: "call-2", Name: "open_project", Arguments: json.RawMessage(`{"path":"late"}`)}}}},
		{{TextDelta: "this must never be asked for"}},
	}}
	tool := ToolFunc{ToolSpec: provider.ToolSpec{Name: "open_project", Parameters: map[string]any{"type": "object"}}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		return ToolResult{Content: "Opening shop.", EndTurn: true}, nil
	}}
	registry, err := NewToolRegistry(tool)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := (&Agent{Provider: p, Model: "mock", Tools: registry}).RunTurn(context.Background(), nil, "open the shop")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.requests) != 1 || turn.ToolCalls != 1 {
		t.Fatalf("the turn went on after the tool ended it: %d requests", len(p.requests))
	}
	if done := turn.Messages[len(turn.Messages)-2]; done.Role != "tool" || done.Content != "Opening shop." {
		t.Fatalf("the result was not recorded: %+v", done)
	}
	if late := turn.Messages[len(turn.Messages)-1]; !strings.HasPrefix(late.Content, "Not run") {
		t.Fatalf("a step sent with it ran in the old place: %+v", late)
	}
}

// The instructions are the fixed start of every request: they never change
// between rounds, however the board moves, so the provider can reuse them.
// The board reaches the model as a message instead, sent when it changed.
func TestInstructionsNeverChangeBetweenRounds(t *testing.T) {
	step := 0
	p := &eventProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "a", Name: "work", Arguments: json.RawMessage(`{"n":1}`)}}}},
		{{ToolCalls: []provider.ToolCall{{ID: "b", Name: "work", Arguments: json.RawMessage(`{"n":2}`)}}}},
		{{ToolCalls: []provider.ToolCall{{ID: "c", Name: "work", Arguments: json.RawMessage(`{"n":3}`)}}}},
	}}
	registry, _ := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "work"}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		step++
		return ToolResult{Content: "done"}, nil
	}})
	a := Agent{Provider: p, Tools: registry, Drive: true, Instructions: "fixed rules",
		Progress: func(context.Context, []provider.Message) (string, bool, error) {
			return fmt.Sprintf("Board: %d of 3", step), step < 3, nil
		}}
	if _, err := a.RunTurn(context.Background(), nil, "build"); err != nil {
		t.Fatal(err)
	}
	for i, req := range p.requests {
		if req.Messages[0].Role != "system" || req.Messages[0].Content != "fixed rules" {
			t.Fatalf("request %d changed the instructions: %q", i, req.Messages[0].Content)
		}
		if note := lastNote(req); note != fmt.Sprintf(NotePrefix+"Board: %d of 3", i) {
			t.Fatalf("request %d carried the board %q", i, note)
		}
	}
	notes := 0
	for _, m := range p.requests[len(p.requests)-1].Messages {
		if m.Note {
			notes++
		}
	}
	if notes != 3 {
		t.Fatalf("the model does not keep what it was told: %d notes in history", notes)
	}
}

// The board is in every request: when its note falls out of a small window,
// and when a reply with no text is turned back and a correction is sent.
func TestEveryRequestCarriesTheBoard(t *testing.T) {
	big := strings.Repeat("x", 4000)
	var responses [][]provider.Event
	responses = append(responses, []provider.Event{{FinishReason: "length"}})
	for i := 0; i < 8; i++ {
		responses = append(responses, []provider.Event{{ToolCalls: []provider.ToolCall{{ID: fmt.Sprint("c", i), Name: "work", Arguments: json.RawMessage(fmt.Sprintf(`{"n":%d}`, i))}}}})
	}
	p := &eventProvider{responses: responses}
	rounds := 0
	registry, _ := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "work"}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		rounds++
		return ToolResult{Content: big}, nil
	}})
	a := Agent{Provider: p, Tools: registry, Drive: true, ContextBytes: 9000,
		Progress: func(context.Context, []provider.Message) (string, bool, error) {
			return "Board: task 1 open", rounds < 8, nil
		}}
	if _, err := a.RunTurn(context.Background(), nil, "build"); err != nil {
		t.Fatal(err)
	}
	for i, req := range p.requests {
		found := false
		for _, m := range req.Messages {
			found = found || m.Note && strings.Contains(m.Content, "Board: task 1 open")
		}
		if !found {
			t.Fatalf("request %d had no board", i)
		}
	}
}

// What the model says mid-work stays where the owner saw it; Mr. Code says
// plainly why it continues, and nothing is marked as interrupted.
func TestMidWorkReplyStaysAndTheReasonIsPlain(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{
		{{TextDelta: "I updated the file; running the check next."}},
		{{TextDelta: "Done."}},
	}}
	calls := 0
	resets, reasons := 0, []string{}
	registry, _ := NewToolRegistry()
	a := Agent{Provider: p, Drive: true, Tools: registry,
		OnReset:    func() { resets++ },
		OnRecovery: func(reason string) { reasons = append(reasons, reason) },
		Progress: func(context.Context, []provider.Message) (string, bool, error) {
			calls++
			return "Board: task 1 open", calls <= 2, nil
		}}
	turn, err := a.RunTurn(context.Background(), nil, "build")
	if err != nil {
		t.Fatal(err)
	}
	kept := false
	for _, m := range turn.Messages {
		kept = kept || m.Role == "assistant" && !m.Rejected && strings.Contains(m.Content, "running the check next")
	}
	if !kept || resets != 0 || len(reasons) != 1 || strings.Contains(reasons[0], "Recovery") {
		t.Fatalf("kept=%t resets=%d reasons=%q", kept, resets, reasons)
	}
}

// The same failing step with the same result, round after round: the model is
// told at same_step_pause and takes another way; as many again pause the turn
// for the owner. 0 does neither.
func TestTheSameFailingStepPausesForTheOwner(t *testing.T) {
	before := Limits.SameStepPause
	defer func() { Limits.SameStepPause = before }()
	idx := 0
	step := []provider.Event{{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "c", Name: "run", Arguments: json.RawMessage(`{"command":"make"}`)}}}}
	tool := ToolFunc{ToolSpec: provider.ToolSpec{Name: "run", Description: "run", Parameters: map[string]any{"type": "object"}}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		return ToolResult{Content: "make: *** no rule", IsError: true}, nil
	}}
	registry, err := NewToolRegistry(tool)
	if err != nil {
		t.Fatal(err)
	}
	responses := func(n int) [][]provider.Event {
		var out [][]provider.Event
		for i := 0; i < n; i++ {
			out = append(out, step)
		}
		return append(out, []provider.Event{{TextDelta: "Stopping here."}})
	}
	Limits.SameStepPause = 3
	p := &eventProvider{responses: responses(10)}
	turn, err := (&Agent{Provider: p, Tools: registry}).RunTurn(context.Background(), nil, "build it")
	last := turn.Messages[len(turn.Messages)-1]
	if last.Role != "assistant" || !strings.Contains(last.Content, "Paused") || strings.Contains(last.Content, "/settings") {
		t.Fatalf("the pause is not in the conversation: %+v", last)
	}
	if err != nil || !turn.NeedsOwner || !strings.Contains(turn.AssistantText, "same_step_pause") || len(p.requests) != 6 || strings.Count(requestsText(p.requests[5]), "nothing changing.\n- Another way") != 1 {
		t.Fatalf("Main is told at 3 same rounds, once, and the owner asked at 6: requests=%d needsOwner=%v text=%q err=%v", len(p.requests), turn.NeedsOwner, turn.AssistantText, err)
	}
	Limits.SameStepPause = 0
	p = &eventProvider{responses: responses(10)}
	turn, err = (&Agent{Provider: p, Tools: registry}).RunTurn(context.Background(), nil, "build it")
	if err != nil || turn.NeedsOwner || len(p.requests) != 11 {
		t.Fatalf("0 should never pause: requests=%d needsOwner=%v err=%v", len(p.requests), turn.NeedsOwner, err)
	}
}

// In work, an earlier step may be taken again once something new happened,
// such as a read after a change; steps that only bring known results back
// pause for the owner, in turns too.
func TestAStepMayRepeatAfterSomethingNew(t *testing.T) {
	step := func(name string) []provider.Event {
		return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: name, Name: name, Arguments: json.RawMessage("{}")}}}}
	}
	run := func(responses ...[]provider.Event) (Turn, []string) {
		content, ran := 0, []string(nil)
		tool := func(name string, do func() string) ToolFunc {
			return ToolFunc{ToolSpec: provider.ToolSpec{Name: name}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
				ran = append(ran, name)
				return ToolResult{Content: do()}, nil
			}}
		}
		registry, err := NewToolRegistry(
			tool("read", func() string { return fmt.Sprint("file ", content) }),
			tool("list", func() string { return "one file" }),
			tool("edit", func() string { content++; return fmt.Sprint("saved ", content) }),
			tool("finish", func() string { content = -1; return "done" }))
		if err != nil {
			t.Fatal(err)
		}
		work := Agent{Provider: &eventProvider{responses: responses}, Tools: registry, Drive: true,
			Progress: func(context.Context, []provider.Message) (string, bool, error) { return "Task 1", content >= 0, nil }}
		turn, err := work.RunTurn(context.Background(), nil, "go")
		if err != nil {
			t.Fatal(err)
		}
		return turn, ran
	}
	fault := []provider.Event{{TextDelta: `!function_call:{"call":"read","arguments":{}}`}}
	turn, ran := run(step("read"), fault, step("edit"), fault, step("read"), step("edit"), fault, step("read"), step("finish"))
	if turn.NeedsOwner || strings.Join(ran, " ") != "read edit read edit read finish" {
		t.Fatalf("a read after a change was refused, or faults far apart paused: %q %s", ran, turn.AssistantText)
	}
	turn, ran = run(step("read"), step("list"), step("read"), step("list"), step("read"), step("list"), step("read"), step("list"), step("finish"))
	if !turn.NeedsOwner || len(ran) > 4 {
		t.Fatalf("two steps in turns with nothing new did not pause: %q", ran)
	}
}

// A server that sends every call with index 0 still gets each call run on its
// own, as its new id says.
func TestCallsSharingAnIndexStayApart(t *testing.T) {
	zero := 0
	p := &eventProvider{responses: [][]provider.Event{
		{
			{ToolCalls: []provider.ToolCall{{Index: &zero, ID: "a", Name: "check", Arguments: json.RawMessage(`{"n":`)}}},
			{ToolCalls: []provider.ToolCall{{Index: &zero, Arguments: json.RawMessage(`1}`)}}},
			{ToolCalls: []provider.ToolCall{{Index: &zero, ID: "b", Name: "check", Arguments: json.RawMessage(`{"n":2}`)}}},
		},
		{{TextDelta: "done"}},
	}}
	var got []string
	registry, err := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "check"}, Run: func(_ context.Context, raw json.RawMessage) (ToolResult, error) {
		got = append(got, string(raw))
		return ToolResult{Content: "ok"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	a := Agent{Provider: p, Tools: registry}
	if _, err := a.RunTurn(context.Background(), nil, "check both"); err != nil || strings.Join(got, " ") != `{"n":1} {"n":2}` {
		t.Fatalf("%v %q", err, got)
	}
}

// Steps that only look run side by side, an edit waits for them, and what comes
// before and after each step stays in order, one at a time.
func TestLooksRunTogetherAndEditsInOrder(t *testing.T) {
	var calls []provider.ToolCall
	for i, name := range []string{"read_file", "search_files", "edit_file", "read_file"} {
		calls = append(calls, provider.ToolCall{Index: &i, ID: fmt.Sprint(i), Name: name, Arguments: json.RawMessage(`{"path":"a.txt","old":"a","new":"b"}`)})
	}
	p := &eventProvider{responses: [][]provider.Event{{{ToolCalls: calls}}, {{TextDelta: "done"}}}}
	var looking, together, edits atomic.Int32
	both := make(chan struct{})
	look := func(ctx context.Context, _ json.RawMessage) (ToolResult, error) {
		defer looking.Add(-1)
		if looking.Add(1) == 2 {
			together.Add(1)
			close(both)
		}
		if edits.Load() == 0 {
			select {
			case <-both:
			case <-time.After(5 * time.Second):
			}
		}
		return ToolResult{Content: fmt.Sprint(ResultRoom(ctx, 0))}, nil
	}
	make1 := func(name string, run func(context.Context, json.RawMessage) (ToolResult, error)) Tool {
		return ToolFunc{ToolSpec: provider.ToolSpec{Name: name, Parameters: map[string]any{"type": "object"}}, Run: run}
	}
	registry, err := NewToolRegistry(make1("read_file", look), make1("search_files", look), make1("edit_file", func(context.Context, json.RawMessage) (ToolResult, error) {
		if looking.Load() != 0 {
			t.Error("an edit ran beside a read")
		}
		edits.Add(1)
		return ToolResult{Content: "edited"}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	var order []string // no lock: these must never run at once
	a := &Agent{Provider: p, Model: "mock-together", Tools: registry, ContextBytes: 4 << 20,
		BeforeTool: func(_ context.Context, c provider.ToolCall) error { order = append(order, "+"+c.ID); return nil },
		AfterTool: func(_ context.Context, c provider.ToolCall, _ *ToolResult) error {
			order = append(order, "-"+c.ID)
			return nil
		}}
	if _, err := a.RunTurn(t.Context(), nil, "go"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(order, " "); together.Load() != 1 || got != "+0 +1 -0 -1 +2 -2 +3 -3" {
		t.Fatalf("together %d, order %s", together.Load(), got)
	}
	// Each result comes back under its own call, with the model's own room.
	sent := p.requests[1].Messages
	for i, m := range sent[len(sent)-4:] {
		if room, _ := strconv.Atoi(m.Content); m.ToolCallID != fmt.Sprint(i) || i != 2 && room < 900<<10 {
			t.Errorf("result %d: %+v", i, m)
		}
	}
}

// A step that waited for something new never ran: it is no repeat, and the
// turn does not pause for it.
func TestAStepThatNeverRanIsNoRepeat(t *testing.T) {
	defer func(before int) { Limits.SameStepPause = before }(Limits.SameStepPause)
	Limits.SameStepPause = 3
	steer, asked := make(chan string, 1), 0
	tool := ToolFunc{ToolSpec: provider.ToolSpec{Name: "run", Parameters: map[string]any{"type": "object"}}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		return ToolResult{Content: "ran"}, nil
	}}
	registry, err := NewToolRegistry(tool)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := (&Agent{Tools: registry, Steer: steer, Provider: eachAsk(func() provider.Event {
		if asked++; asked > 9 {
			return provider.Event{TextDelta: "Done."}
		}
		steer <- "something new"
		return provider.Event{ToolCalls: []provider.ToolCall{{ID: "c", Name: "run", Arguments: json.RawMessage(`{}`)}}}
	})}).RunTurn(context.Background(), nil, "go")
	if err != nil || turn.Paused || turn.AssistantText != "Done." {
		t.Fatalf("paused for a step that never ran: %+v %v", turn.AssistantText, err)
	}
}

type eachAsk func() provider.Event

func (f eachAsk) Stream(context.Context, provider.Request) (provider.Stream, error) {
	return &eventStream{events: []provider.Event{f()}}, nil
}

func requestsText(r provider.Request) string {
	var out strings.Builder
	for _, m := range r.Messages {
		out.WriteString(m.Content + "\n")
	}
	return out.String()
}

// Step after step for one thing each is said, with the ways this role has; a
// step that asks for several starts the count again.
func TestOneThingAtATimeIsSaid(t *testing.T) {
	tool := func(name string) Tool {
		return ToolFunc{ToolSpec: provider.ToolSpec{Name: name, Parameters: map[string]any{"type": "object"}}, Run: func(context.Context, json.RawMessage) (ToolResult, error) { return ToolResult{}, nil }}
	}
	registry, err := NewToolRegistry(tool("read_file"), tool("batch_read"))
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Tools: registry}
	call := func(name, args string) provider.ToolCall {
		return provider.ToolCall{Name: name, Arguments: json.RawMessage(args)}
	}
	one := []provider.ToolCall{call("read_file", `{"path":"a"}`)}
	for i := 1; i < oneAtATime; i++ {
		if said := a.oneThing(one); said != "" {
			t.Fatalf("step %d: %s", i, said)
		}
	}
	if said := a.oneThing(one); !strings.Contains(said, "last 5 steps") || !strings.Contains(said, "batch_read") || strings.Contains(said, "run_command") {
		t.Fatal(said)
	}
	for _, several := range [][]provider.ToolCall{append(one, one...), {call("batch_read", `{"paths":["a","b"]}`)}, {call("run_command", `{"commands":["a","b"]}`)}, {call("write_file", `{}`)}} {
		a.alone = oneAtATime - 1
		if said := a.oneThing(several); said != "" || a.alone != 0 {
			t.Fatalf("%v: %s", several, said)
		}
	}
}
