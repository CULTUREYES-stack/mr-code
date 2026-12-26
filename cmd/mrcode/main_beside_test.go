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

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

func waitTold(ch chan struct{}) {
	select {
	case <-ch:
	case <-time.After(20 * time.Second):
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
			waitTold(free)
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
		waitTold(handed)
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
			waitTold(told)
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
	alone := false
	_, root := togetherStory(t, func(action string) bool {
		if action == scopeAction {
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
			return asks("write_file", `{"path":"extra.txt","content":"needed\n"}`)
		}
		return writes(n-1, said)
	})
	if alone {
		t.Error("the other Coder waited for the owner's answer")
	}
	if _, err := os.Stat(filepath.Join(root, "extra.txt")); err != nil {
		t.Error(err)
	}
}

// A command of Main's that never ends, a server for example, holds no check.
func TestMainsEndlessCommandHoldsNoCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands are sh")
	}
	defer func(wait, most time.Duration) { besideWait, mainStepMost = wait, most }(besideWait, mainStepMost)
	besideWait, mainStepMost = 50*time.Millisecond, 200*time.Millisecond
	began := time.Now()
	started := make(chan struct{})
	togetherStory(t, func(string) bool { return true }, func(n int, said string) provider.Event {
		switch n {
		case 1:
			return asks("delegate_task", firstTask)
		case 2:
			return asks("run_command", `{"command":"sleep 25"}`)
		case 3:
			close(started)
			return asks("delegate_task", secondTask)
		}
		if strings.Contains(said, "2/2 built") {
			return asks("stop_lane", `{"lane":"`+said[strings.LastIndex(said, "lane--Command"):][:len("lane--Command-000000.000-a")]+`"}`)
		}
		return provider.Event{TextDelta: "They are being built."}
	}, func(n int, said string) provider.Event {
		waitTold(started)
		return writes(n, said)
	})
	if took := time.Since(began); took > 20*time.Second {
		t.Errorf("the checks waited for it: %s", took)
	}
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
		m.project.ApproveCommand = m.approver(func(_ context.Context, action, detail string) (bool, error) {
			t.Errorf("a card waits for the owner: %s\n%s", action, detail)
			return false, nil
		}, func(string, string) {})
	})
}
