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
	"sync/atomic"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// togetherStory runs a two-task plan (a.txt, b.txt) with a scripted Main and
// Coder, and returns the project folder once the turn ends.
func togetherStory(t *testing.T, owner func(action string) bool, main, coder func(n int, said string) provider.Event, set ...func(*model)) (*model, string) {
	t.Helper()
	m, root := workerModel(t, laneTwoTaskBlueprint())
	var refused atomic.Bool
	m.project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) {
		yes := owner(action)
		if !yes {
			refused.Store(true)
		}
		return yes, nil
	}
	m.coderModel, m.busy, m.steer = "coder", true, make(chan string, 16)
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.judgeModels, m.modelCatalog = []string{"advisor"}, []openai.Model{{ID: "advisor"}}
	if m.reviewTools, err = agent.NewToolRegistry(projectTools.Lookup("read_file")); err != nil {
		t.Fatal(err)
	}
	for _, change := range set {
		change(m)
	}
	var mu sync.Mutex
	asked := map[string]int{}
	work := agent.Agent{Model: "main", Tools: projectTools, Steer: m.steer, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		said := requestText(request)
		who, script := "main", main
		if request.Model == "coder" {
			who, script = "a", coder
			if strings.Contains(said, "Write done in b.txt.") {
				who = "b"
			}
		}
		if request.Model == "advisor" {
			who, script = "advisor", coder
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
		if refused.Load() {
			break
		}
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
	for _, yes := range []bool{true, false} {
		var mu sync.Mutex
		var heard strings.Builder
		cards, last := 0, ""
		m, _ := togetherStory(t, func(action string) bool {
			mu.Lock()
			defer mu.Unlock()
			if action == scopeAction {
				cards++
			}
			return yes || action != scopeAction
		}, func(n int, said string) provider.Event {
			last = said
			if n == 1 {
				return asks("delegate_tasks", bothTasks)
			}
			return provider.Event{TextDelta: "That is where it stands."}
		}, func(n int, said string) provider.Event {
			mine, word, other := "a.txt", "corrected", "b.txt"
			extra := "echo 1 > shared.lock; "
			if strings.Contains(said, "Write done in b.txt.") {
				mine, word, other, extra = "b.txt", "done", "a.txt", ""
			}
			if n == 1 {
				args, _ := json.Marshal(map[string]any{"command": extra + "echo " + word + " > " + mine + "; i=0; while ! grep -qE 'corrected|done' " + other + " 2>/dev/null; do i=$((i+1)); [ $i -gt 150 ] && echo ALONE && exit 1; sleep 0.1; done; sleep 0.3; echo MET", "timeout_seconds": 40})
				return asks("run_command", string(args))
			}
			mu.Lock()
			heard.WriteString(said)
			mu.Unlock()
			return provider.Event{TextDelta: "READY: written."}
		})
		got := heard.String()
		if strings.Contains(got, "\nALONE") || strings.Count(got, "\nMET") < 2 {
			t.Errorf("owner says %t: the two commands did not run at the same time", yes)
		}
		if strings.Contains(got, "Restore them.") {
			t.Errorf("owner says %t: a Coder was blamed for a file changed while both worked:\n%s", yes, got)
		}
		left, err := m.stillOutside(context.Background(), m.readSpec().ID, nil)
		if err != nil || (len(left) == 0) != yes {
			t.Errorf("owner says %t: left outside the plan: %v %v", yes, left, err)
		}
		if !yes && !strings.Contains(last, "shared.lock") {
			t.Errorf("after a no, Main was not told which file stands outside:\n%s", last)
		}
		if cards == 0 {
			t.Error("the owner was never asked")
		}
	}
}

// A task's check waits until no one changes files, and no one changes them
// while it runs: with one Coder done, the other goes on right after.
func TestACheckRunsOnStillFilesWhileAnotherCoderBuilds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands are sh")
	}
	_, root := togetherStory(t, func(string) bool { return true }, func(n int, said string) provider.Event {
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

// The advisors read while a Coder builds: each waits for the other to have
// started, and the answer reaches Main.
func TestAdvisorsReadWhileACoderBuilds(t *testing.T) {
	var once, twice sync.Once
	reading, building := make(chan struct{}), make(chan struct{})
	meet := func(mine *sync.Once, me, other chan struct{}) {
		mine.Do(func() { close(me) })
		select {
		case <-other:
		case <-time.After(20 * time.Second):
			t.Error("the advisor and the Coder did not work at the same time")
		}
	}
	heard, last := false, ""
	togetherStory(t, func(string) bool { return true }, func(n int, said string) provider.Event {
		last = fmt.Sprint(last, "\n#### ", n, "\n", said[max(0, len(said)-500):])
		// It stays with Main while the tasks change.
		heard = strings.Contains(said, "Mind the newline.")
		switch n {
		case 1:
			return asks("delegate_task", `{"task_id":"1","instructions":"Write corrected in a.txt."}`)
		case 2:
			return asks("consult_specialist", `{"role":"advisors","question":"What can go wrong in b.txt?"}`)
		case 3:
			return asks("delegate_task", `{"task_id":"2","instructions":"Write done in b.txt."}`)
		}
		return provider.Event{TextDelta: "Noted."}
	}, func(n int, said string) provider.Event {
		if strings.Contains(said, "How you advise") {
			meet(&once, reading, building)
			return provider.Event{TextDelta: "Mind the newline."}
		}
		file, args := "a.txt", `{"path":"a.txt","content":"corrected\n"}`
		if strings.Contains(said, "Write done in b.txt.") {
			file, args = "b.txt", `{"path":"b.txt","content":"done\n"}`
		}
		if n > 1 {
			return provider.Event{TextDelta: "READY: " + file + " is written."}
		}
		// The advisor answers only once Main has handed over the second task.
		if file == "b.txt" {
			meet(&twice, building, reading)
		} else {
			// Its report would let a waiting Main go on.
			select {
			case <-building:
			case <-time.After(20 * time.Second):
			}
		}
		return asks("write_file", args)
	})
	if !heard {
		t.Errorf("the advisor's answer never reached Main:\n%s", last)
	}
}

// With several tasks at once Main goes on after a handoff, and the owner's
// words and a stop hold as they do alone, and Main's own command runs.
func TestTheOwnerStopsACoderWhileMainGoesOn(t *testing.T) {
	laneNow := func(said string) string {
		return laneIDOf(said[strings.LastIndex(said, "call wait_lane with"):])
	}
	first := ""
	asked := laneStoryAt(t, 3, 2, laneBlueprint+"\n"+colorTask("2"), "coder", func(step int, said string) (provider.Stream, error) {
		switch step {
		case 1:
			return toolStep("delegate_task", `{"task_id":"1","model_id":"","instructions":"Write corrected in a.txt."}`)
		case 2:
			first = laneNow(said)
			return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{
				{ID: "r", Name: "run_command", Arguments: []byte(`{"command":"echo MA\"\"IN","timeout_seconds":20}`)},
				{ID: "w", Name: "wait_lane", Arguments: []byte(`{"lane":"` + first + `"}`)},
			}}}}, nil
		case 3:
			return toolStep("stop_lane", `{"lane":"`+first+`"}`)
		case 4:
			return toolStep("delegate_task", `{"task_id":"2","model_id":"","instructions":"Write blue in color.txt."}`)
		case 5:
			return toolStep("wait_lane", `{"lane":"`+laneNow(said)+`"}`)
		case 6:
			return toolStep("delegate_task", `{"task_id":"1","model_id":"","instructions":"Write corrected in a.txt."}`)
		}
		return sayStep("Both are done.")
	}, func(step int) (provider.Stream, error) {
		switch step {
		case 1:
			return toolStep("run_command", `{"command":"`+longCommand+`","timeout_seconds":90}`)
		case 2:
			return toolStep("write_file", writeColor)
		case 4:
			return toolStep("write_file", writeContent)
		}
		return sayStep("READY: it is written.")
	})
	if !strings.Contains(asked[2], "\nMAIN\n") {
		t.Fatalf("Main's command did not run:\n%s", asked[2])
	}
}

// Steps go on at once; a check waits for those at work, goes before any that
// asks after it, and no step starts until it lets the files go.
func TestStepsAndChecksNeverMeet(t *testing.T) {
	g := &together{}
	soon := func() (context.Context, context.CancelFunc) { return context.WithTimeout(t.Context(), 5*stepWait) }
	_, end1, err1 := g.change(t.Context(), "1", true)
	_, end2, err2 := g.change(t.Context(), "2", false)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	held := make(chan func(), 1)
	go func() {
		release, _ := g.hold(t.Context())
		held <- release
	}()
	for waits, until := false, time.Now().Add(5*time.Second); !waits; time.Sleep(time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("the check did not wait for the steps at work")
		}
		g.mu.Lock()
		waits = g.waiting > 0
		g.mu.Unlock()
	}
	ctx, cancel := soon()
	defer cancel()
	if _, _, err := g.change(ctx, "3", true); err == nil {
		t.Fatal("a step went before the check that was waiting")
	}
	end1()
	select {
	case <-held:
		t.Fatal("the check began while a step was at work")
	case <-time.After(5 * stepWait):
	}
	end2()
	release := <-held
	ctx, cancel = soon()
	defer cancel()
	if _, _, err := g.change(ctx, "3", true); err == nil {
		t.Fatal("a step began while the check held the files")
	}
	release()
	if _, end, err := g.change(t.Context(), "3", true); err != nil {
		t.Fatal(err)
	} else {
		end()
	}
}

// Another Coder's file is that Coder's work only while it is changing files:
// a command that writes over it at any other time is told to put it back.
func TestACommandOverAnIdleNeighboursFileIsTold(t *testing.T) {
	// Where no sandbox closes the file, the change is noticed afterwards.
	t.Setenv("MRCODE_SANDBOX", "off")
	if runtime.GOOS == "windows" {
		t.Skip("the commands are sh")
	}
	var once sync.Once
	over, told := make(chan struct{}), false
	togetherStory(t, func(string) bool { return true }, func(n int, said string) provider.Event {
		if n == 1 {
			return asks("delegate_tasks", bothTasks)
		}
		return provider.Event{TextDelta: "Both are built."}
	}, func(n int, said string) provider.Event {
		if strings.Contains(said, "Write done in b.txt.") {
			if n == 1 {
				// Thinking, not writing, while the other command runs.
				select {
				case <-over:
				case <-time.After(20 * time.Second):
				}
				return asks("write_file", `{"path":"b.txt","content":"done\n"}`)
			}
			return provider.Event{TextDelta: "READY: b.txt is written."}
		}
		if n == 1 {
			return asks("run_command", `{"command":"echo corrected > a.txt; echo stray > b.txt; echo stray > extra.txt","timeout_seconds":20}`)
		}
		told = told || strings.Contains(said, "changed files outside task 1: b.txt, extra.txt. Restore them.")
		if n == 2 {
			return asks("run_command", `{"command":"rm b.txt","timeout_seconds":20}`)
		}
		// One is put back, the other still stands outside while b.txt is built.
		once.Do(func() { close(over) })
		if n == 3 {
			return asks("run_command", `{"command":"i=0; while ! grep -qx done b.txt 2>/dev/null; do i=$((i+1)); [ $i -gt 150 ] && exit 1; sleep 0.1; done; rm extra.txt","timeout_seconds":30}`)
		}
		return provider.Event{TextDelta: "READY: a.txt is written."}
	})
	if !told {
		t.Error("the command over the other Coder's file was not told")
	}
}
