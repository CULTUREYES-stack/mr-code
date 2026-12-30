package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

func TestDrivenPlanChecksEveryTaskAtTheEnd(t *testing.T) {
	m, _ := workerModel(t, builtBlueprint)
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
		call("wrong-check", "run_command", `{"command":"git grep --no-index -q first a.txt && echo true"}`),
		call("edit-1", "write_file", `{"path":"a.txt","content":"first task"}`),
		// Mr. Code runs task 1's check itself when the model says it is done.
		{{TextDelta: "Everything is complete."}},
		call("edit-2", "write_file", `{"path":"b.txt","content":"second task"}`),
		// Task 2's check: it passes, task 1 next to it is checked again,
		// and the final proof runs every check on the same files.
		call("prove-2", "run_command", `{"command":"git hash-object b.txt"}`),
		{{TextDelta: "Both files are written. Nobody has opened them yet."}},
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
	if err != nil || step != "close" || !strings.Contains(summary, "2/2 proven · closed") || p.i != 7 || !turn.Reported || !strings.Contains(turn.AssistantText, "Nobody has opened") {
		t.Fatalf("whole plan not proven: %s %s calls=%d err=%v; %v", summary, step, p.i, err, results)
	}
	if !strings.Contains(results[0], "cannot edit b.txt") {
		t.Fatalf("out-of-scope edit got through: %v", results)
	}
}

// A model may name a file by its full path: the task's own file is allowed
// and another task's and the plan's own folder are not.
func TestTaskScopeTakesFullPaths(t *testing.T) {
	m, root := workerModel(t, workerBlueprint)
	var work agent.Agent
	m.drivePlan(&work, m.readSpec())
	if _, _, err := work.Progress(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	for path, allowed := range map[string]bool{
		filepath.Join(root, "a.txt"):                true,
		filepath.Join(root, "sub", "..", "a.txt"):   true,
		filepath.Join(root, "b.txt"):                false,
		filepath.Join(root, ".mrcode", "spec.json"): false,
		// Another folder is not the plan's: the tool itself asks the owner.
		filepath.Join(filepath.Dir(root), "a.txt"): true,
	} {
		args, _ := json.Marshal(map[string]string{"path": path, "content": "x"})
		err := work.BeforeTool(context.Background(), provider.ToolCall{Name: "write_file", Arguments: args})
		if (err == nil) != allowed {
			t.Errorf("%s: allowed=%t, got %v", path, allowed, err)
		}
	}
}

// A command that changes files outside its task is told which files, the
// work goes on (no jam), the files stay named until restored, and no check
// proves anything meanwhile, across a restart too.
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
	result := agent.ToolResult{}
	if err := work.AfterTool(ctx, provider.ToolCall{}, &result); err != nil || !result.IsError || !strings.Contains(result.Content, "outside task 1: outside.txt") {
		t.Fatalf("the change outside the task was not named: %v %+v", err, result)
	}
	var restarted agent.Agent
	m.drivePlan(&restarted, s)
	report, open, err := restarted.Progress(ctx, nil)
	if err != nil || !open || !strings.Contains(report, "not restored: outside.txt") {
		t.Fatalf("resuming lost the change outside the task: %v %q", err, report)
	}
	args, _ := json.Marshal(map[string]string{"command": "git hash-object a.txt"})
	check := provider.ToolCall{Name: "run_command", Arguments: args}
	if err := restarted.BeforeTool(ctx, check); err != nil {
		t.Fatal(err)
	}
	code := 0
	ran := agent.ToolResult{Execution: &provider.Execution{Command: "git hash-object a.txt", Status: "passed", ExitCode: &code, Workspace: m.project.Workspace(ctx)}}
	restarted.AfterTool(ctx, check, &ran)
	if ran.Execution.Status != "unverified" {
		t.Fatal("a check proved the task while a file outside it was changed")
	}
	// Putting the file back is done by a command too; that is not a change
	// outside the task.
	if err := restarted.BeforeTool(ctx, provider.ToolCall{Name: "run_command"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(outside); err != nil {
		t.Fatal(err)
	}
	restore := agent.ToolResult{}
	if err := restarted.AfterTool(ctx, provider.ToolCall{}, &restore); err != nil || restore.IsError {
		t.Fatalf("restoring the file was reported as a change: %v %+v", err, restore)
	}
	if report, open, err := restarted.Progress(ctx, nil); err != nil || !open || strings.Contains(report, "outside.txt") {
		t.Fatalf("restoring the file did not clear it: open=%t, err=%v, %q", open, err, report)
	}
}

func TestAPlanRequestMayAskTheOwnerFirst(t *testing.T) {
	m, _ := workerModel(t, "")
	p := &scriptProvider{responses: [][]provider.Event{{{TextDelta: "Which folder should it be built in?"}}}}
	registry, _ := agent.NewToolRegistry()
	m.agent, m.reviewTools = &agent.Agent{Provider: p, Tools: registry}, registry
	m.runTurn("Plan the entire change", "plan")()
	if result := (<-m.streamQueue).(turnDoneMsg); result.err != nil || p.i != 1 || result.taskStatus != "" {
		t.Fatalf("a question was not left for the owner: calls=%d, status=%q, err=%v", p.i, result.taskStatus, result.err)
	}
}

// A question that lists steps is still a question: nothing pushes the model
// into a plan before the owner answers.
func TestAQuestionWithAListIsNotForcedIntoAPlan(t *testing.T) {
	m, _ := workerModel(t, "")
	p := &scriptProvider{responses: [][]provider.Event{{{TextDelta: "I see two steps:\n- [ ] **1** the server\n- [ ] **2** the screens\nWhich country is this for first?"}}}}
	registry, _ := agent.NewToolRegistry()
	m.agent, m.reviewTools = &agent.Agent{Provider: p, Tools: registry}, registry
	m.runTurn("Plan an app for my mother", "plan")()
	if result := (<-m.streamQueue).(turnDoneMsg); result.err != nil || p.i != 1 || result.taskStatus != "" {
		t.Fatalf("the question was talked over: calls=%d, status=%q, err=%v", p.i, result.taskStatus, result.err)
	}
}

func TestDraftRecoveryAndPersistence(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	propose := func(id, plan string) provider.Event {
		args, _ := json.Marshal(map[string]string{"plan": plan, "why": "The first plan was too small."})
		return provider.Event{ToolCalls: []provider.ToolCall{{ID: id, Name: "propose_plan", Arguments: args}}}
	}
	p := &scriptProvider{responses: [][]provider.Event{
		{propose("a", "Objective: fix it\n- [ ] **1** fix it\n  check: go test ./...")},
		{propose("b", sampleDraft)},
		{{TextDelta: "The plan is in the card."}},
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

// A plan written as plain words is never saved unchecked: it goes back once,
// and reaches its card the one way every plan does.
func TestAPlanWrittenAsWordsIsSentTheOneWay(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	args, _ := json.Marshal(map[string]string{"plan": sampleDraft, "why": "The first plan was too small."})
	p := &scriptProvider{responses: [][]provider.Event{
		{{TextDelta: sampleDraft}},
		{{ToolCalls: []provider.ToolCall{{ID: "a", Name: "propose_plan", Arguments: args}}}},
		{{TextDelta: "The plan is in the card."}},
	}}
	registry, _ := agent.NewToolRegistry()
	m.agent, m.reviewTools = &agent.Agent{Provider: p, Tools: registry}, registry
	m.runTurn("Plan the entire change", "plan")()
	result := (<-m.streamQueue).(turnDoneMsg)
	if result.err != nil || p.i != 3 || !strings.Contains(result.taskStatus, "Plan drafted") {
		t.Fatalf("calls=%d, status=%q, err=%v", p.i, result.taskStatus, result.err)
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
	m.project.ApproveCommand = approveAll
	tools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, err = agent.NewToolRegistry(tools.Lookup("read_file"))
	if err != nil {
		t.Fatal(err)
	}
	m.setProjectKind("data", "owner", "")
	chose(t, &m, fullPlanKind)
	plan, _ := json.Marshal(map[string]string{"plan": fullPlan("- [ ] **1** Write the note\n  touches: note.txt\n  scope: Create the note.\n  check: git hash-object note.txt\n"), "straight": "a one-line note"})
	script := &scriptProvider{responses: [][]provider.Event{
		{{TextDelta: "Would you like me to draft a blueprint?"}},
		{{ToolCalls: []provider.ToolCall{{ID: "plan", Name: "propose_plan", Arguments: plan}}}},
		{{TextDelta: "The plan adds one note file."}},
		{{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: []byte(`{"path":"note.txt","content":"hello"}`)}}}},
		{{ToolCalls: []provider.ToolCall{{ID: "proof", Name: "run_command", Arguments: []byte(`{"command":"git hash-object note.txt"}`)}}}},
	}}
	m.agent = &agent.Agent{Model: m.modelName, Tools: tools, Provider: orchestraScript(func(req provider.Request) (provider.Stream, error) {
		return script.Stream(context.Background(), req)
	})}
	m.runTurn("Could you help with a note?")()
	m.Update(<-m.streamQueue)
	if m.planReviewOpen() || m.working {
		t.Fatal("a clarification started the workflow")
	}
	m.runTurn("Yes, make a note that says hello.")()
	m.Update(<-m.streamQueue)
	if !m.planReviewOpen() || m.blueprintLocked || m.working {
		t.Fatal("a proposed blueprint should open its card and wait for the owner")
	}
	m.specReview = false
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
	_, start := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	if start == nil || !m.blueprintLocked || !m.working {
		t.Fatal("approval did not start the existing driver")
	}
	if batch, ok := start().(tea.BatchMsg); ok {
		for _, cmd := range batch {
			cmd()
		}
	}
	// Messages arrive in no fixed order on a busy machine: take them until the work ends.
	for deadline := time.After(time.Minute); m.working; {
		select {
		case msg := <-m.streamQueue:
			m.Update(msg)
		case <-deadline:
			t.Fatal("the work never finished")
		}
	}
	// Nobody tried to break it here, so it is built and not yet proven.
	if m.board.Built != 1 || m.board.Proven != 0 || m.board.Open == "" || m.board.Pending || m.working || script.i != 5 {
		t.Fatalf("the work did not end built, and unproven until it is tried: %+v", m.board)
	}
}

func TestCheckThatEditsItsInputsDoesNotEarnProof(t *testing.T) {
	blueprint := "- [ ] **1** Edit and test\n  touches a.txt\n  scope: check the greeting\n  check: echo changed > a.txt"
	m, _ := workerModel(t, blueprint)
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	p := &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "check", Name: "run_command", Arguments: []byte(`{"command":"echo changed > a.txt"}`)}}}},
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

// pumpUntil runs the app's loop the way Bubble Tea does: each message goes
// back through Update and its commands run, until the awaited message comes.
// The order in which the chat and the work end is never assumed.
func pumpUntil(t *testing.T, m *model, cmd tea.Cmd, match func(tea.Msg) bool) tea.Msg {
	t.Helper()
	out := make(chan tea.Msg, 64)
	var start func(tea.Cmd)
	start = func(c tea.Cmd) {
		if c == nil {
			return
		}
		go func() {
			msg := c()
			if batch, ok := msg.(tea.BatchMsg); ok {
				for _, b := range batch {
					start(b)
				}
				return
			}
			if msg != nil {
				out <- msg
			}
		}()
	}
	start(cmd)
	timeout := time.After(time.Minute)
	for {
		select {
		case msg := <-out:
			if match(msg) {
				return msg
			}
			_, next := m.Update(msg)
			start(next)
		case <-timeout:
			t.Fatal("the awaited message never came")
			return nil
		}
	}
}

// With an open plan, conversation changes an unfinished task's file only with
// the owner's yes. When the owner asks
// for the work, the model starts it, and it is the same work the plan card
// and /work start: the task's scope and the whole plan's proof.
func TestChatWithAnOpenPlanChangesNothingAndStartsTheSameWork(t *testing.T) {
	m, root := workerModel(t, builtBlueprint)
	m.permissionMode = "auto"
	asked := 0
	m.project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) {
		if action == plannedFileAction {
			asked++
			return false, nil
		}
		return action != scopeAction, nil
	}
	if m.decide(plannedFileAction, "Path: b.txt") != "ask" {
		t.Fatal("a planned file changed in conversation without asking")
	}
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
	m.workTool = m.startWorkTool(func() { m.workAfterTurn = true }, func() { m.reviewAfterTurn = true })
	m.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "test-model"})
	m.modelName = "test-model"
	call := func(id, name, args string) []provider.Event {
		return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: []byte(args)}}}}
	}
	p := &scriptProvider{responses: [][]provider.Event{
		call("chat-write", "write_file", `{"path":"b.txt","content":"premature"}`),
		call("go", "start_work", `{}`),
		call("blocked", "write_file", `{"path":"b.txt","content":"premature"}`),
		call("edit-1", "write_file", `{"path":"a.txt","content":"first task"}`),
		call("first", "run_command", `{"command":"git grep --no-index -q first a.txt"}`),
		call("edit-2", "write_file", `{"path":"b.txt","content":"second task"}`),
		call("second", "run_command", `{"command":"git hash-object b.txt"}`),
		call("try", tryTool, `{"mistake":"b.txt holds the wrong words.","command":"git grep --no-index -q second b.txt"}`),
		says("Both notes are written."),
	}}
	m.agent = &agent.Agent{Provider: p, Tools: registry}
	m.busy = true
	m.runTurn("finish the locked plan")()
	_, next := m.Update(<-m.streamQueue)
	if _, err := os.Stat(filepath.Join(root, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("conversation changed a file: %v", err)
	}
	if asked != 1 {
		t.Fatalf("the owner was asked %d times", asked)
	}
	if !m.working {
		t.Fatal("start_work did not start the work")
	}
	done, ok := pumpUntil(t, m, next, func(msg tea.Msg) bool { done, ok := msg.(turnDoneMsg); return ok && done.jobStep != "" }).(turnDoneMsg)
	if !ok || done.err != nil || done.jobStep != "close" || !strings.Contains(done.taskStatus, "2/2 proven") {
		t.Fatalf("the work did not use the shared proof flow: %+v, err=%v", done, done.err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "b.txt")); string(data) != "second task" {
		t.Fatalf("work wrote a file outside the current task: %q", data)
	}
	seenDenial := false
	for _, msg := range done.turn.Messages {
		seenDenial = seenDenial || strings.Contains(msg.Content, "task 1 cannot edit b.txt")
	}
	if !seenDenial {
		t.Fatal("the model did not get the reason for the rejected edit")
	}
}

func TestLockedBlueprintWithoutTasksStaysOpenAndAllowsDirectOrders(t *testing.T) {
	m, root := workerModel(t, "Design notes without tasks")
	m.project.ApproveCommand = approveAll
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "test-model"})
	m.modelName = "test-model"
	m.agent = &agent.Agent{Tools: registry, Provider: &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: []byte(`{"path":"b.txt","content":"unexpected"}`)}}}},
		{{TextDelta: "b.txt is written."}},
	}}}
	m.runTurn("write b.txt")()
	<-m.streamQueue
	if _, err := os.Stat(filepath.Join(root, "b.txt")); err != nil {
		t.Fatalf("a direct order was not carried out: %v", err)
	}
	m.startWork("")()
	done := (<-m.streamQueue).(turnDoneMsg)
	if done.err == nil || !strings.Contains(done.err.Error(), "the locked plan has no tasks") || done.jobStep == "close" {
		t.Fatalf("taskless locked blueprint should stay open with a reason: %+v", done)
	}
}

// Advisors read the whole: Main edits without asking them about a task, they
// are asked once when every check has passed, and what they find reaches the
// closing report.
func TestAdvisorsReadTheWholeAtTheEndAndNeverEachTask(t *testing.T) {
	m, root := workerModel(t, strings.ReplaceAll(strings.SplitN(workerBlueprint, "- [ ] **2**", 2)[0], "git hash-object a.txt", holdsCorrected))
	m.project.ApproveCommand = approveAll
	registry, err := agent.NewToolRegistry(append(m.project.Tools(), m.keepNoteTool())...)
	if err != nil {
		t.Fatal(err)
	}
	p := &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "note", Name: "keep_note", Arguments: []byte(`{"note":"The name is English only."}`)}}}},
		{{ToolCalls: []provider.ToolCall{{ID: "fix", Name: "write_file", Arguments: []byte(`{"path":"a.txt","content":"corrected\n"}`)}}}},
		{{TextDelta: "Task 1 is done."}},
		{{ToolCalls: []provider.ToolCall{{ID: "look", Name: "read_file", Arguments: []byte(`{"path":"a.txt"}`)}}}},
		{{TextDelta: "nothing opens the file"}},
		{{TextDelta: "a.txt is corrected. Nobody has opened it yet."}},
	}}
	m.judgeModels, m.reviewTools = []string{"advisor"}, registry
	work := agent.Agent{Provider: p, Model: "worker", Tools: registry}
	j, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	m.drivePlan(&work, j.Spec)
	asked := 0
	turn, err := m.runOrchestra(context.Background(), &work, nil, "finish the job", func(event agent.JudgeEvent) {
		if event.Kind == "start" {
			asked++
			board, err := m.evaluateSpec(context.Background(), j.Spec)
			if err != nil || board.Pending || !strings.Contains(event.Text, "finish the job") {
				t.Fatalf("the advisors were asked before the whole was proven: %+v, %v\n%s", board, err, event.Text)
			}
		}
	})
	if err != nil || asked != 1 || !turn.Reported {
		t.Fatalf("asked=%d reported=%v err=%v", asked, turn.Reported, err)
	}
	var sent strings.Builder
	for _, message := range turn.Messages {
		sent.WriteString(message.Content)
	}
	// What differs from the approved plan is mended, never reported as a gap;
	// what was never in it is only suggested.
	for _, want := range []string{"nothing opens the file", "The name is English only.", "then repair only that, in the task it belongs to. The plan stays as it is.", "Missing from the plan: add its lines (propose_plan with changes)", "belongs in it too", "Live, the way a person gets it. Screens", "Not tried: how someone else gets it."} {
		if !strings.Contains(sent.String(), want) {
			t.Fatalf("the closing report was asked for without %q", want)
		}
	}
	if strings.Contains(sent.String(), "have not reviewed these files") {
		t.Fatal("above what the advisors said, it is told they have not read")
	}
	summary, _ := m.finishPlan(context.Background(), j, &turn, &err)
	data, readErr := os.ReadFile(filepath.Join(root, "a.txt"))
	if err != nil || readErr != nil || !strings.Contains(summary, "1/1 proven · closed") || string(data) != "corrected\n" {
		t.Fatalf("the task was not proven and closed: %s, %q, %v %v", summary, data, err, readErr)
	}
}

// readBeside sends a piece the advisors read first: the call returns at once,
// and what they said comes when they end.
func readBeside(t *testing.T, m *model, tool agent.Tool, ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
	t.Helper()
	m.streamQueue = nil
	at, err := tool.Call(ctx, args)
	if err != nil || !at.NotRun || !strings.Contains(at.Content, "advisors are reading it") {
		t.Fatalf("Main waited for the advisors: %+v %v", at, err)
	}
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		m.lanes.mu.Lock()
		kept := m.lanes.kept
		m.lanes.kept = nil
		m.lanes.mu.Unlock()
		if len(kept) == 1 {
			return kept[0].result, kept[0].err
		}
	}
	t.Fatal("what the advisors said never came")
	return agent.ToolResult{}, nil
}

// The advisors read the whole plan once, before the owner sees it.
func TestAdvisorsReadThePlanBeforeTheOwner(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	if err := m.closePlan("test"); err != nil {
		t.Fatal(err)
	}
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.setProjectKind("data", "owner", "")
	chose(t, m, fullPlanKind)
	asked := 0
	ctx := context.WithValue(context.Background(), wholeReviewKey{}, func(_ context.Context, what, body string) agent.Reading {
		asked++
		return agent.Reading{Said: "task 1 cannot be seen by the owner", Read: 1}
	})
	// What the owner said in passing holds nothing up: Main weighs it.
	spoken := &ownerSpoke{}
	spoken.add("Hmm maybe Tuesday could be a song one day, I am only thinking out loud here.")
	ctx = context.WithValue(ctx, ownerSpokeKey{}, spoken)
	draft := sampleDraft
	tool := m.proposePlanTool(func(int) {})
	args, _ := json.Marshal(map[string]string{"plan": draft, "straight": "a small change"})
	first, err := readBeside(t, m, tool, ctx, args)
	if err != nil || !strings.Contains(first.Content, "cannot be seen by the owner") || strings.Contains(first.Content, "a song") {
		t.Fatalf("%+v %v", first, err)
	}
	if !first.NotRun {
		t.Fatal("the plan held for the advisors counts as sent: sending it again, as asked, would be blocked as a repeat")
	}
	if _, waiting := m.waitingDraft(); waiting {
		t.Fatal("the owner was shown a plan the advisors had not read")
	}
	second, err := tool.Call(ctx, args)
	if err != nil || second.IsError || asked != 1 {
		t.Fatalf("asked=%d %+v %v", asked, second, err)
	}
	if _, waiting := m.waitingDraft(); !waiting {
		t.Fatal("the plan does not wait for the owner")
	}
	// The same tasks again cost nothing; changed ones are read once more, and
	// the version that takes the advice in goes to the owner.
	if _, err := tool.Call(ctx, args); err != nil || asked != 1 {
		t.Fatalf("an unchanged plan was read again: asked=%d %v", asked, err)
	}
	args, _ = json.Marshal(map[string]string{"plan": draft + "\n- [ ] **9** One more thing\n  serves: R1\n  needs: —\n  touches: nine.txt\n  scope: add it\n  check: `test -f nine.txt`\n", "straight": "a small change"})
	changed, err := readBeside(t, m, tool, ctx, args)
	if err != nil || asked != 2 || !strings.Contains(changed.Content, "cannot be seen by the owner") {
		t.Fatalf("a changed plan reached the owner unread: asked=%d %+v %v", asked, changed, err)
	}
	if last, err := tool.Call(ctx, args); err != nil || last.IsError || asked != 2 {
		t.Fatalf("the plan was read without an end: asked=%d %+v %v", asked, last, err)
	}
	if card, _ := m.waitingDraft(); !strings.Contains(string(card.blueprint), "One more thing") {
		t.Fatal("the changed plan does not wait for the owner")
	}
}

// A reading cut off before its end is no reading: Main hears that nobody has
// spoken, and the plan goes to them again.
func TestAStoppedReadingIsNotAnAnswer(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	if err := m.closePlan("test"); err != nil {
		t.Fatal(err)
	}
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.setProjectKind("data", "owner", "")
	chose(t, m, fullPlanKind)
	asked := 0
	ctx := context.WithValue(context.Background(), wholeReviewKey{}, func(ctx context.Context, what, body string) agent.Reading {
		if asked++; asked == 1 {
			m.stopLanes()
			<-ctx.Done()
			return agent.Reading{}
		}
		return agent.Reading{Said: "task 1 cannot be seen by the owner", Read: 1}
	})
	args, _ := json.Marshal(map[string]string{"plan": sampleDraft, "straight": "a small change"})
	cut, err := readBeside(t, m, m.proposePlanTool(func(int) {}), ctx, args)
	if err != nil || !strings.Contains(cut.Content, "stopped before its end") || strings.Contains(cut.Content, "From your advisors") {
		t.Fatalf("a cut-off reading was told as one: %+v %v", cut, err)
	}
	again, err := readBeside(t, m, m.proposePlanTool(func(int) {}), ctx, args)
	if err != nil || asked != 2 || !strings.Contains(again.Content, "cannot be seen by the owner") {
		t.Fatalf("not read again: asked=%d %+v %v", asked, again, err)
	}
}

func TestManualAndModelUseSameProofRules(t *testing.T) {
	// A tip shown once would come between the result and the end, and whether
	// it was shown depends on which tests ran first.
	defer func(on bool) { tipsOn = on }(tipsOn)
	tipsOn = false
	for _, check := range []string{"echo changed > a.txt", "git hash-object missing; echo finished", "git hash-object missing | git hash-object --stdin", "git grep --no-index -q greeting a.txt"} {
		wantPass := check == "git grep --no-index -q greeting a.txt"
		for _, manual := range []bool{true, false} {
			t.Run(fmt.Sprintf("manual=%t/%s", manual, check), func(t *testing.T) {
				m, root := workerModel(t, "- [ ] **1** Verify the greeting\n  touches a.txt\n  scope: check the greeting\n  check: "+check)
				if manual {
					if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("greeting"), 0600); err != nil {
						t.Fatal(err)
					}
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
					// The task's work comes first, so its check is the task's proof.
					p := &scriptProvider{responses: [][]provider.Event{
						{{ToolCalls: []provider.ToolCall{{ID: "work", Name: "write_file", Arguments: []byte(`{"path":"a.txt","content":"greeting"}`)}}}},
						{{ToolCalls: []provider.ToolCall{{ID: "proof", Name: "run_command", Arguments: args}}}},
						{{TextDelta: "NEEDS_OWNER: This check needs a decision."}},
					}}
					if wantPass {
						p.responses[2] = []provider.Event{{TextDelta: "The greeting is in a.txt."}}
					}
					work := &agent.Agent{Provider: p, Tools: registry}
					m.drivePlan(work, m.readSpec())
					turn, err := work.RunTurn(context.Background(), nil, "prove the check")
					if err != nil || turn.NeedsOwner == wantPass {
						t.Fatalf("unexpected model result: needs owner=%t err=%v", turn.NeedsOwner, err)
					}
				}
				// The same receipt rules for both: a passing check builds the
				// task. The model's work goes on to the final proof.
				board, err := m.evaluateSpec(context.Background(), m.readSpec())
				if err != nil || (board.Built == 1) != wantPass || !manual && (board.Proven == 1) != wantPass {
					t.Fatalf("unexpected proof: %s, %v", board.Summary(), err)
				}
			})
		}
	}
}

// A task's check among other commands is the task's proof all the same: no
// question for it, its own receipt, and what else broke is not held against it.
func TestACheckAmongOtherCommandsCounts(t *testing.T) {
	const check = "git grep --no-index -q greeting a.txt"
	for _, other := range []string{"echo other", "exit 3"} {
		m, _ := workerModel(t, "- [ ] **1** Greet\n  touches a.txt\n  scope: the greeting\n  check: "+check)
		m.project.ApproveCommand = func(_ context.Context, _, detail string) (bool, error) {
			if strings.Contains(detail, check) {
				t.Error("the check was asked about again")
			}
			return true, nil
		}
		registry, err := agent.NewToolRegistry(m.project.Tools()...)
		if err != nil {
			t.Fatal(err)
		}
		args, _ := json.Marshal(map[string][]string{"commands": {other, check}})
		p := &scriptProvider{responses: [][]provider.Event{
			{{ToolCalls: []provider.ToolCall{{ID: "work", Name: "write_file", Arguments: []byte(`{"path":"a.txt","content":"greeting"}`)}}}},
			{{ToolCalls: []provider.ToolCall{{ID: "proof", Name: "run_command", Arguments: args}}}},
			{{TextDelta: "The greeting is in a.txt."}},
		}}
		work := &agent.Agent{Provider: p, Tools: registry}
		m.drivePlan(work, m.readSpec())
		if _, err := work.RunTurn(context.Background(), nil, "prove the check"); err != nil {
			t.Fatal(err)
		}
		runs, err := m.taskReceipts(m.readSpec().ID, "1")
		if err != nil || !slices.ContainsFunc(runs, func(run provider.Execution) bool {
			return run.By == "" && run.Status == "passed" && run.Command == check && run.ProofVersion == currentProofVersion
		}) {
			t.Errorf("%s: no receipt of the check: %+v, %v", other, runs, err)
		}
	}
}

func TestHelperOnlyReadsAndNeverChangesFiles(t *testing.T) {
	m, root := workerModel(t, workerBlueprint)
	var err error
	m.client, err = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "helper"})
	if err != nil {
		t.Fatal(err)
	}
	m.project.ApproveCommand = approveAll
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	p := &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "write", Name: "write_file", Arguments: []byte(`{"path":"b.txt","content":"helper"}`)}}}},
		{{TextDelta: "I can only read here."}},
	}}
	m.agent = &agent.Agent{Provider: p, Tools: registry}
	guard, err := m.lockWork()
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Close()
	// A helper talks and reads; it never changes files, so it never needs
	// the work lock another session holds.
	m.startHelper("helper", "make changes")()
	for {
		if _, ok := (<-m.streamQueue).(turnDoneMsg); ok {
			break
		}
	}
	if _, err = os.Stat(filepath.Join(root, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("helper modified a locked project: %v", err)
	}
}

func TestWorkerShowsInvalidPlanReason(t *testing.T) {
	m, _ := workerModel(t, "- [ ] **1** Cannot start\n  needs 9\n  check: git hash-object a.txt")
	m.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "test-model"})
	m.modelName = "test-model"
	m.agent = &agent.Agent{Provider: &scriptProvider{}}
	m.Update(m.startWork("")())
	m.Update(<-m.streamQueue)
	if m.working || !m.turnStopped || !strings.Contains(m.transcript, "depends on missing task 9") {
		t.Fatalf("the work hid the reason: %s", m.transcript)
	}
}

// A status answer that lists the plan's tasks is an answer: it is neither
// turned back nor saved as a new plan.
func TestChatStatusListingTasksIsJustAnAnswer(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	registry, _ := agent.NewToolRegistry(m.project.Tools()...)
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
	m.workTool = m.startWorkTool(func() { m.workAfterTurn = true }, func() { m.reviewAfterTurn = true })
	m.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "test-model"})
	m.modelName = "test-model"
	m.agent = &agent.Agent{Tools: registry, Provider: &scriptProvider{responses: [][]provider.Event{
		{{TextDelta: "Where it stands:\n- [x] **1** first\n- [ ] **2** second (needs b.txt)"}},
	}}}
	m.runTurn("where are we?")()
	done := (<-m.streamQueue).(turnDoneMsg)
	if done.err != nil || done.taskStatus != "" || !strings.Contains(done.turn.AssistantText, "Where it stands") {
		t.Fatalf("a status answer was treated as a plan: %v %+v", done.err, done)
	}
	if drafts, _ := filepath.Glob(filepath.Join(m.stateDir, "*.draft.md")); len(drafts) > 0 {
		t.Fatal("a status answer was saved as a plan")
	}
}

// When the model says it is done, Mr. Code runs the task's check itself; on
// the same files a failed check is not run again.
func TestMrCodeRunsTheCheckWhenTheModelSaysDone(t *testing.T) {
	m, root := workerModel(t, "- [ ] **1** Make b\n  touches b.txt\n  scope: create b\n  check: git hash-object b.txt")
	registry, _ := agent.NewToolRegistry(m.project.Tools()...)
	var said []string
	m.notify = func(text string) { said = append(said, text) }
	p := &scriptProvider{responses: [][]provider.Event{
		{{TextDelta: "Done."}},
		{{TextDelta: "Done, really."}},
		{{ToolCalls: []provider.ToolCall{{ID: "w", Name: "write_file", Arguments: []byte(`{"path":"b.txt","content":"b"}`)}}}},
		{{TextDelta: "Now it is done."}},
		{{TextDelta: "b.txt holds b."}},
	}}
	m.project.ApproveCommand = approveAll
	work := agent.Agent{Provider: p, Tools: registry}
	m.drivePlan(&work, m.readSpec())
	if _, err := work.RunTurn(context.Background(), nil, "make b"); err != nil {
		t.Fatal(err)
	}
	board, _ := m.evaluateSpec(context.Background(), m.readSpec())
	// Two runs on different files (before and after b.txt), none on the same
	// files twice, the final proof's included.
	checks := 0
	for _, line := range said {
		if strings.HasPrefix(line, "Checking task 1") {
			checks++
		}
	}
	if _, err := os.Stat(filepath.Join(root, "b.txt")); err != nil || board.Pending || board.Proven != 1 || checks != 2 {
		t.Fatalf("checks=%d board=%s said=%q", checks, board.Summary(), said)
	}
}

// A check that can pass only once a later task exists does not hold the work
// hostage: after two tries the task is set aside, the work goes on, and the
// final proof proves every task on the same files.
func TestALaterTaskCanMendAnEarlierCheck(t *testing.T) {
	limitTries(t, 2)
	m, root := workerModel(t, `- [ ] **1** First
  touches a.txt
  scope: the first part
  check: git hash-object c.txt
- [ ] **2** Second
  needs 1
  touches b.txt
  scope: the second part
  check: git hash-object b.txt
- [ ] **3** Third
  needs 2
  touches c.txt
  scope: the third part
  check: git hash-object c.txt && git hash-object b.txt`)
	registry, _ := agent.NewToolRegistry(m.project.Tools()...)
	write := func(path, content string) []provider.Event {
		args, _ := json.Marshal(map[string]string{"path": path, "content": content})
		return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: path + content, Name: "write_file", Arguments: args}}}}
	}
	done := []provider.Event{{TextDelta: "Done."}}
	p := &scriptProvider{responses: [][]provider.Event{
		write("a.txt", "x"), done, // try 1 of task 1
		write("a.txt", "y"), done, // try 2: set aside
		write("b.txt", "b"), done, // task 2 built
		write("c.txt", "c"), done, // task 3 built, then the final proof
		{{TextDelta: "All three files are there."}},
	}}
	m.project.ApproveCommand = approveAll
	work := agent.Agent{Provider: p, Tools: registry}
	m.drivePlan(&work, m.readSpec())
	if _, err := work.RunTurn(context.Background(), nil, "build it"); err != nil {
		t.Fatal(err)
	}
	board, err := m.evaluateSpec(context.Background(), m.readSpec())
	if err != nil || board.Pending || board.Proven != 3 || p.i != 9 {
		t.Fatalf("calls=%d board=%s\n%s %v", p.i, board.Summary(), board.Details, err)
	}
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
}

// A check that times out or changes files it must not is a try like a failed
// one, so such a task is set aside and the work moves on; a re-check that
// finds a break does not spend the task's tries.
func TestStuckChecksAreTriesButRechecksAreNot(t *testing.T) {
	limitTries(t, 2)
	m, root := workerModel(t, "- [ ] **1** One\n  touches a.txt\n  check: git hash-object a.txt\n- [ ] **2** Two\n  touches b.txt\n  check: git hash-object b.txt")
	s := m.readSpec()
	ctx := context.Background()
	record := func(task, status, by string) {
		code := 1
		if err := m.recordExecution(provider.Execution{Plan: s.ID, Task: task, Command: "git hash-object a.txt", Status: status, ExitCode: &code, Workspace: m.project.Workspace(ctx), By: by, ProofVersion: currentProofVersion}); err != nil {
			t.Fatal(err)
		}
	}
	record("1", "interrupted", "")
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("changed"), 0600)
	record("1", "unverified", "mrcode")
	board, err := m.evaluateSpec(ctx, s)
	if err != nil || len(board.Aside) != 1 || board.NextID != "2" {
		t.Fatalf("a timed-out and a file-changing check are two tries: %s", board.Summary())
	}
	m2, root2 := workerModel(t, "- [ ] **1** One\n  touches a.txt\n  check: git hash-object a.txt")
	s2 := m2.readSpec()
	code := 0
	m2.recordExecution(provider.Execution{Plan: s2.ID, Task: "1", Command: "git hash-object a.txt", Status: "passed", ExitCode: &code, Workspace: m2.project.Workspace(ctx), ProofVersion: currentProofVersion})
	os.Remove(filepath.Join(root2, "a.txt"))
	failed := 1
	m2.recordExecution(provider.Execution{Plan: s2.ID, Task: "1", Command: "git hash-object a.txt", Status: "failed", ExitCode: &failed, Workspace: m2.project.Workspace(ctx), By: "neighbour"})
	board, err = m2.evaluateSpec(ctx, s2)
	if err != nil || !board.Reopened || board.Rows[0].Tries != 0 {
		t.Fatalf("a re-check spent a try: %+v %v", board.Rows, err)
	}
}

// The work pauses only when nothing changed at all: the same final failures
// on the same files. Any change gives the final proof another round.
func TestFinalProofPausesOnlyWhenNothingMoved(t *testing.T) {
	m, root := workerModel(t, "- [ ] **1** One\n  touches z.txt\n  check: git hash-object z.txt")
	s := m.readSpec()
	ctx := context.Background()
	if _, err := m.finalProof(ctx, s); err != nil {
		t.Fatalf("a first failing final proof opens a new round: %v", err)
	}
	if told, err := m.finalProof(ctx, s); err != nil || !strings.Contains(told, "nothing was changed") {
		t.Fatalf("Main is told first: %q %v", told, err)
	}
	if _, err := m.finalProof(ctx, s); !errors.Is(err, errNoProgress) {
		t.Fatalf("the same failure on the same files must pause: %v", err)
	}
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("moved"), 0600)
	if _, err := m.finalProof(ctx, s); err != nil {
		t.Fatalf("after a change the final proof gets another round: %v", err)
	}
	state, _ := m.readPass(s.ID)
	if state.Round != 4 {
		t.Fatalf("round = %d", state.Round)
	}
}

// The task's own check, approved with the plan, runs without asking whoever
// runs it: Main alone, or the Coder in a team. One path.
func TestTheCoderRunsThePlansCheckWithoutAskingAgain(t *testing.T) {
	m, root := workerModel(t, "- [ ] **1** Make b\n  touches b.txt\n  scope: create b\n  check: git hash-object b.txt")
	m.project.ApproveCommand = approveAll
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	if m.reviewTools, err = agent.NewToolRegistry(registry.Lookup("read_file")); err != nil {
		t.Fatal(err)
	}
	var asked []string
	m.project.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
		asked = append(asked, action+": "+detail)
		return true, nil
	}
	m.coderModel = "coder"
	call := func(id, name, args string) provider.Event {
		return provider.Event{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: []byte(args)}}}
	}
	p := &scriptProvider{responses: [][]provider.Event{
		{call("d", "delegate_task", `{"task_id":"1","model_id":"","instructions":"Create b.txt and run the check."}`)},
		{call("w", "write_file", `{"path":"b.txt","content":"b"}`)},
		{call("c", "run_command", `{"command":"git hash-object b.txt"}`)},
		{{TextDelta: "READY: b.txt exists and the check passed."}},
		{call("k", "check_task", `{"task_id":"1"}`)},
		{{TextDelta: "Task 1 is done."}},
	}}
	work := agent.Agent{Provider: p, Model: "main", Tools: registry}
	m.drivePlan(&work, m.readSpec())
	if _, err := m.runOrchestra(context.Background(), &work, nil, "finish the job", nil); err != nil {
		t.Fatal(err)
	}
	board, _ := m.evaluateSpec(context.Background(), m.readSpec())
	if _, err := os.Stat(filepath.Join(root, "b.txt")); err != nil || board.Pending || board.Proven != 1 {
		t.Fatalf("the Coder did not finish task 1: %s, %v", board.Summary(), err)
	}
	for _, question := range asked {
		if strings.Contains(question, "git hash-object b.txt") {
			t.Fatalf("the plan's own check asked again when the Coder ran it: %q", asked)
		}
	}
}

// A final proof ends when a file it covered changes, even to the same size
// and time.
func TestFinalProofEndsWhenAFileChangesInPlace(t *testing.T) {
	ctx := context.Background()
	m, root := workerModel(t, "- [ ] **1** first\n  touches a.txt\n  scope: x\n  check: git hash-object a.txt")
	path, old := filepath.Join(root, "a.txt"), time.Now().Add(-time.Hour)
	put := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	put("one")
	plan := m.readSpec()
	if passed, _, err := m.checkTask(ctx, plan, plan.Tasks[0], "mrcode"); !passed || err != nil {
		t.Fatal(passed, err)
	}
	if _, err := m.finalProof(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if board, _ := m.evaluateSpec(ctx, plan); board.Proven != 1 {
		t.Fatalf("not proven: %s", board.Summary())
	}
	put("two")
	if board, _ := m.evaluateSpec(ctx, plan); board.Proven != 0 || !board.Pending {
		t.Fatalf("the proof outlived the file it covered: %s", board.Summary())
	}
}

// A final proof that changes the project's own files names them.
func TestAFinalProofNamesTheFilesItChanged(t *testing.T) {
	needsShell(t)
	m, _ := workerModel(t, "- [ ] **1** first\n  touches a.txt\n  scope: x\n  check: echo ran >> run.txt")
	if said, _ := m.finalProof(t.Context(), m.readSpec()); !strings.Contains(said, "changed while it ran: run.txt.") {
		t.Fatalf("it does not say what changed: %s", said)
	}
}

// During work, a model the owner has not heard from in update_minutes is
// told so once, as a fact; words to the owner start the time again.
func TestTheOwnerIsKeptUpdated(t *testing.T) {
	defer func(n int) { updateMinutes = n }(updateMinutes)
	updateMinutes = 10
	h := newOwnerHeard()
	work := []provider.Message{{Role: "user", Content: "build it"}, {Role: "assistant"}, {Role: "tool", Content: "ok"}}
	if h.note(work) != "" {
		t.Fatal("reminded at once")
	}
	h.spoke = time.Now().Add(-25 * time.Minute)
	work = append(work, provider.Message{Role: "assistant"}, provider.Message{Role: "tool", Content: "ok"})
	note := h.note(work)
	if !strings.Contains(note, "The owner last heard from you 25m ago") {
		t.Fatalf("no reminder: %q", note)
	}
	if h.note(work) != "" {
		t.Fatal("reminded twice in a row")
	}
	h.spoke = time.Now().Add(-25 * time.Minute)
	work = append(work, provider.Message{Role: "assistant", Content: "Task 3 is built; its check runs next."})
	if h.note(work) != "" {
		t.Fatal("reminded right after the model spoke to the owner")
	}
	updateMinutes = 0
	h.spoke = time.Now().Add(-time.Hour)
	if h.note(work) != "" {
		t.Fatal("reminded with update_minutes 0")
	}
}

// Every check passed and the end waits on the owner for
// something only they can do: the plan stays open until they answer. Then it closes.
func TestAPlanWaitingOnTheOwnersAnswerAtTheEndStaysOpen(t *testing.T) {
	m, root := workerModel(t, strings.SplitN(workerBlueprint, "- [ ] **2**", 2)[0])
	plan := m.readSpec()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a.txt"), 0600); err != nil {
		t.Fatal(err)
	}
	if passed, out, err := m.checkTask(context.Background(), plan, plan.Tasks[0], "mrcode"); err != nil || !passed {
		t.Fatalf("%s %v", out, err)
	}
	if final, err := m.finalProof(context.Background(), plan); err != nil {
		t.Fatal(final, err)
	}
	j, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	asks := agent.Turn{Reported: true, NeedsOwner: true, AssistantText: "NEEDS_OWNER: Everything passed. The store listing needs your account."}
	var runErr error
	summary, step := m.finishPlan(context.Background(), j, &asks, &runErr)
	if j.board.Closed || strings.Contains(summary, "closed") || step != "close" || m.readSpec().ID == "" {
		t.Fatalf("the plan closed while the owner's answer was awaited: %s %s %v", summary, step, runErr)
	}
	done := agent.Turn{Reported: true, AssistantText: "Shipped; the live site is the new build."}
	if summary, _ = m.finishPlan(context.Background(), j, &done, &runErr); !strings.Contains(summary, "closed") {
		t.Fatalf("the plan did not close after the answer: %s %v", summary, runErr)
	}
}

// Red first: a check that passes before any of its task's files changed is
// not the task's proof and spends no try; once the work is there, it is.
func TestACheckThatPassesBeforeTheWorkDoesNotProveItsTask(t *testing.T) {
	m, root := workerModel(t, "- [ ] **1** first\n      needs —\n      touches a.txt\n      scope: keep it simple\n      check: git hash-object a.txt\n")
	ctx := context.Background()
	plan := m.readSpec()
	task := plan.Tasks[0]
	m.rememberFilesAtStart(ctx, plan, task)
	passed, out, err := m.checkTask(ctx, plan, task, "mrcode")
	if err != nil || passed || !strings.Contains(out, "Task 1 is not proven") {
		t.Fatalf("a check that passed on what was already there proved its task: %v %v\n%s", passed, err, out)
	}
	board, err := m.evaluateSpec(ctx, plan)
	if err != nil || board.Built != 0 || board.Rows[0].Tries != 0 {
		t.Fatalf("built=%d tries=%d %v", board.Built, board.Rows[0].Tries, err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("the work\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// With the work there too: this check passes with or without it.
	if passed, out, err := m.checkTask(ctx, plan, task, "mrcode"); err != nil || passed || !strings.Contains(out, "passes without its work") {
		t.Fatalf("a check that cannot tell proved its task: %v\n%s", err, out)
	}
	if board, _ := m.evaluateSpec(ctx, plan); board.Built != 0 || board.Rows[0].Tries != 0 {
		t.Fatalf("built=%d tries=%d", board.Built, board.Rows[0].Tries)
	}
	// The live test runs and looks; a task with no files of its own has
	// nothing to change. Neither is held to red first.
	if redFirstApplies(spec.Task{ID: "2", Touches: []string{"a.txt"}, AsUser: "walk it"}) || redFirstApplies(spec.Task{ID: "3"}) {
		t.Fatal("red first held the live test or a task without files")
	}
}

// A task whose check passes on what is there and whose work changes nothing
// waits on the owner: Mr. Code does not run it again on the same files, and
// the owner's own run of the check builds it.
func TestAVerifyOnlyTaskIsBuiltByTheOwnersOwnCheck(t *testing.T) {
	defer func(on bool) { tipsOn = on }(tipsOn)
	tipsOn = false
	m, _ := workerModel(t, "- [ ] **1** Verify the greeting\n  touches a.txt\n  scope: check the greeting\n  check: git hash-object a.txt")
	var work agent.Agent
	m.drivePlan(&work, m.readSpec())
	if _, _, err := work.Progress(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	said, done, err := work.Ready(context.Background())
	if err != nil || done || !strings.Contains(said, "does not prove the task yet") || !strings.Contains(said, "NEEDS_OWNER") {
		t.Fatalf("first check: %v %v %s", done, err, said)
	}
	if said, done, err := work.Ready(context.Background()); err != nil || done || !strings.Contains(said, "same files") {
		t.Fatalf("the same check ran again on the same files: %v %v %s", done, err, said)
	}
	m.runShell("!git hash-object a.txt")()
	<-m.streamQueue
	if finished := (<-m.streamQueue).(turnDoneMsg); finished.err != nil {
		t.Fatalf("the owner's check: %v", finished.err)
	}
	if board, err := m.evaluateSpec(context.Background(), m.readSpec()); err != nil || board.Built != 1 {
		t.Fatalf("the owner's own check did not build the task: %s %v", board.Summary(), err)
	}
}

// Work done under a plan still counts after the owner approves a revised
// one, and a plan already running before tasks' files were noted is not held.
func TestRedFirstKeepsEarlierWorkAcrossPlans(t *testing.T) {
	m, root := workerModel(t, "- [ ] **1** first\n      needs —\n      touches a.txt\n      scope: keep it simple\n      check: git grep --no-index -q work a.txt\n")
	ctx := context.Background()
	old := m.readSpec()
	m.rememberFilesAtStart(ctx, old, old.Tasks[0])
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("the work\n"), 0600); err != nil {
		t.Fatal(err)
	}
	revised := spec.Parse("- [ ] **1** first\n      needs —\n      touches a.txt\n      scope: keep it simpler\n      check: git grep --no-index -q work a.txt\n")
	if revised.ID == old.ID {
		t.Fatal("the revised plan has the same id")
	}
	m.carryProof(old, revised, nil)
	m.rememberFilesAtStart(ctx, revised, revised.Tasks[0])
	if passed, out, err := m.checkTask(ctx, revised, revised.Tasks[0], "mrcode"); err != nil || !passed {
		t.Fatalf("the work done under the earlier plan no longer counted: %v\n%s", err, out)
	}

	running := spec.Parse("- [ ] **1** first\n      needs —\n      touches a.txt\n      scope: already running\n      check: git hash-object a.txt\n- [ ] **2** second\n      needs 1\n      touches a.txt\n      scope: next\n      check: git hash-object a.txt\n")
	if _, _, err := m.checkTask(ctx, running, running.Tasks[0], "mrcode"); err != nil {
		t.Fatal(err)
	}
	if !m.startedBefore(running.ID, "2") {
		t.Fatal("a plan that ran before tasks' files were noted was held to red first")
	}
}

// Told that its check passes on a file already there, a task takes the file
// away and has its check corrected. Making the same file again is its work.
func TestAFileTakenAwayAndMadeAgainIsWork(t *testing.T) {
	plan := func(check string) string {
		return "- [ ] **1** first\n      needs —\n      touches made.txt\n      scope: make it\n      check: " + check + "\n"
	}
	for name, taken := range map[string]bool{"taken away first": true, "left as it was": false} {
		t.Run(name, func(t *testing.T) {
			m, root := workerModel(t, plan("git hash-object made.txt"))
			ctx, file := context.Background(), filepath.Join(root, "made.txt")
			write := func() {
				if err := os.WriteFile(file, []byte("the same every time\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write()
			old := m.readSpec()
			m.rememberFilesAtStart(ctx, old, old.Tasks[0])
			if taken {
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
			}
			revised := spec.Parse(plan("git grep --no-index -q same made.txt"))
			m.carryProof(old, revised, nil)
			m.carryTestsAtStart(old.ID, "1", revised.ID, "1")
			m.rememberFilesAtStart(ctx, revised, revised.Tasks[0])
			write()
			run, out, err := m.checkTask(ctx, revised, revised.Tasks[0], "mrcode")
			if last, _, _ := m.lastCheck(revised.ID, "1"); err != nil || (last.Status == "passed") != taken {
				t.Errorf("recorded %s, %v: %v\n%s", last.Status, run, err, out)
			}
		})
	}
}

// A live test that also builds something is not proven by a check that passes
// on what earlier tasks built; one that only runs and looks is.
func TestALiveTestThatBuildsNeedsItsWork(t *testing.T) {
	t.Run("the final proof opened it again", func(t *testing.T) {
		m, _ := workerModel(t, "- [ ] **1** Live test\n  touches: a.txt, made.txt\n  as a user: open it and look\n  check: git hash-object a.txt")
		ctx, plan := context.Background(), m.readSpec()
		m.rememberFilesAtStart(ctx, plan, plan.Tasks[0])
		if err := m.reopenForBreak(plan, nil, "made.txt is missing"+strings.Repeat("\nand more was found", 60), m.project.Workspace(ctx)); err != nil {
			t.Fatal(err)
		}
		// No check failed, so the record says none did, and the task still
		// needs its work.
		if last, ran, _ := m.lastCheck(plan.ID, "1"); !ran || last.Status != reopenedStatus {
			t.Fatalf("recorded as %+v", last)
		}
		// What was found reaches the one who repairs it: Main's note and a
		// Coder's brief, whole.
		if board, err := m.evaluateSpec(ctx, plan); err != nil || !strings.Contains(m.taskBrief(plan, board, plan.Tasks[0]), "What was found:\nmade.txt is missing") {
			t.Errorf("a Coder is not told: %v", err)
		}
		work := &agent.Agent{}
		m.drivePlan(work, plan)
		if note, open, err := work.Progress(ctx, nil); err != nil || !open || !strings.Contains(note, "What was found:\nmade.txt is missing") {
			t.Errorf("Main is not told: %v\n%s", err, note)
		}
		_, out, err := m.checkTask(ctx, plan, plan.Tasks[0], "mrcode")
		if board, _ := m.evaluateSpec(ctx, plan); err != nil || board.Built != 0 || !strings.Contains(out, "made.txt") {
			t.Errorf("built %d without its work: %v\n%s", board.Built, err, out)
		}
	})
	for name, c := range map[string]struct {
		touches string
		make    string
		built   int
	}{
		"it lists a file nobody made":  {"a.txt, made.txt", "", 0},
		"the file is made":             {"a.txt, made.txt", "made.txt", 1},
		"it only runs what is there":   {"a.txt", "", 1},
		"it changed a file of its own": {"a.txt, made.txt", "a.txt", 1},
	} {
		t.Run(name, func(t *testing.T) {
			m, root := workerModel(t, "- [ ] **1** Live test\n  touches: "+c.touches+"\n  as a user: open it and look\n  check: git hash-object a.txt")
			ctx, plan := context.Background(), m.readSpec()
			m.rememberFilesAtStart(ctx, plan, plan.Tasks[0])
			if c.make != "" {
				if err := os.WriteFile(filepath.Join(root, c.make), []byte("new\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, out, err := m.checkTask(ctx, plan, plan.Tasks[0], "mrcode")
			board, _ := m.evaluateSpec(ctx, plan)
			if err != nil || board.Built != c.built || c.built == 0 && !strings.Contains(out, "made.txt") {
				t.Errorf("built %d, want %d: %v\n%s", board.Built, c.built, err, out)
			}
		})
	}
}

// A file the live test made for itself and took away again is not missing.
func TestATemporaryFileIsNotMissingWork(t *testing.T) {
	step := func(command string) []provider.Event {
		args, _ := json.Marshal(map[string]string{"command": command})
		return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: command, Name: "run_command", Arguments: args}}}}
	}
	m, _ := workerModel(t, "- [ ] **1** Live test\n  touches: a.txt, probe.sh\n  as a user: open it and look\n  check: git hash-object a.txt")
	m.project.ApproveCommand = approveAll
	_, why, _ := workToTheEnd(t, m, step("echo look > probe.sh"), step("rm probe.sh"), says("Done."), says("Done."), says("Done."), says("Done."))
	if board, err := m.evaluateSpec(context.Background(), m.readSpec()); err != nil || board.Built != 1 {
		t.Fatalf("built %d: %v %s", board.Built, err, why)
	}
}

// Sent again while they still read, a plan waits for them; the owner's words
// come first even then.
func TestMainStaysFreeWhileTheAdvisorsRead(t *testing.T) {
	m, _ := workerModel(t, "")
	m.sessionPath, m.steer = filepath.Join(m.stateDir, "session-a.json"), make(chan string, 1)
	open := make(chan struct{})
	ctx := context.WithValue(context.Background(), wholeReviewKey{}, func(context.Context, string, string) agent.Reading {
		<-open
		return agent.Reading{Said: "one thing is missing", Read: 1}
	})
	if got, waits := m.advisorsFirst(ctx, "study", "x", "", "- Send it again."); !waits || !strings.Contains(got.Content, "advisors are reading it") {
		t.Fatalf("%+v", got)
	}
	m.steer <- "Is it going well?"
	if got, waits := m.advisorsFirst(ctx, "study", "x", "", ""); !waits || !got.Owner || !strings.Contains(got.Content, "Is it going well?") {
		t.Fatalf("the owner waited for the advisors: %+v", got)
	}
	time.AfterFunc(20*time.Millisecond, func() { close(open) })
	if got, waits := m.advisorsFirst(ctx, "study", "x", "", ""); !waits || !strings.Contains(got.Content, "one thing is missing") || !strings.Contains(got.Content, "Send it again") {
		t.Fatalf("%+v", got)
	}
	if got, waits := m.advisorsFirst(ctx, "study", "x", "", ""); waits {
		t.Fatalf("read twice: %+v", got)
	}
}

// One who does not answer holds nobody: Main ends the reading and goes on with
// what the others said. The owner's stop leaves the piece to be read again.
func TestMainGoesOnWithoutAnAdvisorWhoIsSilent(t *testing.T) {
	for name, c := range map[string]struct {
		read    int
		said    string
		byMain  bool
		content string
		waits   bool
	}{
		"one of two answered": {1, "one thing is missing", true, "one thing is missing", false},
		"nobody answered":     {0, "slow could not answer", true, "no advisor could read", false},
		"the owner's stop":    {0, "slow could not answer", false, "stopped before its end", true},
	} {
		m, _ := workerModel(t, "")
		m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
		ctx := context.WithValue(context.Background(), wholeReviewKey{}, func(ctx context.Context, _, _ string) agent.Reading {
			<-ctx.Done()
			return agent.Reading{Said: c.said, Read: c.read, Unread: []string{"slow (context canceled)"}}
		})
		m.advisorsFirst(ctx, "study", "x", "", "")
		l := m.lanesActive()[0]
		got := ""
		if c.byMain {
			result, err := m.stopLaneTool().Call(ctx, json.RawMessage(`{"lane":"`+l.id+`"}`))
			if err != nil {
				t.Fatal(err)
			}
			got = result.Content
		} else {
			l.claim()
			l.stop()
			l.ends(time.Second)
			result, _ := l.finish()
			got = result.Content
		}
		m.lanes.drop(l.id)
		if !strings.Contains(got, c.content) || strings.Contains(got, "not proven") {
			t.Errorf("%s: %q", name, got)
		}
		if unread := m.beginText("unread.study"); (unread != "") != c.byMain {
			t.Errorf("%s: the card names %q", name, unread)
		}
		if _, waits := m.advisorsFirst(ctx, "study", "x", "", ""); waits != c.waits {
			t.Errorf("%s: it waits %v", name, waits)
		}
		m.endLanes()
	}
}

// Their own answers before the design are kept too when Main ends the wait.
func TestWhatTheyAnsweredIsKeptWhenMainEndsTheWait(t *testing.T) {
	for _, byMain := range []bool{true, false} {
		m, _ := workerModel(t, "")
		if err := m.keepJudged(changeSize{Uses: []string{"b.go"}}); err != nil {
			t.Fatal(err)
		}
		l := &bgLane{}
		l.byMain.Store(byMain)
		ctx, stop := context.WithCancel(context.WithValue(context.Background(), laneKey{}, l))
		ctx = context.WithValue(ctx, wholeReviewKey{}, func(context.Context, string, string) agent.Reading {
			stop()
			return agent.Reading{Read: 1, Said: "ada: I would lock it."}
		})
		if said := m.ownViews(ctx); strings.Contains(said, "I would lock it") != byMain {
			t.Errorf("ended by Main %t: %q", byMain, said)
		}
	}
}

// Main leads the advisors' talk: his answer goes back to them with what was
// said, and after the third round it is closed, whatever he sends.
func TestMainClosesTheAdvisorsTalk(t *testing.T) {
	m, _ := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	asked, talk := 0, ""
	ctx := context.WithValue(context.Background(), wholeReviewKey{}, func(_ context.Context, what, _ string) agent.Reading {
		asked++
		talk = m.roundsText(what, "x")
		return agent.Reading{Said: fmt.Sprintf("question %d", asked), Read: 1}
	})
	send := func(answer string) (agent.ToolResult, bool) {
		got, waits := m.advisorsFirst(ctx, "study", "x", answer, "")
		if waits {
			got, _ = m.advisorsFirst(ctx, "study", "x", "", "")
		}
		return got, waits
	}
	if got, waits := send(""); !waits || !strings.Contains(got.Content, "(2 left)") || talk != "" {
		t.Fatalf("%+v %q", got, talk)
	}
	if got, waits := send("It is in a.go."); !waits || !strings.Contains(got.Content, "question 2") || !strings.Contains(talk, "question 1") || !strings.Contains(talk, "It is in a.go.") {
		t.Fatalf("%+v %q", got, talk)
	}
	if got, waits := send("And b.go."); !waits || !strings.Contains(got.Content, "last round") || !strings.Contains(talk, "question 2") {
		t.Fatalf("%+v %q", got, talk)
	}
	if _, waits := send("Once more."); waits || asked != 3 {
		t.Fatalf("the talk goes on: asked %d", asked)
	}
	m.forgetAdvised("study")
	if _, waits := send("Old words."); !waits || talk != "" {
		t.Fatalf("a new talk begins with the old one: %q", talk)
	}
	if _, waits := send(""); waits || asked != 4 {
		t.Fatalf("Main could not close it after one round: asked %d", asked)
	}
	m.markAdvised("design")
	if err := m.setAside(""); err != nil || m.advised("study") || m.advised("design") || len(m.rounds("study")) != 0 {
		t.Fatalf("what comes after a cancelled piece would go out unread: %v", err)
	}
}

// A command that starts while a lock is let go never keeps it: the next save
// of the same window would be refused, and its turn would stop.
func TestALockLetGoIsFreeWhileCommandsStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.lock")
	stop, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-stop:
				return
			default:
				_ = exec.Command("git", "--version").Run()
			}
		}
	}()
	defer func() { close(stop); <-ended }()
	for i := range 20000 {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if err := tools.LockFile(file.Fd()); err != nil {
			t.Fatalf("lock %d was still held: %v", i, err)
		}
		tools.UnlockFile(file)
	}
}

// The final proof runs a command that several tasks share once, and every one
// of them has its receipt.
func TestTheFinalProofRunsASharedCheckOnce(t *testing.T) {
	m, _ := workerModel(t, "- [ ] **1** first\n  touches: a.txt\n  scope: x\n  check: git hash-object a.txt\n- [ ] **2** second\n  touches: a.txt\n  scope: y\n  check: git hash-object a.txt\n- [ ] **3** third\n  touches: a.txt\n  scope: z\n  check: git grep --no-index -q . a.txt\n")
	m.project.ApproveCommand = approveAll
	var steps []string
	m.passing = func(text string) { steps = append(steps, text) }
	if out, err := m.finalProof(t.Context(), m.readSpec()); err != nil || !strings.Contains(out, "Final proof passed.") {
		t.Fatal(out, err)
	}
	if n := strings.Count(strings.Join(steps, "\n"), "Checking task"); n != 2 {
		t.Errorf("ran %d checks, want 2:\n%s", n, strings.Join(steps, "\n"))
	}
	if run, ran, err := m.lastCheck(m.readSpec().ID, "2"); err != nil || !ran || run.Status != "passed" || run.By != "final" {
		t.Errorf("task 2 has no receipt: %+v %v", run, err)
	}
}

// A file that changes while the report is written, from outside, makes the
// final proof run again. Main is not held between two steps that wait for
// each other.
func TestAChangeDuringTheReportRunsTheFinalProofAgain(t *testing.T) {
	m, root := workerModel(t, strings.ReplaceAll(strings.SplitN(workerBlueprint, "- [ ] **2**", 2)[0], "git hash-object a.txt", holdsCorrected))
	m.project.ApproveCommand = approveAll
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	call := func(name, args string) (provider.Stream, error) {
		return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "c", Name: name, Arguments: json.RawMessage(args)}}}}}, nil
	}
	step, told := 0, ""
	work := agent.Agent{Model: "worker", Tools: registry, Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
		switch step++; step {
		case 1:
			return call("write_file", `{"path":"a.txt","content":"corrected\n"}`)
		case 2:
			return sayStep("Task 1 is done.")
		case 3: // the report is asked for now
			putFile(t, root, "from-outside.txt", "new")
			return call("run_command", `{"command":"git status"}`)
		}
		told = requestText(r)
		return sayStep("a.txt is corrected.")
	})}
	j, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	m.drivePlan(&work, j.Spec)
	turn, err := m.runOrchestra(context.Background(), &work, nil, "finish the job", nil)
	summary, _ := m.finishPlan(context.Background(), j, &turn, &err)
	if err != nil || !strings.Contains(summary, "1/1 proven · closed") || strings.Contains(told, "Take this step again") {
		t.Fatalf("the work stopped between two steps: %q %v\n%s", summary, err, tail(told, 1500))
	}
}

// The current task is told whole once; after that only what is new.
func TestTheCurrentTaskIsToldWholeOnce(t *testing.T) {
	m, root := workerModel(t, strings.ReplaceAll(strings.SplitN(workerBlueprint, "- [ ] **2**", 2)[0], "git hash-object a.txt", holdsCorrected))
	m.project.ApproveCommand = approveAll
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	step, last := 0, ""
	work := agent.Agent{Model: "worker", Tools: registry, Provider: orchestraScript(func(r provider.Request) (provider.Stream, error) {
		last = requestText(r)
		if step++; step > 4 {
			return nil, errors.New("enough")
		}
		if !strings.Contains(last, "Exact check:") {
			t.Errorf("step %d does not hold the task", step)
		}
		if n := strings.Count(last, "Recorded proof:"); n > max(1, step-1) {
			t.Errorf("step %d holds %d reports", step, n)
		}
		if step == 1 { // an empty reply: the next note takes this one's place
			return &scriptStream{}, nil
		}
		putFile(t, root, "a.txt", fmt.Sprintf("wrong %d\n", step))
		return sayStep("Task 1 is done.")
	})}
	m.drivePlan(&work, m.readSpec())
	_, _ = m.runOrchestra(t.Context(), &work, nil, "finish the job", nil)
	if n := strings.Count(last, "Exact check:"); step < 3 || n != 1 || !strings.Contains(last, "Current task 1, as told before.") {
		t.Fatalf("after %d steps the task was told whole %d times:\n%s", step, n, tail(last, 3000))
	}
}

// The short form stands only while the whole one is in the request.
func TestATrimmedTaskIsToldWholeAgain(t *testing.T) {
	m, _ := workerModel(t, oneNote)
	work := agent.Agent{Model: "worker"}
	work.Tools, _ = agent.NewToolRegistry()
	m.drivePlan(&work, m.readSpec())
	report, _, err := work.Progress(t.Context(), nil)
	if err != nil || !strings.Contains(report, "Exact check:") {
		t.Fatal(report, err)
	}
	told := []provider.Message{{Note: true, Content: agent.NotePrefix + strings.TrimSpace(report)}, {Role: "assistant", Content: "Yes."}}
	if short := work.Shorter(report, told); strings.Contains(short, "Exact check:") || !strings.Contains(short, "as told before") {
		t.Errorf("told again: %s", short)
	}
	for _, gone := range [][]provider.Message{nil, told[1:], told[:1]} {
		if whole := work.Shorter(report, gone); whole != report {
			t.Errorf("the task is lost: %s", whole)
		}
	}
}
