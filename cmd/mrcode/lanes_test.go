package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// laneBlueprint is one task: the Coder writes corrected to a.txt, the check
// says so.
var laneBlueprint = `- [ ] **1** Fix content
  touches a.txt
  scope: Set the content of a.txt to corrected and a newline.
  check: ` + holdsCorrected

// laneScript is what Main asks for, in order: hand task 1 over, then report.
func laneScript() [][]provider.Event {
	return [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "a", Name: "delegate_task", Arguments: json.RawMessage(`{"task_id":"1","model_id":"","instructions":"Write corrected to a.txt."}`)}}}},
		{{TextDelta: "Task 1 is done."}},
	}
}

// laneOwnerWords are the owner's words the setup test pushes into the steer
// stream while the Coder works.
const laneOwnerWords = "also check the closing report wording"

// laneTestSetup builds a locked one-task job and drives the real
// delegate_task path: Main (scripted) hands task 1 to the Coder, the Coder
// writes a.txt and reports, Main verifies the check and reports. owner, when
// set, is pushed into the steer stream once while the Coder works, as the
// owner's own message would be.
func laneTestSetup(t *testing.T, owner string) (*model, *agent.Agent, io.Closer, *[]string, *atomic.Int32, chan []string, *atomic.Bool) {
	t.Helper()
	m, _ := workerModel(t, laneBlueprint)
	m.project.ApproveCommand = approveAll
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	if m.reviewTools, err = agent.NewToolRegistry(projectTools.Lookup("read_file")); err != nil {
		t.Fatal(err)
	}
	m.coderModel = "coder"
	streamQueue := make(chan tea.Msg, 64)
	m.streamQueue = streamQueue
	steer := make(chan string, 16)
	m.steer = steer
	var coderRuns atomic.Int32
	var ownerOnce atomic.Bool
	coderStep := 0
	// The Coder writes the scoped file, then reports READY.
	coderProvider := func(request provider.Request) (provider.Stream, error) {
		coderRuns.Add(1)
		coderStep++
		if coderStep%2 == 1 {
			return &scriptStream{events: []provider.Event{
				{ToolCalls: []provider.ToolCall{{ID: "w", Name: "write_file", Arguments: json.RawMessage(`{"path":"a.txt","content":"corrected\n"}`)}}},
			}}, nil
		}
		return &scriptStream{events: []provider.Event{
			{TextDelta: "READY: The scoped edit is in place."},
			{FinishReason: "stop"},
		}}, nil
	}
	mainRequests := make(chan []string, 64)
	scripted := atomic.Bool{}
	var mainStep int
	work := agent.Agent{Model: "main", Tools: projectTools, Steer: steer, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		if request.Model == "coder" {
			if owner != "" && ownerOnce.CompareAndSwap(false, true) {
				// The owner's words arrive while the lane works, as a message
				// typed during the turn arrives: on the waiting stream.
				steer <- owner
			}
			return coderProvider(request)
		}
		mainStep++
		if mainStep == 1 {
			return &scriptStream{events: laneScript()[0]}, nil
		}
		if mainStep >= 5 {
			scripted.Store(true)
			t.Fatalf("Main was asked again: %s", request.Messages[len(request.Messages)-1].Content)
		}
		var context strings.Builder
		for _, message := range request.Messages {
			context.WriteString(message.Content)
			context.WriteString("\x00")
		}
		text := context.String()
		mainRequests <- strings.Split(text, "\x00")
		if mainStep == 2 && strings.Contains(text, laneOwnerWords+"\nThe Coder") {
			// The handoff came back with the owner's words: Main answers them
			// and waits for the lane's report.
			return &scriptStream{events: []provider.Event{{TextDelta: "Waiting for the lane's report."}}}, nil
		}
		if mainStep == 2 {
			// The handoff came back: the Coder wrote the file and reported.
			return &scriptStream{events: []provider.Event{{TextDelta: "The handoff is in; I will verify it."}}}, nil
		}
		if mainStep >= 4 {
			return &scriptStream{events: []provider.Event{{TextDelta: "Task 1 is done."}}}, nil
		}
		if mainStep == 3 && !strings.Contains(text, "Task 1 is done.") {
			// The check found nothing new: the Coder's words are not the
			// proof; the file is fixed with a direct command, as Main would.
			if _, err := m.project.RunCommand(tools.ProofCommand(laneCtx()), "printf 'corrected\n' > a.txt", 0); err != nil {
				t.Fatalf("the fix did not run: %v", err)
			}
			return &scriptStream{events: []provider.Event{{TextDelta: "Fixed the file directly; the check should pass now."}}}, nil
		}
		return &scriptStream{events: []provider.Event{{TextDelta: "The handoff is in; I will verify it."}}}, nil
	})}
	job, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	_, lock, err := m.prepareProjectFlow(&work, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	var requests []string
	work.OnToolResult = func(call provider.ToolCall, result agent.ToolResult, err error) {
		requests = append(requests, call.Name+" "+result.Content)
	}
	return m, &work, lock, &requests, &coderRuns, mainRequests, &scripted
}

func laneCtx() context.Context { return context.Background() }

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

func runLaneTurn(t *testing.T, m *model, work *agent.Agent, lock io.Closer) error {
	t.Helper()
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err = m.runOrchestra(context.Background(), work, nil, "Finish the task.", nil)
	}()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		m.stopLanes()
		t.Fatal("the turn did not end")
	}
	lock.Close()
	return err
}

// The owner's words, read by the waiting lane, are marked read: the turn does
// not send them again when it ends.
func TestLaneOwnerWordsMarkedReadOnce(t *testing.T) {
	m, work, lock, _, coderRuns, mainRequests, _ := laneTestSetup(t, laneOwnerWords)
	defer lock.Close()
	defer m.stopLanes()
	if err := runLaneTurn(t, m, work, lock); err != nil {
		t.Fatalf("turn failed: %v", err)
	}
	// The lane keeps working after the turn ends; wait until it is done so
	// nothing is still touching the test's folder.
	waitFor(t, func() bool { return len(m.lanesActive()) == 0 })
	if coderRuns.Load() != 2 {
		t.Fatalf("the Coder ran %d times", coderRuns.Load())
	}
	// The waiting lane read the owner's words: the read mark took them off
	// the waiting list, so the turn does not send them again.
	if n := len(m.waiting); n != 0 {
		t.Fatalf("the owner's words are still waiting and would be sent again: %v", m.waiting)
	}
	for i, block := range m.blocks {
		if block.title == waitingTitle {
			t.Fatalf("the waiting block stayed on screen at %d", i)
		}
	}
	var last string
	for {
		select {
		case request := <-mainRequests:
			last = strings.Join(request, "\n")
		default:
			goto counted
		}
	}
counted:
	if last == "" {
		t.Fatal("Main was never asked again after the owner's words")
	}
	if got := strings.Count(last, laneOwnerWords); got != 1 {
		t.Fatalf("the owner's words should reach Main exactly once in its last request, saw %d:\n%s", got, last)
	}
	if strings.Count(last, "Waiting for the lane's report.") < 1 {
		t.Fatalf("Main did not answer the owner's words:\n%s", last)
	}
	if drafts := m.takeWaiting(); len(drafts) != 0 {
		t.Fatalf("takeWaiting sent the words again: %v", drafts)
	}
}

// The Coder's result arrives exactly once, to the tool that waited for it, and
// never also as a note to Main.
func TestLaneCoderResultDeliveredOnce(t *testing.T) {
	m, work, lock, requests, coderRuns, _, _ := laneTestSetup(t, "")
	defer lock.Close()
	if err := runLaneTurn(t, m, work, lock); err != nil {
		t.Fatalf("turn failed: %v", err)
	}
	if coderRuns.Load() != 2 {
		t.Fatalf("the Coder ran %d times", coderRuns.Load())
	}
	const marker = "Coder coder: READY: The scoped edit is in place."
	handoffs, notes := 0, 0
	for _, text := range *requests {
		if strings.Contains(text, marker) {
			handoffs++
		}
	}
	for _, block := range m.blocks {
		if strings.Contains(block.body, "Background work") {
			notes++
		}
	}
	if handoffs != 1 {
		t.Fatalf("the Coder's result reached the handoff %d times: %v", handoffs, *requests)
	}
	if notes != 0 {
		t.Fatalf("the result also went out as a background note: %d", notes)
	}
	// A lane that finishes after Main answered its words still arrives once,
	// as a note, and is not lost.
	lanes := laneTestModel(t)
	lanes.busy = true
	lanes.steer = make(chan string, 4)
	l := lanes.startLane(context.Background(), "Coder", "1", func(context.Context) (agent.ToolResult, error) {
		return agent.ToolResult{Content: "Task 1 checked and passed."}, nil
	})
	l.claim()
	l.release(lanes.streamQueue)
	select {
	case msg := <-lanes.streamQueue:
		done, ok := msg.(laneDoneMsg)
		if !ok || !strings.Contains(done.result.Content, "Task 1 checked and passed.") {
			t.Fatalf("released lane's note wrong: %+v", msg)
		}
		if note := lanes.laneNote(done); !strings.Contains(note, "Task 1 checked and passed.") {
			t.Fatalf("note to Main lacks the result: %q", note)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a released lane's result never reached Main")
	}
	if len(lanes.lanesActive()) != 0 {
		t.Fatal("the lane stayed active")
	}
}

// A Coder that fails stops the turn with its reason: Main gets the error, not
// an empty result.
func TestLaneCoderFailureStopsWithReason(t *testing.T) {
	m, _ := workerModel(t, laneBlueprint)
	m.project.ApproveCommand = approveAll
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(projectTools.Lookup("read_file"))
	m.coderModel = "coder"
	m.streamQueue = make(chan tea.Msg, 64)
	m.steer = make(chan string, 16)
	var asked int
	var sawFailure bool
	work := agent.Agent{Model: "main", Tools: projectTools, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		if request.Model == "coder" {
			return nil, errors.New("provider returned HTTP 401: bad key")
		}
		asked++
		if asked == 1 {
			return &scriptStream{events: laneScript()[0]}, nil
		}
		var context strings.Builder
		for _, message := range request.Messages {
			context.WriteString(message.Content)
			context.WriteString("\x00")
		}
		if strings.Contains(context.String(), "did not finish the handoff") {
			sawFailure = true
		}
		return &scriptStream{events: []provider.Event{{TextDelta: "Task 1 is done."}}}, nil
	})}
	job, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	_, lock, err := m.prepareProjectFlow(&work, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := runLaneTurn(t, m, &work, lock); err != nil {
		t.Fatalf("the Coder's failure ended the turn: %v", err)
	}
	// Main was asked again with the Coder's reason in its own words, so the
	// failure reaches Main and the turn goes on with it.
	if asked < 2 || !sawFailure {
		t.Fatalf("asked=%d, Main saw the reason=%v", asked, sawFailure)
	}
	// The same failure with nobody waiting on the lane stops the turn with
	// its reason, as before. The Coder is a second, separate run below; Main
	// here is done after its report.
	lanes := laneTestModel(t)
	lanes.busy = true
	stopped := make(chan struct{}, 1)
	lanes.cancelTurn = func() {
		select {
		case stopped <- struct{}{}:
		default:
		}
	}
	lanes.streamQueue = make(chan tea.Msg, 8)
	lanes.steer = make(chan string, 4)
	lanes.startLane(context.Background(), "Coder", "1", func(context.Context) (agent.ToolResult, error) {
		return agent.ToolResult{}, errors.New("Coder coder: provider returned HTTP 401")
	})
	// The main loop takes the note; a failed Coder stops the turn with it.
	select {
	case msg := <-lanes.streamQueue:
		next, _ := lanes.Update(msg)
		lanes = next.(*model)
	case <-time.After(3 * time.Second):
		t.Fatal("the failed lane never reached the main loop")
	}
	select {
	case <-stopped:
	default:
		t.Fatalf("the failed lane did not stop the turn: busy=%v active=%d", lanes.busy, len(lanes.lanesActive()))
	}
	var reason string
	for _, block := range lanes.blocks {
		if block.title == "Stopped" {
			reason = block.body
		}
	}
	if reason == "" || !strings.Contains(reason, "Authentication failed") {
		t.Fatalf("the stop did not carry the Coder's reason: %q", reason)
	}
	if len(lanes.lanesActive()) != 0 {
		t.Fatal("the failed lane stayed active")
	}
}

// A Mr. Code note in the steer stream is not reported as the owner's words;
// the owner's words are.
func TestLaneNoteNotReportedAsOwnerWords(t *testing.T) {
	const owner = "keep the wording plain"
	const note = "the check was re-run"
	lanes := laneTestModel(t)
	lanes.streamQueue = make(chan tea.Msg, 8)
	l := lanes.startLane(context.Background(), "Coder", "1", func(ctx context.Context) (agent.ToolResult, error) {
		<-ctx.Done()
		return agent.ToolResult{Content: "stopped"}, nil
	})
	steer := make(chan string, 2)
	steer <- agent.NotePrefix + note
	steer <- owner
	done, words := lanes.awaitLane(context.Background(), l, steer)
	if done {
		t.Fatal("the lane should still be working")
	}
	if got := laneWords(words); strings.Contains(got, "The owner said") || !strings.Contains(got, note) {
		t.Fatalf("a Mr. Code note was reported as the owner's words: %q", got)
	}
	if n := len(lanes.streamQueue); n != 0 {
		t.Fatalf("a note should not be marked read: %d", n)
	}
	done, words = lanes.awaitLane(context.Background(), l, steer)
	if done {
		t.Fatal("the lane should still be working")
	}
	if got := laneWords(words); !strings.Contains(got, "The owner said: "+owner) {
		t.Fatalf("the owner's words were not named as theirs: %q", got)
	}
	if n := len(lanes.streamQueue); n != 1 {
		t.Fatalf("the owner's words were not marked read: %d", n)
	}
	msg, ok := <-lanes.streamQueue
	if !ok {
		t.Fatal("no read mark")
	}
	if event, ok := msg.(streamMsg); !ok || event.kind != "read" {
		t.Fatalf("wrong read mark: %+v", msg)
	}
	lanes.laneNote(laneDoneMsg{id: l.id, label: "Coder", task: "1"})
	if len(lanes.lanesActive()) != 0 {
		t.Fatal("the lane stayed after its note")
	}
	lanes.stopLanes()
}

func laneTestModel(t *testing.T) *model {
	t.Helper()
	m, _ := workerModel(t, "")
	m.streamQueue = make(chan tea.Msg, 8)
	return m
}

// A lane that finishes in the window between the owner's words being read and
// the claim being released: nobody else would carry its result, so release
// sends it once.
func TestLaneReleaseAfterFinishDeliversOnce(t *testing.T) {
	lanes := laneTestModel(t)
	lanes.streamQueue = make(chan tea.Msg, 8)
	release := make(chan struct{})
	gate := make(chan struct{})
	l := lanes.startLane(context.Background(), "Coder", "1", func(context.Context) (agent.ToolResult, error) {
		close(release)
		<-gate
		return agent.ToolResult{Content: "Task 1 checked and passed."}, nil
	})
	l.claim()
	<-release
	// The lane finishes while the tool still waits, and Main is reading the
	// owner's words: the claim is given back after the lane is done.
	close(gate)
	waitFor(t, func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.done
	})
	l.release(lanes.streamQueue)
	select {
	case msg := <-lanes.streamQueue:
		done, ok := msg.(laneDoneMsg)
		if !ok || !strings.Contains(done.result.Content, "Task 1 checked and passed.") {
			t.Fatalf("the released lane's result wrong: %+v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the result that arrived in the window never reached Main")
	}
	// The lane's own completion must not send it a second time.
	select {
	case msg := <-lanes.streamQueue:
		t.Fatalf("the result reached Main twice: %+v", msg)
	case <-time.After(200 * time.Millisecond):
	}
}

// Stopping one lane on purpose tells Main, and its turn goes on: only a real
// Coder failure stops the turn.
func TestLaneStopOneLaneKeepsMainTurn(t *testing.T) {
	lanes := laneTestModel(t)
	lanes.busy = true
	stopped := make(chan struct{}, 1)
	lanes.cancelTurn = func() {
		select {
		case stopped <- struct{}{}:
		default:
		}
	}
	lanes.streamQueue = make(chan tea.Msg, 8)
	lanes.steer = make(chan string, 4)
	gate := make(chan struct{})
	l := lanes.startLane(context.Background(), "Coder", "1", func(ctx context.Context) (agent.ToolResult, error) {
		<-ctx.Done()
		return agent.ToolResult{}, ctx.Err()
	})
	l.stop()
	select {
	case msg := <-lanes.streamQueue:
		next, _ := lanes.Update(msg)
		lanes = next.(*model)
	case <-time.After(2 * time.Second):
		t.Fatal("the stopped lane never reached the main loop")
	}
	select {
	case <-stopped:
		t.Fatal("stopping a lane on purpose ended Main's turn")
	default:
	}
	if !lanes.busy {
		t.Fatal("Main's turn ended when a lane was stopped")
	}
	if len(lanes.steer) == 0 && len(lanes.shellNotes) == 0 {
		t.Fatal("Main was not told the lane stopped")
	}
	for _, block := range lanes.blocks {
		if strings.Contains(block.body, laneNews) {
			t.Fatalf("the owner's chat shows Main's note: %q", block.body)
		}
	}
	close(gate)
	// A real failure still stops the turn, with its reason.
	real := laneTestModel(t)
	real.busy = true
	failed := make(chan struct{}, 1)
	real.cancelTurn = func() {
		select {
		case failed <- struct{}{}:
		default:
		}
	}
	real.streamQueue = make(chan tea.Msg, 8)
	real.steer = make(chan string, 4)
	real.startLane(context.Background(), "Coder", "1", func(context.Context) (agent.ToolResult, error) {
		return agent.ToolResult{}, errors.New("Coder coder: provider returned HTTP 401")
	})
	select {
	case msg := <-real.streamQueue:
		next, _ := real.Update(msg)
		real = next.(*model)
	case <-time.After(2 * time.Second):
		t.Fatal("the failed lane never reached the main loop")
	}
	select {
	case <-failed:
	default:
		t.Fatal("a real Coder failure did not stop the turn")
	}
	if !real.turnStopped {
		t.Fatal("the turn did not record that it stopped")
	}
}

// Two Coders build two tasks beside each other in one lane: both run, each
// check runs in plan order after they report, and a second handoff is refused
// while the Coder lane is active. Tasks that share files are still refused.
func TestLaneSeveralCoders(t *testing.T) {
	blueprint := laneTwoTaskBlueprint()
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
	m.streamQueue = make(chan tea.Msg, 64)
	steer := make(chan string, 16)
	m.steer = steer
	var coderRuns atomic.Int32
	var checks atomic.Int32
	// Each Coder writes its own file, then reports READY.
	coderProvider := func(request provider.Request) (provider.Stream, error) {
		coderRuns.Add(1)
		var text strings.Builder
		for _, message := range request.Messages {
			text.WriteString(message.Content)
		}
		said := text.String()
		mine, content := "a.txt", "corrected\n"
		if strings.Contains(said, "Write done in b.txt.") {
			mine, content = "b.txt", "done\n"
		}
		if strings.Contains(said, "Wrote "+mine) {
			return &scriptStream{events: []provider.Event{{TextDelta: "READY: " + mine + " is written."}, {FinishReason: "stop"}}}, nil
		}
		return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "w-" + mine, Name: "write_file", Arguments: json.RawMessage(`{"path":"` + mine + `","content":"` + strings.ReplaceAll(content, "\n", `\n`) + `"}`)}}}}}, nil
	}
	var mainStep int
	work := agent.Agent{Model: "main", Tools: projectTools, Steer: steer, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		if request.Model == "coder" {
			return coderProvider(request)
		}
		mainStep++
		var text strings.Builder
		for _, message := range request.Messages {
			text.WriteString(message.Content)
		}
		said := text.String()
		if mainStep == 1 {
			return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "b", Name: "delegate_tasks", Arguments: json.RawMessage(`{"handoffs":[{"task_id":"1","instructions":"Write corrected in a.txt."},{"task_id":"2","instructions":"Write done in b.txt."}]}`)}}}}}, nil
		}
		if mainStep == 2 {
			// The batch came back: both tasks built and checked. Hand one over
			// again: the lane is over, so this one is allowed.
			return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "d", Name: "delegate_task", Arguments: json.RawMessage(`{"task_id":"1","instructions":"Already done."}`)}}}}}, nil
		}
		if !strings.Contains(said, "Task 1:") || !strings.Contains(said, "Task 2:") {
			t.Errorf("Main did not hear both tasks: %s", said)
		}
		return &scriptStream{events: []provider.Event{{TextDelta: "Both tasks are built."}}}, nil
	})}
	work.OnToolCall = func(call provider.ToolCall) {
		if call.Name == "run_command" {
			checks.Add(1)
		}
	}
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
		t.Fatalf("the batch failed: %v", err)
	}
	if coderRuns.Load() < 2 {
		t.Fatalf("the Coders ran %d times, want at least 2", coderRuns.Load())
	}
	if checks.Load() != 2 {
		t.Fatalf("the checks ran %d times, want 2 in plan order", checks.Load())
	}
	board, err := m.evaluateSpec(context.Background(), m.readSpec())
	if err != nil || board.Built != 2 {
		t.Fatalf("both tasks should be built by their own checks: %d built, %v", board.Built, err)
	}
	if mainStep < 3 {
		t.Fatalf("Main only got %d steps", mainStep)
	}
	// Tasks that share files are still refused.
	shared := laneSharedBlueprint()
	m2, _ := workerModel(t, shared)
	m2.project.ApproveCommand = approveAll
	m2.coderModel = "coder"
	tools2, err := agent.NewToolRegistry(m2.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m2.reviewTools, _ = agent.NewToolRegistry(tools2.Lookup("read_file"))
	m2.streamQueue = make(chan tea.Msg, 64)
	m2.steer = make(chan string, 16)
	asked := false
	work2 := agent.Agent{Model: "main", Tools: tools2, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		if request.Model == "coder" {
			return &scriptStream{events: []provider.Event{{TextDelta: "READY: done."}, {FinishReason: "stop"}}}, nil
		}
		asked = true
		return &scriptStream{events: []provider.Event{{TextDelta: "They cannot be built at once."}}}, nil
	})}
	job2, err := m2.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	_, lock2, err := m2.prepareProjectFlow(&work2, job2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock2.Close()
	if _, err := m2.runOrchestra(context.Background(), &work2, nil, "Build both at once.", nil); err != nil {
		t.Fatalf("the shared-file batch failed: %v", err)
	}
	if !asked {
		t.Fatal("Main was never asked about the shared-file batch")
	}
}

// mark is the start of a blueprint task line.
var mark = "- [ ] " + "**"

// laneTwoTaskBlueprint is two tasks that can be built beside each other.
func laneTwoTaskBlueprint() string {
	return laneBlueprint + "\n" + mark + "2** Fix b\n  touches: b.txt\n  check: " + byShell("grep -qx done b.txt", "if (-not (Select-String -Quiet '^done$' b.txt)) { exit 1 }") + "\n"
}

// laneSharedBlueprint is two tasks that change the same file.
func laneSharedBlueprint() string {
	return laneBlueprint + "\n" + mark + "2** Two\n  touches: a.txt\n  check: " + holdsCorrected + "\n"
}

// The advisors work in a lane: Main can receive the owner's words while they
// read, and still gets their answer once.
func TestLaneAdvisor(t *testing.T) {
	m, _ := workerModel(t, laneBlueprint)
	m.project.ApproveCommand = approveAll
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, err = agent.NewToolRegistry(projectTools.Lookup("read_file"))
	if err != nil {
		t.Fatal(err)
	}
	m.judgeModels = []string{"advisor"}
	m.modelCatalog = []openai.Model{{ID: "advisor"}}
	m.streamQueue = make(chan tea.Msg, 64)
	steer := make(chan string, 16)
	m.steer = steer
	var advisorRuns atomic.Int32
	var ownerOnce atomic.Bool
	work := agent.Agent{Model: "main", Tools: projectTools, Steer: steer, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		if request.Model == "advisor" {
			advisorRuns.Add(1)
			if !ownerOnce.CompareAndSwap(false, true) {
				steer <- "also check the closing report wording"
			}
			return &scriptStream{events: []provider.Event{{TextDelta: "Use the exact word corrected."}, {FinishReason: "stop"}}}, nil
		}
		var text strings.Builder
		for _, message := range request.Messages {
			text.WriteString(message.Content)
		}
		said := text.String()
		if !strings.Contains(said, "consult_specialist") {
			return &scriptStream{events: []provider.Event{{TextDelta: "Done."}}}, nil
		}
		return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "c", Name: "consult_specialist", Arguments: json.RawMessage(`{"role":"advisors","question":"What should the content be?"}`)}}}}}, nil
	})}
	job, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	_, lock, err := m.prepareProjectFlow(&work, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := m.runOrchestra(context.Background(), &work, nil, "Finish the task.", nil); err != nil {
		t.Fatalf("the turn failed: %v", err)
	}
	if advisorRuns.Load() == 0 {
		t.Fatal("the advisor never ran")
	}
	// The owner's words were read by the waiting lane: they are off the
	// waiting list and the turn does not send them again.
	if n := len(m.waiting); n != 0 {
		t.Fatalf("the owner's words are still waiting: %v", m.waiting)
	}
}

// While Mr. Code's own check runs, a model's file-changing tool is refused;
// the check's own proof-marked command is exempt, the owner's own command is
// never refused, and an owner command that changes files makes the check not
// count.
func TestLaneCheck(t *testing.T) {
	m, _ := workerModel(t, laneBlueprint)
	m.project.ApproveCommand = approveAll
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(projectTools.Lookup("read_file"))
	m.coderModel = "coder"
	m.streamQueue = make(chan tea.Msg, 64)
	m.steer = make(chan string, 16)
	// A model's write_file is refused while a check runs.
	atomic.AddInt32(&m.ownChecks, 1)
	defer func() { atomic.AddInt32(&m.ownChecks, -1) }()
	err = checkGate(laneCtx(), m, provider.ToolCall{Name: "write_file", Arguments: json.RawMessage(`{"path":"a.txt","content":"x"}`)})
	if err == nil || !strings.Contains(err.Error(), "A check is running") {
		t.Fatalf("a model's write_file was not refused during a check: %v", err)
	}
	err = checkGate(laneCtx(), m, provider.ToolCall{Name: "run_command", Arguments: json.RawMessage(`{"command":"echo hi"}`)})
	if err == nil {
		t.Fatal("a model's run_command was not refused during a check")
	}
	// The check's own proof-marked command is exempt.
	err = checkGate(tools.ProofCommand(laneCtx()), m, provider.ToolCall{Name: "run_command", Arguments: json.RawMessage(`{"command":"` + holdsCorrected + `"}`)})
	if err != nil {
		t.Fatalf("the check's own command was refused: %v", err)
	}
	err = checkGate(tools.PlanCheck(laneCtx()), m, provider.ToolCall{Name: "run_command", Arguments: json.RawMessage(`{"command":"` + holdsCorrected + `"}`)})
	if err != nil {
		t.Fatalf("the plan check's own command was refused: %v", err)
	}
	// The owner's own command is never refused.
	err = checkGate(tools.OwnerCommand(laneCtx()), m, provider.ToolCall{Name: "run_command", Arguments: json.RawMessage(`{"command":"echo hi"}`)})
	if err != nil {
		t.Fatalf("the owner's own command was refused: %v", err)
	}
	// A read is never refused, whatever the check.
	if err := checkGate(laneCtx(), m, provider.ToolCall{Name: "read_file", Arguments: json.RawMessage(`{"path":"a.txt"}`)}); err != nil {
		t.Fatalf("a read was refused during a check: %v", err)
	}
	// The real path: the orchestra's check runs its own command with the proof
	// mark, and the task is proven.
	var checks atomic.Int32
	work := agent.Agent{Model: "main", Tools: projectTools, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		if request.Model == "coder" {
			return &scriptStream{events: []provider.Event{
				{ToolCalls: []provider.ToolCall{{ID: "w", Name: "write_file", Arguments: json.RawMessage(`{"path":"a.txt","content":"corrected\n"}`)}}},
				{TextDelta: "READY: written."},
				{FinishReason: "stop"},
			}}, nil
		}
		checks.Add(1)
		return &scriptStream{events: []provider.Event{{TextDelta: "Task 1 is done."}}}, nil
	})}
	job, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	_, lock, err := m.prepareProjectFlow(&work, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := m.runOrchestra(context.Background(), &work, nil, "Finish the task.", nil); err != nil {
		t.Fatalf("the turn failed: %v", err)
	}
	if checks.Load() == 0 {
		t.Fatal("Main was never asked")
	}
	if atomic.LoadInt32(&m.ownChecks) != 1 {
		t.Fatalf("ownChecks left at %d, want the one this test holds", m.ownChecks)
	}
}

// Main's long command runs as a lane: the owner's words reach Main while it
// runs, the result returns once, and pause and stop work on it.
func TestLaneLongCommand(t *testing.T) {
	m, _ := workerModel(t, laneBlueprint)
	m.project.ApproveCommand = approveAll
	projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(projectTools.Lookup("read_file"))
	m.coderModel = "coder"
	m.streamQueue = make(chan tea.Msg, 64)
	steer := make(chan string, 16)
	m.steer = steer
	// The command Main runs: its own time limit, network and a folder outside
	// the project, none of which may be lost on the way to the real tool.
	commandArgs := `{"command":"sleep 3","timeout_seconds":30,"network":true,"folders":["` + filepath.ToSlash(laneOtherFolder(t)) + `"],"reason":"waiting for the build"}`
	var words atomic.Bool
	var callArgs atomic.Value
	var mainStep int
	// Capture the arguments the real run_command received, at the tool
	// boundary: the wrapper the orchestra installs calls the project's tool,
	// which is this one, so its arguments are watched here.
	real := projectTools.Lookup("run_command")
	watchRun := func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		callArgs.Store(string(raw))
		var a struct {
			Command string
		}
		_ = json.Unmarshal(raw, &a)
		if strings.TrimSpace(a.Command) == "sleep 3" {
			// The owner's words arrive while the command runs.
			steer <- laneOwnerWords
			words.Store(true)
		}
		return real.Call(ctx, raw)
	}
	watched := agent.ToolFunc{ToolSpec: real.Spec(), Run: watchRun}
	rest := []agent.Tool{}
	for _, spec := range projectTools.Specs() {
		if spec.Name == "run_command" {
			continue
		}
		rest = append(rest, projectTools.Lookup(spec.Name))
	}
	registryTools := append([]agent.Tool{watched}, rest...)
	projectTools, err = agent.NewToolRegistry(registryTools...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(projectTools.Lookup("read_file"))
	var mainSteps int
	work := agent.Agent{Model: "main", Tools: projectTools, Steer: steer, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		if request.Model == "coder" {
			return &scriptStream{events: []provider.Event{{TextDelta: "READY: nothing to do."}, {FinishReason: "stop"}}}, nil
		}
		mainStep++
		mainSteps = mainStep
		var text strings.Builder
		for _, message := range request.Messages {
			text.WriteString(message.Content)
		}
		said := text.String()
		if mainStep == 1 {
			return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "r", Name: "run_command", Arguments: json.RawMessage(commandArgs)}}}}}, nil
		}
		if mainStep == 2 && strings.Contains(said, "is still running") {
			// The command is a lane and the owner's words came in while it
			// ran: Main answers them and waits for the command.
			return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "w", Name: "wait_lane", Arguments: json.RawMessage(`{"lane":"` + laneIDOf(said) + `"}`)}}}}}, nil
		}
		if mainStep >= 3 {
			// The command came back. The owner's words were read while it
			// ran: Main's next request carries them, and the lane is over.
			if !words.Load() {
				t.Errorf("the owner's words never reached Main while the command ran")
			}
			if !strings.Contains(said, laneOwnerWords) {
				t.Errorf("the owner's words did not reach Main after the command: %s", said)
			}
			return &scriptStream{events: []provider.Event{{TextDelta: "The command finished."}}}, nil
		}
		if strings.Contains(said, "sleep 3") {
			return &scriptStream{events: []provider.Event{{TextDelta: "The command finished."}}}, nil
		}
		t.Errorf("Main did not hear the command's result: %s", said)
		return &scriptStream{events: []provider.Event{{TextDelta: "The command finished."}}}, nil
	})}
	job, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	_, lock, err := m.prepareProjectFlow(&work, job, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := m.runOrchestra(context.Background(), &work, nil, "Run a long command.", nil); err != nil {
		t.Fatalf("the turn failed: %v", err)
	}
	// The command ran to its end and its result came back; no lane is left.
	if mainSteps < 3 {
		t.Fatalf("Main only got %d steps after the command", mainSteps)
	}
	if len(m.lanesActive()) != 0 {
		t.Fatalf("the command lane stayed active: %d", len(m.lanesActive()))
	}
	// No setting was lost: the real tool saw the whole request.
	got, _ := callArgs.Load().(string)
	for _, want := range []string{"sleep 3", `"timeout_seconds":30`, `"network":true`, `"folders"`, `"reason":"waiting for the build"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("the command's arguments lost %s: %s", want, got)
		}
	}
}

// laneOtherFolder is a folder outside the project for a command's folders.
func laneOtherFolder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	return dir
}

// Stopping a lane leaves nothing running: the command's process is gone and
// no live shell remains, within a bounded wait.
func TestLaneStopLeavesNothingRunning(t *testing.T) {
	m, root := workerModel(t, laneBlueprint)
	m.project.ApproveCommand = approveAll
	m.project.AutoBackground = 0
	m.streamQueue = make(chan tea.Msg, 8)
	m.steer = make(chan string, 4)
	started := make(chan struct{})
	var once sync.Once
	l := m.startLane(context.Background(), "Command", "", func(ctx context.Context) (agent.ToolResult, error) {
		// A real command that would run for a minute. It goes to the
		// background after a moment, so the lane can be stopped while it
		// still runs; the lane's stop cancels it.
		once.Do(func() { close(started) })
		return m.project.RunCommand(tools.Background(ctx), "sleep 60", 0)
	})
	<-started
	// The command is running in the project's shell list.
	waitFor(t, func() bool {
		for _, shell := range m.project.Shells() {
			if shell.Running && strings.Contains(shell.Command, "sleep 60") {
				return true
			}
		}
		return false
	})
	l.stop()
	waitFor(t, func() bool { return len(m.lanesActive()) == 0 })
	// The lane's stop cancels its command; the shell is stopped too, so no
	// live shell remains.
	m.project.CloseShells()
	waitFor(t, func() bool {
		for _, shell := range m.project.Shells() {
			if shell.Running && strings.Contains(shell.Command, "sleep 60") {
				return false
			}
		}
		return true
	})
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("the project folder is gone: %v", err)
	}
}

// Pause holds a lane between its steps; resume lets it go on and finish. The
// Coder path is the real delegate_task through the scripted provider.
func TestLanePauseResume(t *testing.T) {
	m, work, lock, _, coderRuns, _, _ := laneTestSetup(t, "")
	defer lock.Close()
	if err := runLaneTurn(t, m, work, lock); err != nil {
		t.Fatalf("turn failed: %v", err)
	}
	if coderRuns.Load() == 0 {
		t.Fatal("the Coder never ran")
	}
	// Pause and resume a lane directly: it holds between steps and goes on.
	lanes := laneTestModel(t)
	lanes.streamQueue = make(chan tea.Msg, 8)
	steps := make(chan int, 8)
	gate := make(chan *bgLane, 1)
	lane := lanes.startLane(context.Background(), "Coder", "1", func(ctx context.Context) (agent.ToolResult, error) {
		l := <-gate
		for i := 0; i < 3; i++ {
			if l.held(ctx) || ctx.Err() != nil {
				return agent.ToolResult{}, ctx.Err()
			}
			steps <- i
			time.Sleep(20 * time.Millisecond)
		}
		return agent.ToolResult{Content: "done"}, nil
	})
	gate <- lane
	waitFor(t, func() bool { return len(steps) > 0 })
	lane.pause()
	time.Sleep(60 * time.Millisecond)
	at := len(steps)
	time.Sleep(80 * time.Millisecond)
	if len(steps) != at {
		t.Fatalf("pause did not hold the lane: %d -> %d", at, len(steps))
	}
	lane.resume()
	waitFor(t, func() bool { return len(steps) > at })
	waitFor(t, func() bool { return len(lanes.lanesActive()) == 0 })
	if result, err := lane.finish(); err != nil || result.Content != "done" {
		t.Fatalf("the lane did not finish cleanly: %q %v", result.Content, err)
	}
}

// laneIDOf pulls the lane id out of Main's answer text.
func laneIDOf(said string) string {
	const marker = "call wait_lane with \""
	at := strings.Index(said, marker)
	if at < 0 {
		return ""
	}
	rest := said[at+len(marker):]
	if end := strings.Index(rest, "\""); end > 0 {
		return rest[:end]
	}
	return ""
}

// pumpScreen runs the screen's side of a turn: it takes what the turn and the
// background work send, as the open window does.
func pumpScreen(t *testing.T, m *model) (notes func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	quit, over := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(over)
		for {
			select {
			case msg := <-m.streamQueue:
				if done, ok := msg.(laneDoneMsg); ok {
					mu.Lock()
					seen = append(seen, done.result.Content)
					mu.Unlock()
					m.Update(done)
				}
			case <-quit:
				return
			}
		}
	}()
	t.Cleanup(func() { close(quit); <-over })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

func requestText(request provider.Request) string {
	var text strings.Builder
	for _, message := range request.Messages {
		text.WriteString(message.Content + "\n")
	}
	return text.String()
}

// Main answers the owner in words while a Coder still builds: the turn stays
// open, no check runs on half-done files, and the Coder's result continues it.
func TestTurnStaysOpenWhileWorkRuns(t *testing.T) {
	for _, together := range []bool{false, true} {
		blueprint, call := laneBlueprint, provider.ToolCall{ID: "a", Name: "delegate_task", Arguments: json.RawMessage(`{"task_id":"1","model_id":"","instructions":"Write corrected in a.txt."}`)}
		if together {
			blueprint, call = laneTwoTaskBlueprint(), provider.ToolCall{ID: "a", Name: "delegate_tasks", Arguments: json.RawMessage(`{"handoffs":[{"task_id":"1","instructions":"Write corrected in a.txt."},{"task_id":"2","instructions":"Write done in b.txt."}]}`)}
		}
		m, _ := workerModel(t, blueprint)
		m.project.ApproveCommand = approveAll
		m.coderModel, m.busy = "coder", true
		projectTools, err := agent.NewToolRegistry(m.project.Tools()...)
		if err != nil {
			t.Fatal(err)
		}
		m.reviewTools, _ = agent.NewToolRegistry(projectTools.Lookup("read_file"))
		m.streamQueue, m.steer = make(chan tea.Msg, 64), make(chan string, 16)
		steer := m.steer
		notes := pumpScreen(t, m)
		build, answered := make(chan struct{}), make(chan struct{})
		var once, answer sync.Once
		var checks, mainAsked atomic.Int32
		var last atomic.Value
		work := agent.Agent{Model: "main", Tools: projectTools, Steer: steer, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
			said := requestText(request)
			if request.Model == "coder" {
				once.Do(func() { steer <- laneOwnerWords })
				<-build
				file, content := "a.txt", `corrected\n`
				if strings.Contains(said, "Write done in b.txt.") {
					file, content = "b.txt", `done\n`
				}
				if strings.Contains(said, "Wrote "+file) {
					return &scriptStream{events: []provider.Event{{TextDelta: "READY: " + file + " is written."}, {FinishReason: "stop"}}}, nil
				}
				return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "w-" + file, Name: "write_file", Arguments: json.RawMessage(`{"path":"` + file + `","content":"` + content + `"}`)}}}}}, nil
			}
			last.Store(said)
			if mainAsked.Add(1) == 1 {
				return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{call}}}}, nil
			}
			answer.Do(func() { close(answered) })
			return &scriptStream{events: []provider.Event{{TextDelta: "I heard you; the work goes on."}}}, nil
		})}
		var spoken strings.Builder
		var speaking sync.Mutex
		work.OnText = func(text string) {
			speaking.Lock()
			defer speaking.Unlock()
			spoken.WriteString(text)
		}
		work.OnToolCall = func(call provider.ToolCall) {
			if call.Name == "run_command" {
				checks.Add(1)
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
		ended := make(chan error, 1)
		go func() {
			_, err := m.runOrchestra(context.Background(), &work, nil, "Finish the task.", nil)
			ended <- err
		}()
		<-answered
		select {
		case err := <-ended:
			t.Fatalf("together=%v: the turn ended while the Coder works: %v", together, err)
		case <-time.After(300 * time.Millisecond):
		}
		if asked, ran := mainAsked.Load(), checks.Load(); asked != 2 || ran != 0 {
			t.Fatalf("together=%v: while the Coder works Main was asked %d times, want 2, and %d checks ran", together, asked, ran)
		}
		if _, ran, _ := m.lastCheck(m.readSpec().ID, "1"); ran {
			t.Fatalf("together=%v: a check looked at files the Coder is still changing", together)
		}
		close(build)
		select {
		case err = <-ended:
		case <-time.After(60 * time.Second):
			m.stopLanes()
			t.Fatalf("together=%v: the turn never went on", together)
		}
		lock.Close()
		if err != nil {
			t.Fatalf("together=%v: %v", together, err)
		}
		speaking.Lock()
		if text := spoken.String(); strings.Contains(text, "is written.") {
			t.Fatalf("together=%v: the Coder's words ran into Main's: %q", together, text)
		}
		speaking.Unlock()
		if got := notes(); len(got) != 1 || !strings.Contains(got[0], "READY: a.txt is written.") {
			t.Fatalf("together=%v: the Coder's result came %d times: %q", together, len(got), got)
		}
		said, _ := last.Load().(string)
		if strings.Count(said, "Background work finished") != 1 || strings.Contains(said, "not proven yet") {
			t.Fatalf("together=%v: Main's last request:\n%s", together, said)
		}
		board, err := m.evaluateSpec(context.Background(), m.readSpec())
		if err != nil || board.Built != len(m.readSpec().Tasks) {
			t.Fatalf("together=%v: %d built, %v", together, board.Built, err)
		}
	}
}

// A run nobody watches has no screen to read its results: Main gets each one
// itself, however long the work takes, and stopping the run stops the work.
func TestHeadlessWaitsForLane(t *testing.T) {
	for _, stop := range []bool{false, true} {
		m, _ := workerModel(t, laneBlueprint)
		m.headless = true
		m.streamQueue = make(chan tea.Msg) // nobody reads it
		gate, answered := make(chan struct{}), make(chan struct{})
		var asked atomic.Int32
		var last atomic.Value
		var l *bgLane
		work := agent.Agent{Model: "main", Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
			last.Store(requestText(request))
			if asked.Add(1) == 1 {
				l = m.startLane(context.Background(), "Command", "", func(ctx context.Context) (agent.ToolResult, error) {
					select {
					case <-gate:
						return agent.ToolResult{Content: "the build is ready"}, nil
					case <-ctx.Done():
						return agent.ToolResult{}, ctx.Err()
					}
				})
				close(answered)
			}
			return &scriptStream{events: []provider.Event{{TextDelta: "It runs."}}}, nil
		})}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ended := make(chan error, 1)
		go func() {
			_, err := m.runOrchestra(ctx, &work, nil, "Build it.", nil)
			ended <- err
		}()
		<-answered
		select {
		case <-ended:
			t.Fatal("the run ended before its work")
		case <-time.After(300 * time.Millisecond):
		}
		if stop {
			cancel()
		} else {
			close(gate)
		}
		var err error
		select {
		case err = <-ended:
		case <-time.After(10 * time.Second):
			t.Fatalf("stop=%v: the run never ended", stop)
		}
		if len(m.lanesActive()) != 0 {
			t.Fatalf("stop=%v: work was left running", stop)
		}
		said, _ := last.Load().(string)
		if stop {
			if !errors.Is(err, context.Canceled) || !l.stoppedOnPurpose() {
				t.Fatalf("the stopped run said %v", err)
			}
		} else if err != nil || asked.Load() != 2 || strings.Count(said, "the build is ready") != 1 {
			t.Fatalf("Main was asked %d times, %v:\n%s", asked.Load(), err, said)
		}
	}
}

// A result from the background never tells Main to leave the open plan; a
// study approved over that plan still does.
func TestGoOnKeepsOpenPlan(t *testing.T) {
	for _, fromWork := range []bool{true, false} {
		m, _ := workerModel(t, laneBlueprint)
		var said atomic.Value
		client, err := openai.New(openai.Config{BaseURL: "http://127.0.0.1:1/v1", APIKey: "x"})
		if err != nil {
			t.Fatal(err)
		}
		m.client, m.modelName, m.busy = client, "main", false
		m.streamQueue = make(chan tea.Msg, 64)
		m.agent = &agent.Agent{Model: "main", Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
			said.Store(requestText(request))
			return &scriptStream{events: []provider.Event{{TextDelta: "Understood."}}}, nil
		})}
		m.agent.Tools, _ = agent.NewToolRegistry()
		var cmd tea.Cmd
		if fromWork {
			_, cmd = m.Update(laneDoneMsg{id: "x", label: "Command", result: agent.ToolResult{Content: "the build is ready"}})
		} else {
			cmd = m.goOn("The owner approved the study.")
		}
		if cmd == nil {
			t.Fatalf("fromWork=%v: Main was not continued", fromWork)
		}
		read := screenRuns(cmd)
		for ended := false; !ended; {
			var msg tea.Msg
			select {
			case msg = <-read:
			case msg = <-m.streamQueue:
			case <-time.After(20 * time.Second):
				t.Fatalf("fromWork=%v: the turn never ended", fromWork)
			}
			if done, ok := msg.(turnDoneMsg); ok {
				if ended = true; done.err != nil {
					t.Fatalf("fromWork=%v: %v", fromWork, done.err)
				}
			}
		}
		text, _ := said.Load().(string)
		if text == "" || strings.Contains(text, "Leave its work until the owner approves") == fromWork {
			t.Fatalf("fromWork=%v: Main was told:\n%s", fromWork, text)
		}
	}
}

// typeKeys presses what the owner types on an open card, one key at a time.
func typeKeys(m *model, text string) {
	for _, r := range text {
		key := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
		if r == ' ' {
			key.Type = tea.KeySpace
		}
		m.Update(key)
	}
}

// openCard shows a permission card the owner has had time to see.
func openCard(m *model, card approvalMsg) chan bool {
	card.answer = make(chan bool, 1)
	m.Update(card)
	m.pending.opened = time.Now().Add(-time.Second)
	return card.answer
}

// TestLaneCardWordsTouchOnce: a card takes the answer and the owner's words
// together, and Main gets those words once.
func TestLaneCardWordsTouchOnce(t *testing.T) {
	enter, esc := tea.KeyMsg{Type: tea.KeyEnter}, tea.KeyMsg{Type: tea.KeyEsc}
	step := approvalMsg{prompt: "run command\nCommand: go test ./...", tool: "run command", rule: "go test commands", rules: []string{"go test"}}
	busy := func() *model {
		m := laneTestModel(t)
		m.width, m.height = 100, 40
		m.busy, m.steer, m.approvalQueue = true, make(chan string, 4), make(chan approvalMsg, 1)
		m.input.SetValue("half a message")
		return m
	}
	passed := func(m *model, want ...string) {
		t.Helper()
		var got []string
		for len(m.steer) > 0 {
			got = append(got, <-m.steer)
		}
		if strings.Join(got, "|") != strings.Join(want, "|") || len(m.waiting) != len(want) || len(m.queued) != 0 {
			t.Fatalf("Main got %q (waiting %q, queued %q), want %q", got, m.waiting, m.queued, want)
		}
	}

	// Words that begin with a card's own keys are still words.
	for _, c := range []struct {
		moves int
		want  bool
	}{{0, true}, {1, true}, {3, false}} {
		m := busy()
		answer := openCard(m, step)
		typeKeys(m, " yes and use 2 colours")
		if view := ansi.Strip(m.approvalView(100)); !strings.Contains(view, "yes and use 2 colours") {
			t.Fatalf("the card does not show the words:\n%s", view)
		}
		for range c.moves {
			m.Update(tea.KeyMsg{Type: tea.KeyDown})
		}
		if len(answer) != 0 || m.pending == nil {
			t.Fatal("the card was answered while the owner was still writing")
		}
		m.Update(enter)
		if got := <-answer; got != c.want || m.pending != nil {
			t.Fatalf("after %d moves the answer is %v, want %v", c.moves, got, c.want)
		}
		passed(m, "yes and use 2 colours")
		if m.input.Value() != "half a message" {
			t.Fatalf("the owner's half-written message became %q", m.input.Value())
		}
	}

	// With nothing written, the card's own keys answer it as before.
	for key, want := range map[string]bool{"y": true, "n": false, "1": true} {
		m := busy()
		answer := openCard(m, step)
		m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
		m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
		typeKeys(m, key)
		if got := <-answer; got != want {
			t.Fatalf("%s answered %v", key, got)
		}
		passed(m)
	}

	// Esc stops, and what was written is not lost.
	m := busy()
	answer := openCard(m, step)
	typeKeys(m, " wait")
	m.Update(esc)
	if <-answer {
		t.Fatal("Esc approved the step")
	}
	passed(m)
	if m.input.Value() != "half a message\nwait" {
		t.Fatalf("the box holds %q", m.input.Value())
	}

	// A key card takes the key and nothing else.
	m = busy()
	reply := make(chan string, 1)
	m.Update(approvalMsg{prompt: "It signs in.", secret: "API_KEY", reply: reply})
	m.pending.opened = time.Now().Add(-time.Second)
	typeKeys(m, " k-1")
	m.Update(enter)
	if got := <-reply; strings.TrimSpace(got) != "k-1" {
		t.Fatalf("the key given is %q", got)
	}
	passed(m)

	// The plan card: started with words, talked about with words, and Esc.
	plan := func() *model {
		m := laneTestModel(t)
		m.width, m.height, m.launch = 100, 40, false
		withModel(t, m)
		draftFor(t, m, sampleDraft)
		card, err := m.buildSpecCard()
		if err != nil {
			t.Fatal(err)
		}
		m.specCard, m.draftReady, m.specReview = &card, true, true
		m.specSelfOpened = time.Now().Add(-time.Second)
		typeKeys(m, " yes, days in blue")
		if !m.planReviewOpen() || !strings.Contains(ansi.Strip(strings.Join(m.specCardView(*m.specCard, 100), "\n")), "yes, days in blue") {
			t.Fatal("the plan card closed, or does not show the words")
		}
		return m
	}
	m = plan()
	m.Update(enter)
	if m.specCard != nil || !m.working {
		t.Fatal("the plan did not start")
	}
	passed(m, "yes, days in blue")

	m = plan()
	for i, choice := range m.planChoices() {
		if choice == "talk" {
			m.specChoice = i
		}
	}
	m.Update(enter)
	if m.working || m.specCard == nil || m.planReviewOpen() || !m.busy {
		t.Fatalf("working %v, open %v, busy %v", m.working, m.planReviewOpen(), m.busy)
	}
	sent := 0
	for _, b := range m.blocks {
		sent += strings.Count(b.body, "yes, days in blue")
	}
	if sent != 1 || m.input.Value() != "" {
		t.Fatalf("the words were sent %d times, box %q", sent, m.input.Value())
	}

	m = plan()
	m.Update(esc)
	if m.specCard == nil || m.busy || m.input.Value() != "yes, days in blue" {
		t.Fatalf("after Esc: busy %v, box %q", m.busy, m.input.Value())
	}
}

// TestRemoteCardWords: the phone's answer carries the owner's words the same
// way, and never with a key.
func TestRemoteCardWords(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	h.m.busy, h.m.steer = true, make(chan string, 4)
	for i, value := range []string{"allow", "session", "decline"} {
		answer := openCard(h.m, approvalMsg{prompt: "run command\nCommand: go test ./...", tool: "run command", rules: []string{"go test"}})
		ask := h.nod.waitSent("ask", i+1)[i]
		if ask["field"] == nil {
			t.Fatalf("the phone's card has no place for words: %v", ask)
		}
		h.m.remoteApplyAnswer(remoteAnswerMsg{id: ask["id"].(string), value: value, text: "and use blue"})
		if got := <-answer; got != (value != "decline") {
			t.Fatalf("%s answered %v", value, got)
		}
		if len(h.m.steer) != 1 || <-h.m.steer != "and use blue" {
			t.Fatalf("%s: Main did not get the words once", value)
		}
	}

	h = connectRemote(t, linkFor(t, testLinkReply))
	h.m.busy, h.m.steer = true, make(chan string, 4)
	key := make(chan string, 1)
	h.m.Update(approvalMsg{prompt: "Connects your shop.", reply: key, secret: "SHOP_API_KEY"})
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: h.nod.waitSent("ask", 1)[0]["id"].(string), value: "made-up", text: "and use blue"})
	if <-key != "made-up" || len(h.m.steer) != 0 {
		t.Fatal("words went along with a key")
	}

	h = connectRemote(t, linkFor(t, testLinkReply))
	withModel(t, h.m)
	draftFor(t, h.m, sampleDraft)
	card, err := h.m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	h.m.specCard, h.m.draftReady, h.m.specReview = &card, true, true
	h.m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	ask := h.nod.waitSent("ask", 1)[0]
	if ask["kind"] != "plan" || ask["field"] == nil {
		t.Fatalf("the phone's plan card has no place for words: %v", ask["field"])
	}
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: ask["id"].(string), value: "pick:0", text: "and use blue"})
	if !h.m.blueprintLocked || len(h.m.steer) != 1 || <-h.m.steer != "and use blue" {
		t.Fatal("the plan did not start with the owner's words")
	}
}

// Main can wait for, pause, resume and stop background work at any time: they
// change no file, so a proven plan does not refuse them.
func TestLaneControlsWorkOnAProvenPlan(t *testing.T) {
	m, work, lock, _, _, _, _ := laneTestSetup(t, "")
	if err := runLaneTurn(t, m, work, lock); err != nil {
		t.Fatal(err)
	}
	if board, err := m.evaluateSpec(context.Background(), m.readSpec()); err != nil || board.Built != 1 {
		t.Fatalf("the plan should be built: %d, %v", board.Built, err)
	}
	if err := work.BeforeTool(context.Background(), provider.ToolCall{Name: "write_file", Arguments: json.RawMessage(`{"path":"a.txt"}`)}); err == nil {
		t.Fatal("a file change passed on a proven plan")
	}
	for _, name := range []string{"wait_lane", "pause_lane", "resume_lane", "stop_lane"} {
		if err := work.BeforeTool(context.Background(), provider.ToolCall{Name: name, Arguments: json.RawMessage(`{"lane":"lane-1"}`)}); err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
	}
}

// stoppedOnPurpose says whether the owner stopped this lane, read under its
// lock.
func (l *bgLane) stoppedOnPurpose() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stopped
}

// startLane starts a lane no tool waits for.
func (m *model) startLane(ctx context.Context, label, task string, fn func(context.Context) (agent.ToolResult, error)) *bgLane {
	return m.openLane(ctx, label, task, false, fn)
}

// screenRuns runs a command as the screen does, a batch side by side, and gives
// every message that comes of it.
func screenRuns(cmd tea.Cmd) <-chan tea.Msg {
	out := make(chan tea.Msg, 64)
	var run func(tea.Cmd)
	run = func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		go func() {
			msg := cmd()
			if batch, ok := msg.(tea.BatchMsg); ok {
				for _, next := range batch {
					run(next)
				}
				return
			}
			out <- msg
		}()
	}
	run(cmd)
	return out
}

type markMsg struct{ n int }

// marksRead puts that many messages in the stream and counts those read.
func marksRead(m *model, cmd tea.Cmd, marks int) int {
	m.streamQueue = make(chan tea.Msg, marks)
	for n := range marks {
		m.streamQueue <- markMsg{n}
	}
	read, got := screenRuns(cmd), 0
	for {
		select {
		case msg := <-read:
			if _, ok := msg.(markMsg); ok {
				got++
			}
		case <-time.After(300 * time.Millisecond):
			return got
		}
	}
}

// Whatever ends in the background, the screen reads on: exactly one reader.
func TestTheScreenReadsOnAfterBackgroundWork(t *testing.T) {
	failed := errors.New("no answer")
	for name, c := range map[string]struct {
		busy bool
		msg  laneDoneMsg
	}{
		"told already":            {true, laneDoneMsg{told: true}},
		"failed in a turn":        {true, laneDoneMsg{err: failed}},
		"ended in a turn":         {true, laneDoneMsg{}},
		"stopped in a turn":       {true, laneDoneMsg{err: context.Canceled, stopped: true}},
		"failed with no turn":     {false, laneDoneMsg{err: failed}},
		"stopped with no turn":    {false, laneDoneMsg{err: context.Canceled, stopped: true}},
		"told, and no turn since": {false, laneDoneMsg{told: true}},
	} {
		m := laneTestModel(t)
		m.busy, m.steer = c.busy, make(chan string, 1)
		c.msg.id, c.msg.label = "lane-1", "Command"
		// The command reads the queue when it runs, not when it is made.
		_, cmd := m.Update(c.msg)
		if got := marksRead(m, cmd, 3); got != 1 {
			t.Errorf("%s: %d readers", name, got)
		}
	}
}

// A card whose asker is gone makes room for the next one at the end of a turn;
// one still waited for stays. An answered card starts no second reader.
func TestCardsAfterATurn(t *testing.T) {
	over, stop := context.WithCancel(context.Background())
	stop()
	for _, gone := range []bool{true, false} {
		m := laneTestModel(t)
		m.approvalQueue = make(chan approvalMsg, 1)
		card := &approvalMsg{ctx: context.Background(), prompt: "first", answer: make(chan bool, 1)}
		if gone {
			card.ctx = over
		}
		m.pending, m.busy = card, true
		_, cmd := m.Update(turnDoneMsg{})
		if (m.pending == nil) != gone {
			t.Fatalf("gone=%v: the card is %v", gone, m.pending)
		}
		m.approvalQueue <- approvalMsg{ctx: context.Background(), prompt: "second"}
		opened := false
		for read, waiting := screenRuns(cmd), true; waiting; {
			select {
			case msg := <-read:
				_, card := msg.(approvalMsg)
				opened = opened || card
			case <-time.After(300 * time.Millisecond):
				waiting = false
			}
		}
		if opened != gone {
			t.Errorf("gone=%v: the next card opened: %v", gone, opened)
		}
	}
	m := laneTestModel(t)
	m.approvalQueue = make(chan approvalMsg, 1)
	_, cmd := m.Update(approvalDoneMsg{approved: true})
	if got := marksRead(m, cmd, 3); got != 0 {
		t.Errorf("an answered card started %d more readers", got)
	}
}

// A lane is stopped only once it ended, and a pause with nobody there ends
// when Main has nothing left to do.
func TestStopAndPauseSayWhatIsTrue(t *testing.T) {
	m := laneTestModel(t)
	hold := make(chan struct{})
	l := m.startLane(context.Background(), "Coder", "1", func(context.Context) (agent.ToolResult, error) {
		<-hold
		return agent.ToolResult{Content: "half of it"}, context.Canceled
	})
	l.claim()
	l.stop()
	if l.ends(20 * time.Millisecond) {
		t.Fatal("it says ended while its last step runs")
	}
	if _, err := l.finish(); !errors.Is(err, context.Canceled) {
		t.Fatalf("a lane not ended gave %v", err)
	}
	close(hold)
	if !l.ends(5 * time.Second) {
		t.Fatal("it never ended")
	}
	if result, _ := l.finish(); result.Content != "half of it" {
		t.Fatalf("what it did is lost: %q", result.Content)
	}
	m.lanes.drop(l.id)

	m.headless = true
	l = m.startLane(context.Background(), "Coder", "2", func(ctx context.Context) (agent.ToolResult, error) {
		time.Sleep(50 * time.Millisecond)
		if l, _ := ctx.Value(laneKey{}).(*bgLane); l.held(ctx) {
			return agent.ToolResult{}, ctx.Err()
		}
		return agent.ToolResult{Content: "built"}, nil
	})
	l.pause()
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	m.nextNews(ctx, nil)
	if ctx.Err() != nil || !l.ends(time.Second) {
		t.Fatal("a paused lane held a run with nobody there")
	}
}

// A turn without the tool to wait is never told to use it.
func TestWaitingIsOfferedWhereItCanBeDone(t *testing.T) {
	work := &agent.Agent{}
	if said := answerNow(work, "lane-1", "result"); strings.Contains(said, "wait_lane") || !strings.Contains(said, "when it ends") {
		t.Errorf("a turn that cannot wait: %s", said)
	}
	work.Tools, _ = agent.NewToolRegistry(orchestraTool("wait_lane", "", nil, nil))
	if said := answerNow(work, "lane-1", "result"); !strings.Contains(said, `wait_lane with "lane-1"`) {
		t.Errorf("a turn that can wait: %s", said)
	}
}
