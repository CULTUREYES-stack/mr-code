package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// TestProofRecordsTheModelRun is the end-to-end proof path: the model asks for a
// command, the command really runs through the tool, and the result becomes
// evidence the gate can judge. A claim without this record must not close a job.
func TestProofRecordsTheModelRun(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"init"}, {"-c", "user.name=T", "-c", "user.email=t@t", "commit", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("hi\n"), 0600); err != nil {
		t.Fatal(err)
	}
	project, err := tools.NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	project.ApproveCommand = approveAll
	project.ApproveCommand = func(context.Context, string, string) (bool, error) { return true, nil }
	m := testModel()
	m.root, m.stateDir, m.project = root, t.TempDir(), project

	// Commands run in sh, or in PowerShell on Windows, so the check is written for each.
	check := "test -f hello.txt && grep -q hi hello.txt"
	if runtime.GOOS == "windows" {
		check = "if (-not (Select-String -Quiet -Path hello.txt -Pattern hi)) { exit 1 }"
	}
	snapshot := "- [ ] **1** Greeting exists\n      needs —\n      touches hello.txt\n      scope: keep the greeting\n      check: " + check
	parsed := spec.Parse(snapshot)
	if len(parsed.Tasks) != 1 || parsed.Tasks[0].Check == "" {
		t.Fatalf("blueprint has no readable check: %+v", parsed.Tasks)
	}
	planID := parsed.ID
	if err := os.WriteFile(filepath.Join(m.stateDir, "blueprint.md"), []byte(snapshot), 0600); err != nil {
		t.Fatal(err)
	}
	m.blueprintLocked = true
	_ = planID

	// The gate must be open before any real run.
	if board, err := m.evaluateSpec(context.Background(), m.readSpec()); err != nil || !board.Pending {
		t.Fatalf("job started verified: %+v %v", board, err)
	}

	// Run the exact locked command through the real tool, recording evidence.
	registry, err := agent.NewToolRegistry(project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	idx := 0
	p := &scriptProvider{responses: [][]provider.Event{
		// The task's work comes first, so its check is the task's proof.
		{{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "w1", Name: "write_file", Arguments: mustJSON(map[string]string{"path": "hello.txt", "content": "hi there\n"})}}}},
		{{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "c1", Name: "run_command", Arguments: mustJSON(map[string]string{"command": check})}}}},
		{{TextDelta: "The greeting file exists."}},
	}}
	a := &agent.Agent{Provider: p, Tools: registry}
	m.drivePlan(a, parsed)
	if _, err := a.RunTurn(context.Background(), nil, "verify the greeting"); err != nil {
		t.Fatalf("turn: %v", err)
	}

	status, err := m.evaluateSpec(context.Background(), m.readSpec())
	if err != nil {
		t.Fatal(err)
	}
	if status.Pending {
		t.Fatalf("real evidence did not close the check: %s", status.Summary())
	}
	if !strings.Contains(status.Summary(), "1/1") {
		t.Fatalf("summary=%q", status.Summary())
	}

	m.agent = &agent.Agent{Provider: &scriptProvider{responses: [][]provider.Event{{{TextDelta: "The greeting check passed."}}}}, Tools: registry}
	m.runTurn("What did the check verify?")()
	// A screen line, such as the first tip after a proof, may come first.
	var msg turnDoneMsg
	for done := false; !done; {
		msg, done = (<-m.streamQueue).(turnDoneMsg)
	}
	if msg.err != nil || msg.turn.AssistantText != "The greeting check passed." {
		t.Fatalf("ordinary chat after proof did not answer: %v, %q", msg.err, msg.turn.AssistantText)
	}

	fresh := testModel()
	fresh.root, fresh.stateDir, fresh.project = m.root, t.TempDir(), m.project
	unverified, err := fresh.evaluateSpec(context.Background(), m.readSpec())
	if err != nil || !unverified.Pending {
		t.Fatalf("the portable history was treated as a local run: %+v, %v", unverified, err)
	}

	// An edit after the run must make that evidence stale again.
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	stale, err := m.evaluateSpec(context.Background(), m.readSpec())
	if err != nil {
		t.Fatal(err)
	}
	if !stale.Pending {
		t.Fatalf("stale evidence still counted as proof: %s", stale.Summary())
	}
}

// scriptProvider replays a fixed script of stream events.
type scriptProvider struct {
	responses [][]provider.Event
	i         int
	last      provider.Request
}

func (s *scriptProvider) Stream(_ context.Context, asked provider.Request) (provider.Stream, error) {
	s.last = asked
	if s.i >= len(s.responses) {
		return nil, fmt.Errorf("the script has no reply %d: an earlier step failed", s.i+1)
	}
	events := s.responses[s.i]
	s.i++
	return &scriptStream{events: events}, nil
}

type scriptStream struct {
	events []provider.Event
	i      int
}

func (s *scriptStream) Next(context.Context) (provider.Event, error) {
	if s.i >= len(s.events) {
		return provider.Event{}, io.EOF
	}
	e := s.events[s.i]
	s.i++
	return e, nil
}
func (s *scriptStream) Close() error { return nil }

func mustJSON(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}
