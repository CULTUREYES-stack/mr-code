package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"

	tea "github.com/charmbracelet/bubbletea"
)

type orchestraScript func(provider.Request) (provider.Stream, error)

func (s orchestraScript) Stream(_ context.Context, request provider.Request) (provider.Stream, error) {
	return s(request)
}

func TestOrchestraMainVerifiesAfterCoderAndKeepsWorkingOnFailure(t *testing.T) {
	check := holdsCorrected
	blueprint := `- [ ] **1** Fix content
  touches: a.txt
  scope: Set the content of a.txt to corrected and a newline.
  check: ` + check
	m, root := workerModel(t, blueprint)
	m.project.ApproveCommand = approveAll
	m.headless = true
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, err = agent.NewToolRegistry(projectTools.Lookup("read_file"))
	if err != nil {
		t.Fatal(err)
	}
	m.modelCatalog, m.coderModel = []openai.Model{{ID: "coder"}}, "coder"
	m.specialists = map[string]string{"debugging": "specialist"}
	var assignments int
	approve := m.project.ApproveCommand
	m.project.ApproveCommand = func(ctx context.Context, action, detail string) (bool, error) {
		if action == "Assign model" {
			assignments++
		}
		return approve(ctx, action, detail)
	}
	call := func(id, name, args string) provider.Event {
		return provider.Event{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: []byte(args)}}}
	}
	steps := []struct {
		model, expected string
		event           provider.Event
	}{
		{"main", "Current task 1", call("a", "consult_specialist", `{"role":"debugging","question":"What should the content be?"}`)},
		{"specialist", "What should the content be?", provider.Event{TextDelta: "Use the exact word corrected."}},
		{"main", "Use the exact word corrected.", call("b", "delegate_task", `{"task_id":"1","model_id":"coder","instructions":"Set the line to corrected."}`)},
		// An empty reply is asked for again, in the Coder as in every role.
		{"coder", "Set the line to corrected.", provider.Event{FinishReason: "stop"}},
		{"coder", "Your last reply was empty", call("c", "write_file", `{"path":"unapproved.txt","content":"incorrect"}`)},
		{"coder", "cannot edit unapproved.txt", provider.Event{TextDelta: "READY: Please check the current file."}},
		// The report reaches Main first; the check runs once, when Main starts it.
		{"main", "READY: Please check the current file.", call("k", "check_task", `{"task_id":"1"}`)},
		{"main", "exit status 1", call("d", "delegate_task", `{"task_id":"1","model_id":"coder","instructions":"The content check failed. Update a.txt to the required line."}`)},
		{"coder", "The content check failed.", call("e", "write_file", `{"path":"a.txt","content":"corrected\n"}`)},
		{"coder", "Wrote a.txt", provider.Event{TextDelta: "READY: The scoped edit is in place."}},
		{"main", "READY: The scoped edit is in place.", call("l", "check_task", `{"task_id":"1"}`)},
		{"main", "Nothing missing: the closing report", provider.Event{TextDelta: "The line is corrected."}},
	}
	var requests, checks int
	var one sync.Mutex
	work := agent.Agent{Model: "main", Tools: projectTools, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		one.Lock()
		defer one.Unlock()
		if request.Model == "main" && (requests == 1 || requests == 2) && !strings.Contains(requestText(request), "Use the exact word corrected.") {
			return sayStep("The specialist is still reading.") // the answer comes by itself
		}
		if requests >= len(steps) {
			t.Fatalf("unexpected extra request to %s", request.Model)
		}
		step := steps[requests]
		requests++
		var context strings.Builder
		for _, message := range request.Messages {
			context.WriteString(message.Content)
		}
		if request.Model != step.model || !strings.Contains(context.String(), step.expected) {
			t.Fatalf("request %d should reach %s with %q, got %s: %s", requests, step.model, step.expected, request.Model, context.String())
		}
		// The second handoff reaches a Coder that remembers the first.
		if step.model == "coder" && strings.Contains(context.String(), "The content check failed.") && !strings.Contains(context.String(), "Set the line to corrected.") {
			t.Fatalf("the Coder forgot its earlier handoff: %s", context.String())
		}
		for _, tool := range request.Tools {
			// Advisors only read; the Coder edits and runs commands through
			// the same gate as Main.
			if (tool.Name == "run_command" || tool.Name == "write_file" || tool.Name == "edit_file") && request.Model == "specialist" {
				t.Fatalf("model %s received tool %s", request.Model, tool.Name)
			}
		}
		return &scriptStream{events: []provider.Event{step.event}}, nil
	})}
	work.OnToolCall = func(call provider.ToolCall) {
		if call.Name != "run_command" {
			return
		}
		checks++
		command, ok := commandFromArgs(call.Arguments)
		if !ok || command != check || requests != 7 && requests != 11 {
			t.Fatalf("check ran without Main starting it: request %d, %q", requests, command)
		}
	}
	job, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	history, lock, err := m.prepareProjectFlow(&work, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	var roles []string
	turn, err := m.runOrchestra(context.Background(), &work, history, "Finish the task.", func(event agent.JudgeEvent) {
		roles = append(roles, event.Role+"/"+event.Kind)
	})
	if got := strings.Join(roles, ", "); got != "Specialist · debugging/start, Specialist · debugging/say, Coder/start, Coder/end, Mr. Code/verify, Coder/start, Coder/end, Mr. Code/verify" {
		t.Fatalf("the user did not see the handoffs and verification in order: %s", got)
	}
	status, step := m.finishPlan(context.Background(), job, &turn, &err)
	if assignments != 0 || m.coderModel != "coder" {
		t.Fatalf("the owner's own Coder was asked for again or changed: approvals=%d, Coder=%q", assignments, m.coderModel)
	}
	if err != nil || checks != 2 || requests != len(steps) || step != "close" || status != "1/1 proven · closed" {
		t.Fatalf("unexpected outcome: %s, %s, %d requests, %d checks, %v", status, step, requests, checks, err)
	}
	if _, err := os.Stat(filepath.Join(root, "unapproved.txt")); !os.IsNotExist(err) {
		t.Fatalf("Coder bypassed the locked task scope: %v", err)
	}
	paths, err := m.evidenceFiles(job.ID)
	// Newest first: the final proof, Main's passing check, the failing one.
	if err != nil || len(paths) != 3 {
		t.Fatalf("expected three receipts in the shared job: %v, %v", paths, err)
	}
	for i, want := range []string{"passed", "passed", "failed"} {
		data, err := os.ReadFile(paths[i])
		var run provider.Execution
		if err != nil || json.Unmarshal(data, &run) != nil || run.Task != "1" || run.Command != check || run.Status != want {
			t.Fatalf("wrong proof for %s: %+v, %v", want, run, err)
		}
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	// Proven at 100%, the plan closed itself: nothing is left to resume, and
	// the next request starts a new plan.
	if open := m.readSpec(); open.ID != "" {
		t.Fatalf("a proven plan stayed open: %s", open.ID)
	}
}

// The Coder's report is a step of its own: it ends the handoff and reaches Main
// also beside other steps, and Main hears when the step before it failed.
func TestTheCodersReportEndsItsPart(t *testing.T) {
	step := func(name string, args map[string]string) provider.ToolCall {
		data, _ := json.Marshal(args)
		return provider.ToolCall{Name: name, Arguments: data}
	}
	look := step("run_command", map[string]string{"command": "git --version"})
	fails := step("run_command", map[string]string{"command": "git hash-object missing.txt"})
	done := step(reportToMain, map[string]string{"report": "a.txt is written."})
	for name, test := range map[string]struct {
		replies []provider.Event // after the file is written, over and over
		at      int              // the reply that ends the handoff
		want    string
		without string
	}{
		"alone":         {[]provider.Event{{ToolCalls: []provider.ToolCall{look}}, {TextDelta: "All satisfied.", ToolCalls: []provider.ToolCall{done}}}, 2, "Coder coder: READY: a.txt is written.", "did not pass"},
		"beside a step": {[]provider.Event{{ToolCalls: []provider.ToolCall{look, done}}}, 1, "Coder coder: READY: a.txt is written.", "did not pass"},
		"after a failure": {[]provider.Event{{ToolCalls: []provider.ToolCall{fails, done}}}, 1,
			"READY: a.txt is written.\nIts last step before the report did not pass: run_command git hash-object missing.txt", ""},
		"an empty one is asked again": {[]provider.Event{{ToolCalls: []provider.ToolCall{step(reportToMain, map[string]string{"report": " "})}}, {ToolCalls: []provider.ToolCall{done}}}, 2, "READY: a.txt is written.", ""},
		"cannot go on": {[]provider.Event{{ToolCalls: []provider.ToolCall{step(reportToMain, map[string]string{"report": "Half is written.", "needs_main": "b.txt is not in the task"})}}}, 1,
			"NEEDS_MAIN: b.txt is not in the task\nHalf is written.", "READY"},
		"in words": {[]provider.Event{{TextDelta: "READY: in words."}}, 1, "Coder coder: READY: in words.", ""},
	} {
		t.Run(name, func(t *testing.T) {
			m, _ := workerModel(t, oneNote)
			m.project.ApproveCommand = approveAll
			m.headless = true
			m.modelCatalog, m.coderModel = []openai.Model{{ID: "coder"}}, "coder"
			registry, err := agent.NewToolRegistry(m.project.Tools()...)
			if err != nil {
				t.Fatal(err)
			}
			stop := errors.New("seen")
			var mu sync.Mutex
			coder, handed, heard := 0, false, ""
			work := agent.Agent{Model: "main", Tools: registry, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
				mu.Lock()
				defer mu.Unlock()
				if request.Model == "coder" {
					coder++
					if coder == 1 {
						return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "w", Name: "write_file", Arguments: []byte(`{"path":"a.txt","content":"corrected\n"}`)}}}}}, nil
					}
					if coder > 12 {
						return nil, errors.New("the Coder goes in a circle")
					}
					event := test.replies[(coder-2)%len(test.replies)]
					event.ToolCalls = slices.Clone(event.ToolCalls)
					for i := range event.ToolCalls {
						event.ToolCalls[i].ID = fmt.Sprintf("s%d-%d", coder, i)
					}
					return &scriptStream{events: []provider.Event{event}}, nil
				}
				if !handed {
					handed = true
					return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "d", Name: "delegate_task", Arguments: []byte(`{"task_id":"1","instructions":"Write it."}`)}}}}}, nil
				}
				heard = requestText(request)
				return nil, stop
			})}
			j, err := m.loadJob()
			if err != nil {
				t.Fatal(err)
			}
			m.drivePlan(&work, j.Spec)
			ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
			defer cancel()
			_, err = m.runOrchestra(ctx, &work, nil, "finish the job", func(agent.JudgeEvent) {})
			if coder != test.at+1 || !strings.Contains(heard, test.want) || test.without != "" && strings.Contains(heard[strings.LastIndex(heard, "Coder coder:"):], test.without) {
				t.Fatalf("the Coder was asked %d times, want %d, %v; Main heard: %.1200s", coder, test.at+1, err, heard[max(0, len(heard)-1200):])
			}
		})
	}
}

// A Coder that fails goes back to Main, which decides the next step; the
// turn does not end on it.
func TestCoderFailureGoesBackToMain(t *testing.T) {
	m, root := workerModel(t, "- [ ] **1** Fix content\n  touches: a.txt\n  scope: a.txt holds corrected.\n  check: "+holdsCorrected+"\n")
	m.project.ApproveCommand = approveAll
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(projectTools.Lookup("read_file"))
	m.coderModel = "coder"
	call := func(id, name, args string) []provider.Event {
		return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: []byte(args)}}}}
	}
	coderRequests, mainSawFailure := 0, false
	main := [][]provider.Event{
		call("a", "delegate_task", `{"task_id":"1","model_id":"","instructions":"Write corrected to a.txt."}`),
		call("b", "delegate_task", `{"task_id":"1","model_id":"","instructions":"Try again: write corrected to a.txt."}`),
		call("k", "check_task", `{"task_id":"1"}`),
		{{TextDelta: "Task 1 is done."}},
	}
	coder := [][]provider.Event{
		call("c", "write_file", `{"path":"a.txt","content":"corrected\n"}`),
		{{TextDelta: "READY: written."}},
	}
	var shown strings.Builder
	work := agent.Agent{Model: "main", Tools: projectTools, OnText: func(s string) { shown.WriteString(s) }, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		if request.Model == "coder" {
			coderRequests++
			if coderRequests == 1 {
				return nil, errors.New("provider returned HTTP 401: bad key")
			}
			events := coder[0]
			coder = coder[1:]
			return &scriptStream{events: events}, nil
		}
		last := request.Messages[len(request.Messages)-1].Content
		mainSawFailure = mainSawFailure || strings.Contains(last, "did not finish the handoff")
		if len(main) == 0 {
			t.Fatalf("Main was asked again: %s", last)
		}
		events := main[0]
		main = main[1:]
		return &scriptStream{events: events}, nil
	})}
	job, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	history, lock, err := m.prepareProjectFlow(&work, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := m.runOrchestra(context.Background(), &work, history, "Finish the task.", nil); err != nil {
		t.Fatalf("the Coder's failure ended the turn: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "a.txt"))
	coderSaid := "" // the Coder's words reach the screen under its own name
	for len(m.streamQueue) > 0 {
		if msg, ok := (<-m.streamQueue).(streamMsg); ok && msg.kind == "text" && msg.call.Role == "Coder" {
			coderSaid += msg.text
		}
	}
	if !mainSawFailure || string(data) != "corrected\n" || !strings.Contains(coderSaid, "READY: written.") || strings.Contains(shown.String(), "READY") {
		t.Fatalf("failure seen=%v, file=%q, the Coder said %q, Main said %q", mainSawFailure, data, coderSaid, shown.String())
	}
}

// With a Coder set, Main keeps its read tools, asking the owner, the plan
// card and starting work, each once; the Coder makes the changes.
// The app's read tools already carry ask_owner; adding it again stopped every
// team turn with "duplicate tool".
func TestTeamWithACoderKeepsMainsPlanAndWorkTools(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	all := m.project.Tools()
	registry, err := agent.NewToolRegistry(all...)
	if err != nil {
		t.Fatal(err)
	}
	var talk []agent.Tool
	for _, tool := range all {
		if readTools[tool.Spec().Name] {
			talk = append(talk, tool)
		}
	}
	if m.reviewTools, err = agent.NewToolRegistry(talk...); err != nil {
		t.Fatal(err)
	}
	m.coderModel, m.judgeModels = "coder", []string{"advisor"}
	// A conversation turn's tools, as runTurn gives them: the plan card,
	// starting work, and the read tools.
	chat := []agent.Tool{m.proposePlanTool(func(int) {}), m.startWorkTool(func() {}, func() {})}
	chat = append(chat, talk...)
	if registry, err = agent.NewToolRegistry(chat...); err != nil {
		t.Fatal(err)
	}
	var sent []string
	work := agent.Agent{Model: "main", Tools: registry, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		for _, tool := range request.Tools {
			sent = append(sent, tool.Name)
		}
		return &scriptStream{events: []provider.Event{{TextDelta: "Here is the plan."}}}, nil
	})}
	if _, err := m.runOrchestra(context.Background(), &work, nil, "Plan it first please.", nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ask_owner", "propose_plan", "start_work", "read_file", "consult_specialist"} {
		if at := slices.Index(sent, name); at < 0 || slices.Index(sent[at+1:], name) >= 0 {
			t.Errorf("Main in a team should get %s exactly once: %v", name, sent)
		}
	}
	for _, name := range []string{"write_file", "edit_file", "run_command"} {
		if slices.Contains(sent, name) {
			t.Errorf("Main in a team got %s; changes go to the Coder: %v", name, sent)
		}
	}
}

// The Coder reports to Main: only Main can put a question to the owner.
func TestOnlyMainAsksTheOwner(t *testing.T) {
	m, _ := workerModel(t, "- [ ] **1** Make b\n  touches b.txt\n  scope: create b\n  check: git hash-object b.txt")
	m.project.ApproveCommand = approveAll
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"), registry.Lookup("ask_owner"), registry.Lookup("ask_secret"))
	m.coderModel = "coder"
	tools, replies := map[string][]string{}, map[string]int{}
	var told string
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	work := agent.Agent{Model: "main", Tools: registry, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		if replies[request.Model]++; replies[request.Model] == 1 {
			for _, tool := range request.Tools {
				tools[request.Model] = append(tools[request.Model], tool.Name)
			}
		}
		event := provider.Event{TextDelta: "Stopped."}
		switch {
		case request.Model == "coder":
			event = provider.Event{TextDelta: "NEEDS_MAIN: may I change c.txt?"}
		case replies["main"] == 1:
			event = provider.Event{ToolCalls: []provider.ToolCall{{ID: "d", Name: "delegate_task", Arguments: json.RawMessage(`{"task_id":"1","model_id":"","instructions":"Create b.txt."}`)}}}
		default:
			for _, message := range request.Messages {
				told += message.Content
			}
			stop()
		}
		return &scriptStream{events: []provider.Event{event}}, nil
	})}
	m.drivePlan(&work, m.readSpec())
	_, _ = m.runOrchestra(ctx, &work, nil, "Build it.", nil)
	if !slices.Contains(tools["main"], "ask_owner") || !slices.Contains(tools["coder"], "read_file") {
		t.Fatalf("Main or the Coder lost a tool: %v", tools)
	}
	for _, name := range []string{"ask_owner", "ask_secret"} {
		if slices.Contains(tools["coder"], name) {
			t.Errorf("the Coder can ask the owner itself with %s", name)
		}
	}
	if !strings.Contains(told, "may I change c.txt?") {
		t.Errorf("Main did not get the Coder's question: %q", told)
	}
	m.consult(context.Background(), &work, "Advisor", []string{"advisor"}, "Is it right?", "a-", false, nil, func(_, _, _, _ string) {})
	if got := tools["advisor"]; !slices.Contains(got, "read_file") || slices.Contains(got, "ask_owner") || slices.Contains(got, "ask_secret") {
		t.Errorf("an advisor reads and never asks the owner: %v", got)
	}
}

// Work the Coder finished is proven however the Coder ends: READY after other
// words, or its own wording twice. Its run of the plan's check with a cd
// into the project first is that check, and asks nothing.
func TestFinishedWorkIsProvenHoweverTheCoderEnds(t *testing.T) {
	for name, ending := range map[string][][]provider.Event{
		"READY at the end": {{{TextDelta: "All tests pass.\n\n**READY:**"}}},
		"never says READY": {{{TextDelta: "All tests pass."}}},
	} {
		m, root := workerModel(t, "- [ ] **1** Make b\n  touches b.txt\n  scope: create b\n  check: git hash-object b.txt")
		m.project.ApproveCommand = approveAll
		registry, err := agent.NewToolRegistry(m.project.Tools()...)
		if err != nil {
			t.Fatal(err)
		}
		m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
		m.coderModel = "coder"
		m.project.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
			if action == "run command" {
				t.Errorf("%s: the plan's check asked: %s", name, detail)
			}
			return true, nil
		}
		call := func(id, name string, args map[string]string) []provider.Event {
			data, _ := json.Marshal(args)
			return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: data}}}}
		}
		responses := [][]provider.Event{
			call("d", "delegate_task", map[string]string{"task_id": "1", "model_id": "", "instructions": "Create b.txt."}),
			call("w", "write_file", map[string]string{"path": filepath.Join(root, "b.txt"), "content": "b"}),
			call("c", "run_command", map[string]string{"command": "cd " + strings.ReplaceAll(root, " ", `\ `) + " && git hash-object b.txt"}),
		}
		work := agent.Agent{Provider: &scriptProvider{responses: append(append(responses, ending...), call("k", "check_task", map[string]string{"task_id": "1"}), []provider.Event{{TextDelta: "Done."}})}, Model: "main", Tools: registry}
		m.drivePlan(&work, m.readSpec())
		if _, err := m.runOrchestra(context.Background(), &work, nil, "finish", nil); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if board, _ := m.evaluateSpec(context.Background(), m.readSpec()); board.Proven != 1 {
			t.Fatalf("%s: %s", name, board.Summary())
		}
	}
}

// In chat, a hand-off of the open plan's task starts the plan's work.
func TestHandingOffFromChatStartsTheWork(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	m.coderModel = "coder"
	started := false
	registry, err := agent.NewToolRegistry(m.startWorkTool(func() { started = true }, func() {}))
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(m.project.Tools()[0])
	work := agent.Agent{Model: "main", Tools: registry, Provider: &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "d", Name: "delegate_task", Arguments: []byte(`{"task_id":"1","model_id":"","instructions":"Go on."}`)}}}},
	}}}
	turn, err := m.runOrchestra(context.Background(), &work, nil, "continue", nil)
	if err != nil || !started {
		t.Fatalf("started=%t err=%v", started, err)
	}
	// Main must not believe its instructions ran.
	if last := turn.Messages[len(turn.Messages)-1].Content; !strings.Contains(last, "are kept, and nothing in them ran yet") {
		t.Fatalf("Main was told only: %s", last)
	}
	// In the work, the task alone is enough: the Coder reads what was kept.
	builder := &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "e", Name: "delegate_task", Arguments: []byte(`{"task_id":"1"}`)}}}},
		{{TextDelta: "What is the port?"}},
		{{TextDelta: "NEEDS_OWNER: which port?"}},
	}}
	registry, _ = agent.NewToolRegistry(m.project.Tools()...)
	drive := agent.Agent{Model: "main", Tools: registry, Provider: builder}
	m.drivePlan(&drive, m.readSpec())
	_, _ = m.runOrchestra(context.Background(), &drive, nil, "finish", nil)
	if len(builder.requests) < 2 || !slices.ContainsFunc(builder.requests[1].Messages, func(msg provider.Message) bool { return strings.HasPrefix(msg.Content, "Go on.") }) {
		t.Fatal("the Coder did not get the instructions Main gave before the work")
	}
	if len(m.keptWords) != 0 {
		t.Errorf("kept after they were handed over: %v", m.keptWords)
	}
}

// What the Coder found reaches Main also when it never says READY, and an
// answer with no change does not run the task's check.
func TestTheCodersAnswerReachesMainInItsOwnWords(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	m.project.ApproveCommand = approveAll
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
	m.coderModel = "coder"
	coder, heard := 0, ""
	work := agent.Agent{Model: "main", Tools: registry, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		if request.Model == "coder" {
			coder++
			for _, name := range []string{"run_command", "git", "look_at_app"} {
				if !slices.ContainsFunc(request.Tools, func(t provider.ToolSpec) bool { return t.Name == name }) {
					t.Errorf("the Coder lacks %s, which Main has", name)
				}
			}
			return &scriptStream{events: []provider.Event{{TextDelta: "The port is closed: connection refused."}}}, nil
		}
		if heard == "" && coder == 0 {
			return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "d", Name: "delegate_task", Arguments: []byte(`{"task_id":"1","model_id":"","instructions":"Is the port open? Change nothing."}`)}}}}}, nil
		}
		for _, message := range request.Messages {
			if message.Role == "tool" {
				heard = message.Content
			}
		}
		return &scriptStream{events: []provider.Event{{TextDelta: "NEEDS_OWNER: open the port?"}}}, nil
	})}
	m.drivePlan(&work, m.readSpec())
	if _, err := m.runOrchestra(context.Background(), &work, nil, "finish", nil); err != nil {
		t.Fatal(err)
	}
	if coder != 1 || !strings.Contains(heard, "connection refused") || !strings.Contains(heard, "changed no file") || strings.Contains(heard, "Paused") {
		t.Fatalf("coder asked %d times; Main heard %q", coder, heard)
	}
}

// Handing off a plan that was only just drafted opens its card for the owner.
func TestHandingOffADraftOpensThePlanCard(t *testing.T) {
	m, _ := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.coderModel = "coder"
	m.setProjectKind("data", "owner", "")
	chose(t, m, fullPlanKind)
	started, reviewed := false, false
	registry, err := agent.NewToolRegistry(m.proposePlanTool(func(int) {}), m.startWorkTool(func() { started = true }, func() { reviewed = true }))
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(m.project.Tools()[0])
	plan, _ := json.Marshal(map[string]string{"plan": sampleDraft, "straight": "a small change"})
	handOff := []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "d", Name: "delegate_task", Arguments: []byte(`{"task_id":"1","model_id":"","instructions":"Go on."}`)}}}}
	script := &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "p", Name: "propose_plan", Arguments: plan}}}},
		handOff,
		{{TextDelta: "The plan waits for you."}},
		handOff,
	}}
	work := agent.Agent{Model: "main", Tools: registry, Provider: script}
	// Sent, it waits: he cannot hand it over before the owner answers.
	turn, err := m.runOrchestra(context.Background(), &work, nil, "add it", nil)
	if err != nil || started || reviewed || turn.AssistantText != "The plan waits for you." {
		t.Fatalf("started=%t reviewed=%t err=%v %+v", started, reviewed, err, turn.Messages)
	}
	work = agent.Agent{Model: "main", Tools: registry, Provider: script}
	turn, err = m.runOrchestra(context.Background(), &work, turn.Messages, "go on", nil)
	if err != nil || started || !reviewed {
		t.Fatalf("started=%t reviewed=%t err=%v %+v", started, reviewed, err, turn.Messages)
	}
}

// The owner's Coder and advisors bind Main: it cannot name itself, or another
// model, in the Coder's place, nor ask itself in place of the advisors.
func TestMainCannotReplaceTheOwnersCoderOrAdvisors(t *testing.T) {
	m, root := workerModel(t, "- [ ] **1** Fix content\n  touches: a.txt\n  scope: a.txt holds corrected.\n  check: "+holdsCorrected+"\n")
	m.project.ApproveCommand = approveAll
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(projectTools.Lookup("read_file"))
	m.coderModel, m.judgeModels = "coder", []string{"advisor"}
	m.modelCatalog = []openai.Model{{ID: "coder"}, {ID: "other"}, {ID: "main"}}
	call := func(id, name, args string) []provider.Event {
		return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: []byte(args)}}}}
	}
	main := [][]provider.Event{
		call("a", "consult_specialist", `{"role":"main","question":"Is this right?"}`),
		call("b", "delegate_task", `{"task_id":"1","model_id":"main","instructions":"Write corrected to a.txt."}`),
		call("c", "delegate_task", `{"task_id":"1","model_id":"other","instructions":"Write corrected to a.txt."}`),
		call("d", "delegate_task", `{"task_id":"1","model_id":"","instructions":"Write corrected to a.txt."}`),
		{{TextDelta: "Task 1 is done."}},
	}
	coder := [][]provider.Event{
		call("e", "write_file", `{"path":"a.txt","content":"corrected\n"}`),
		{{TextDelta: "READY: written."}},
	}
	var refusals []string
	work := agent.Agent{Model: "main", Tools: projectTools, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		switch request.Model {
		case "coder":
			events := coder[0]
			coder = coder[1:]
			return &scriptStream{events: events}, nil
		case "advisor":
			// The owner's advisor reads the finished work, as always.
			return &scriptStream{events: []provider.Event{{TextDelta: "Looks right."}}}, nil
		case "main":
		default:
			t.Fatalf("%s was asked in place of the owner's team", request.Model)
		}
		last := request.Messages[len(request.Messages)-1].Content
		if strings.Contains(last, "owner") && (strings.Contains(last, "advisors are advisor") || strings.Contains(last, "set the Coder: coder")) {
			refusals = append(refusals, last)
		}
		if len(main) == 0 {
			t.Fatalf("Main was asked again: %s", last)
		}
		events := main[0]
		main = main[1:]
		return &scriptStream{events: events}, nil
	})}
	job, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	history, lock, err := m.prepareProjectFlow(&work, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := m.runOrchestra(context.Background(), &work, history, "Finish the task.", nil); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "a.txt"))
	if len(refusals) != 3 || string(data) != "corrected\n" {
		t.Fatalf("refusals=%d %q, file=%q", len(refusals), refusals, data)
	}
}

// The study's talk runs both ways: the advisors get Main's answer and are
// asked only what is left, Main closes it, and the owner's change is read too.
func TestTheStudysTalkGoesBothWays(t *testing.T) {
	m, _ := workerModel(t, "")
	m.setProjectKind("app", "owner", "")
	judged(t, m)
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.project.ApproveCommand = approveAll
	saved := 0
	reg, err := agent.NewToolRegistry(append(m.project.Tools(), m.proposeBeginTools(func() bool { return true }, func(string) { saved++ })...)...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(reg.Lookup("read_file"))
	m.judgeModels, m.modelCatalog = []string{"one", "two"}, []openai.Model{{ID: "one"}, {ID: "two"}}
	var mu sync.Mutex
	var asked []string
	run := func(steps ...any) (heard string) {
		steer := make(chan string, 16)
		m.steer = steer
		work := agent.Agent{Model: "main", Tools: reg, Steer: steer, Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
			mu.Lock()
			defer mu.Unlock()
			if r.Model != "main" {
				asked = append(asked, r.Messages[len(r.Messages)-1].Content)
				return &scriptStream{events: []provider.Event{{TextDelta: "ASKED: where is the voice?"}}}, nil
			}
			heard = requestText(r)
			// The advisors' answer may arrive during the turn or after it: when one just came, the filler reply
			// ("They read.") is skipped, so the same steps come out in either order.
			if n := len(r.Messages); n > 0 && r.Messages[n-1].Role == "user" && strings.HasPrefix(r.Messages[n-1].Content, agent.NotePrefix) {
				for len(steps) > 0 {
					if _, filler := steps[0].(string); !filler {
						break
					}
					steps = steps[1:]
				}
			}
			if len(steps) == 0 { // its closing words, under the card
				return &scriptStream{events: []provider.Event{{TextDelta: "It is a page."}}}, nil
			}
			step := steps[0]
			steps = steps[1:]
			if words, ok := step.(string); ok {
				return &scriptStream{events: []provider.Event{{TextDelta: words}}}, nil
			}
			raw, _ := json.Marshal(step)
			return toolStep("propose_study", string(raw))
		})}
		if _, err := m.runOrchestra(context.Background(), &work, nil, "A page that says the day.", nil); err != nil {
			t.Fatal(err)
		}
		return heard
	}
	change := func(old, new string) map[string]any {
		return map[string]any{"changes": []map[string]string{{"old": old, "new": new}}}
	}
	heard := run(map[string]any{"text": sampleStudy}, "They read.",
		map[string]any{"as_read": true, "answer": "The browser speaks."}, "They read.",
		change("## What follows", "- **"+advisorsSaid+":** the voice: checked.\n## What follows"))
	if saved != 1 || len(asked) != 4 || !strings.Contains(heard, "ASKED: where is the voice?") {
		t.Fatalf("saved %d, asked %d\n%s", saved, len(asked), heard)
	}
	for i, q := range asked {
		if !strings.Contains(q, "- A page that says the day.") {
			t.Errorf("question %d lost the owner's words:\n%s", i+1, clipRunes(q, 300))
		}
		if second := i > 1; strings.Contains(q, "The browser speaks.") != second || strings.Contains(q, "It is in .mrcode/artifacts/") != second || strings.Contains(q, "## What it is made of") == second || strings.Contains(q, stillUnsettled) != second || strings.Contains(q, "What was not looked at") == second {
			t.Errorf("question %d:\n%s", i+1, q)
		}
	}
	// The owner's change on the card goes to them before the card opens again.
	run(change("None: she likes the slow voice.", "None: a loud voice."), "They read.", map[string]any{"as_read": true})
	if saved != 2 || len(asked) != 6 || !strings.Contains(asked[5], "a loud voice") || strings.Contains(asked[5], "The browser speaks.") {
		t.Fatalf("saved %d, asked %d", saved, len(asked))
	}
}

// Questions during the work close after three rounds too; the owner's next
// words open a new talk.
func TestQuestionsDuringTheWorkClose(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	m.project.ApproveCommand = approveAll
	reg, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(reg.Lookup("read_file"))
	m.judgeModels, m.modelCatalog = []string{"one"}, []openai.Model{{ID: "one"}}
	steer := make(chan string, 16)
	m.steer = steer
	var asked atomic.Int32
	turns, refused, last := 0, 0, ""
	var heard sync.Mutex
	work := agent.Agent{Model: "main", Tools: reg, Steer: steer, Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
		if r.Model == "one" {
			heard.Lock()
			last = requestText(r)
			heard.Unlock()
			asked.Add(1)
			return &scriptStream{events: []provider.Event{{TextDelta: "This way."}}}, nil
		}
		turns++
		// An answer may arrive after the refusal, so it is looked for in all of it.
		if refused == 0 && strings.Contains(requestText(r), "this talk had its 3 rounds") {
			refused++
			steer <- "Look at the other file."
		}
		if turns > 8 {
			return &scriptStream{events: []provider.Event{{TextDelta: "NEEDS_OWNER: which?"}}}, nil
		}
		return toolStep("consult_specialist", fmt.Sprintf(`{"role":"advisors","question":"Question %d?"}`, turns))
	})}
	m.drivePlan(&work, m.readSpec())
	if _, err := m.runOrchestra(context.Background(), &work, nil, "Go.", nil); err != nil {
		t.Fatal(err)
	}
	// The last question is read beside the turn, which may end before it.
	for end := time.Now().Add(10 * time.Second); asked.Load() < 4 && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
	}
	heard.Lock()
	defer heard.Unlock()
	if refused == 0 || asked.Load() < 4 || !strings.Contains(last, "- Go.") || !strings.Contains(last, "Look at the other file.") || !strings.Contains(last, "The work is at task 1: ") || strings.Contains(last, "the plan's board now") {
		t.Fatalf("refused %d, asked %d; the last question had:\n%s", refused, asked.Load(), last[max(0, strings.Index(last, "What the owner said")):])
	}
}

// The owner's newest words go to the advisors, whatever note came after them.
func TestTheLastWordsAreTheOwners(t *testing.T) {
	history := []provider.Message{{Role: "user", Content: "First."}, {Role: "user", Content: "Then blue."}, {Role: "user", Note: true, Content: agent.NotePrefix + "a result"}}
	for text, want := range map[string]string{agent.NotePrefix + "ended": "Then blue.", "Now red.": "Now red."} {
		if got := lastWords(history, text); !strings.Contains(got, want) || strings.Contains(got, "First.") {
			t.Errorf("%q: %q", text, got)
		}
	}
}

// Main hears the words of the work in the work, and not while he studies.
func TestTheWordsOfTheWorkStayInTheWork(t *testing.T) {
	for _, plan := range []string{"", workerBlueprint} {
		m, _ := workerModel(t, plan)
		m.project.ApproveCommand = approveAll
		reg, err := agent.NewToolRegistry(append(m.project.Tools(), m.proposePlanTool(func(int) {}))...)
		if err != nil {
			t.Fatal(err)
		}
		heard := ""
		work := agent.Agent{Model: "main", Tools: reg, Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
			heard = requestText(r)
			return &scriptStream{events: []provider.Event{{TextDelta: "NEEDS_OWNER: which?"}}}, nil
		})}
		if plan != "" {
			m.drivePlan(&work, m.readSpec())
		}
		if _, err := m.runOrchestra(context.Background(), &work, nil, "Go.", nil); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(heard, "In the work\n") != (plan != "") {
			t.Errorf("plan %t:\n%s", plan != "", heard)
		}
	}
}

// An advisor does not open the same files again: it hears which changed since.
// The finished work it always reads anew.
func TestAnAdvisorKeepsWhatItRead(t *testing.T) {
	m, root := workerModel(t, oneNote)
	putFile(t, root, "code.txt", "THE CODE AS IT IS")
	registry, _ := agent.NewToolRegistry(m.project.Tools()...)
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
	m.sessionPath = filepath.Join(m.stateDir, "session-one.json")
	knew, began, told, opens, opened := false, true, "", false, false
	main := &agent.Agent{Model: "main", Instructions: "RULES", Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
		has := slices.ContainsFunc(r.Messages, func(one provider.Message) bool { return strings.Contains(one.Content, "THE CODE AS IT IS") })
		if began {
			knew, began, told = has, false, r.Messages[len(r.Messages)-1].Content
		}
		if !has || opens && !opened {
			opened = true
			return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "r", Name: "read_file", Arguments: json.RawMessage(`{"path":"code.txt"}`)}}}}}, nil
		}
		return sayStep("Fine.")
	})}
	for _, step := range []struct {
		what                 string
		open, change, closed bool
		knows                bool
	}{
		{what: "study"},
		{what: ownView, knows: true},
		{what: "design", knows: true},
		{what: "plan", knows: true},
		{what: ownView, knows: true},
		{what: finishedWork, open: true, knows: true},
		{what: repairedWork, open: true, change: true, knows: true},
		{what: "plan", closed: true, knows: true},
	} {
		if step.change {
			putFile(t, root, "other.txt", "new")
		}
		if step.closed {
			m.advisorTalks = nil // the window was closed and opened again
		}
		began, opened, opens = true, false, step.open
		reading := m.consult(context.Background(), main, "Advisor", []string{"one"}, wholeReview(step.what, "BODY", "- words"), "x", step.open, nil, func(string, string, string, string) {})
		if reading.Read != 1 || knew != step.knows {
			t.Fatalf("%+v: it came with what it read: %v; %+v", step, knew, reading)
		}
		if strings.Contains(told, "Changed since you read them: other.txt.") != step.change {
			t.Fatalf("%+v: %s", step, told)
		}
	}
}

// What an advisor said stays with it when its test is disputed, when it is
// asked two things at once and in a copy of the chat; a new chat starts clean.
func TestAnAdvisorIsTheSameOneEveryTime(t *testing.T) {
	m, root := workerModel(t, oneNote)
	putFile(t, root, "code.txt", "x")
	m.messages = []provider.Message{{Role: "user", Content: "hello"}}
	if err := m.saveSession(m.messages); err != nil {
		t.Fatal(err)
	}
	registry, _ := agent.NewToolRegistry(m.project.Tools()...)
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
	var mu sync.Mutex
	asked := ""
	both := make(chan struct{})
	waiting := 0
	main := &agent.Agent{Model: "main", Instructions: "RULES", Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
		mu.Lock()
		asked = requestText(r)
		last := r.Messages[len(r.Messages)-1].Content
		if strings.Contains(last, "AT ONCE") {
			if waiting++; waiting == 2 {
				close(both)
			}
			mu.Unlock()
			<-both
			return sayStep("ANSWER " + last[strings.Index(last, "AT ONCE"):])
		}
		mu.Unlock()
		if r.Messages[len(r.Messages)-1].Role == "user" && strings.Contains(last, "DISPUTED") {
			return toolStep("read_file", `{"path":"code.txt"}`)
		}
		return sayStep("MY OBJECTION.")
	})}
	ask := func(question string, open bool) {
		if got := m.consult(context.Background(), main, "Advisor", []string{"one"}, question, "test-", open, nil, func(string, string, string, string) {}); got.Read != 1 {
			t.Errorf("%s: %+v", question, got)
		}
	}
	ask("FIRST", false)
	ask("DISPUTED", true)
	if !strings.Contains(asked, "MY OBJECTION.") || !strings.Contains(asked, "Hold to them") {
		t.Fatalf("its own objection was not there:\n%s", asked)
	}
	var wg sync.WaitGroup
	for _, question := range []string{"AT ONCE 1", "AT ONCE 2"} {
		wg.Go(func() { ask(question, false) })
	}
	wg.Wait()
	has := func(when string, want bool) {
		t.Helper()
		ask("NOW", false)
		for _, said := range []string{"ANSWER AT ONCE 1", "ANSWER AT ONCE 2", "MY OBJECTION."} {
			if strings.Contains(asked, said) != want {
				t.Fatalf("%s, %q there: %v", when, said, !want)
			}
		}
	}
	has("after two at once", true)
	m.handleFork()
	if err := m.saveSession(m.messages); err != nil {
		t.Fatal(err)
	}
	has("in the copy", true)
	m.newChatTalks("")
	m.sessionPath = ""
	has("in a new chat", false)
}

// The reader searches for Main: Main's own model, places and no advice, also
// when the owner set advisors.
func TestTheReaderBringsBackPlaces(t *testing.T) {
	m, root := workerModel(t, workerBlueprint)
	putFile(t, root, "code.txt", "x")
	m.project.ApproveCommand = approveAll
	reg, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(reg.Lookup("read_file"))
	m.judgeModels = []string{"one"}
	m.streamQueue = make(chan tea.Msg, 64)
	steer := make(chan string, 16)
	m.steer = steer
	var mu sync.Mutex
	reader, back, turns := "", false, 0
	work := agent.Agent{Model: "main", Tools: reg, Steer: steer, Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
		mu.Lock()
		defer mu.Unlock()
		if said := requestText(r); strings.Contains(said, "You find things in the project") {
			if r.Model != "main" || strings.Contains(said, "How you advise") {
				t.Errorf("%s: %s", r.Model, said)
			}
			reader = said
			return sayStep("code.txt:1-1, the word.")
		} else if strings.Contains(said, "code.txt:1-1, the word.") {
			back = true
		}
		if turns++; turns == 1 {
			return toolStep("consult_specialist", `{"role":"reader","question":"Where is the word?"}`)
		} else if !back && turns < 6 {
			return sayStep("I wait for the reader.")
		}
		return &scriptStream{events: []provider.Event{{TextDelta: "NEEDS_OWNER: which?"}}}, nil
	})}
	m.drivePlan(&work, m.readSpec())
	if _, err := m.runOrchestra(context.Background(), &work, nil, "Go.", nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if reader == "" || !back {
		t.Fatalf("asked %t, came back %t after %d turns", reader != "", back, turns)
	}
}

// An advisor gets the files a question names with it and answers from one
// request; what it had already comes again only when it changed. The finished
// work it opens itself: an answer without that does not count.
func TestAnAdvisorAnswersFromOneRequest(t *testing.T) {
	m, root := workerModel(t, oneNote)
	putFile(t, root, "code.txt", "THE CODE AS IT IS")
	putFile(t, root, "other.txt", "NOT NAMED")
	registry, _ := agent.NewToolRegistry(m.project.Tools()...)
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"), registry.Lookup("batch_read"))
	requests, newest := 0, ""
	main := &agent.Agent{Model: "main", Instructions: "RULES", Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
		requests++
		newest = r.Messages[len(r.Messages)-1].Content
		return sayStep("Fine.")
	})}
	ask := func(what string, open bool) agent.Reading {
		return m.consult(context.Background(), main, "Advisor", []string{"one"}, wholeReview(what, "It changes code.txt.", "- words"), "x", open, nil, func(string, string, string, string) {})
	}
	for i, step := range []struct {
		what, put  string
		open, held bool
	}{{what: "study", held: true}, {what: "design"}, {what: "plan", put: "NOW CHANGED", held: true}, {what: finishedWork, open: true}} {
		if step.put != "" {
			putFile(t, root, "code.txt", step.put)
		}
		reading := ask(step.what, step.open)
		if (reading.Read == 1) == step.open || requests != i+1 || strings.Contains(newest, "--- code.txt ---") != step.held || strings.Contains(newest, "NOT NAMED") {
			t.Fatalf("%+v: %d requests, %+v\n%s", step, requests, reading, newest)
		}
	}
}

// Main found a finished task wrong: handing it back opens it, whatever is next.
func TestAFinishedTaskMainFoundWrongOpensAgain(t *testing.T) {
	m, _ := workerModel(t, laneTwoTaskBlueprint())
	plan := m.readSpec()
	passTask(t, m, plan.ID, "1")
	if err := m.recordExecution(provider.Execution{Plan: plan.ID, Task: "1", Command: plan.Tasks[0].Check, Status: reopenedStatus, By: "main", ProofVersion: currentProofVersion}); err != nil {
		t.Fatal(err)
	}
	board, err := m.evaluateSpec(t.Context(), plan)
	if err != nil || board.Built != 0 || board.Reopened || !slices.Contains(board.Ready, "1") {
		t.Fatalf("built %d, ready %v, held alone %t: %v", board.Built, board.Ready, board.Reopened, err)
	}
}

// Working alone is one path: Main writes, checks and goes on. No step hands
// over, and what just passed on the same files is not run again at the end.
func TestMainAloneHandsNothingOver(t *testing.T) {
	m, _ := workerModel(t, builtBlueprint)
	m.project.ApproveCommand = approveAll
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.modelName = "main"
	ran := map[string]int{}
	m.passing = func(text string) {
		if strings.HasPrefix(text, "Checking task") {
			ran[text]++
		}
	}
	step := 0
	work := agent.Agent{Model: "main", Tools: registry, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		for _, tool := range request.Tools {
			if coderOnly[tool.Name] || tool.Name == "consult_specialist" {
				t.Errorf("step %d still offers %s", step, tool.Name)
			}
		}
		if said := requestText(request); strings.Contains(said, "delegate_") || strings.Contains(said, "its own Coder") || strings.Contains(said, "consult_specialist") {
			t.Errorf("step %d still speaks of handing over:\n%s", step, said)
		}
		step++
		switch step {
		case 1:
			return toolStep("write_file", `{"path":"a.txt","content":"first task"}`)
		case 2:
			return toolStep("run_command", `{"command":"git grep --no-index -q first a.txt"}`)
		case 3:
			return toolStep("write_file", `{"path":"b.txt","content":"second task"}`)
		case 4:
			return toolStep("run_command", `{"command":"git hash-object b.txt"}`)
		}
		return sayStep("Both files are written.")
	})}
	j, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	m.drivePlan(&work, j.Spec)
	if _, err := m.runOrchestra(context.Background(), &work, nil, "go", nil); err != nil {
		t.Fatal(err)
	}
	board, err := m.evaluateSpec(context.Background(), m.readSpec())
	if err != nil || board.Pending || step != 5 {
		t.Fatalf("not proven in one go, %d steps: %v %s", step, err, board.Summary())
	}
	// Task 1 is looked at once more after task 2 changed the files; task 2's own
	// run counts.
	if first, second := ran[checkingLine("1", builtFirst)], ran[checkingLine("2", builtSecond)]; first != 1 || second != 0 {
		t.Errorf("checked again by the program: %v", ran)
	}
}
