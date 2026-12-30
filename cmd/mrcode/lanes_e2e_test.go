package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	tea "github.com/charmbracelet/bubbletea"
)

const (
	ownerRedirect = "stop that part and change the color first"
	longCommand   = "sleep 60"
)

func toolStep(name, arguments string) (provider.Stream, error) {
	return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: name, Name: name, Arguments: json.RawMessage(arguments)}}}}}, nil
}

func sayStep(text string) (provider.Stream, error) {
	return &scriptStream{events: []provider.Event{{TextDelta: text}, {FinishReason: "stop"}}}, nil
}

// laneScreen is the window during a turn: everything the turn tells it goes
// through Update, and so does what the owner types.
type laneScreen struct {
	keys  chan string
	quit  chan struct{}
	over  chan struct{}
	model *model
}

func openLaneScreen(m *model) *laneScreen {
	s := &laneScreen{keys: make(chan string), quit: make(chan struct{}), over: make(chan struct{}), model: m}
	go func() {
		defer close(s.over)
		for {
			select {
			case msg := <-m.streamQueue:
				m.Update(msg)
			case text := <-s.keys:
				m.input.SetValue(text)
				m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			case <-s.quit:
				return
			}
		}
	}()
	return s
}

func (s *laneScreen) close() {
	close(s.quit)
	<-s.over
	for len(s.model.streamQueue) > 0 {
		s.model.Update(<-s.model.streamQueue)
	}
}

// laneStory runs one whole turn on the plan and returns what Main was asked,
// step by step. The owner writes while the first long command runs.
func laneStory(t *testing.T, plan, coder string, main func(step int, said string) (provider.Stream, error), build func(step int) (provider.Stream, error)) (asked []string) {
	t.Helper()
	return laneStoryAt(t, 1, 1, plan, coder, main, build)
}

// laneStoryAt is that story with this many tasks at once, where Main reads the
// owner's words at the given step.
func laneStoryAt(t *testing.T, most, at int, plan, coder string, main func(step int, said string) (provider.Stream, error), build func(step int) (provider.Stream, error)) (asked []string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stories are written for sh")
	}
	before := parallelTasks
	parallelTasks = most
	t.Cleanup(func() { parallelTasks = before })
	m, root := workerModel(t, plan)
	m.project.ApproveCommand = approveAll
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(projectTools.Lookup("read_file"))
	withModel(t, m)
	m.coderModel, m.busy, m.width, m.height = coder, true, 100, 40
	m.streamQueue, m.steer = make(chan tea.Msg, 256), make(chan string, 16)
	var mu sync.Mutex
	coderStep := 0
	work := agent.Agent{Model: "main", Tools: projectTools, Steer: m.steer, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		mu.Lock()
		defer mu.Unlock()
		if coder != "" && request.Model == coder {
			coderStep++
			return build(coderStep)
		}
		asked = append(asked, requestText(request))
		return main(len(asked), asked[len(asked)-1])
	})}
	queue := m.streamQueue
	work.OnSteer = func(text string) {
		if !strings.HasPrefix(text, agent.NotePrefix) {
			queue <- streamMsg{kind: "read"}
		}
	}
	job, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	_, lock, err := m.prepareProjectFlow(&work, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	screen, project := openLaneScreen(m), m.project
	go func() {
		// The owner writes once the long step really runs.
		for end := time.Now().Add(40 * time.Second); !project.CommandRunning() && time.Now().Before(end); {
			time.Sleep(20 * time.Millisecond)
		}
		select {
		case screen.keys <- ownerRedirect:
		case <-screen.over:
		}
	}()
	// Longer than the command would take alone: only a stop ends it sooner.
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Second)
	defer cancel()
	_, err = m.runOrchestra(ctx, &work, nil, "Go on with the plan.", nil)
	screen.close()
	if err != nil {
		t.Fatalf("the turn failed after %d steps: %v\n%s", len(asked), err, asked[len(asked)-1])
	}
	last := asked[len(asked)-1]
	if !strings.Contains(asked[at], ownerRedirect) || strings.Count(last, ownerRedirect) != 1 {
		t.Fatalf("Main read the owner's words %d times, and at the first chance: %v", strings.Count(last, ownerRedirect), strings.Contains(asked[at], ownerRedirect))
	}
	if left := m.takeWaiting(); len(left) != 0 || len(m.queued) != 0 {
		t.Fatalf("the words would be sent again: %q %q", left, m.queued)
	}
	if len(m.lanesActive()) != 0 || project.CommandRunning() {
		t.Fatal("something Mr. Code started is still running")
	}
	if !strings.Contains(asked[at+1], "Stopped ") || !strings.Contains(asked[at+1], "The task is not proven") {
		t.Fatalf("after the stop Main was told:\n%s", asked[at+1])
	}
	for file, want := range map[string]string{"color.txt": "blue", "a.txt": "corrected"} {
		if got, _ := os.ReadFile(filepath.Join(root, file)); strings.TrimSpace(string(got)) != want {
			t.Fatalf("%s holds %q, want %q", file, got, want)
		}
	}
	return asked
}

func colorTask(id string) string {
	return mark + id + "** Change the color\n  touches: color.txt\n  check: " + byShell("grep -qx blue color.txt", "if (-not (Select-String -Quiet '^blue$' color.txt)) { exit 1 }") + "\n"
}

const (
	writeColor   = `{"path":"color.txt","content":"blue\n"}`
	writeContent = `{"path":"a.txt","content":"corrected\n"}`
)

// The owner writes while the Coder works: the Coder stops, Main answers, the
// color, a later task, is done first, the stopped task is not shown done, and
// then it is finished too.
func TestLaneStopThatPartAndChangeTheColorFirst(t *testing.T) {
	asked := laneStory(t, laneBlueprint+"\n"+colorTask("2"), "coder", func(step int, said string) (provider.Stream, error) {
		switch step {
		case 1:
			return toolStep("delegate_task", `{"task_id":"1","model_id":"","instructions":"Write corrected in a.txt."}`)
		case 2:
			return toolStep("stop_lane", `{"lane":"`+laneIDOf(said)+`"}`)
		case 3:
			return toolStep("delegate_task", `{"task_id":"2","model_id":"","instructions":"Write blue in color.txt."}`)
		case 4:
			return toolStep("check_task", `{"task_id":"2"}`)
		case 5:
			return toolStep("delegate_task", `{"task_id":"1","model_id":"","instructions":"Now write corrected in a.txt."}`)
		case 6:
			return toolStep("check_task", `{"task_id":"1"}`)
		}
		return sayStep("The color is done first, then the content.")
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
	_, color, _ := strings.Cut(asked[3], "Stopped ")
	if !strings.Contains(color, "READY: it is written.") || strings.Contains(color, "Tool error") {
		t.Fatalf("the color was not done first:\n%s", color)
	}
	if board := asked[4][strings.LastIndex(asked[4], "Recorded proof:")+1:]; !strings.Contains(board, "1/2 built · next: 1 Fix content") {
		t.Fatalf("with the color done, the stopped task must still be open:\n%s", board)
	}
}

// With no Coder set Main does the work, and the owner's words still reach it
// while its own long command runs.
func TestLaneWordsWithNoCoderSet(t *testing.T) {
	laneStory(t, colorTask("1")+strings.Replace(laneBlueprint, "**1**", "**2**", 1), "", func(step int, said string) (provider.Stream, error) {
		switch step {
		case 1:
			return toolStep("run_command", `{"command":"`+longCommand+`","timeout_seconds":90}`)
		case 2:
			return toolStep("stop_lane", `{"lane":"`+laneIDOf(said)+`"}`)
		case 3:
			return toolStep("write_file", writeColor)
		case 5:
			return toolStep("write_file", writeContent)
		}
		return sayStep("I stopped that; the color is done.")
	}, nil)
}

// Main answers the owner, holds the Coder and lets it go on, then waits for it:
// when the task passes, the proof counts it before the turn is over.
func TestLaneWaitShowsTheBuiltTask(t *testing.T) {
	m, _ := workerModel(t, laneBlueprint)
	m.project.ApproveCommand = approveAll
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(projectTools.Lookup("read_file"))
	m.coderModel, m.busy, m.width, m.height = "coder", true, 100, 40
	m.turnStarted = time.Now()
	m.streamQueue, m.steer = make(chan tea.Msg, 256), make(chan string, 16)
	waiting := make(chan struct{})
	mainSteps, coderSteps, lane, held := 0, 0, "", 0
	work := agent.Agent{Model: "main", Tools: projectTools, Steer: m.steer, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		if request.Model == "coder" {
			coderSteps++
			if coderSteps == 1 {
				m.steer <- ownerRedirect
				<-waiting
				return toolStep("write_file", `{"path":"a.txt","content":"corrected\n"}`)
			}
			return sayStep("READY: written.")
		}
		mainSteps++
		switch mainSteps {
		case 1:
			return toolStep("delegate_task", `{"task_id":"1","instructions":"Write corrected to a.txt."}`)
		case 2:
			lane = `{"lane":"` + laneIDOf(requestText(request)) + `"}`
			return toolStep("pause_lane", lane)
		case 3:
			close(waiting)
			return toolStep("resume_lane", lane)
		case 4:
			return toolStep("wait_lane", lane)
		case 5:
			return toolStep("check_task", `{"task_id":"1"}`)
		}
		return sayStep("Built.")
	})}
	shown := 0
	work.OnToolResult = func(call provider.ToolCall, result agent.ToolResult, _ error) {
		if (call.Name == "pause_lane" || call.Name == "resume_lane") && !result.IsError {
			held++
		}
		// The screen reads the proof at each step that can change it.
		if projectChange(call) {
			if board, err := m.evaluateSpec(context.Background(), m.readSpec()); err == nil {
				shown = board.Built
			}
		}
	}
	job, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	_, lock, err := m.prepareProjectFlow(&work, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := m.runOrchestra(context.Background(), &work, nil, "Go on with the plan.", nil); err != nil {
		t.Fatal(err)
	}
	if held != 2 {
		t.Errorf("pausing and resuming worked %d times of 2", held)
	}
	if mainSteps != 6 || shown != 1 {
		t.Fatalf("after %d of Main's steps the screen shows %d built, want 1", mainSteps, shown)
	}
}
