package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// TestFaultIsCorrectedAndWorkGetsDone covers the driver's real job: when a model
// sends a tool call as text, Mr. Code says what arrived wrongly and the model
// sends it properly. Refusing would end the work; correcting gets it done.
func TestFaultIsCorrectedAndWorkGetsDone(t *testing.T) {
	idx := 0
	p := &eventProvider{responses: [][]provider.Event{
		// First: the fault. The call arrives as words.
		{{TextDelta: `!function_call:{"call": "write_file", "arguments": {"path": "a.go"}}`}},
		// Second: corrected. A real tool call this time.
		{{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "w", Name: "write_file", Arguments: []byte(`{"path":"a.go","content":"x"}`)}}}},
		{{TextDelta: "The file `a.go` has been created."}},
	}}
	registry, err := NewToolRegistry(ToolFunc{
		ToolSpec: provider.ToolSpec{Name: "write_file", Parameters: map[string]string{"type": "object"}},
		Run: func(context.Context, json.RawMessage) (ToolResult, error) {
			return ToolResult{Content: "Wrote a.go"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Provider: p, Tools: registry, Drive: true}
	turn, err := a.RunTurn(context.Background(), nil, "create a.go")
	if err != nil {
		t.Fatalf("the work did not get done after a correction: %v", err)
	}
	if turn.ToolCalls != 1 {
		t.Fatalf("the tool never ran: %+v", turn)
	}
	if len(p.requests) != 3 {
		t.Fatalf("the model was asked %d times; want the fault corrected and the work done", len(p.requests))
	}
	// The correction said what arrived and how to fix it.
	second := lastNote(p.requests[1])
	if !strings.Contains(second, "as text") || !strings.Contains(second, "real tool call") {
		t.Fatalf("the correction did not say how to send it: %q", second)
	}
	// The rejected reply stays, as plain text, so the model sees what it said.
	kept := false
	for _, message := range p.requests[1].Messages {
		kept = kept || message.Role == "assistant" && strings.Contains(message.Content, "!function_call") && len(message.ToolCalls) == 0
	}
	if !kept {
		t.Fatal("the rejected reply was dropped")
	}
}

func TestRecoveryChangesPastTwoCorrections(t *testing.T) {
	defer func(before int) { Limits.SameStepPause = before }(Limits.SameStepPause)
	Limits.SameStepPause = 20 // this test is about the corrections, not the pause
	var wrote bool
	registry, err := NewToolRegistry(ToolFunc{
		ToolSpec: provider.ToolSpec{Name: "write_file"},
		Run: func(context.Context, json.RawMessage) (ToolResult, error) {
			wrote = true
			return ToolResult{Content: "saved"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	fault := provider.Event{TextDelta: `!function_call:{"call":"write_file","arguments":{}}`}
	p := &eventProvider{responses: [][]provider.Event{
		{fault}, {fault}, {fault}, {fault},
		{{TextDelta: "Writing the file.", ToolCalls: []provider.ToolCall{{ID: "bad", Name: "write_file", Arguments: []byte("{}")}}}},
		{{TextDelta: "Finished."}},
		{{ToolCalls: []provider.ToolCall{{ID: "edit", Name: "write_file", Arguments: []byte(`{"path":"a.txt","content":"created"}`)}}}},
	}}
	work := Agent{Provider: p, Tools: registry, Drive: true,
		Ready: func(context.Context) (string, bool, error) {
			t.Fatal("a rejected file call reached proof")
			return "", false, nil
		},
		Progress: func(context.Context, []provider.Message) (string, bool, error) {
			return "Task 1: create a file", !wrote, nil
		}}
	if _, err := work.RunTurn(context.Background(), nil, "create a file"); err != nil || !wrote {
		t.Fatalf("work did not reach proof: %v", err)
	}
	for i := 2; i < len(p.requests); i++ {
		if lastNote(p.requests[i]) == lastNote(p.requests[i-1]) {
			t.Fatalf("recovery repeated the same correction at %d: %s", i, lastNote(p.requests[i]))
		}
	}
}

func TestRepeatedActionFindsAnotherWayWithoutExecutingTwice(t *testing.T) {
	calls := 0
	registry, err := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "check"},
		Run: func(_ context.Context, args json.RawMessage) (ToolResult, error) {
			calls++
			return ToolResult{Content: string(args)}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	p := &eventProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "a", Name: "check", Arguments: []byte(`{"a":1,"b":2}`)}}}},
		{{ToolCalls: []provider.ToolCall{{ID: "b", Name: "check", Arguments: []byte(`{"b":2,"a":1}`)}}}},
		{{ToolCalls: []provider.ToolCall{{ID: "c", Name: "check", Arguments: []byte(`{"a":3}`)}}}},
	}}
	work := Agent{Provider: p, Tools: registry, Drive: true,
		Progress: func(context.Context, []provider.Message) (string, bool, error) {
			return "Open check", calls < 2, nil
		}}
	if _, err := work.RunTurn(context.Background(), nil, "finish"); err != nil || calls != 2 ||
		!strings.Contains(lastNote(p.requests[2]), "Their last results:") {
		t.Fatalf("did not recover from duplicate action: calls=%d err=%v", calls, err)
	}
}

// TestAPlainAnswerIsNotAFault covers the false positive that would break real
// work: an ordinary answer claims nothing and must pass.
func TestAPlainAnswerIsNotAFault(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{{{TextDelta: "The total is wrong because the discount is subtracted twice."}}}}
	a := &Agent{Provider: p, Tools: &ToolRegistry{tools: map[string]Tool{}}, Drive: true}
	if _, err := a.RunTurn(context.Background(), nil, "why is the total wrong?"); err != nil {
		t.Fatalf("an ordinary answer was treated as a fault: %v", err)
	}
	if len(p.requests) != 1 {
		t.Fatalf("an ordinary answer was sent back: %d requests", len(p.requests))
	}
}

// lastNote is Mr. Code's latest message to the model in a request.
func lastNote(req provider.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Note {
			return req.Messages[i].Content
		}
	}
	return ""
}

// A reply that shows a file with a "name" in it, or talks about a function
// call, is an answer; a call written as text is still caught.
func TestAnAnswerShowingJSONIsNotACall(t *testing.T) {
	for _, answer := range []string{
		"Here is the package.json:\n```json\n{\"name\": \"shop\", \"version\": \"1.0.0\"}\n```",
		"{\"name\": \"shop\", \"private\": true}",
		"The API returns function_call: {\"name\": \"x\"} when it wants a tool.",
		"Older clients send `!function_call:{...}` and Qwen writes `<|tool_call|>` first.",
		"A reply with <|tool_call|> in the middle of a sentence is only talk.",
		"In the OpenAI format a call looks like this, which is why the client parses it before running anything; the server sends it in pieces, so the client joins them first, then reads the name and the arguments, and only then calls the tool:\n```json\n{\"name\": \"get_weather\", \"arguments\": {\"city\": \"Dubai\"}}\n```\nThat is all the client needs. The rest of the reply carries the text, and the client shows it as it arrives, piece by piece, while the call waits until it is whole.",
	} {
		if name, ok := writtenToolCall(answer); ok {
			t.Errorf("taken for the call %q: %s", name, answer)
		}
	}
	for _, call := range []string{
		`!function_call:{"call": "write_file", "arguments": {"path": "a.go"}}`,
		"function_call: {\"name\": \"read_file\"}",
		"```json\n{\"name\": \"read_file\", \"arguments\": {\"path\": \"a.go\"}}\n```",
		`{"name": "run_command", "arguments": {"command": "ls"}}`,
	} {
		if _, ok := writtenToolCall(call); !ok {
			t.Errorf("missed: %s", call)
		}
	}
}

// A call written in any model's own format is caught when it names a tool of
// this turn; talk about calls, code shown as an example, and names that are
// not tools here are answers.
func TestACallWrittenInAnyModelsFormatIsCaught(t *testing.T) {
	tools := &ToolRegistry{tools: map[string]Tool{"run_command": nil, "read_file": nil}}
	tools.tools["run_command"] = ToolFunc{}
	tools.tools["read_file"] = ToolFunc{ToolSpec: provider.ToolSpec{Name: "read_file"}}
	for _, call := range []string{
		"I'll check the builder.\n\n<｜DSML｜ invoke name=\"run_command\">\n<｜DSML｜ parameter name=\"command\" string=\"true\">ls</｜DSML｜ parameter>\n</｜DSML｜ invoke>",
		"<｜tool▁calls▁begin｜><｜tool▁call▁begin｜>function<｜tool▁sep｜>read_file\n```json\n{\"path\":\"a.go\"}\n```",
		"<invoke name=\"read_file\"><parameter name=\"path\">a.go</parameter></invoke>",
		"<tool_call>\n{\"name\": \"run_command\", \"arguments\": {\"command\": \"ls\"}}\n</tool_call>",
		"<function=run_command>\n<parameter=command>ls</parameter>\n</function>",
		"<|tool_calls_section_begin|><|tool_call_begin|>functions.read_file:0<|tool_call_argument_begin|>{\"path\":\"a.go\"}",
		"<|start|>assistant<|channel|>commentary to=functions.run_command <|constrain|>json<|message|>{\"command\":\"ls\"}",
		"[TOOL_CALLS]run_command[ARGS]{\"command\": \"ls\"}",
		"[TOOL_CALLS] [{\"name\": \"read_file\", \"arguments\": {\"path\": \"a.go\"}}]",
	} {
		if name, ok := markedToolCall(call, tools); !ok || (name != "run_command" && name != "read_file") {
			t.Errorf("missed (%q): %s", name, call)
		}
	}
	// Main in a team has no run_command: its call is still a step.
	if name, ok := markedToolCall("<｜DSML｜ invoke name=\"write_file\">\n<｜DSML｜ parameter name=\"path\">a</｜DSML｜ parameter>\n</｜DSML｜ invoke>\n", tools); !ok || name != "write_file" {
		t.Errorf("a call to a tool that is not here was taken for an answer: %q", name)
	}
	if _, fault := (&Agent{Tools: tools}).detectFault("<tool_call>{\"name\": \"write_file\"}</tool_call>", nil, ""); !strings.Contains(fault, "not a tool of yours") || !strings.Contains(fault, "read_file") {
		t.Errorf("told: %q", fault)
	}
	for _, answer := range []string{
		"The parser reads `<invoke name=\"run_command\">` and turns it into a call.",
		"An example:\n```\n<tool_call>{\"name\": \"run_command\"}</tool_call>\n```\nThat is the Qwen format.",
		"<invoke name=\"deploy_site\">",
		"The tests passed; the function read_file returns the text.",
	} {
		if name, ok := markedToolCall(answer, tools); ok {
			t.Errorf("taken for the call %q: %s", name, answer)
		}
	}
}

// A reply whose call came as text is asked again, and the owner is told why.
func TestACallThatCameAsTextIsAskedAgain(t *testing.T) {
	ran, first := 0, 0
	tool := ToolFunc{ToolSpec: provider.ToolSpec{Name: "run_command"}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		ran++
		return ToolResult{Content: "ok"}, nil
	}}
	p := &eventProvider{responses: [][]provider.Event{
		{{TextDelta: "Checking.\n<｜DSML｜ invoke name=\"run_command\">\n</｜DSML｜ invoke>"}, {FinishReason: "stop"}},
		{{ToolCalls: []provider.ToolCall{{Index: &first, ID: "c1", Name: "run_command", Arguments: json.RawMessage(`{"command":"ls"}`)}}}, {FinishReason: "tool_calls"}},
		{{TextDelta: "Done."}, {FinishReason: "stop"}},
	}}
	told := ""
	a := &Agent{Provider: p, Tools: &ToolRegistry{tools: map[string]Tool{"run_command": tool}}, OnRecovery: func(s string) { told = s }}
	if _, err := a.RunTurn(context.Background(), nil, "check it"); err != nil {
		t.Fatal(err)
	}
	if ran != 1 || !strings.Contains(told, "came as text") || len(p.requests) != 3 || !strings.Contains(lastNote(p.requests[1]), "\"run_command\" tool call as text") {
		t.Fatalf("ran %d, told %q, requests %d", ran, told, len(p.requests))
	}
}

// A step Mr. Code answered with "send it again" (a plan the advisors read
// first) may be sent again unchanged: that is what was asked, not a loop.
func TestAStepAskedToBeSentAgainIsNotARepeat(t *testing.T) {
	calls := 0
	registry, err := NewToolRegistry(ToolFunc{ToolSpec: provider.ToolSpec{Name: "propose_plan"},
		Run: func(context.Context, json.RawMessage) (ToolResult, error) {
			if calls++; calls == 1 {
				return ToolResult{Content: "Not shown to the owner yet. Send the whole plan again.", NotRun: true}, nil
			}
			return ToolResult{Content: "Saved for the owner."}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	same := []byte(`{"plan":"# Mend\n- [ ] **1** hide Retry"}`)
	p := &eventProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "a", Name: "propose_plan", Arguments: same}}}},
		{{ToolCalls: []provider.ToolCall{{ID: "b", Name: "propose_plan", Arguments: same}}}},
		{{TextDelta: "The plan waits for you."}},
	}}
	work := Agent{Provider: p, Tools: registry, Drive: true,
		Progress: func(context.Context, []provider.Message) (string, bool, error) { return "Open plan", calls < 2, nil }}
	if _, err := work.RunTurn(context.Background(), nil, "mend it"); err != nil || calls != 2 {
		t.Fatalf("the plan sent again as asked was blocked: calls=%d err=%v", calls, err)
	}
}

// Another name for the same command is not another step; another command is.
func TestANewNameIsNotANewStep(t *testing.T) {
	step := func(args string) string {
		return string(sameStep(provider.ToolCall{Name: "run_command", Arguments: []byte(args)}))
	}
	if step(`{"command":"make","description":"Build"}`) != step(`{ "description":"Build once more", "command":"make" }`) {
		t.Error("a new name made it a new step")
	}
	if step(`{"command":"make"}`) == step(`{"command":"make test"}`) {
		t.Error("two commands read as one step")
	}
}
