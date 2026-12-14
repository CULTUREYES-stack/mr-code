package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	tea "github.com/charmbracelet/bubbletea"
)

func TestDrivenPlanChecksEveryTaskAtTheEnd(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	ctx := context.Background()
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	call := func(id, name, args string) []provider.Event {
		return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: []byte(args)}}}}
	}
	p := &scriptProvider{responses: [][]provider.Event{
		call("outside", "write_file", `{"path":"b.txt","content":"skip ahead"}`),
		call("wrong-check", "run_command", `{"command":"test -f a.txt && true"}`),
		{{TextDelta: "Everything is complete."}},
		call("prove-1", "run_command", `{"command":"test -f a.txt"}`),
		call("edit-2", "write_file", `{"path":"b.txt","content":"second task"}`),
		call("reprove-1", "run_command", `{"command":"test -f a.txt"}`),
		call("prove-2", "run_command", `{"command":"test -f a.txt"}`),
	}}
	var results []string
	work := agent.Agent{Provider: p, Tools: registry, OnToolResult: func(c provider.ToolCall, r agent.ToolResult, err error) {
		results = append(results, fmt.Sprintf("%s: %v", c.ID, err))
	}}
	j, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	m.drivePlan(&work, j.Spec)
	turn, err := work.RunTurn(ctx, nil, "finish the blueprint")
	if err != nil {
		t.Fatal(err)
	}
	summary, step := m.finishPlan(ctx, j, &turn, &err)
	if err != nil || step != "close" || !strings.Contains(summary, "2/2 proven") || p.i != 7 {
		t.Fatalf("whole plan not proven: %s %s calls=%d err=%v; %v", summary, step, p.i, err, results)
	}
	if !strings.Contains(results[0], "cannot edit b.txt") {
		t.Fatalf("out-of-scope edit got through: %v", results)
	}
}

func TestCommandScopeViolationPersistsUntilFilesAreRestored(t *testing.T) {
	m, root := workerModel(t, workerBlueprint)
	ctx := context.Background()
	s := m.readSpec()
	var work agent.Agent
	m.drivePlan(&work, s)
	if _, _, err := work.Progress(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := work.BeforeTool(ctx, provider.ToolCall{Name: "run_command"}); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.txt")
	if err := os.WriteFile(outside, []byte("outside task scope"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := work.AfterTool(ctx, provider.ToolCall{}, &agent.ToolResult{}); err == nil {
		t.Fatal("out-of-scope change was accepted")
	}
	var restarted agent.Agent
	m.drivePlan(&restarted, s)
	if _, _, err := restarted.Progress(ctx, nil); err == nil {
		t.Fatal("resuming bypassed the scope violation")
	}
	if err := os.Remove(outside); err != nil {
		t.Fatal(err)
	}
	if _, open, err := restarted.Progress(ctx, nil); err != nil || !open {
		t.Fatalf("could not resume after restoring scope: open=%t, err=%v", open, err)
	}
}

func TestDraftRecoveryAndPersistence(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	p := &scriptProvider{responses: [][]provider.Event{
		{{TextDelta: "We should make a plan."}},
		{{TextDelta: "Objective: fix it\n- [ ] **1** fix it\n  check: go test ./..."}},
		{{TextDelta: sampleDraft}},
	}}
	registry, err := agent.NewToolRegistry()
	if err != nil {
		t.Fatal(err)
	}
	m.agent = &agent.Agent{Provider: p, Tools: registry}
	m.reviewTools = registry
	m.runTurn("Plan the entire change", "plan")()
	result := (<-m.streamQueue).(turnDoneMsg)
	if result.err != nil || p.i != 3 || !strings.Contains(result.taskStatus, "Plan drafted") {
		t.Fatalf("the planner did not correct and save the draft: calls=%d, status=%q, err=%v", p.i, result.taskStatus, result.err)
	}
	card, err := m.buildSpecCard()
	if err != nil || len(card.Tasks) != 2 {
		t.Fatalf("saved draft: %v, %+v", err, card)
	}
}

func TestChatUsesApprovalCardAndExistingProofDriver(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	var err error
	m.client, err = openai.New(openai.Config{BaseURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	m.project, err = newTestProject(m.root)
	if err != nil {
		t.Fatal(err)
	}
	m.project.TrustedEdits = true
	tools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, err = agent.NewToolRegistry(tools.Lookup("read_file"))
	if err != nil {
		t.Fatal(err)
	}
	script := &scriptProvider{responses: [][]provider.Event{
		{{TextDelta: "Would you like me to draft a blueprint?"}},
		{{TextDelta: "Objective: Add a note.\n\nTasks\n- [ ] **1** Write the note\n  touches: note.txt\n  scope: Create the note.\n  check: test -f note.txt"}},
		{{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: []byte(`{"path":"note.txt","content":"hello"}`)}}}},
		{{ToolCalls: []provider.ToolCall{{ID: "proof", Name: "run_command", Arguments: []byte(`{"command":"test -f note.txt"}`)}}}},
	}}
	m.agent = &agent.Agent{Model: m.modelName, Tools: tools, Provider: orchestraScript(func(req provider.Request) (provider.Stream, error) {
		if script.i < 2 {
			for _, tool := range req.Tools {
				if projectChange(provider.ToolCall{Name: tool.Name}) {
					t.Fatalf("unapproved chat offered a work tool: %s", tool.Name)
				}
			}
		}
		return script.Stream(context.Background(), req)
	})}
	m.runTurn("Could you help with a note?")()
	m.Update(<-m.streamQueue)
	if m.planReviewOpen() || m.workerRunning {
		t.Fatal("a clarification started the workflow")
	}
	m.runTurn("Yes, make a note that says hello.")()
	m.Update(<-m.streamQueue)
	if m.planReviewOpen() || !m.planReviewReady() || m.blueprintLocked || m.workerRunning {
		t.Fatal("a proposed blueprint should remain ready without covering the reply")
	}
	// The plan action stays in the chat until the owner opens the review card.
	planY := -1
	for y, line := range strings.Split(m.View(), "\n") {
		if strings.Contains(line, "Plan ready") {
			planY = y
			break
		}
	}
	if planY < 0 {
		t.Fatal("the plan review action is not visible")
	}
	m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 4, Y: planY})
	m.Update(tea.MouseMsg{Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft, X: 4, Y: planY})
	if !m.planReviewOpen() {
		t.Fatal("the visible plan action should open its approval card")
	}
	if _, err := os.Stat(filepath.Join(m.root, "note.txt")); !os.IsNotExist(err) {
		t.Fatalf("work happened before approval: %v", err)
	}
	_, start := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if start == nil || !m.blueprintLocked || !m.workerRunning {
		t.Fatal("approval did not start the existing driver")
	}
	if batch, ok := start().(tea.BatchMsg); ok {
		for _, cmd := range batch {
			cmd()
		}
	}
	m.Update(<-m.streamQueue)
	if m.board.Proven != 1 || m.board.Pending || m.workerRunning || script.i != 4 {
		t.Fatalf("automatic work did not finish with recorded proof: %+v", m.board)
	}
}

func TestCheckThatEditsItsInputsDoesNotEarnProof(t *testing.T) {
	blueprint := "- [ ] **1** Edit and test\n  touches a.txt\n  scope: check the greeting\n  check: printf changed > a.txt"
	m, _ := workerModel(t, blueprint)
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	p := &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "check", Name: "run_command", Arguments: []byte(`{"command":"printf changed > a.txt"}`)}}}},
		{{TextDelta: "NEEDS_OWNER: The check rewrites the file."}},
	}}
	work := agent.Agent{Provider: p, Tools: registry}
	s := m.readSpec()
	m.drivePlan(&work, s)
	turn, err := work.RunTurn(context.Background(), nil, "prove the check")
	if err != nil || !turn.NeedsOwner {
		t.Fatalf("source-changing check did not leave a task open: %+v, %v", turn, err)
	}
	board, err := m.evaluateSpec(context.Background(), s)
	if err != nil || !board.Pending || board.Proven != 0 {
		t.Fatalf("source-changing check earned proof: %+v, %v", board, err)
	}
}

func TestChatWorkUsesLockedTaskScopeAndProof(t *testing.T) {
	m, root := workerModel(t, workerBlueprint)
	m.project.TrustedEdits = true
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	call := func(id, name, args string) []provider.Event {
		return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: []byte(args)}}}}
	}
	p := &scriptProvider{responses: [][]provider.Event{
		call("start", "write_file", `{"path":"b.txt","content":"premature"}`),
		call("blocked", "write_file", `{"path":"b.txt","content":"premature"}`),
		call("first", "run_command", `{"command":"test -f a.txt"}`),
		call("second", "run_command", `{"command":"test -f a.txt"}`),
	}}
	m.agent = &agent.Agent{Provider: p, Tools: registry}
	m.runTurn("finish the locked plan")()
	done := (<-m.streamQueue).(turnDoneMsg)
	if done.err != nil || done.jobStep != "close" || !strings.Contains(done.taskStatus, "2/2 proven") {
		t.Fatalf("chat did not use the shared proof flow: %+v, err=%v", done, done.err)
	}
	if _, err := os.Stat(filepath.Join(root, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("chat wrote a file outside the current task: %v", err)
	}
	seenDenial := false
	for _, msg := range done.turn.Messages {
		seenDenial = seenDenial || strings.Contains(msg.Content, "task 1 cannot edit b.txt")
	}
	if !seenDenial {
		t.Fatal("the model did not get the reason for the rejected edit")
	}
}

func TestLockedBlueprintWithoutTasksDoesNotAllowChatWrites(t *testing.T) {
	m, root := workerModel(t, "Design notes without tasks")
	m.project.TrustedEdits = true
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.agent = &agent.Agent{Tools: registry, Provider: &scriptProvider{responses: [][]provider.Event{{{
		ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: []byte(`{"path":"b.txt","content":"unexpected"}`)}},
	}}}}}
	m.runTurn("write b.txt")()
	done := (<-m.streamQueue).(turnDoneMsg)
	if done.err == nil || !strings.Contains(done.err.Error(), "the locked plan has no tasks") || done.jobStep == "close" {
		t.Fatalf("taskless locked blueprint should stay open with a reason: %+v", done)
	}
	if _, err := os.Stat(filepath.Join(root, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("chat wrote through a locked blueprint without a task: %v", err)
	}
}

func TestAdvisorHelpsWithFailureAndOnlyTheCheckEarnsProof(t *testing.T) {
	m, root := workerModel(t, strings.ReplaceAll(strings.SplitN(workerBlueprint, "- [ ] **2**", 2)[0], "test -f a.txt", "grep -qx corrected a.txt"))
	m.project.TrustedEdits = true
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	check := provider.Event{ToolCalls: []provider.ToolCall{{ID: "first", Name: "run_command", Arguments: []byte(`{"command":"grep -qx corrected a.txt"}`)}}}
	p := &scriptProvider{responses: [][]provider.Event{
		{check},
		{{TextDelta: "the file has the wrong content"}},
		{{ToolCalls: []provider.ToolCall{{ID: "fix", Name: "write_file", Arguments: []byte(`{"path":"a.txt","content":"corrected\n"}`)}}}},
		{check},
	}}
	m.judgeModels, m.reviewTools = []string{"advisor"}, registry
	work := agent.Agent{Provider: p, Model: "worker", Tools: registry}
	plan := m.readSpec()
	m.drivePlan(&work, plan)
	var advised bool
	_, err = m.runWithTeam(context.Background(), &work, nil, "finish the job", func(event agent.JudgeEvent) {
		if event.Kind == "say" {
			advised = true
			board, err := m.evaluateSpec(context.Background(), plan)
			if err != nil || !board.Pending || board.Proven != 0 {
				t.Fatalf("the task earned proof before review: %+v, %v", board, err)
			}
		}
	})
	if err != nil || !advised {
		t.Fatalf("the advisor was not heard: advised=%v, err=%v", advised, err)
	}
	board, err := m.evaluateSpec(context.Background(), plan)
	data, readErr := os.ReadFile(filepath.Join(root, "a.txt"))
	if err != nil || readErr != nil || board.Pending || board.Proven != 1 || string(data) != "corrected\n" {
		t.Fatalf("the worker did not fix and recheck the task: %+v, %v, %q, %v", board, err, data, readErr)
	}
}

func TestManualAndModelUseSameProofRules(t *testing.T) {
	for _, check := range []string{"printf changed > a.txt", "false; printf finished", "false | cat", "test -f a.txt"} {
		wantPass := check == "test -f a.txt"
		for _, manual := range []bool{true, false} {
			t.Run(fmt.Sprintf("manual=%t/%s", manual, check), func(t *testing.T) {
				m, _ := workerModel(t, "- [ ] **1** Verify the greeting\n  touches a.txt\n  scope: check the greeting\n  check: "+check)
				if manual {
					m.runShell("!" + check)()
					<-m.streamQueue // tool output
					done := (<-m.streamQueue).(turnDoneMsg)
					if (done.err == nil) != wantPass {
						t.Fatalf("unexpected manual result: %v", done.err)
					}
				} else {
					registry, err := agent.NewToolRegistry(m.project.Tools()...)
					if err != nil {
						t.Fatal(err)
					}
					args, _ := json.Marshal(map[string]string{"command": check})
					p := &scriptProvider{responses: [][]provider.Event{
						{{ToolCalls: []provider.ToolCall{{ID: "proof", Name: "run_command", Arguments: args}}}},
						{{TextDelta: "NEEDS_OWNER: This check needs a decision."}},
					}}
					work := &agent.Agent{Provider: p, Tools: registry}
					m.drivePlan(work, m.readSpec())
					turn, err := work.RunTurn(context.Background(), nil, "prove the check")
					if err != nil || turn.NeedsOwner == wantPass {
						t.Fatalf("unexpected model result: needs owner=%t err=%v", turn.NeedsOwner, err)
					}
				}
				board, err := m.evaluateSpec(context.Background(), m.readSpec())
				if err != nil || board.Pending == wantPass || (board.Proven == 1) != wantPass {
					t.Fatalf("unexpected proof: %s, %v", board.Summary(), err)
				}
			})
		}
	}
}

func TestHelperRespectsProjectWorkLock(t *testing.T) {
	m, root := workerModel(t, workerBlueprint)
	var err error
	m.client, err = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "helper"})
	if err != nil {
		t.Fatal(err)
	}
	p := &scriptProvider{}
	m.agent = &agent.Agent{Provider: p}
	guard, err := m.lockWork()
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Close()
	m.startHelper("helper", "make changes")()
	done := (<-m.streamQueue).(turnDoneMsg)
	if done.err == nil || !strings.Contains(done.err.Error(), "ownership") || p.i != 0 {
		t.Fatalf("helper began while the project was locked: %v", done.err)
	}
	if _, err = os.Stat(filepath.Join(root, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("helper modified a locked project: %v", err)
	}
}

func TestWorkerShowsInvalidPlanReason(t *testing.T) {
	m, _ := workerModel(t, "- [ ] **1** Cannot start\n  needs 9\n  check: test -f a.txt")
	m.workerRunning = true
	m.Update(m.workerStepCmd()())
	if m.workerRunning || !m.turnStopped || !strings.Contains(m.transcript, "depends on missing task 9") {
		t.Fatalf("worker hid the reason: %s", m.transcript)
	}
}
