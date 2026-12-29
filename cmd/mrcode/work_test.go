package main

import (
	"context"
	"encoding/json"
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
	m.blueprintLocked, m.sessionPlan = true, m.readSpec().ID
	return &m, root
}

// builtBlueprint is workerBlueprint with checks that fail until each task's
// own work is there.
var builtBlueprint = strings.Replace(strings.Replace(workerBlueprint, "check: git hash-object a.txt", "check: "+builtFirst, 1), "check: git hash-object a.txt", "check: "+builtSecond, 1)

const (
	builtFirst  = "git grep --no-index -q first a.txt"
	builtSecond = "git hash-object b.txt"
)

const workerBlueprint = `- [ ] **1** first
      needs —
      touches a.txt
      scope: keep it simple
      check: git hash-object a.txt
- [ ] **2** second
      needs 1
      touches b.txt
      scope: one file
      check: git hash-object a.txt
`

// TestWorkerPicksTheNextOpenTask covers the core of the worker: it reads the
// board and asks for the task that may run now, not the first in the file.
func TestWorkerPicksTheNextOpenTask(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	var work agent.Agent
	m.drivePlan(&work, m.readSpec())
	prompt, _, err := work.Progress(context.Background(), nil)
	if err != nil || !strings.Contains(prompt, "Current task 1:") || !strings.Contains(prompt, "git hash-object a.txt") || !strings.Contains(prompt, "keep it simple") || !strings.Contains(prompt, "Allowed files: a.txt") {
		t.Fatalf("shared work path did not carry the check and scope: %s, %v", prompt, err)
	}
	// With the blueprint in every request, its scope and files are not told again.
	work.Lock = workerBlueprint
	prompt, _, err = work.Progress(context.Background(), nil)
	if err != nil || !strings.Contains(prompt, "in the locked blueprint") || strings.Contains(prompt, "Allowed files") || !strings.Contains(prompt, "git hash-object a.txt") {
		t.Fatalf("told again: %s, %v", prompt, err)
	}
}

// A file a yes added after the approval is named as added: the plan's text in
// the instructions stays as it was approved.
func TestAnAddedFileIsNamedInTheCard(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	asked := ""
	m.project.ApproveCommand = func(_ context.Context, _, detail string) (bool, error) { asked = detail; return true, nil }
	for name, text := range map[string]string{"c.txt": "c\n", "user.py": "open('c.txt')\n"} {
		if err := os.WriteFile(filepath.Join(m.root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var work agent.Agent
	plan := m.readSpec()
	m.drivePlan(&work, plan)
	before, _, err := work.Progress(context.Background(), nil)
	if err != nil || strings.Contains(before, "Added since") {
		t.Fatalf("%s, %v", before, err)
	}
	task, _ := plan.Task("1")
	if ok, err := m.openForTask(context.Background(), plan, task, []string{"c.txt"}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if !strings.Contains(asked, "user.py") {
		t.Fatalf("the card does not say who uses the file:\n%s", asked)
	}
	after, _, err := work.Progress(context.Background(), nil)
	if err != nil || !strings.Contains(after, "Allowed files: a.txt, c.txt\nAdded since the approval: c.txt\n") {
		t.Fatalf("%s, %v", after, err)
	}
}

// TestWorkerWaitsForTheWire covers order: task 2 cannot be picked before 1 is
// proven, even when 2 is the only thing left open.
func TestWorkerWaitsForTheWire(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	s := m.readSpec()
	passTask(t, m, s.ID, "1")

	var work agent.Agent
	m.drivePlan(&work, s)
	prompt, _, err := work.Progress(context.Background(), nil)
	if err != nil || !strings.Contains(prompt, "Current task 2:") || !strings.Contains(prompt, "Upstream tasks: 1") {
		t.Fatalf("shared work path did not carry the prerequisite: %s, %v", prompt, err)
	}
}

// TestWorkerStopsWhenEverythingIsProven covers the end: nothing left to do.
func TestWorkerStopsWhenEverythingIsProven(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	s := m.readSpec()
	passTask(t, m, s.ID, "1")
	passTask(t, m, s.ID, "2")

	var work agent.Agent
	m.drivePlan(&work, s)
	if _, pending, err := work.Progress(context.Background(), nil); pending || err != nil {
		t.Fatalf("worker did not stop after all tasks passed: %v", err)
	}
}

// TestWorkerStopKeepsWhatWasProven covers /stop: the work stops, and nothing
// already proven is undone.
func TestWorkerStopKeepsWhatWasProven(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	s := m.readSpec()
	passTask(t, m, s.ID, "1")
	m.working, m.busy = true, true
	m.workStarted = time.Now()
	stopped := false
	m.cancelTurn = func() { stopped = true }

	m.handleStop()
	m.Update(turnDoneMsg{err: context.Canceled})

	if !stopped || m.working {
		t.Fatal("the work kept running after /stop")
	}
	board, err := m.evaluateSpec(context.Background(), m.readSpec())
	if err != nil {
		t.Fatal(err)
	}
	if board.Built != 1 {
		t.Fatalf("stopping the work changed the proof: %d built", board.Built)
	}
}

// TestWorkerNeedsASpec covers the honest refusal: no spec, no worker.
func TestWorkerNeedsASpec(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.client = nil
	if cmd := m.startWork(""); cmd != nil {
		t.Fatal("the work started without an approved plan")
	}
	if !strings.Contains(m.blocks[len(m.blocks)-1].body, "No plan is approved") {
		t.Fatalf("the refusal does not say what to do: %q", m.blocks[len(m.blocks)-1].body)
	}
}

// TestWorkerShowsInHeader covers the thing the owner asked for: while the worker
// runs, the screen says so, with the task and the count.
func TestWorkerShowsInHeader(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	m.width, m.height = 100, 30
	m.apiStatus = "Connected"
	m.working = true
	m.workTask = "1"
	m.workStarted = time.Now()
	m.board = taskBoard{Total: 2, Proven: 0, Pending: true}

	view := m.View()
	if !strings.Contains(view, "working") || !strings.Contains(view, "task 1") {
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
	m.working = true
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
		Plan: s.ID, Command: "git hash-object a.txt", Status: "passed", ExitCode: &code, Workspace: ws,
	}); err != nil {
		t.Fatal(err)
	}
	board, err := m.evaluateSpec(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if board.Built != 1 {
		t.Fatalf("evidence recorded against task 1 did not count: %d built", board.Built)
	}
}

// TestBareWorkStartsTheWorker covers the wiring the owner asked for: typing
// /work with no text starts the work on the whole plan.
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
	if !m.working {
		t.Fatal("the worker is not marked running after /work")
	}
}

// TestWorkWithTextStaysOneTurn covers the other side: /work with words starts
// the same work, with the owner's words as their message.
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
	if !m.working || m.blocks[len(m.blocks)-1].body != "just fix the typo" {
		t.Fatal("/work with text did not start the work with the owner's words")
	}
}

// TestFailedTurnDoesNotLeaveWorkerRunning covers the fourth case found by
// reading the code: a step that fails (not cancelled) must not leave the worker
// looking busy forever.
func TestFailedTurnDoesNotLeaveWorkerRunning(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	m.working = true
	m.workStarted = time.Now()
	m.busy = true

	_, _ = m.Update(turnDoneMsg{err: errors.New("model stream: provider returned HTTP 500")})

	if m.working {
		t.Fatal("a failed turn left the worker marked as running")
	}
	if last := m.blocks[len(m.blocks)-1]; last.title != "Stopped" || !strings.Contains(last.body, "HTTP 500") {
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
	m.working = true
	m.workTask = "1"
	m.workStarted = time.Now()
	// The board is refreshed when a check finishes (a result event in the real
	// loop); the test mirrors that by re-evaluating after recording evidence.
	passTask(t, m, m.readSpec().ID, "1")
	m.refreshBoard(context.Background())

	first := m.View()
	if !strings.Contains(first, "1/2 built") {
		t.Fatalf("the worker line does not carry the count:\n%s", first)
	}

	// Stop the worker: the line must go at once, and the count must stay.
	m.working = false
	stopped := m.View()
	if strings.Contains(stopped, "working") {
		t.Fatal("the worker line stayed after the worker stopped")
	}
	if !strings.Contains(stopped, "1/2 built") {
		t.Fatalf("stopping the worker lost the count:\n%s", stopped)
	}

}

// A fresh start goes ahead with the note Mr. Code asked with, plan or no plan.
func TestAFreshStartTakesTheNoteItAskedWith(t *testing.T) {
	m, _ := workerModel(t, "")
	m.messages = []provider.Message{{Role: "user", Content: "old talk"}}
	m.handleProof("fresh", "/fresh")
	if m.messages[0].Content != "old talk" {
		t.Fatal("a fresh start with no note went ahead")
	}
	m.messages = append(m.messages, provider.Message{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "1", Name: "fresh_start", Arguments: json.RawMessage(`{"note":"keep the blue header"}`)}}})
	m.handleProof("fresh", "/fresh")
	if len(m.messages) != 1 || !strings.Contains(m.messages[0].Content, "keep the blue header") || m.freshNote() != "" {
		t.Fatalf("%+v", m.messages)
	}
	m.handleProof("fresh", "/fresh my own words")
	if !strings.Contains(m.messages[0].Content, "my own words") {
		t.Fatalf("%+v", m.messages)
	}
	if commandAliases["tasks"] != "todo" {
		t.Error("/tasks does not open the task list")
	}
}
