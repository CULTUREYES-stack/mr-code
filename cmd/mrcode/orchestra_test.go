package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

type orchestraScript func(provider.Request) (provider.Stream, error)

func (s orchestraScript) Stream(_ context.Context, request provider.Request) (provider.Stream, error) {
	return s(request)
}

func TestOrchestraMainVerifiesAfterCoderAndKeepsWorkingOnFailure(t *testing.T) {
	const check = "grep -qx corrected a.txt"
	const blueprint = `- [ ] **1** Fix content
  touches: a.txt
  scope: Set the content of a.txt to corrected and a newline.
  check: ` + check
	m, root := workerModel(t, blueprint)
	m.project.TrustedEdits = true
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, err = agent.NewToolRegistry(projectTools.Lookup("read_file"))
	if err != nil {
		t.Fatal(err)
	}
	m.modelCatalog = []openai.Model{{ID: "coder"}}
	m.specialists = map[string]string{"debugging": "specialist"}
	var assignments int
	approve := m.project.ApproveCommand
	m.project.ApproveCommand = func(ctx context.Context, action, detail string) (bool, error) {
		if action == "Assign model" {
			assignments++
			if !strings.Contains(detail, "Role: Coder\nModel: coder") {
				t.Fatalf("approval did not name the on-demand assignment: %s", detail)
			}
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
		{"coder", "Set the line to corrected.", provider.Event{FinishReason: "stop"}},
		{"main", "without sending any text or tool calls", call("retry", "delegate_task", `{"task_id":"1","model_id":"coder","instructions":"Inspect the current file before proceeding."}`)},
		{"coder", "Inspect the current file before proceeding.", call("c", "write_file", `{"path":"unapproved.txt","content":"incorrect"}`)},
		{"coder", "cannot edit unapproved.txt", provider.Event{TextDelta: "READY: Please check the current file."}},
		{"main", "exit status 1", call("d", "delegate_task", `{"task_id":"1","model_id":"coder","instructions":"The content check failed. Update a.txt to the required line."}`)},
		{"coder", "The content check failed.", call("e", "write_file", `{"path":"a.txt","content":"corrected\n"}`)},
		{"coder", "Wrote a.txt", provider.Event{TextDelta: "READY: The scoped edit is in place."}},
	}
	var requests, checks int
	work := agent.Agent{Model: "main", Tools: projectTools, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		if requests >= len(steps) {
			t.Fatalf("unexpected extra request to %s", request.Model)
		}
		step := steps[requests]
		requests++
		var context strings.Builder
		for _, message := range request.Messages {
			context.WriteString(message.Content)
		}
		if request.Model != step.model || request.WaitForModel != (requests > 1) || !strings.Contains(context.String(), step.expected) {
			t.Fatalf("request %d should reach %s with %q, got %s: %s", requests, step.model, step.expected, request.Model, context.String())
		}
		for _, tool := range request.Tools {
			if tool.Name == "run_command" && request.Model != "main" || (tool.Name == "write_file" || tool.Name == "edit_file") && request.Model == "specialist" {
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
		if !ok || command != check || requests != 7 && requests != 10 {
			t.Fatalf("check ran outside Main's verification after Coder's report: request %d, %q", requests, command)
		}
	}
	job, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	history, lock, err := m.prepareProjectFlow(&work, job, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	var roles []string
	turn, err := m.runWithTeam(context.Background(), &work, history, "Finish the task.", func(event agent.JudgeEvent) {
		roles = append(roles, event.Role+"/"+event.Kind)
	})
	if got := strings.Join(roles, ", "); got != "Specialist · debugging/start, Specialist · debugging/say, Coder/start, Coder/error, Coder/start, Coder/say, Main/verify, Coder/start, Coder/say, Main/verify" {
		t.Fatalf("the user did not see the handoffs and verification in order: %s", got)
	}
	status, step := m.finishPlan(context.Background(), job, &turn, &err)
	if assignments != 1 || m.coderModel != "" {
		t.Fatalf("on-demand Coder should be approved once without changing the project defaults; approvals=%d, saved Coder=%q", assignments, m.coderModel)
	}
	if err != nil || checks != 2 || requests != len(steps) || step != "close" || status != "1/1 proven · Verified" {
		t.Fatalf("unexpected outcome: %s, %s, %d requests, %d checks, %v", status, step, requests, checks, err)
	}
	if _, err := os.Stat(filepath.Join(root, "unapproved.txt")); !os.IsNotExist(err) {
		t.Fatalf("Coder bypassed the locked task scope: %v", err)
	}
	paths, err := m.evidenceFiles(job.ID)
	if err != nil || len(paths) != 2 {
		t.Fatalf("expected two receipts in the shared job: %v, %v", paths, err)
	}
	for i, want := range []string{"passed", "failed"} {
		data, err := os.ReadFile(paths[i])
		var run provider.Execution
		if err != nil || json.Unmarshal(data, &run) != nil || run.Task != "1" || run.Command != check || run.Status != want {
			t.Fatalf("wrong proof for %s: %+v, %v", want, run, err)
		}
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	resumed := agent.Agent{Model: "main", Tools: projectTools, Provider: work.Provider}
	job, err = m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	history, resumedLock, err := m.prepareProjectFlow(&resumed, job, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer resumedLock.Close()
	if _, err := m.runWithTeam(context.Background(), &resumed, history, "Resume the project.", nil); err != nil {
		t.Fatal(err)
	}
	if requests != len(steps) {
		t.Fatal("resuming already proven work ran a model again")
	}
}
