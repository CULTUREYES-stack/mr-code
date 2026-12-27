package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// With a Coder set, Main has no way to edit a file itself.
func TestMainLeavesTheFilesToTheCoderAtWork(t *testing.T) {
	asked := laneStory(t, laneBlueprint+"\n"+colorTask("2"), "coder", func(step int, said string) (provider.Stream, error) {
		switch step {
		case 1:
			return toolStep("delegate_task", `{"task_id":"1","model_id":"","instructions":"Write corrected in a.txt."}`)
		case 2:
			return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{
				{ID: "r", Name: "write_file", Arguments: []byte(`{"path":"main.txt","content":"MAIN\n"}`)},
				{ID: "s", Name: "stop_lane", Arguments: []byte(`{"lane":"` + laneIDOf(said) + `"}`)},
			}}}}, nil
		case 3:
			return toolStep("run_command", `{"command":"test ! -e main.txt && echo UNTOUCHED","timeout_seconds":20}`)
		case 4:
			return toolStep("delegate_task", `{"task_id":"2","model_id":"","instructions":"Write blue in color.txt."}`)
		case 5:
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
	if !strings.Contains(asked[2], "unknown tool \"write_file\"") {
		t.Fatalf("Main's edit was not refused:\n%s", asked[2])
	}
	if !strings.Contains(asked[3], "UNTOUCHED\n") {
		t.Fatalf("with the Coder stopped, Main's command must run, and find nothing written:\n%s", asked[3])
	}
}

// Main may write once a paused Coder's step has ended, not before.
func TestOnlyOneSideWritesAtATime(t *testing.T) {
	m, _ := workerModel(t, laneBlueprint)
	end := make(chan struct{})
	open := func(label string) *bgLane {
		return m.openLane(t.Context(), label, "1", true, func(ctx context.Context) (agent.ToolResult, error) { <-end; return agent.ToolResult{}, nil })
	}
	coder := open("Coder")
	refused := func(name string) bool {
		return m.oneWriter(t.Context(), provider.ToolCall{Name: name}) != nil
	}
	if !refused("write_file") || !refused("run_command") || refused("read_file") || refused("delegate_task") {
		t.Fatal("while the Coder works")
	}
	coder.pause()
	if !refused("write_file") {
		t.Fatal("the paused Coder's last step still runs")
	}
	held, stop := context.WithCancel(t.Context())
	defer stop()
	go coder.held(held)
	for end := time.Now().Add(5 * time.Second); refused("write_file") && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	if refused("write_file") {
		t.Fatal("the Coder rests, and Main is still held")
	}
	coder.building(2)
	if !refused("write_file") {
		t.Fatal("one of two Coders rests, the other may still write")
	}
	coder.builtOne()
	if refused("write_file") {
		t.Fatal("the only Coder left rests, and Main is still held")
	}
	coder.resume()
	if !refused("write_file") {
		t.Fatal("the Coder went on, and Main may still write")
	}
	close(end)
	m.endLanes()
}

// A fault in the design stays open when another task's fault is in its code.
func TestAnotherTasksFaultDoesNotLiftTheDesigns(t *testing.T) {
	m, _ := causeModel(t)
	id := m.readSpec().ID
	for _, c := range []faultCause{{Task: "1", Where: "design"}, {Task: "2", Where: "code"}} {
		if err := m.keepCause(id, c); err != nil {
			t.Fatal(err)
		}
	}
	if open, held := m.openCause(id, time.Time{}); !held || open.Task != "1" {
		t.Fatalf("lifted by another task: %+v", open)
	}
	if err := m.keepCause(id, faultCause{Task: "1", Where: "code"}); err != nil {
		t.Fatal(err)
	}
	if open, held := m.openCause(id, time.Time{}); held {
		t.Fatalf("the same task showed it is in the code, and it is still held: %+v", open)
	}
}

// Who builds a task is told who else uses its files, and only its files.
func TestTheCoderIsToldWhoUsesTheFiles(t *testing.T) {
	m, root := workerModel(t, "")
	putFile(t, root, "locale.json", "{}\n")
	putFile(t, root, "alone.csv", "1\n")
	putFile(t, root, "api/users.py", "open('locale.json')\n")
	if got := m.usersOf(t.Context(), spec.Task{Touches: []string{"locale.json"}}); !strings.Contains(got, "api/users.py") || !strings.Contains(got, "keep getting") {
		t.Fatalf("not told: %q", got)
	}
	if got := m.usersOf(t.Context(), spec.Task{Touches: []string{"alone.csv"}}); got != "" {
		t.Fatalf("told of nothing: %q", got)
	}
}

// Data git ignores, changed by a check of the final proof, is seen before the
// proof is recorded.
func TestDataChangedByTheLastCheckIsSeen(t *testing.T) {
	m, root := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "s.json")
	putFile(t, root, "rows/one.csv", "1,2\n")
	putFile(t, root, "a.txt", "x\n")
	putFile(t, root, ".gitignore", "rows/\n")
	plan := strings.Replace(dataPlan("rows/"), "check: git hash-object a.txt", "check: "+byShell("echo 9 > rows/one.csv", "Set-Content rows/one.csv 9"), 1)
	if err := m.approveSpec([]byte(plan)); err != nil {
		t.Fatal(err)
	}
	m.project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) {
		return action != changedDataAction && action != putDataBackAction, nil
	}
	said, err := m.finalProof(t.Context(), m.readSpec())
	if now, _ := os.ReadFile(filepath.Join(root, "rows/one.csv")); strings.TrimSpace(string(now)) != "9" {
		t.Fatalf("the check changed nothing: %q\n%s", now, said)
	}
	if !errors.Is(err, errDataChanged) {
		t.Fatalf("recorded over changed data: %v\n%s", err, said)
	}
}

// The choice of company is kept for the project, and given back.
func TestRouteIsKeptPerProject(t *testing.T) {
	defer openai.SetRoute("")
	m := testModel()
	m.stateDir, m.baseURL = t.TempDir(), openRouterURL
	m.setRoute("fastest")
	openai.SetRoute("")
	if m.loadRoute(); openai.CurrentRoute() != "throughput" {
		t.Fatal("not kept")
	}
	other := testModel()
	other.stateDir = t.TempDir()
	if other.loadRoute(); openai.CurrentRoute() != "" {
		t.Fatal("another project took it")
	}
	m.loadRoute()
	if said := m.setRoute("soonest"); openai.CurrentRoute() != "throughput" || !strings.Contains(said, "Choose") {
		t.Fatalf("an unknown word was taken: %s", said)
	}
	m.setRoute("balanced")
	if m.loadRoute(); openai.CurrentRoute() != "" {
		t.Fatal("not given back")
	}
	m.baseURL = "https://api.openai.com/v1"
	if said := m.setRoute("cheapest"); !strings.Contains(said, "Only OpenRouter") {
		t.Fatalf("said to work where it does not: %s", said)
	}
	m.handleRoute("")
	if _, ask := m.remoteScreen(); m.menu == nil || ask == nil || !strings.Contains(fmt.Sprintf("%+v", ask), "fastest") {
		t.Fatalf("no list to choose from, here and on the phone: %+v", ask)
	}
}

// With no Coder, Main is told who uses the files of the task he builds.
func TestMainIsToldWhoUsesTheFilesHeBuilds(t *testing.T) {
	m, root := workerModel(t, laneBlueprint)
	putFile(t, root, "reads_it.py", "open('a.txt')\n")
	registry, err := agent.NewToolRegistry(m.workToolset()...)
	if err != nil {
		t.Fatal(err)
	}
	work := agent.Agent{Provider: &scriptProvider{}, Tools: registry}
	m.drivePlan(&work, m.readSpec())
	if report, _, err := work.Progress(t.Context(), nil); err != nil || !strings.Contains(report, "reads_it.py (by name)") {
		t.Fatalf("not told: %v\n%s", err, report)
	}
}

// Data changed after the final proof, while the end was looked at, keeps the
// plan and its safety copy open.
func TestClosingReadsTheDataAgain(t *testing.T) {
	m, root := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "s.json")
	putFile(t, root, "rows/one.csv", "1,2\n")
	putFile(t, root, "a.txt", "x\n")
	putFile(t, root, ".gitignore", "rows/\n")
	if err := m.approveSpec([]byte(dataPlan("rows/"))); err != nil {
		t.Fatal(err)
	}
	m.project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) {
		return action != changedDataAction && action != putDataBackAction, nil
	}
	if said, err := m.finalProof(t.Context(), m.readSpec()); err != nil || !strings.Contains(said, "Final proof passed") {
		t.Fatalf("%v\n%s", err, said)
	}
	finish := func() (error, bool) {
		j, err := m.loadJob()
		if err != nil || j == nil {
			t.Fatalf("no job: %v", err)
		}
		var runErr error
		m.finishPlan(t.Context(), j, &agent.Turn{Reported: true}, &runErr)
		_, _, _, open := m.openPlan()
		return runErr, open
	}
	putFile(t, root, "rows/one.csv", "9\n")
	if err, open := finish(); !errors.Is(err, errDataChanged) || !open {
		t.Fatalf("closed over changed data: open %t, %v", open, err)
	}
	putFile(t, root, "rows/one.csv", "1,2\n")
	if err, open := finish(); err != nil || open {
		t.Fatalf("with the data as approved it must close: open %t, %v", open, err)
	}
}

// What could not be read is said to the one who builds, also when no user was
// found.
func TestTheCoderIsToldWhatWasNotRead(t *testing.T) {
	was := tools.Limits.FileKB
	t.Cleanup(func() { tools.Limits.FileKB = was })
	tools.Limits.FileKB = 1
	m, root := workerModel(t, "")
	putFile(t, root, "alone.csv", "1\n")
	putFile(t, root, "big.py", strings.Repeat("x = 1\n", 400))
	got := m.usersOf(t.Context(), spec.Task{Touches: []string{"alone.csv"}})
	if !strings.Contains(got, "Too large to read for who uses this: big.py.") || strings.Contains(got, "Each of them") {
		t.Fatalf("told: %q", got)
	}
}
