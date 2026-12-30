package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/charmbracelet/x/ansi"
)

const threeTasks = `# Three files

## Requirements
- **R1** Three files are there.
  - **C1** WHEN the work ends THEN a1.txt exists because: the owner asked for it proof: 1
  - **C2** WHEN the work ends THEN a2.txt exists because: the owner asked for it proof: 2
  - **C3** WHEN the work ends THEN a3.txt exists because: the owner asked for it proof: 3

## Design
Plain files.

## Tasks
- [ ] **1** Make the first
  serves: R1
  touches: a1.txt
  scope: one file
  check: git hash-object a1.txt
- [ ] **2** Make the second
  serves: R1
  needs: 1
  takes: the first file as it is
  touches: a2.txt
  scope: one file
  check: git hash-object a2.txt
- [ ] **3** Make the third
  serves: R1
  needs: 2
  takes: the second file as it is
  touches: a3.txt
  scope: one file
  check: git hash-object a3.txt
`

// Each member of the team gets the whole plan, its own task and nothing of
// the tasks before it, and the record of the work says where it stands.
func TestEachTaskGetsWhatItNeedsAndNoMore(t *testing.T) {
	closed := false
	m, _ := workerModel(t, threeTasks)
	m.project.ApproveCommand = approveAll
	m.project.AskOwner = func(context.Context, string, []string) (string, error) { return "the blue one", nil }
	m.coderModel = "coder"
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
	current := regexp.MustCompile(`Current task (\d):`)
	coderTask := regexp.MustCompile(`Task (\d): Make the`)
	handoffs, handed := map[string]int{}, map[string]bool{}
	coderSteps := map[string]int{}
	var resumed string
	call := func(name, args string) provider.Event {
		return provider.Event{ToolCalls: []provider.ToolCall{{ID: name + args, Name: name, Arguments: []byte(args)}}}
	}
	text := func(request provider.Request) string {
		var out strings.Builder
		for _, message := range request.Messages {
			out.WriteString(message.Content + "\n")
			for _, c := range message.ToolCalls {
				out.Write(c.Arguments)
			}
		}
		return out.String()
	}
	none := func(who, task, body string) {
		for _, other := range []string{"1", "2", "3"} {
			if other != task && (strings.Contains(body, "main-mark-"+other) || strings.Contains(body, "coder-mark-"+other)) {
				t.Errorf("%s on task %s still carries the steps of task %s", who, task, other)
			}
		}
	}
	work := agent.Agent{Model: "main", Tools: registry, Instructions: "The rules." + m.planShape(), Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		body := text(request)
		if !strings.Contains(request.Messages[0].Content, threeTasks) {
			t.Errorf("%s got a plan that is not whole", request.Model)
		}
		event := provider.Event{TextDelta: "All three files are there."}
		if request.Model == "main" {
			if !strings.Contains(body, "Finish it, and keep it plain.") {
				t.Error("Main lost the owner's words")
			}
			if strings.Contains(body, "Nothing missing: the closing report") {
				// The report rests on the plan, the owner's words and the last
				// task's steps; what the others did is in the plan's proof.
				for want, there := range map[string]bool{"Make the first": true, "Owner answer: the blue one": true, "coder-mark-3": true, "coder-mark-1": false, "coder-mark-2": false} {
					if strings.Contains(body, want) != there {
						t.Errorf("the closing report's request: %q there = %t", want, !there)
					}
				}
				closed = true
				return &scriptStream{events: []provider.Event{event}}, nil
			}
			all := current.FindAllStringSubmatch(body, -1)
			task := all[len(all)-1][1]
			none("Main", task, body)
			if told := strings.Contains(body, "Owner answer: the blue one"); !told && task == "1" {
				return &scriptStream{events: []provider.Event{call("ask_owner", `{"question":"Which one?"}`)}}, nil
			} else if !told {
				t.Errorf("Main on task %s lost the owner's answer", task)
			}
			if handed[task] {
				handed[task] = false
				return &scriptStream{events: []provider.Event{call("check_task", `{"task_id":"`+task+`"}`)}}, nil
			}
			handed[task] = true
			handoffs[task]++
			event = call("delegate_task", `{"task_id":"`+task+`","model_id":"","instructions":"main-mark-`+task+` go, try `+fmt.Sprint(handoffs[task])+`"}`)
			return &scriptStream{events: []provider.Event{event}}, nil
		}
		task := coderTask.FindStringSubmatch(body[strings.LastIndex(body, "Your task now"):])[1]
		none("The Coder", task, body)
		if strings.Contains(body, "propose_plan") {
			t.Error("the Coder reads how a plan is written")
		}
		for _, want := range []string{"Its check shows C" + task + ": WHEN the work ends THEN a" + task + ".txt exists (because the owner asked for it)", "Exact check: git hash-object a" + task + ".txt"} {
			if !strings.Contains(body, want) {
				t.Errorf("the Coder on task %s lacks %q", task, want)
			}
		}
		if task == "2" && (!strings.Contains(body, "It takes: the first file as it is") || !strings.Contains(body, "It builds on task 1 (Make the first), which is built: a1.txt")) {
			t.Error("the Coder does not know what it builds on")
		}
		coderSteps[task]++
		switch step := coderSteps[task]; {
		case task == "3" && step == 1:
			event = provider.Event{TextDelta: "READY: coder-mark-3, but nothing is written."}
		case task == "3" && step == 2:
			if !strings.Contains(body, "Its last check did not pass. The end of what it printed:") || !strings.Contains(body, "coder-mark-3") {
				t.Errorf("the second try does not know the first:\n%s", body)
			}
			data, _ := os.ReadFile(m.progressPath(m.readSpec().ID))
			resumed = string(data)
			event = call("write_file", `{"path":"a3.txt","content":"x\n"}`)
		case step == 1:
			event = call("write_file", `{"path":"a`+task+`.txt","content":"x\n"}`)
		default:
			event = provider.Event{TextDelta: "READY: coder-mark-" + task}
		}
		return &scriptStream{events: []provider.Event{event}}, nil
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
	turn, err := m.runOrchestra(context.Background(), &work, history, "Finish it, and keep it plain.", func(agent.JudgeEvent) {})
	if err != nil {
		t.Fatal(err)
	}
	if handoffs["1"] != 1 || handoffs["2"] != 1 || handoffs["3"] != 2 {
		t.Fatalf("handoffs %v", handoffs)
	}
	if !closed {
		t.Fatal("no closing report was asked for")
	}
	if len(m.coderHistory) != 0 {
		t.Fatalf("%d finished tasks are still carried", len(m.coderHistory))
	}
	var saved strings.Builder
	for _, message := range turn.Messages {
		saved.WriteString(message.Content)
	}
	if !strings.Contains(saved.String(), "coder-mark-1") {
		t.Fatal("the saved conversation lost a finished task's steps")
	}
	for _, want := range []string{"Done, 2 of 3: 1 (Make the first), 2 (Make the second).", "Task 3 did not pass its check", "It said:", "Still to do: 3 (Make the third).", "Next: task 3 (Make the third)."} {
		if !strings.Contains(resumed, want) {
			t.Errorf("the progress record lacks %q: %s", want, resumed)
		}
	}
	data, _ := os.ReadFile(m.progressPath(job.ID))
	if !strings.Contains(string(data), "Everything passed together on the same files, so it is proven.") {
		t.Fatalf("the record does not say it is proven: %s", data)
	}
}

// Another chat, another model: it reads where the work stands and why.
func TestANewChatReadsWhereTheWorkStands(t *testing.T) {
	m, _ := workerModel(t, threeTasks)
	plan := m.readSpec()
	one := 1
	if err := m.recordExecution(provider.Execution{Plan: plan.ID, Task: "1", Command: "git hash-object a1.txt", Status: "failed", ExitCode: &one, ProofVersion: currentProofVersion, Said: strings.Repeat("noise ", 500) + "the disk is full"}); err != nil {
		t.Fatal(err)
	}
	record, err := os.ReadFile(filepath.Join(m.stateDir, "jobs", plan.ID, "progress.md"))
	if err != nil {
		t.Fatal(err)
	}
	fresh := testModel()
	fresh.root, fresh.stateDir, fresh.project, fresh.blueprintLocked = m.root, m.stateDir, m.project, true
	fresh.width, fresh.height = 100, 60
	fresh.client, fresh.modelName = &openai.Client{}, "another"
	board, err := fresh.evaluateSpec(context.Background(), fresh.readSpec())
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]string{
		"words":      fresh.progressWords(plan, board, true),
		"task list":  ansi.Strip(strings.Join(fresh.boardView(board, 100), " ")),
		"the record": string(record),
	} {
		got = strings.Join(strings.Fields(got), " ")
		if !strings.Contains(got, "the disk is full") || !strings.Contains(got, "Next: task 1 (Make the first)") || len(got) > 2500 {
			t.Errorf("%s: %s", name, got)
		}
	}
	if got := fresh.progressWords(plan, board, false); strings.Contains(got, "disk") || !strings.Contains(got, "Task 1 did not pass its check") {
		t.Fatalf("what a command printed is in the instructions: %s", got)
	}
	// The phone and the terminal say it, asked for and when the work goes on.
	for _, show := range []func(){func() { fresh.runCommand("/todo") }, func() { fresh.startWork("") }} {
		fresh.blocks, fresh.busy, fresh.working = nil, false, false
		show()
		phone := ""
		for _, b := range fresh.remoteBlocksPayload().Blocks {
			phone += b.Title + " " + b.Body
		}
		if !strings.Contains(strings.Join(strings.Fields(phone), " "), "Next: task 1 (Make the first)") {
			t.Fatalf("the phone does not say where the work stands: %s", phone)
		}
	}
	var work agent.Agent
	job, _ := fresh.loadJob()
	_, lock, err := fresh.prepareProjectFlow(&work, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if note, _, err := work.Progress(context.Background(), nil); err != nil || !strings.Contains(note, "It said:") || !strings.Contains(note, "the disk is full") {
		t.Fatalf("the work does not say why it stopped: %v %s", err, note)
	}
}

// A Coder with too little room for the plan stops the work with a question.
func TestTheWorkStopsWhenTheCoderCannotHoldThePlan(t *testing.T) {
	m, _ := workerModel(t, threeTasks)
	m.project.ApproveCommand = approveAll
	m.headless = true
	m.coderModel = "tiny"
	registry, _ := agent.NewToolRegistry(m.project.Tools()...)
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
	m.teamPlaces = map[string]backupModel{"tiny": {BaseURL: "http://elsewhere.invalid", Context: 300}}
	advised := false
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	m.judgeModels = []string{"tiny"}
	asked := 0
	work := agent.Agent{Model: "main", Tools: registry, Instructions: strings.Repeat("a rule ", 1200), Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		asked++
		if asked > 4 || request.Model != "main" {
			t.Errorf("%s was asked", request.Model)
			stop()
			return nil, ctx.Err()
		}
		if asked == 1 {
			return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "q", Name: "consult_specialist", Arguments: []byte(`{"role":"advisors","question":"Is it right?"}`)}}}}}, nil
		}
		// An advisor that cannot hold the plan is one failed answer.
		for _, message := range request.Messages {
			advised = advised || message.Note && strings.Contains(message.Content, "does not fit tiny")
		}
		if !advised {
			return sayStep("They are still reading.") // their answer comes by itself
		}
		return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "a", Name: "delegate_task", Arguments: []byte(`{"task_id":"1","model_id":"","instructions":"go"}`)}}}}}, nil
	})}
	job, _ := m.loadJob()
	history, lock, err := m.prepareProjectFlow(&work, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	_, err = m.runOrchestra(ctx, &work, history, "Finish it.", func(agent.JudgeEvent) {})
	var room *agent.LockRoom
	if !errors.As(err, &room) || room.Model != "tiny" || !advised {
		t.Fatalf("advised=%t %v", advised, err)
	}
}

// The real program: a talk reads where the plan stands, the work's requests
// carry nothing of Mr. Code's own marks, and an unwatched run whose model has
// no room for the plan says so and ends.
func TestTheProgramSendsThePlanWholeOrStops(t *testing.T) {
	for _, small := range []bool{false, true} {
		home := t.TempDir()
		useHome(t.Setenv, home)
		if small {
			if err := errors.Join(setSetting("context_tokens", 2000), saveSettings()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { contextTokensMost = 0 })
		}
		scope := "one file"
		if small {
			scope += strings.Repeat(", as the owner asked for it", 400)
		}
		_, root := projectWithPlan(t, fullPlan("- [ ] **1** Make a file\n  touches: a.txt\n  scope: "+scope+"\n  check: git hash-object a.txt\n"))
		var talk, work string
		out := runProgram(t, root, localModel(t, func(n int, sent string) []frame {
			switch {
			case n == 1:
				talk = sent
				return callsTool("s", "start_work", frame{})
			case strings.Contains(sent, "Nothing missing: the closing report"):
				return saysText("The file is there.")
			case strings.Contains(sent, "Wrote a.txt"):
				work = sent
				return saysText("Done.")
			}
			work = sent
			return callsTool("w", "write_file", frame{"path": "a.txt", "content": "made"})
		}), nil, "--trusted", "-c", "run", "go on")
		if !strings.Contains(talk, "The open plan: 0/1 built. Nothing is built yet.") {
			t.Fatalf("the talk does not say where the plan stands: %.300s", talk)
		}
		if small {
			if out.code == 0 || out.timedOut || work != "" || !strings.Contains(out.stderr+out.stdout, "does not fit") {
				t.Fatalf("the small model: %+v, work sent: %t", out, work != "")
			}
			continue
		}
		if !strings.Contains(out.stderr, "Final proof passed") || !strings.Contains(work, "Current task 1") || strings.Contains(work, `"part"`) || strings.Contains(work, `"owner":`) {
			t.Fatalf("%+v\n%.300s", out, work)
		}
	}
}

// A task opened again never ran since: no check of its is said to have failed.
func TestATaskOpenedAgainIsNotAFailedCheck(t *testing.T) {
	m, _ := workerModel(t, threeTasks)
	plan := m.readSpec()
	if err := m.recordExecution(provider.Execution{Plan: plan.ID, Task: "1", Command: "git hash-object a1.txt", Status: reopenedStatus, ProofVersion: currentProofVersion}); err != nil {
		t.Fatal(err)
	}
	board, err := m.evaluateSpec(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.progressWords(plan, board, true); !strings.Contains(got, "Task 1 was opened again") || strings.Contains(got, "did not pass") || strings.Contains(got, "It said") {
		t.Error(got)
	}
}
