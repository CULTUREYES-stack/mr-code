package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// togetherStory runs a two-task plan (a.txt, b.txt) with a scripted Main and
// Coder, and returns the project folder once the turn ends.
func togetherStory(t *testing.T, main, coder func(n int, said string) provider.Event) (*model, string) {
	t.Helper()
	m, root := workerModel(t, laneTwoTaskBlueprint())
	m.project.ApproveCommand = func(context.Context, string, string) (bool, error) { return true, nil }
	m.coderModel, m.busy = "coder", true
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	asked := map[string]int{}
	work := agent.Agent{Model: "main", Tools: projectTools, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		said := requestText(request)
		who, script := "main", main
		if request.Model == "coder" {
			who, script = "a", coder
			if strings.Contains(said, "Write done in b.txt.") {
				who = "b"
			}
		}
		mu.Lock()
		asked[who]++
		n := asked[who]
		mu.Unlock()
		return &scriptStream{events: []provider.Event{script(n, said), {FinishReason: "stop"}}}, nil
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
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := m.runOrchestra(ctx, &work, history, "Build both.", nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"1", "2"} {
		if runs, _ := m.taskReceipts(job.ID, id); len(runs) == 0 || runs[0].Status != "passed" {
			t.Errorf("task %s's check did not pass: %+v", id, runs)
		}
	}
	return m, root
}

func asks(name, args string) provider.Event {
	return provider.Event{ToolCalls: []provider.ToolCall{{ID: name + "-" + args[:min(20, len(args))], Name: name, Arguments: json.RawMessage(args)}}}
}

const bothTasks = `{"handoffs":[{"task_id":"1","instructions":"Write corrected in a.txt."},{"task_id":"2","instructions":"Write done in b.txt."}]}`

// Two Coders' commands run at the same time: each waits for the file the other
// one's command writes. A file neither task lists, changed while both ran, is
// no Coder's fault: it is settled before the checks.
func TestCodersRunTheirCommandsAtTheSameTime(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands are sh")
	}
	var mu sync.Mutex
	var heard strings.Builder
	m, _ := togetherStory(t, func(n int, said string) provider.Event {
		if n == 1 {
			return asks("delegate_tasks", bothTasks)
		}
		return provider.Event{TextDelta: "Both are built."}
	}, func(n int, said string) provider.Event {
		mine, word, other := "a.txt", "corrected", "b.txt"
		extra := "echo 1 > shared.lock; "
		if strings.Contains(said, "Write done in b.txt.") {
			mine, word, other, extra = "b.txt", "done", "a.txt", ""
		}
		if n == 1 {
			args, _ := json.Marshal(map[string]any{"command": extra + "echo " + word + " > " + mine + "; i=0; while ! grep -qE 'corrected|done' " + other + " 2>/dev/null; do i=$((i+1)); [ $i -gt 60 ] && echo ALONE && exit 1; sleep 0.1; done; sleep 0.3; echo MET", "timeout_seconds": 20})
			return asks("run_command", string(args))
		}
		mu.Lock()
		heard.WriteString(said)
		mu.Unlock()
		return provider.Event{TextDelta: "READY: written."}
	})
	if got := heard.String(); strings.Contains(got, "\nALONE") || strings.Count(got, "\nMET") < 2 {
		t.Errorf("the two commands did not run at the same time")
	}
	if got := heard.String(); strings.Contains(got, "Restore them.") {
		t.Errorf("a Coder was blamed for a file changed while both worked:\n%s", got)
	}
	if left, err := m.stillOutside(context.Background(), m.readSpec().ID, nil); err != nil || len(left) != 0 {
		t.Errorf("the shared file was not settled: %v %v", left, err)
	}
}

// A task's check waits until no one changes files, and no one changes them
// while it runs: with one Coder done, the other goes on right after.
func TestACheckRunsOnStillFilesWhileAnotherCoderBuilds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands are sh")
	}
	_, root := togetherStory(t, func(n int, said string) provider.Event {
		switch n {
		case 1:
			return asks("delegate_task", `{"task_id":"1","instructions":"Write corrected in a.txt."}`)
		case 2:
			if !strings.Contains(said, "Task 2 can be built beside it") {
				t.Errorf("Main was kept waiting, or not told what else can start:\n%s", said[max(0, len(said)-900):])
			}
			return asks("delegate_task", `{"task_id":"2","instructions":"Write done in b.txt."}`)
		}
		return provider.Event{TextDelta: "Noted."}
	}, func(n int, said string) provider.Event {
		if strings.Contains(said, "Write done in b.txt.") {
			// Many short steps: task 1's check runs between two of them.
			if n <= 12 {
				word := fmt.Sprint("part", n)
				if n == 12 {
					word = "done"
				}
				args, _ := json.Marshal(map[string]any{"command": "echo " + word + " > b.txt; sleep 0.1", "timeout_seconds": 20})
				return asks("run_command", string(args))
			}
			return provider.Event{TextDelta: "READY: b.txt is written."}
		}
		if n == 1 {
			return asks("write_file", `{"path":"a.txt","content":"corrected\n"}`)
		}
		return provider.Event{TextDelta: "READY: a.txt is written."}
	})
	if b, _ := os.ReadFile(filepath.Join(root, "b.txt")); string(b) != "done\n" {
		t.Errorf("b.txt: %q", b)
	}
}
