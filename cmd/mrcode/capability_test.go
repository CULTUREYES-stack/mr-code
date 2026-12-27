package main

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// ownRecords gives a test an empty record of its own.
func ownRecords(t *testing.T) *modelRecords {
	t.Helper()
	home := t.TempDir()
	useHome(func(name, value string) { t.Setenv(name, value) }, home)
	return openModelRecords()
}

func TestARecordTellsTheModelFromItsProvider(t *testing.T) {
	first := &model{modelName: "x", baseURL: "https://a.test/v1", seen: ownRecords(t)}
	second := &model{modelName: "x", baseURL: "https://b.test/v1", seen: openModelRecords()}
	first.heardReply(agent.ReplyEnd{Model: "x", Reported: "x-0901", ServedBy: "Acme", Calls: 1, Usage: provider.Usage{PromptTokens: 900}})
	first.heardReply(agent.ReplyEnd{Model: "x", Lost: true})
	first.heardReply(agent.ReplyEnd{Model: "x", Err: errors.New("busy")})
	first.heardReply(agent.ReplyEnd{Model: "x", Err: context.Canceled})
	second.heardReply(agent.ReplyEnd{Model: "x", Calls: 1})
	first.heardReply(agent.ReplyEnd{Model: "x", StoodIn: &provider.Backup{Place: "https://c.test/v1", Model: "spare"}, Calls: 1})

	again := openModelRecords()
	at := again.of("Main", "https://a.test/v1", "x")
	if at.Answers != 2 || at.lost() != 1 || len(at.Failed) != 1 || at.Largest != 900 || at.Reported["x-0901"] != 1 || at.ServedBy["Acme"] != 1 {
		t.Fatalf("%+v", at)
	}
	if other := again.of("Main", "https://b.test/v1", "x"); other.Answers != 1 || other.lost() != 0 {
		t.Fatalf("the same name at another provider was mixed in: %+v", other)
	}
	if spare := again.of("Main", "https://c.test/v1", "spare"); spare.Answers != 1 {
		t.Fatalf("the backup's answer was not its own: %+v", spare)
	}
	data, err := os.ReadFile(again.path)
	if err != nil || strings.Contains(string(data), "busy") {
		t.Fatalf("%v %s", err, data)
	}
}

// A refusal, an outage, an empty balance and another model answering are each
// told apart, and none of them counts as a lost step.
func TestWhatStoppedACallIsNamed(t *testing.T) {
	m := &model{modelName: "x", baseURL: "https://a.test/v1", seen: ownRecords(t)}
	for want, r := range map[string]agent.ReplyEnd{
		"busy or at its limit":      {Err: &provider.Busy{Err: errors.New("later")}},
		"out of credit":             {Err: errors.New("provider returned HTTP 402: pay")},
		"not allowed":               {Err: errors.New("provider returned HTTP 403: no")},
		"not offered":               {Err: errors.New("provider returned HTTP 404: none")},
		"request refused":           {Err: errors.New("provider returned HTTP 400: bad")},
		"network or provider error": {Err: errors.New("connection reset")},
		"refused by its policy":     {Finish: "content_filter"},
	} {
		r.Model = "x"
		m.heardReply(r)
		if got := m.seen.of("Main", m.baseURL, "x").Failed[want]; got != 1 {
			t.Errorf("%s: counted %d", want, got)
		}
	}
	m.heardReply(agent.ReplyEnd{Model: "x", Reported: "y", Calls: 1})
	if seen := m.seen.of("Main", m.baseURL, "x"); seen.lost() != 0 || seen.Answers != 1 {
		t.Fatalf("%+v", seen)
	}
	if got := m.builderServed(); got != "Main: x · answered as y · from a.test" {
		t.Fatal(got)
	}
}

func TestWhatIsSaidSeenAndUnknownStayApart(t *testing.T) {
	m := &model{modelName: "x", baseURL: "https://a.test/v1", seen: ownRecords(t)}
	if got := strings.Join(m.capabilityOf("Main", "x").lines(), "\n"); !strings.Contains(got, "says nothing of it") || !strings.Contains(got, "Not known: its memory, its longest reply, its price, tools, several tools at once, thinking, pictures") {
		t.Fatal(got)
	}
	m.modelCatalog = []openai.Model{{ID: "x", ContextLength: 5000, MaxOutput: 900, Supports: []string{"temperature"}}}
	c := m.capabilityOf("Coder", "x")
	if got := strings.Join(c.lines(), "\n"); !c.noTools || !strings.Contains(got, "5000 tokens of memory, replies of up to 900 tokens, no tools") {
		t.Fatal(got)
	}
	// What was seen working, in any role, outweighs the list.
	m.seen.change("Main", m.baseURL, "x", func(r *modelRecord) { r.Answers, r.Calls = 1, 1 })
	if m.capabilityOf("Coder", "x").noTools {
		t.Fatal("a model seen using tools is still taken to have none")
	}
}

// The owner decides whether a model listed without tools builds, and is
// asked once in a turn.
func TestAModelListedWithoutToolsBuildsOnlyOnTheOwnersWord(t *testing.T) {
	for _, yes := range []bool{true, false} {
		m, _ := workerModel(t, workerBlueprint)
		m.seen = ownRecords(t)
		asked := 0
		m.project.ApproveCommand = func(ctx context.Context, action, detail string) (bool, error) {
			if action == "Assign model" && strings.Contains(detail, "Model: coder\nIts provider lists it without tools") {
				asked++
				return yes, nil
			}
			return approveAll(ctx, action, detail)
		}
		registry, err := agent.NewToolRegistry(m.project.Tools()...)
		if err != nil {
			t.Fatal(err)
		}
		m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
		m.modelName, m.coderModel = "main", "coder"
		m.modelCatalog = []openai.Model{{ID: "coder", Supports: []string{"temperature"}}}
		reached, main, heard := 0, 0, ""
		work := agent.Agent{Model: "main", Tools: registry, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
			if request.Model == "coder" {
				reached++
				return &scriptStream{events: []provider.Event{{TextDelta: "I cannot open the file."}}}, nil
			}
			main++
			heard = request.Messages[len(request.Messages)-1].Content
			if main <= 2 {
				return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "d", Name: "delegate_task", Arguments: []byte(`{"task_id":"1","model_id":"","instructions":"Go ` + strings.Repeat("on", main) + `."}`)}}}}}, nil
			}
			return &scriptStream{events: []provider.Event{{TextDelta: "NEEDS_OWNER: choose another Coder?"}}}, nil
		})}
		m.drivePlan(&work, m.readSpec())
		if _, err := m.runOrchestra(context.Background(), &work, nil, "finish", nil); err != nil {
			t.Fatal(err)
		}
		if asked != 1 || (reached > 0) != yes || !yes && !strings.Contains(heard, "Only the owner changes a model") {
			t.Fatalf("yes=%t: asked %d times, reached the Coder %d times; Main heard %q", yes, asked, reached, heard)
		}
	}
}

// An ordinary Coder, whose checks fail now and then, changes nothing in what
// Main is told.
func TestAnOrdinaryCoderAddsNothingToTheInstructions(t *testing.T) {
	m := &model{modelName: "main", coderModel: "coder", baseURL: "https://a.test/v1", seen: ownRecords(t)}
	m.seen.change("Coder", m.baseURL, "coder", func(r *modelRecord) {
		r.Answers, r.Steps, r.Handoffs = 50, strings.Repeat(".", 48)+"xc", "x..x..x..."
	})
	if got := m.teamMethod() + m.coderMethod("coder"); got != "" {
		t.Fatal(got)
	}
	// Nor does a Coder nobody has seen yet; the card says so to the owner.
	m.coderModel = "new"
	if got := m.teamMethod() + m.coderMethod("new"); got != "" {
		t.Fatal(got)
	}
	// One that holds less costs one short line.
	m.modelCatalog = []openai.Model{{ID: "main", ContextLength: 1000000}, {ID: "new", ContextLength: 200000}}
	if got := m.teamMethod(); !strings.Contains(got, "holds less") || len(got) > 200 {
		t.Fatalf("%d characters: %s", len(got), got)
	}
}

// A small model with a poor record and a large one with a good record get
// another way of working, and the very same requirements, checks and models.
func TestTheSameProofForASmallAndALargeModel(t *testing.T) {
	type outcome struct{ checks, instructions string }
	run := func(small bool) outcome {
		m, _ := workerModel(t, "- [ ] **1** Fix content\n  touches: a.txt\n  scope: a.txt holds corrected.\n  check: "+holdsCorrected+"\n")
		m.seen = ownRecords(t)
		m.project.ApproveCommand = approveAll
		registry, err := agent.NewToolRegistry(m.project.Tools()...)
		if err != nil {
			t.Fatal(err)
		}
		m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
		m.modelName, m.coderModel = "main", "coder"
		place, size := m.baseURL, 1000000
		if small {
			size = 60000
		}
		m.modelCatalog = []openai.Model{{ID: "main", ContextLength: 1000000}, {ID: "coder", ContextLength: size}}
		m.contextLimits = map[string]int{"main": 1000000, "coder": size}
		m.seen.change("Coder", m.baseURL, "coder", func(r *modelRecord) {
			r.Answers, r.Calls, r.Steps, r.Handoffs = 20, 20, "....", ".."
			if small {
				r.Steps, r.Handoffs = "x.x.x", "xx"
			}
		})
		call := func(id, name, args string) provider.Event {
			return provider.Event{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: []byte(args)}}}
		}
		script := []struct {
			model string
			event provider.Event
		}{
			{"main", call("a", "delegate_task", `{"task_id":"1","model_id":"","instructions":"Write corrected."}`)},
			{"coder", call("b", "write_file", `{"path":"a.txt","content":"nearly\n"}`)},
			{"coder", provider.Event{TextDelta: "READY: written."}},
			{"main", call("c", "delegate_task", `{"task_id":"1","model_id":"","instructions":"The check failed. Write corrected."}`)},
			{"coder", call("d", "write_file", `{"path":"a.txt","content":"corrected\n"}`)},
			{"coder", provider.Event{TextDelta: "READY: written."}},
			{"main", provider.Event{TextDelta: "Done."}},
		}
		asked := 0
		var checks []string
		work := agent.Agent{Model: "main", Tools: registry, OnReply: m.heardReply, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
			if asked >= len(script) || request.Model != script[asked].model {
				t.Fatalf("small=%t: request %d went to %s", small, asked, request.Model)
			}
			asked++
			return &scriptStream{events: []provider.Event{script[asked-1].event}}, nil
		})}
		m.drivePlan(&work, m.readSpec())
		told := work.OnToolCall
		work.OnToolCall = func(c provider.ToolCall) {
			if c.Name == "run_command" {
				checks = append(checks, string(c.Arguments))
			}
			if told != nil {
				told(c)
			}
		}
		if _, err := m.runOrchestra(context.Background(), &work, nil, "finish", nil); err != nil {
			t.Fatal(err)
		}
		board, _ := m.evaluateSpec(context.Background(), m.readSpec())
		if board.Proven != 1 || m.modelName != "main" || m.coderModel != "coder" {
			t.Fatalf("small=%t: %s, team %s and %s", small, board.Summary(), m.modelName, m.coderModel)
		}
		if marks := m.seen.of("Coder", m.baseURL, "coder").Handoffs; !strings.HasSuffix(marks, "x.") || len(marks) != 4 || m.baseURL != place || len(m.teamPlaces) != 0 {
			t.Fatalf("the two checks were not recorded: %q", marks)
		}
		return outcome{strings.Join(checks, "\n"), work.Instructions}
	}
	small, large := run(true), run(false)
	if small.checks != large.checks || small.checks == "" {
		t.Fatalf("the proof changed with the model:\n%s\n---\n%s", small.checks, large.checks)
	}
	for _, line := range []string{"one small step at a time", "only the files and lines it needs"} {
		if !strings.Contains(small.instructions, line) || strings.Contains(large.instructions, line) {
			t.Fatalf("%q: small %t, large %t", line, strings.Contains(small.instructions, line), strings.Contains(large.instructions, line))
		}
	}
}

func TestTheRecordIsShownWhereModelsAreChosenAndUsed(t *testing.T) {
	m := &model{modelName: "main", coderModel: "coder", judgeModels: []string{"main"}, baseURL: "https://a.test/v1", seen: ownRecords(t), busy: true}
	m.heardReply(agent.ReplyEnd{Role: "Coder", Model: "coder", Reported: "coder-0901", ServedBy: "Acme", Calls: 1})
	team := strings.Join(m.teamShown(), "\n")
	if !strings.Contains(team, "Coder coder: 0 of its last 1 steps lost") || !strings.Contains(team, "Main main: not seen at work yet") || !strings.Contains(team, "no second opinion") {
		t.Fatal(team)
	}
	m.pickerAssignment = "/orchestra"
	if got := m.pickerDetail(openai.Model{ID: "coder"}); !strings.Contains(got, "0 of its last 1 steps lost") {
		t.Fatal(got)
	}
	m.pickerAssignment = "/advisor"
	if got := m.pickerDetail(openai.Model{ID: "coder"}); strings.Contains(got, "steps lost") {
		t.Fatalf("a Coder's record was shown for an advisor: %s", got)
	}
	board := taskBoard{Total: 1, NextID: "1", Pending: true, Rows: []taskRow{{ID: "1", Name: "Go", State: "open"}}}
	for _, view := range [][]string{m.taskLines(board, 200, 9), m.boardView(board, 200)} {
		if got := strings.Join(view, "\n"); !strings.Contains(got, "Coder: coder · answered as coder-0901 · served by Acme") {
			t.Fatal(got)
		}
	}
	m.board, m.blueprintLocked = board, true
	if got := m.remoteTask().Served; got != "Coder: coder · answered as coder-0901 · served by Acme" {
		t.Fatalf("the phone's task says %q", got)
	}
	m.teamMenu()
	if m.menu == nil || !slices.ContainsFunc(m.menu.items, func(item menuItem) bool { return item.label == "What each has shown" }) {
		t.Fatal("/team does not offer the record")
	}
}

// Main hears once what it cannot do itself: no pictures, little room.
func TestMainHearsWhatItCannotDo(t *testing.T) {
	m := testModel()
	m.modelName = "small"
	m.teamPlaces = map[string]backupModel{"small": {Context: 32000, Inputs: []string{"text"}}}
	if got := m.teamMethod(); !strings.Contains(got, "no pictures") || !strings.Contains(got, "hold little") {
		t.Fatal(got)
	}
	m.teamPlaces["small"] = backupModel{Context: 200000, Inputs: []string{"text", "image"}}
	if got := m.teamMethod(); got != "" {
		t.Fatal(got)
	}
}
