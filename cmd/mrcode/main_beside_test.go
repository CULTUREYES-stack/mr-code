package main

import (
	"context"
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

func waitTold(t *testing.T, ch chan struct{}) {
	select {
	case <-ch:
	case <-time.After(20 * time.Second):
		t.Error("the step this one waits for never came")
	}
}

const (
	firstTask  = `{"task_id":"1","instructions":"Write corrected in a.txt.","model_id":""}`
	secondTask = `{"task_id":"2","instructions":"Write done in b.txt.","model_id":""}`
)

// writes is a Coder that writes its task's file and reports.
func writes(n int, said string) provider.Event {
	if n > 1 {
		return provider.Event{TextDelta: "READY: written."}
	}
	if strings.Contains(said, "Write done in b.txt.") {
		return asks("write_file", `{"path":"b.txt","content":"done\n"}`)
	}
	return asks("write_file", `{"path":"a.txt","content":"corrected\n"}`)
}

// Main's command runs and answers while the Coder is at work; one that changes
// the Coder's file is told to put it back, and the Coder is not blamed: what it
// then writes there is its work.
func TestMainsCommandRunsBesideTheCoder(t *testing.T) {
	// Where no sandbox closes the file, the change is noticed afterwards.
	t.Setenv("MRCODE_SANDBOX", "off")
	if runtime.GOOS == "windows" {
		t.Skip("the commands are sh")
	}
	looked, over, coder := "", "", ""
	free := make(chan struct{})
	togetherStory(t, func(string) bool { return true }, func(n int, said string) provider.Event {
		switch n {
		case 1:
			return asks("delegate_task", firstTask)
		case 2:
			return asks("run_command", `{"command":"echo LOOKED; grep -qx corrected a.txt || echo EARLY"}`)
		case 3:
			looked = said[max(0, len(said)-1500):]
			return asks("run_command", `{"command":"echo mine > a.txt"}`)
		case 4:
			over = said[max(0, len(said)-1500):]
			return asks("run_command", `{"command":"exit 3"}`)
		case 5:
			over += "\n#### " + said[max(0, len(said)-1500):]
			close(free)
			return asks("delegate_task", secondTask)
		}
		return provider.Event{TextDelta: "Both are built."}
	}, func(n int, said string) provider.Event {
		if n == 1 {
			waitTold(t, free)
		}
		coder += said
		return writes(n, said)
	})
	if !strings.Contains(looked, "LOOKED\nEARLY") {
		t.Errorf("Main's command did not run while the Coder worked:\n%s", looked)
	}
	if !strings.Contains(over, "changed files outside task 1: a.txt. Restore them.") || !strings.Contains(over, "exit status 3") {
		t.Errorf("Main was not told of the Coder's file, or of the failed command:\n%s", over)
	}
	if strings.Contains(coder, "Restore them.") {
		t.Error("the Coder was blamed for Main's command")
	}
}

// A long command of Main's goes on by itself: Main hands over the next task
// meanwhile, and the result reaches it, also when the command fails.
func TestMainsLongCommandGoesOnByItself(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands are sh")
	}
	defer func(was time.Duration) { besideWait = was }(besideWait)
	besideWait = 100 * time.Millisecond
	going, ended := false, false
	handed := make(chan struct{})
	togetherStory(t, func(string) bool { return true }, func(n int, said string) provider.Event {
		ended = ended || strings.Contains(said, "LONG") && strings.Contains(said, "exit status 4") && strings.Contains(said, laneNews)
		switch n {
		case 1:
			return asks("delegate_task", firstTask)
		case 2:
			return asks("run_command", `{"command":"sleep 1.5; echo LO\"\"NG; exit 4","timeout_seconds":30}`)
		case 3:
			going = strings.Contains(said, "is still running beside the Coder")
			close(handed)
			return asks("delegate_task", secondTask)
		}
		return provider.Event{TextDelta: "That is where it stands."}
	}, func(n int, said string) provider.Event {
		waitTold(t, handed)
		return writes(n, said)
	})
	if !going || !ended {
		t.Errorf("Main went on: %t, and read how it ended: %t", going, ended)
	}
}

// The owner's correction reaches the Coder at work: nothing is stopped, and
// the task is handed over once.
func TestACorrectionReachesTheCoderAtWork(t *testing.T) {
	told := make(chan struct{})
	heard, passed, late := false, "", ""
	handoffs := 0
	togetherStory(t, func(string) bool { return true }, func(n int, said string) provider.Event {
		switch n {
		case 1:
			handoffs++
			return asks("delegate_task", firstTask)
		case 2:
			return asks("tell_coder", `{"task_id":"1","message":"End the file with a newline."}`)
		case 3:
			passed = said
			close(told)
			return asks("tell_coder", `{"task_id":"9","message":"Nobody is there."}`)
		case 4:
			late = said
			handoffs++
			return asks("delegate_task", secondTask)
		}
		return provider.Event{TextDelta: "Both are built."}
	}, func(n int, said string) provider.Event {
		if strings.Contains(said, "Write done in b.txt.") {
			return writes(n, said)
		}
		heard = heard || strings.Contains(said, "Main says, while you work: End the file with a newline.")
		if n == 1 {
			return asks("read_file", `{"path":"a.txt"}`)
		}
		if n == 2 {
			waitTold(t, told)
			return asks("write_file", `{"path":"a.txt","content":"corrected"}`)
		}
		if n == 3 {
			return asks("write_file", `{"path":"a.txt","content":"corrected\n"}`)
		}
		return provider.Event{TextDelta: "READY: written."}
	})
	if !heard || handoffs != 2 || !strings.Contains(passed, "The Coder of task 1 reads it before its next step.") || !strings.Contains(late, "Not passed on") {
		t.Errorf("heard %t, handoffs %d\n%s\n%s", heard, handoffs, passed, late)
	}
}

// While the owner reads one Coder's card, the other Coder's steps go on.
func TestAnOpenCardHoldsNobodyElse(t *testing.T) {
	var once sync.Once
	written := make(chan struct{})
	alone, cards := false, 0
	togetherStory(t, func(action string) bool {
		if action == "run command" && cards == 0 {
			cards++
			select {
			case <-written:
			case <-time.After(8 * time.Second):
				alone = true
			}
		}
		return true
	}, func(n int, said string) provider.Event {
		if n == 1 {
			return asks("delegate_tasks", bothTasks)
		}
		return provider.Event{TextDelta: "Both are built."}
	}, func(n int, said string) provider.Event {
		if strings.Contains(said, "Write done in b.txt.") {
			if n > 1 {
				once.Do(func() { close(written) })
			} else {
				time.Sleep(300 * time.Millisecond)
			}
			return writes(n, said)
		}
		if n == 1 {
			return asks("run_command", `{"command":"git --version"}`)
		}
		return writes(n-1, said)
	})
	if cards == 0 {
		t.Error("the owner was never asked")
	}
	if alone {
		t.Error("the other Coder waited for the owner's answer")
	}
}

// A command of Main's that never ends, a server for example, holds no check
// and does not keep an unattended run open.
func TestMainsEndlessCommandHoldsNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands are sh")
	}
	defer func(wait, most time.Duration) { besideWait, mainStepMost = wait, most }(besideWait, mainStepMost)
	besideWait, mainStepMost = 50*time.Millisecond, 200*time.Millisecond
	began := time.Now()
	started := make(chan struct{})
	known, seen := false, make(chan struct{})
	var once, check sync.Once
	m, _ := togetherStory(t, func(string) bool { return true }, func(n int, said string) provider.Event {
		switch n {
		case 1:
			return asks("delegate_task", firstTask)
		case 2:
			return asks("run_command", `{"command":"sleep 40"}`)
		case 3:
			close(started)
			return asks("delegate_task", secondTask)
		}
		if strings.Contains(said, "1/2 built") {
			// The task changed: what Main started before is still known.
			once.Do(func() { known = strings.Contains(said, "lane-Command"); close(seen) })
		}
		reply := provider.Event{TextDelta: "They are being built."}
		if strings.Contains(said, "READY: written.") {
			check.Do(func() { reply = asks("check_task", `{"task_id":"1"}`) })
		}
		return reply
	}, func(n int, said string) provider.Event {
		waitTold(t, started)
		if strings.Contains(said, "Write done in b.txt.") {
			waitTold(t, seen)
		}
		return writes(n, said)
	}, func(m *model) { m.headless = true })
	if took := time.Since(began); took > 30*time.Second || !known || len(m.lanesActive()) != 0 {
		t.Errorf("took %s, Main still knows of it: %t, running: %d", took, known, len(m.lanesActive()))
	}
	// One with a time limit is waited for; one without is, for a while only.
	m.lanes = nil
	end := make(chan struct{})
	l := m.openLane(t.Context(), "Command", "", false, func(context.Context) (agent.ToolResult, error) { <-end; return agent.ToolResult{}, nil })
	l.started = l.started.Add(-time.Minute)
	if !m.lanes.working() {
		t.Error("a command with a time limit was not waited for")
	}
	l.open = true
	if m.lanes.working() {
		t.Error("a command with no end in sight keeps the turn open")
	}
	close(end)
	m.endLanes()
}

// A mend is done alone: no command of Main's runs beside it, and it does not
// start or go on over one.
func TestAMendIsDoneAlone(t *testing.T) {
	m, _ := workerModel(t, laneTwoTaskBlueprint())
	end := make(chan struct{})
	wait := func(context.Context) (agent.ToolResult, error) { <-end; return agent.ToolResult{}, nil }
	command := provider.ToolCall{Name: "run_command", Arguments: []byte(`{"command":"echo x > a.txt"}`)}
	building := m.openLane(context.WithValue(t.Context(), parallelBatchKey{}, []string{"1"}), "Coder", "1", true, wait)
	if err := m.oneWriter(t.Context(), command); err != nil {
		t.Fatalf("beside a Coder on its own files: %v", err)
	}
	check := provider.ToolCall{Name: "run_command", Arguments: []byte(`{"command":"` + holdsCorrected + `"}`)}
	if m.oneWriter(t.Context(), check) == nil {
		t.Fatal("a task's check ran in the middle of its building")
	}
	building.pause()
	m.openLane(t.Context(), "Coder", "2", true, wait)
	if err := m.oneWriter(t.Context(), command); err == nil || !strings.Contains(err.Error(), "fixing task 2") {
		t.Fatalf("beside a mend: %v", err)
	}
	if m.mendWaits() != "" {
		t.Fatal("nothing of Main's runs")
	}
	m.openLane(t.Context(), "Command", "", true, wait)
	if m.mendWaits() == "" {
		t.Fatal("a mend could start over Main's command")
	}
	close(end)
	m.endLanes()
}

// With nobody there and everything trusted, files of no task left by two
// Coders at once hold nothing up: no card waits and both tasks are proven.
func TestUnattendedCodersLeavingStrayFilesFinish(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands are sh")
	}
	togetherStory(t, func(string) bool { return true }, func(n int, said string) provider.Event {
		if n == 1 {
			return asks("delegate_tasks", bothTasks)
		}
		return provider.Event{TextDelta: "Both are built."}
	}, func(n int, said string) provider.Event {
		if n > 1 {
			return provider.Event{TextDelta: "READY: written."}
		}
		if strings.Contains(said, "Write done in b.txt.") {
			return asks("run_command", `{"command":"mkdir -p cache2; echo 1 > cache2/x; echo done > b.txt; sleep 1"}`)
		}
		return asks("run_command", `{"command":"mkdir -p cache1; echo 1 > cache1/x; echo corrected > a.txt; sleep 1"}`)
	}, func(m *model) {
		m.headless, m.permissionMode = true, "trusted"
		m.project.Trusted = func() bool { return true }
		m.project.ApproveCommand = m.approver(func(_ context.Context, action, detail string) (bool, error) {
			t.Errorf("a card waits for the owner: %s\n%s", action, detail)
			return false, nil
		}, func(string, string) {})
	})
}

// A check does not count when files change while it runs, whoever changes them.
func TestACheckOverChangingFilesDoesNotCount(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the check is sh")
	}
	m, root := workerModel(t, "- [ ] **1** Fix content\n  touches: a.txt\n  check: sleep 1 && grep -qx corrected a.txt\n")
	path := filepath.Join(root, "a.txt")
	plan := m.readSpec()
	task, _ := plan.Task("1")
	m.rememberFilesAtStart(t.Context(), plan, task)
	if err := os.WriteFile(path, []byte("corrected\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed := make(chan error, 1)
	go func() {
		time.Sleep(500 * time.Millisecond)
		changed <- os.WriteFile(path, []byte("corrected\nmore\n"), 0o644)
	}()
	passed, output, err := m.checkTask(t.Context(), plan, task, "mrcode")
	if err := <-changed; err != nil {
		t.Fatal(err)
	}
	if err != nil || passed || !strings.Contains(output, "the project changed while it ran") {
		t.Fatalf("passed %t, %v\n%s", passed, err, output)
	}
}

// A file of a task being built is closed to another Coder's command, trusted
// and unattended too: nothing waits, and each file holds its own Coder's work.
func TestAFileInWorkIsClosedToOtherCommands(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("closing a file that a command may write otherwise needs the system's sandbox")
	}
	tried := make(chan struct{})
	var once sync.Once
	told := ""
	m, _ := togetherStory(t, func(string) bool { return true }, func(n int, said string) provider.Event {
		if n == 1 {
			return asks("delegate_tasks", bothTasks)
		}
		return provider.Event{TextDelta: "Both are built."}
	}, func(n int, said string) provider.Event {
		if strings.Contains(said, "Write done in b.txt.") {
			switch n {
			case 1:
				return asks("run_command", `{"command":"echo theirs > a.txt"}`)
			case 2:
				told = said
				once.Do(func() { close(tried) })
				return asks("run_command", `{"command":"cat a.txt && echo done > b.txt"}`)
			}
			return provider.Event{TextDelta: "READY: written."}
		}
		waitTold(t, tried)
		if n == 1 {
			return asks("run_command", `{"command":"echo corrected > a.txt"}`)
		}
		return provider.Event{TextDelta: "READY: written."}
	}, func(m *model) {
		m.headless, m.permissionMode = true, "trusted"
		m.project.Trusted = func() bool { return true }
		m.project.ApproveCommand = m.approver(func(_ context.Context, action, detail string) (bool, error) {
			t.Errorf("a card waits for the owner: %s\n%s", action, detail)
			return false, nil
		}, func(string, string) {})
	})
	if !strings.Contains(told, "A Coder holds a.txt") || !strings.Contains(told, "full access, but for the files a Coder is working on") {
		t.Errorf("the other command was not refused:\n%s", told)
	}
	if got, err := os.ReadFile(filepath.Join(m.project.Root, "a.txt")); err != nil || string(got) != "corrected\n" {
		t.Errorf("%q, %v", got, err)
	}
}

// The file a task needs beyond its list: Main names it, the owner says yes on
// one card, and the Coder writes it.
func TestMainOpensAFileToTheCodersTask(t *testing.T) {
	cards := 0
	_, root := togetherStory(t, func(action string) bool {
		if action == scopeAction {
			cards++
		}
		return true
	}, func(n int, said string) provider.Event {
		if n == 1 {
			return asks("delegate_task", `{"task_id":"1","instructions":"Write corrected in a.txt, and its note in extra.txt.","files":"extra.txt"}`)
		}
		if n == 2 {
			return asks("delegate_task", `{"task_id":"2","instructions":"Write done in b.txt."}`)
		}
		return provider.Event{TextDelta: "Both are handed over."}
	}, func(n int, said string) provider.Event {
		if strings.Contains(said, "Write done in b.txt.") {
			return writes(n, said)
		}
		if n == 1 {
			return asks("write_file", `{"path":"extra.txt","content":"needed\n"}`)
		}
		return writes(n-1, said)
	})
	if data, err := os.ReadFile(filepath.Join(root, "extra.txt")); err != nil || string(data) != "needed\n" || cards != 1 {
		t.Errorf("%d cards, %q %v", cards, data, err)
	}
}
