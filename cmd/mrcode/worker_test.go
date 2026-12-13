package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// workerModel builds a locked job with a real project, so the worker is tested
// against the same evaluator the app uses.
func workerModel(t *testing.T, blueprint string) (*model, string) {
	t.Helper()
	root := t.TempDir()
	for _, args := range [][]string{{"init"}, {"-c", "user.name=T", "-c", "user.email=t@t", "commit", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	m := testModel()
	m.root, m.stateDir = root, t.TempDir()
	project, err := newTestProject(root)
	if err != nil {
		t.Fatal(err)
	}
	m.project = project
	if err := os.WriteFile(filepath.Join(m.stateDir, "blueprint.md"), []byte(blueprint), 0600); err != nil {
		t.Fatal(err)
	}
	m.blueprintLocked = true
	return &m, root
}

const workerBlueprint = `- [ ] **1** first
      needs —
      touches a.txt
      scope: keep it simple
      check: test -f a.txt
- [ ] **2** second
      needs 1
      touches b.txt
      scope: one file
      check: test -f a.txt
`

// TestWorkerPicksTheNextOpenTask covers the core of the worker: it reads the
// board and asks for the task that may run now, not the first in the file.
func TestWorkerPicksTheNextOpenTask(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	step, ok := m.workerStep()
	if !ok {
		t.Fatal("the worker found nothing to do with two open tasks")
	}
	if step.task != "1" {
		t.Fatalf("worker picked task %s, want the root", step.task)
	}
	var work agent.Agent
	m.drivePlan(&work, m.readSpec())
	prompt, _, err := work.Progress(context.Background(), nil)
	if err != nil || !strings.Contains(prompt, "test -f a.txt") || !strings.Contains(prompt, "keep it simple") || !strings.Contains(prompt, "Allowed files: a.txt") {
		t.Fatalf("shared work path did not carry the check and scope: %s, %v", prompt, err)
	}
}

// TestWorkerWaitsForTheWire covers order: task 2 cannot be picked before 1 is
// proven, even when 2 is the only thing left open.
func TestWorkerWaitsForTheWire(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	s := m.readSpec()
	passTask(t, m, s.ID, "1")

	step, ok := m.workerStep()
	if !ok {
		t.Fatal("the worker stopped with task 2 open")
	}
	if step.task != "2" {
		t.Fatalf("worker picked %s, want 2 now that 1 is proven", step.task)
	}
	var work agent.Agent
	m.drivePlan(&work, s)
	prompt, _, err := work.Progress(context.Background(), nil)
	if err != nil || !strings.Contains(prompt, "Upstream tasks: 1") {
		t.Fatalf("shared work path did not carry the prerequisite: %s, %v", prompt, err)
	}
}

// TestWorkerStopsWhenEverythingIsProven covers the end: nothing left to do.
func TestWorkerStopsWhenEverythingIsProven(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	s := m.readSpec()
	passTask(t, m, s.ID, "1")
	passTask(t, m, s.ID, "2")

	if step, ok := m.workerStep(); ok {
		t.Fatalf("the worker wanted to keep going on %s after everything was proven", step.task)
	}
}

// TestWorkerStopKeepsWhatWasProven covers /stop: the work stops, and nothing
// already proven is undone.
func TestWorkerStopKeepsWhatWasProven(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	s := m.readSpec()
	passTask(t, m, s.ID, "1")
	m.workerRunning = true
	m.workerStarted = time.Now()

	m.stopWorker("/stop")

	if m.workerRunning {
		t.Fatal("the worker kept running after being stopped")
	}
	board, err := m.evaluateSpec(context.Background(), m.readSpec())
	if err != nil {
		t.Fatal(err)
	}
	if board.Proven != 1 {
		t.Fatalf("stopping the worker changed the proof: %d proven", board.Proven)
	}
}

// TestWorkerNeedsASpec covers the honest refusal: no spec, no worker.
func TestWorkerNeedsASpec(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.client = nil
	if cmd := m.startWorker(); cmd != nil {
		t.Fatal("the worker started without a locked spec")
	}
	if !strings.Contains(m.blocks[len(m.blocks)-1].body, "Lock a spec first") {
		t.Fatalf("the refusal does not say what to do: %q", m.blocks[len(m.blocks)-1].body)
	}
}

// TestWorkerShowsInHeader covers the thing the owner asked for: while the worker
// runs, the screen says so, with the task and the count.
func TestWorkerShowsInHeader(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	m.width, m.height = 100, 30
	m.apiStatus = "Connected"
	m.workerRunning = true
	m.workerTask = "1"
	m.workerStarted = time.Now()
	m.board = taskBoard{Total: 2, Proven: 0, Pending: true}

	view := m.View()
	if !strings.Contains(view, "worker") || !strings.Contains(view, "task 1") {
		t.Fatalf("the header does not show the worker:\n%s", view)
	}
	if !strings.Contains(view, "0/2") {
		t.Fatalf("the header does not show the count:\n%s", view)
	}
}

// TestChatIsNotBlocked covers the owner's words: the chat keeps working while
// the worker runs. A message typed during work is queued, not lost.
func TestChatIsNotBlocked(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	m.workerRunning = true
	m.busy = true
	if cmd := m.queueEnter("what are you doing?"); cmd != nil {
		t.Fatal("a message during work started a second turn")
	}
	if len(m.queued) != 1 || m.queued[0] != "what are you doing?" {
		t.Fatalf("the message was lost: %v", m.queued)
	}
}

// TestWorkerEvidenceCountsForTheTask covers the link that matters: a command the
// worker ran is recorded against the task, so the board moves.
func TestWorkerEvidenceCountsForTheTask(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	s := m.readSpec()
	ws := m.project.Workspace(context.Background())
	code := 0
	if err := m.recordTaskEvidence("1", provider.Execution{
		Plan: s.ID, Command: "test -f a.txt", Status: "passed", ExitCode: &code, Workspace: ws,
	}); err != nil {
		t.Fatal(err)
	}
	board, err := m.evaluateSpec(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if board.Proven != 1 {
		t.Fatalf("evidence recorded against task 1 did not count: %d proven", board.Proven)
	}
}

// TestBareWorkStartsTheWorker covers the wiring the owner asked for: typing
// /work with no text starts the worker, not a single turn.
func TestBareWorkStartsTheWorker(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	client, err := openai.New(openai.Config{BaseURL: "https://example.test/v1", Model: "test-model", APIKey: "x"})
	if err != nil {
		t.Fatal(err)
	}
	m.client = client
	m.modelName = "test-model"
	m.baseURL = "https://example.test/v1"

	if _, cmd := m.runCommand("/work"); cmd == nil {
		t.Fatal("/work did not start the worker")
	}
	if !m.workerRunning {
		t.Fatal("the worker is not marked running after /work")
	}
}

// TestWorkWithTextStaysOneTurn covers the other side: /work with a request is
// still a single instruction, not the whole spec.
func TestWorkWithTextStaysOneTurn(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	client, err := openai.New(openai.Config{BaseURL: "https://example.test/v1", Model: "test-model", APIKey: "x"})
	if err != nil {
		t.Fatal(err)
	}
	m.client = client
	m.modelName = "test-model"
	m.baseURL = "https://example.test/v1"

	if _, cmd := m.runCommand("/work just fix the typo"); cmd == nil {
		t.Fatal("/work with text did nothing")
	}
	if m.workerRunning {
		t.Fatal("a /work with text started the whole worker")
	}
}

// TestFailedTurnDoesNotLeaveWorkerRunning covers the fourth case found by
// reading the code: a step that fails (not cancelled) must not leave the worker
// looking busy forever.
func TestFailedTurnDoesNotLeaveWorkerRunning(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	m.workerRunning = true
	m.workerStarted = time.Now()
	m.busy = true

	_, _ = m.Update(turnDoneMsg{err: errors.New("model stream: provider returned HTTP 500")})

	if m.workerRunning {
		t.Fatal("a failed turn left the worker marked as running")
	}
	if !strings.Contains(m.blocks[len(m.blocks)-1].body, "failed") {
		t.Fatalf("the failure was not reported: %q", m.blocks[len(m.blocks)-1].body)
	}
}

// TestWorkerTellsTheTruth covers 7.2: the header line comes from the evaluator,
// so a change in proof shows up in the same frame, and it disappears the moment
// the worker stops.
func TestWorkerTellsTheTruth(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	m.width, m.height = 110, 30
	m.apiStatus = "Connected"
	m.workerRunning = true
	m.workerTask = "1"
	m.workerStarted = time.Now()
	// The board is refreshed when a check finishes (a result event in the real
	// loop); the test mirrors that by re-evaluating after recording evidence.
	passTask(t, m, m.readSpec().ID, "1")
	m.refreshBoard(context.Background())

	first := m.View()
	if !strings.Contains(first, "1/2 proven") {
		t.Fatalf("the worker line does not carry the count:\n%s", first)
	}

	// Stop the worker: the line must go at once, and the count must stay.
	m.workerRunning = false
	stopped := m.View()
	if strings.Contains(stopped, "worker") {
		t.Fatal("the worker line stayed after the worker stopped")
	}
	if !strings.Contains(stopped, "1/2 proven") {
		t.Fatalf("stopping the worker lost the count:\n%s", stopped)
	}

}
