package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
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
	asked := step("asked")
	asked[0].ToolCalls[0].Name = "ask_owner"
	told := step("told")
	told[1].Owner = true
	all = append(append(append(append(all, asked...), told...), note("2")), step("two")...)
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
	if got, want := read(onlyThisPart(all)), "build it | "+left+" | Here is the plan. | keep it blue | looking asked | result asked | looking told | result told | board 2 | looking two | result two"; got != want {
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
	// An answer that came during task 1 is there when its own task is at hand.
	for about, want := range map[string]bool{"2": true, provider.AboutAll: true, "3": false} {
		early := append(append([]provider.Message(nil), all[:3]...), note("1"))
		answer := step("advice")
		answer[1].About = []string{about}
		early = append(append(early, answer...), provider.Message{Role: "user", Note: true, Content: NotePrefix + "report", About: []string{about}}, note("2"))
		if got := read(onlyThisPart(early)); strings.Contains(got, "result advice") != want || strings.Contains(got, "report") != want {
			t.Fatalf("about %s, on task 2: %s", about, got)
		}
	}
	if now, _ := json.Marshal(all); string(now) != string(saved) {
		t.Fatal("the saved conversation changed")
	}
}

func TestAPlanThatDoesNotFitIsNeverSent(t *testing.T) {
	plan := strings.Repeat("a locked line\n", 1000)
	for name, a := range map[string]*Agent{
		"small model": {Instructions: "rules\n" + plan, ContextBytes: 13 << 10},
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
	// Room nobody declared: the provider's own no ends in the same question,
	// and what it was is a guess that never refuses the next try.
	t.Cleanup(func() { learnedRoom.Delete("undeclared-room") })
	full := []provider.Event{{FinishReason: "context_limit"}}
	p := &eventProvider{responses: [][]provider.Event{full, full, full}}
	a := &Agent{Provider: p, Model: "undeclared-room", Lock: plan, Instructions: plan, Tools: &ToolRegistry{tools: map[string]Tool{}}}
	_, err := a.RunTurn(context.Background(), nil, "work")
	var room *LockRoom
	if !errors.As(err, &room) || !room.Refused || strings.Contains(err.Error(), "has room for") || !strings.Contains(err.Error(), "Which model with more room") {
		t.Fatalf("%v after %d requests", err, len(p.requests))
	}
	if turn, err := (&Agent{Provider: &eventProvider{responses: [][]provider.Event{{{TextDelta: "ok"}}}}, Model: "undeclared-room", Lock: plan, Instructions: plan, Tools: &ToolRegistry{tools: map[string]Tool{}}}).RunTurn(context.Background(), nil, "again"); err != nil || turn.AssistantText != "ok" {
		t.Fatalf("a guess refused the model: %v", err)
	}
	for _, r := range p.requests {
		if !strings.Contains(r.Messages[0].Content, plan) {
			t.Fatal("the plan was cut")
		}
	}
}

// Only what is still true is sent: one board, the newest list of servers, and
// no refusal that was solved later. The saved chat keeps everything.
func TestOnlyWhatStillHoldsIsSent(t *testing.T) {
	note := func(text string, passing bool) provider.Message {
		return provider.Message{Role: "user", Note: true, Passing: passing, Content: NotePrefix + text}
	}
	step := func(id, tool, args, result string) []provider.Message {
		return []provider.Message{
			{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: id, Name: tool, Arguments: json.RawMessage(args)}}},
			{Role: "tool", ToolCallID: id, Content: result},
		}
	}
	history := []provider.Message{{Role: "user", Content: "build it"}, note("Your MCP servers and plugins, as of now:\nold list", false), note("Recorded proof:\nold board", false)}
	history = append(history, step("a", "propose_plan", `{"plan":"x"}`, "Tool error: solved refusal")...)
	history = append(history, step("b", "propose_plan", `{"plan":"y"}`, "Plan saved.")...)
	history = append(history, step("c", "edit_file", `{"path":"a"}`, "Tool error: open refusal")...)
	history = append(history, step("d", "edit_file", `{"path":"b"}`, "Edited b.")...)
	history = append(history, step("k", "edit_file", `{"path":"d","old":"1","new":"first change"}`, "Tool error: first change refused")...)
	history = append(history, step("l", "edit_file", `{"path":"d","old":"2","new":"other change"}`, "Edited d.")...)
	history = append(history, step("m", "edit_file", `{"path":"e","old":"wrong","new":"same change"}`, "Tool error: settled edit")...)
	history = append(history, step("n", "edit_file", `{"path":"e","old":"right","new":"same change"}`, "Edited e.")...)
	history = append(history, step("e", "run_command", `{"command":"one"}`, "Tool error: command refused")...)
	history = append(history, step("f", "run_command", `{"command":"two"}`, "fine")...)
	history = append(history, step("g", "delegate_task", `{"task_id":"3"}`, "Tool error: task 3 waits")...)
	history = append(history, step("h", "delegate_task", `{"task_id":"5"}`, "Task 5 is built.")...)
	history = append(history, step("i", "write_file", `{"path":"c"}`, "Tool error: still refused")...)
	history = append(history, step("j", "write_file", `{"path":"c"}`, "Tool error: refused again")...)
	history = append(history, note("board of last turn", true), provider.Message{Role: "assistant", Rejected: true, Content: "turned back"}, note("Shell 1 ended", false), note("Your MCP servers and plugins, as of now:\nnew list", false))
	asked := &eventProvider{responses: [][]provider.Event{{{TextDelta: "done"}}}}
	a := &Agent{Provider: asked, Model: "m", Tools: &ToolRegistry{}, Progress: func(context.Context, []provider.Message) (string, bool, error) { return "new board", false, nil }}
	turn, err := a.RunTurn(t.Context(), history, "go on")
	if err != nil {
		t.Fatal(err)
	}
	var sent, saved strings.Builder
	for _, m := range asked.requests[0].Messages {
		sent.WriteString(m.Content + "\n")
	}
	for _, m := range turn.Messages {
		saved.WriteString(m.Content + "\n")
	}
	for _, gone := range []string{"old list", "old board", "solved refusal", "settled edit", "board of last turn", "turned back"} {
		if strings.Contains(sent.String(), gone) {
			t.Errorf("still sent: %s", gone)
		}
		if !strings.Contains(saved.String(), gone) {
			t.Errorf("not saved any more: %s", gone)
		}
	}
	for _, stays := range []string{"build it", "Plan saved.", "open refusal", "first change refused", "command refused", "task 3 waits", "still refused", "refused again", "Shell 1 ended", "new list", "go on"} {
		if strings.Count(sent.String(), stays) != 1 {
			t.Errorf("sent %d times: %s", strings.Count(sent.String(), stays), stays)
		}
	}
}

// The same task number in two plans is two tasks.
func TestATaskIsNamedWithItsPlan(t *testing.T) {
	a := &Agent{PlanID: "new"}
	messages := []provider.Message{
		{Role: "user", Note: true, Part: "old/1", Content: "old board"},
		{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "x", Name: "read_file"}}}, {Role: "tool", ToolCallID: "x", Content: "old task one"},
		{Role: "user", Note: true, Part: a.ofPlan("1")[0], Content: "new board"},
	}
	for _, m := range onlyThisPart(messages) {
		if strings.Contains(m.Content, "old") {
			t.Fatalf("an old plan's step came back: %q", m.Content)
		}
	}
	if got := a.ofPlan(provider.AboutAll, ""); got[0] != provider.AboutAll || got[1] != "" {
		t.Fatal(got)
	}
}

// Work that goes on in a new turn still sends only the task at hand: a board
// left out keeps marking where its task's steps begin.
func TestAResumedTurnHoldsOnlyItsTask(t *testing.T) {
	task := func(id string) []provider.Message {
		return []provider.Message{
			{Role: "user", Note: true, Passing: true, Part: "plan/" + id, Content: NotePrefix + "board " + id},
			{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: id, Name: "read_file", Arguments: json.RawMessage(`{"path":"` + id + `"}`)}}},
			{Role: "tool", ToolCallID: id, Content: "steps of task " + id},
		}
	}
	history := append([]provider.Message{{Role: "user", Content: "build it"}}, append(task("1"), task("2")...)...)
	asked := &eventProvider{responses: [][]provider.Event{{{TextDelta: "done"}}}}
	a := &Agent{Provider: asked, Model: "m", Tools: &ToolRegistry{}, PlanID: "plan", Part: func() string { return "2" }, Progress: func(context.Context, []provider.Message) (string, bool, error) { return "board now", false, nil }}
	if _, err := a.RunTurn(t.Context(), history, "go on"); err != nil {
		t.Fatal(err)
	}
	var sent strings.Builder
	for _, m := range asked.requests[0].Messages {
		sent.WriteString(m.Content + "\n")
	}
	if text := sent.String(); strings.Contains(text, "steps of task 1") || !strings.Contains(text, "steps of task 2") || strings.Contains(text, "board 1") || strings.Contains(text, "board 2") {
		t.Fatal(text)
	}
}

// A refusal answered in this turn stays until the turn ends, so what was sent
// already does not change under the provider.
func TestARefusalLeavesOnlyBetweenTurns(t *testing.T) {
	var history []provider.Message
	for id, result := range map[string]string{"a": "Tool error: no", "b": "saved"} {
		at := map[string]int{"a": 0, "b": 2}[id]
		for len(history) < 4 {
			history = append(history, provider.Message{})
		}
		history[at] = provider.Message{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: id, Name: "propose_plan", Arguments: json.RawMessage(`{"plan":"` + id + `"}`)}}}
		history[at+1] = provider.Message{Role: "tool", ToolCallID: id, Content: result}
	}
	if len(stillTrue(history, 2)) != 4 || len(stillTrue(history, 4)) != 2 {
		t.Fatalf("mid-turn %d, next turn %d", len(stillTrue(history, 2)), len(stillTrue(history, 4)))
	}
}

// A plan sent whole again leaves its older copy out of the next turns. Changes
// sent later never do: the whole one is still needed.
func TestAnOlderCopyOfAPlanLeaves(t *testing.T) {
	long := strings.Repeat("a line of the plan. ", 400)
	step := func(id, field string) []provider.Message {
		args, _ := json.Marshal(map[string]string{field: id + long})
		return []provider.Message{{Role: "assistant", Replay: &provider.Replay{}, ToolCalls: []provider.ToolCall{{ID: id, Name: "propose_plan", Arguments: args}}}, {Role: "tool", ToolCallID: id, Content: "saved"}}
	}
	history := slices.Concat(step("first", "plan"), step("second", "plan"), step("third", "changes"))
	sent := stillTrue(history, len(history))
	if len(sent) != 6 || strings.Contains(string(sent[0].ToolCalls[0].Arguments), long) || sent[0].Replay != nil {
		t.Fatalf("the older copy still goes along: %d", len(sent))
	}
	for _, i := range []int{2, 4} {
		if !strings.Contains(string(sent[i].ToolCalls[0].Arguments), long) {
			t.Fatalf("message %d lost what is still needed", i)
		}
	}
	if !strings.Contains(string(history[0].ToolCalls[0].Arguments), long) {
		t.Fatal("the saved chat was changed")
	}
	if same := stillTrue(history, 0); !strings.Contains(string(same[0].ToolCalls[0].Arguments), long) {
		t.Fatal("it changed in the middle of a turn")
	}
}

// The card of where things stand is in every request of its turn, once, before
// the owner's words, and never in the saved chat.
func TestTheCardIsSentAndNeverSaved(t *testing.T) {
	var ran []string
	tools, _ := NewToolRegistry(roomTool("read_file", "reads", &ran))
	asked := &eventProvider{responses: [][]provider.Event{{{ToolCalls: []provider.ToolCall{{ID: "a", Name: "read_file", Arguments: json.RawMessage(`{}`)}}, FinishReason: "tool_calls"}}, {{TextDelta: "done"}}}}
	a := &Agent{Provider: asked, Model: "m", Tools: tools, Here: "Here\n- No plan is open."}
	turn, err := a.RunTurn(t.Context(), []provider.Message{{Role: "user", Content: "hello"}, {Role: "assistant", Content: "hi"}}, "what now?")
	if err != nil || len(asked.requests) != 2 {
		t.Fatalf("%d requests, %v", len(asked.requests), err)
	}
	for _, request := range asked.requests {
		if m := request.Messages; m[2].Content != NotePrefix+"Here\n- No plan is open." || m[3].Content != "what now?" {
			t.Fatalf("%+v", m)
		}
	}
	for _, m := range turn.Messages {
		if strings.Contains(m.Content, "No plan is open") {
			t.Fatal("the card was saved")
		}
	}
	summed := a.withHere([]provider.Message{{Role: "user"}, {Role: "user", Summary: true}, {Role: "assistant"}})
	if len(summed) != 4 || !strings.HasPrefix(summed[2].Content, NotePrefix) {
		t.Fatalf("after a summary: %+v", summed)
	}
}

// A file read again is sent once: its older copies are a line from the next
// turn on, and a part no later read covers stays.
func TestAFileReadAgainIsSentOnce(t *testing.T) {
	long := strings.Repeat("x", 500)
	step := func(id, args string) []provider.Message {
		return []provider.Message{
			{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: id, Name: "read_file", Arguments: []byte(args)}}},
			{Role: "tool", ToolCallID: id, Content: id + long},
		}
	}
	var history []provider.Message
	for _, m := range [][]provider.Message{step("whole1", `{"path":"a.go"}`), step("part", `{"path":"a.go","offset":3}`), step("tail", `{"path":"b.go","offset":9}`), step("whole2", `{"path":"a.go"}`), step("b", `{"path":"b.go","offset":1}`)} {
		history = append(history, m...)
	}
	for earlier, want := range map[int]string{len(history): "part tail whole2 b", 0: "whole1 part tail whole2 b"} {
		var got []string
		for _, m := range stillTrue(history, earlier) {
			if m.Role == "tool" && strings.Contains(m.Content, long) {
				got = append(got, m.ToolCallID)
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("earlier %d: whole copies of %v, want %s", earlier, got, want)
		}
	}
	if !strings.Contains(history[1].Content, long) {
		t.Error("the saved chat was changed")
	}
}

// A skill opened before the task, or before a summary, is still sent, once, and
// what fits a file is said once while the model has it.
func TestOpenedSkillsStayAndWhatFitsIsSaidOnce(t *testing.T) {
	call := func(id, name, args string) provider.Message {
		return provider.Message{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: json.RawMessage(args)}}}
	}
	history := []provider.Message{
		{Role: "user", Content: "Build it."},
		{Role: "user", Note: true, Part: "plan", Content: NotePrefix + "planning"},
		call("1", "use_skill", `{"name":"look"}`),
		{Role: "tool", ToolCallID: "1", Content: "Skill look (device)\nQUIET COLORS"},
		call("2", "use_skill", `{"search":"look"}`),
		{Role: "tool", ToolCallID: "2", Content: "FOUND ONLY"},
	}
	count := func(messages []provider.Message, words string) (n int) {
		for _, m := range messages {
			n += strings.Count(m.Content, words)
		}
		return n
	}
	a := &Agent{Part: func() string { return "" }}
	task := append(slices.Clone(history), provider.Message{Role: "user", Note: true, Part: "1", Content: NotePrefix + "task 1"})
	summed := append(slices.Clone(history), provider.Message{Role: "user", Note: true, Summary: true, Content: NotePrefix + "Summary"})
	for name, messages := range map[string][]provider.Message{"before it": history, "in a task": task, "after a summary": summed} {
		sent := a.sentOf(messages)
		if count(sent, "QUIET COLORS") != 1 || name != "before it" && count(sent, "FOUND ONLY") != 0 {
			t.Errorf("%s: %+v", name, sent)
		}
	}
	again := append(slices.Clone(task), call("3", "use_skill", `{"name":"look"}`), provider.Message{Role: "tool", ToolCallID: "3", Content: "Skill look (device)\nQUIET COLORS"})
	if n := count(a.sentOf(again), "QUIET COLORS"); n != 1 {
		t.Errorf("opened again, sent %d times", n)
	}
	a.Fits = func(path string, said func(string) bool) []string {
		if said("RULES OF " + path) {
			return nil
		}
		return []string{"RULES OF " + path}
	}
	calls := []provider.ToolCall{{Name: "batch_read", Arguments: json.RawMessage(`{"paths":["a.css:1-20","a.css"]}`)}, {Name: "run_command", Arguments: json.RawMessage(`{"path":"b.css"}`)}}
	fits := a.fitsNow(task, calls)
	if fits != "RULES OF a.css" {
		t.Errorf("said %q", fits)
	}
	if more := a.fitsNow(append(task, provider.Message{Role: "user", Note: true, Content: NotePrefix + fits}), calls); more != "" {
		t.Errorf("said twice: %q", more)
	}
}
