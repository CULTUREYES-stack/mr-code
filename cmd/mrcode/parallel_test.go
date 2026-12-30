package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// Two tasks that need nothing from each other and change different files are
// built by two Coders at once; each is then checked alone, through the same
// gates.
func TestTwoCodersBuildAtOnceAndEachTaskIsCheckedAlone(t *testing.T) {
	blueprint := `- [ ] **1** Fix a
  touches: a.txt
  check: ` + holdsCorrected + `
- [ ] **2** Fix b
  touches: b.txt
  check: ` + byShell("grep -qx done b.txt", "if (-not (Select-String -Quiet '^done$' b.txt)) { exit 1 }")
	m, _ := workerModel(t, blueprint)
	m.project.ApproveCommand = approveAll
	m.coderModel = "coder"
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, err = agent.NewToolRegistry(projectTools.Lookup("read_file"))
	if err != nil {
		t.Fatal(err)
	}
	call := func(id, name, args string) provider.Event {
		return provider.Event{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: []byte(args)}}}
	}
	// Each Coder's first reply waits for the other's first request: they
	// only both get there if they think at the same time.
	var mu sync.Mutex
	firsts := 0
	both := make(chan struct{})
	var mainCalls int
	work := agent.Agent{Model: "main", Tools: projectTools, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		var text strings.Builder
		for _, message := range request.Messages {
			text.WriteString(message.Content)
		}
		said := text.String()
		cost := 0.01
		reply := func(e provider.Event) (provider.Stream, error) {
			return &scriptStream{events: []provider.Event{e, {Usage: &provider.Usage{PromptTokens: 10, CompletionTokens: 5, Cost: &cost}}}}, nil
		}
		if request.Model == "main" {
			mu.Lock()
			mainCalls++
			n := mainCalls
			mu.Unlock()
			if n == 1 {
				if !strings.Contains(said, "Can be built beside it now, each by its own Coder (delegate_tasks): 2") {
					t.Errorf("Main was not told which tasks fit together: %s", said)
				}
				return reply(call("m1", "delegate_tasks", `{"handoffs":[{"task_id":"1","instructions":"Write corrected in a.txt."},{"task_id":"2","instructions":"Write done in b.txt."}]}`))
			}
			if !strings.Contains(said, "Task 1:") || !strings.Contains(said, "Task 2:") {
				t.Errorf("Main did not hear both tasks: %s", said)
			}
			if n < 4 {
				id := strconv.Itoa(n - 1)
				return reply(call("k"+id, "check_task", `{"task_id":"`+id+`"}`))
			}
			return reply(provider.Event{TextDelta: "Both tasks are built."})
		}
		mine := "a.txt"
		content := "corrected\n"
		if strings.Contains(said, "Write done in b.txt.") {
			mine, content = "b.txt", "done\n"
		}
		if strings.Contains(said, "Wrote "+mine) {
			return reply(provider.Event{TextDelta: "READY: " + mine + " is written."})
		}
		mu.Lock()
		firsts++
		if firsts == 2 {
			close(both)
		}
		mu.Unlock()
		select {
		case <-both:
		case <-time.After(10 * time.Second):
			t.Error("the two Coders did not think at the same time")
		}
		return reply(call("w-"+mine, "write_file", `{"path":"`+mine+`","content":"`+strings.ReplaceAll(content, "\n", `\n`)+`"}`))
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
	var roles []string
	var rolesMu sync.Mutex
	_, err = m.runOrchestra(context.Background(), &work, history, "Build both.", func(event agent.JudgeEvent) {
		rolesMu.Lock()
		roles = append(roles, event.Role+"/"+event.Kind)
		rolesMu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	board, err := m.evaluateSpec(context.Background(), m.readSpec())
	if err != nil || board.Built != 2 {
		t.Fatalf("both tasks should be built by their own checks: %d built, %v\n%s", board.Built, err, board.Details)
	}
	for _, id := range []string{"1", "2"} {
		runs, _ := m.taskReceipts(job.ID, id)
		if len(runs) == 0 || runs[0].Status != "passed" || runs[0].Task != id {
			t.Fatalf("task %s's check was not recorded as its own pass: %+v", id, runs)
		}
	}
	// One end line when both are done: the screen shows a Coder at work
	// while either still is.
	if got := strings.Join(roles, ", "); got != "Coder/start, Coder/start, Coder/end, Mr. Code/verify, Mr. Code/verify" {
		t.Fatalf("the owner did not see two Coders, then two checks: %s", got)
	}
	screen := testModel()
	for _, kind := range []string{"start", "start"} {
		screen.Update(judgeEventMsg{agent.JudgeEvent{Role: "Coder", Model: "coder", Kind: kind}})
	}
	if screen.orchestraRole != "Coder" {
		t.Fatalf("with two Coders at work the screen shows %q", screen.orchestraRole)
	}
}

// A batch may leave out a ready task; each task in it is still checked as
// its own, and a Coder cannot be opened a file its neighbour builds.
func TestABatchThatSkipsAReadyTaskChecksEachAsItsOwn(t *testing.T) {
	doneC := byShell("grep -qx done c.txt", "if (-not (Select-String -Quiet '^done$' c.txt)) { exit 1 }")
	m, _ := workerModel(t, `- [ ] **1** Fix a
  touches: a.txt
  check: `+holdsCorrected+`
- [ ] **2** Fix b
  touches: b.txt
  check: true
- [ ] **3** Fix c
  touches: c.txt
  check: `+doneC)
	m.project.ApproveCommand = approveAll
	m.coderModel = "coder"
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	mainCalls := 0
	refused := false
	work := agent.Agent{Model: "main", Tools: projectTools, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		var text strings.Builder
		for _, message := range request.Messages {
			text.WriteString(message.Content)
		}
		said := text.String()
		reply := func(e provider.Event) (provider.Stream, error) {
			return &scriptStream{events: []provider.Event{e}}, nil
		}
		write := func(path, content string) (provider.Stream, error) {
			return reply(provider.Event{ToolCalls: []provider.ToolCall{{ID: "w-" + path, Name: "write_file", Arguments: []byte(`{"path":"` + path + `","content":"` + content + `\n"}`)}}})
		}
		if request.Model == "main" {
			mu.Lock()
			mainCalls++
			n := mainCalls
			mu.Unlock()
			if n == 1 {
				return reply(provider.Event{ToolCalls: []provider.ToolCall{{ID: "m1", Name: "delegate_tasks", Arguments: []byte(`{"handoffs":[{"task_id":"1","instructions":"Fix a.txt."},{"task_id":"3","instructions":"Fix c.txt."}]}`)}}})
			}
			if n < 4 {
				id := []string{"1", "3"}[n-2]
				return reply(provider.Event{ToolCalls: []provider.ToolCall{{ID: "k" + id, Name: "check_task", Arguments: []byte(`{"task_id":"` + id + `"}`)}}})
			}
			return reply(provider.Event{TextDelta: "Noted."})
		}
		if strings.Contains(said, "Fix c.txt.") {
			switch {
			case strings.Contains(said, "Wrote c.txt"):
				return reply(provider.Event{TextDelta: "READY: c.txt is written."})
			case strings.Contains(said, "built beside it"):
				mu.Lock()
				refused = true
				mu.Unlock()
				return write("c.txt", "done")
			default:
				// Reaching for the neighbour's file first.
				return write("a.txt", "mine")
			}
		}
		if strings.Contains(said, "Wrote a.txt") {
			return reply(provider.Event{TextDelta: "READY: a.txt is written."})
		}
		return write("a.txt", "corrected")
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
	if _, err := m.runOrchestra(context.Background(), &work, history, "Build.", nil); err != nil {
		t.Fatal(err)
	}
	if !refused {
		t.Fatal("the Coder of task 3 was let write task 1's file")
	}
	for _, id := range []string{"1", "3"} {
		runs, _ := m.taskReceipts(job.ID, id)
		if len(runs) == 0 || runs[0].Status != "passed" {
			t.Fatalf("task %s's check should pass as its own: %+v", id, runs)
		}
	}
	// Task 2 was left out: nothing built it, so nothing counts it built.
	if runs, _ := m.taskReceipts(job.ID, "2"); len(runs) != 0 && runs[0].Status == "passed" {
		t.Fatalf("task 2 was not in the batch, yet counts as built: %+v", runs)
	}
}

// Tasks that share files, or where one needs the other, are not built at once.
func TestTasksThatShareFilesOrNeedEachOtherAreBuiltOneAtATime(t *testing.T) {
	m, _ := workerModel(t, `- [ ] **1** one
  touches: src/
  check: true
- [ ] **2** two
  touches: src/b.go
  check: true
- [ ] **3** three
  needs: 1
  touches: c.txt
  check: true
- [ ] **4** four
  touches: d.txt
  check: true`)
	plan := m.readSpec()
	board, err := m.evaluateSpec(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	for ids, want := range map[string]string{
		"1,2":   "change the same files",
		"1,3":   "upstream",
		"2,4":   "start with the current task",
		"1,4":   "",
		"1,4,2": "change the same files",
	} {
		if got := sideBySide(plan, board, strings.Split(ids, ","), ownersAtOnce()); want == "" && got != "" || want != "" && !strings.Contains(got, want) {
			t.Errorf("%s: got %q, want %q", ids, got, want)
		}
	}
	defer func(n int) { parallelTasks = n }(parallelTasks)
	parallelTasks = 1
	if got := sideBySide(plan, board, []string{"1", "4"}, ownersAtOnce()); !strings.Contains(got, "off") {
		t.Errorf("with parallel_tasks at 1 the tasks were built at once: %q", got)
	}
}

// Side by side, the proof rules hold as alone: after one task's check fails
// the next waits, and a check that passes on what was already there does not
// prove its task.
func TestSideBySideKeepsRedFirstAndHoldsChecksAfterAFailure(t *testing.T) {
	doneB := byShell("grep -qx done b.txt", "if (-not (Select-String -Quiet '^done$' b.txt)) { exit 1 }")
	for _, tc := range []struct {
		name, aText string
		wantA, want string
	}{
		{"a failure holds the next check", "wrong", "failed", ""},
		{"red first holds side by side", "corrected", "passed", unprovenStatus},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, root := workerModel(t, `- [ ] **1** Fix a
  touches: a.txt
  check: `+holdsCorrected+`
- [ ] **2** Fix b
  touches: b.txt
  check: `+doneB)
			// b.txt already holds what task 2's check looks for.
			if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("done\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			m.project.ApproveCommand = approveAll
			m.coderModel = "coder"
			projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
			if err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			mainCalls := 0
			work := agent.Agent{Model: "main", Tools: projectTools, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
				var text strings.Builder
				for _, message := range request.Messages {
					text.WriteString(message.Content)
				}
				said := text.String()
				reply := func(e provider.Event) (provider.Stream, error) {
					return &scriptStream{events: []provider.Event{e}}, nil
				}
				if request.Model == "main" {
					mu.Lock()
					mainCalls++
					n := mainCalls
					mu.Unlock()
					if n == 1 {
						return reply(provider.Event{ToolCalls: []provider.ToolCall{{ID: "m1", Name: "delegate_tasks", Arguments: []byte(`{"handoffs":[{"task_id":"1","instructions":"Fix a.txt."},{"task_id":"2","instructions":"Fix b.txt."}]}`)}}})
					}
					return reply(provider.Event{TextDelta: "Noted."})
				}
				if strings.Contains(said, "Fix b.txt.") {
					return reply(provider.Event{TextDelta: "READY: b.txt already holds it."})
				}
				if strings.Contains(said, "Wrote a.txt") {
					return reply(provider.Event{TextDelta: "READY: a.txt is written."})
				}
				return reply(provider.Event{ToolCalls: []provider.ToolCall{{ID: "w", Name: "write_file", Arguments: []byte(`{"path":"a.txt","content":"` + tc.aText + `\n"}`)}}})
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
			if _, err := m.runOrchestra(context.Background(), &work, history, "Build both.", nil); err != nil {
				t.Fatal(err)
			}
			a, _ := m.taskReceipts(job.ID, "1")
			b, _ := m.taskReceipts(job.ID, "2")
			if len(a) == 0 || a[0].Status != tc.wantA {
				t.Fatalf("task 1: %+v", a)
			}
			if tc.want == "" && len(b) != 0 || tc.want != "" && (len(b) == 0 || b[0].Status != tc.want) {
				t.Fatalf("task 2 should be %q: %+v", tc.want, b)
			}
		})
	}
}
