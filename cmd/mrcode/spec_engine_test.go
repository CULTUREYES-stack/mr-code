package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// specModel builds a model with a locked spec and a real project, so the
// evaluator runs exactly as it does in the app.
func specModel(t *testing.T, blueprint string) (*model, string) {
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
	return &m, root
}

var chainBlueprint = `- [ ] **1** first
      needs —
      touches a.txt
      scope: keep it simple
      check: test -f a.txt
- [ ] **2** second
      needs 1
      touches b.txt
      check: test -f a.txt
- [ ] **3** third
      needs 2
      touches c.txt
      check: test -f a.txt
`

// passTask records a passing result for a task against the current workspace.
func passTask(t *testing.T, m *model, specID, taskID string) {
	t.Helper()
	ws := m.project.Workspace(context.Background())
	code := 0
	if err := m.recordTaskEvidence(taskID, provider.Execution{
		Plan: specID, Command: "test -f a.txt", Status: "passed", ExitCode: &code, Workspace: ws,
	}); err != nil {
		t.Fatal(err)
	}
}

// TestTaskOrder covers 1.2 in the running app: only the root may start first.
func TestTaskOrder(t *testing.T) {
	m, _ := specModel(t, chainBlueprint)
	board, err := m.evaluateSpec(context.Background(), m.readSpec())
	if err != nil {
		t.Fatal(err)
	}
	if board.Next == "" || !strings.HasPrefix(board.Next, "1 ") {
		t.Fatalf("next = %q, want task 1 to start first", board.Next)
	}
	for _, row := range board.Rows {
		if row.ID == "2" && row.State != "waiting" {
			t.Fatalf("task 2 is %q before task 1 is proven", row.State)
		}
	}
}

// TestCumulativeProof covers 1.3: a task cannot close while an earlier task in
// its chain is failing, even if its own check passed.
func TestCumulativeProof(t *testing.T) {
	m, root := specModel(t, chainBlueprint)
	s := m.readSpec()
	passTask(t, m, s.ID, "1")
	passTask(t, m, s.ID, "2")
	passTask(t, m, s.ID, "3")

	board, err := m.evaluateSpec(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if board.Pending {
		t.Fatalf("chain should be verified: %s", board.Summary())
	}

	// Task 1 breaks later. Task 3 cannot stay proven.
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	code := 1
	if err := m.recordTaskEvidence("1", provider.Execution{
		Plan: s.ID, Command: "test -f a.txt", Status: "failed", ExitCode: &code,
		Workspace: m.project.Workspace(context.Background()),
	}); err != nil {
		t.Fatal(err)
	}
	board, err = m.evaluateSpec(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if !board.Pending {
		t.Fatal("the chain verified while task 1 was failing")
	}
	for _, row := range board.Rows {
		if row.ID == "3" && row.State == "proven" {
			t.Fatal("task 3 stayed proven with task 1 failing: cumulative proof is not enforced")
		}
	}
}

func TestNextTaskRequiresCumulativeProof(t *testing.T) {
	m, _ := specModel(t, chainBlueprint)
	s := m.readSpec()
	passTask(t, m, s.ID, "2")

	board, err := m.evaluateSpec(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if board.NextID != "1" || board.Rows[1].State != "blocked" || board.Rows[2].State != "waiting" {
		t.Fatalf("a dependent task moved ahead of the check it requires: %+v", board.Rows)
	}
}

func (m *model) recordTaskEvidence(taskID string, run provider.Execution) error {
	run.Task, run.ProofVersion = taskID, currentProofVersion
	return m.recordExecution(run)
}

func TestUnboundLegacyCheckRequiresRecheckingEachTask(t *testing.T) {
	m, _ := specModel(t, chainBlueprint)
	s := m.readSpec()
	code := 0
	if err := m.recordExecution(provider.Execution{
		Plan: s.ID, Command: "test -f a.txt", Status: "passed", ExitCode: &code,
		Workspace: m.project.Workspace(context.Background()),
	}); err != nil {
		t.Fatal(err)
	}
	board, err := m.evaluateSpec(context.Background(), s)
	if err != nil || board.Proven != 0 || !board.Pending {
		t.Fatalf("legacy result counted as current proof: %+v, %v", board, err)
	}
	passTask(t, m, s.ID, "1")
	board, err = m.evaluateSpec(context.Background(), s)
	if err != nil || board.Proven != 1 || board.NextID != "2" {
		t.Fatalf("one execution should prove only its own task: %+v, %v", board, err)
	}
}

// TestBlastRadius covers 1.4: changing a file marks only the affected tasks
// stale, never the whole project.
func TestBlastRadius(t *testing.T) {
	blueprint := chainBlueprint + `- [ ] **9** unrelated
      needs —
      touches other.txt
      check: test -f a.txt
`
	m, _ := specModel(t, blueprint)
	s := m.readSpec()
	passTask(t, m, s.ID, "1")
	passTask(t, m, s.ID, "9")

	// A change to a file only task 1 touches must not disturb task 9.
	affected := s.Affected("1", []string{"a.txt"})
	for _, id := range affected {
		if id == "9" {
			t.Fatal("an unrelated task was marked affected: that is strict, not scoped")
		}
	}

	// Task 1's own result becomes stale after the workspace changes.
	if err := os.WriteFile(filepath.Join(m.root, "a.txt"), []byte("new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	board, err := m.evaluateSpec(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range board.Rows {
		if row.ID == "1" && row.State == "proven" {
			t.Fatal("task 1 stayed proven after its file changed")
		}
	}
}

// TestOneEvaluator covers 1.6: the summary, the rows and the count all come from
// one call, so they cannot disagree.
func TestOneEvaluator(t *testing.T) {
	m, _ := specModel(t, chainBlueprint)
	s := m.readSpec()
	passTask(t, m, s.ID, "1")
	board, err := m.evaluateSpec(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	proven := 0
	for _, row := range board.Rows {
		if row.Passed {
			proven++
		}
	}
	if board.Proven != proven {
		t.Fatalf("count says %d, rows say %d: two answers from one evaluator", board.Proven, proven)
	}
	if !strings.Contains(board.Summary(), "1/3") {
		t.Fatalf("summary = %q, want the proven count", board.Summary())
	}
	if !strings.Contains(board.Details, "✓ 1") {
		t.Fatalf("details do not show the proven task:\n%s", board.Details)
	}
}

// TestContradictionStops covers 1.5: something new that contradicts an approved
// decision stops the work and is shown, never worked around.
func TestContradictionStops(t *testing.T) {
	stop, reason := contradiction("needs a dependency", "one binary, no runtime dependency")
	if !stop {
		t.Fatal("a decision against the approved spec was not stopped")
	}
	if !strings.Contains(reason, "dependency") {
		t.Fatalf("reason does not name the decision: %q", reason)
	}
	if stop, _ := contradiction("one binary", "one binary, no runtime dependency"); stop {
		t.Fatal("a step that agrees with the spec was stopped")
	}
}

// TestUnprovedDecisionIsNamed covers D7: a decision that cannot be a command is
// kept and marked, never silently dropped or pretended to be proven.
func TestUnprovedDecisionIsNamed(t *testing.T) {
	m, _ := specModel(t, `- [ ] **1** preference
      needs —
      touches DESIGN.md
      scope: the owner judges this one
`)
	board, err := m.evaluateSpec(context.Background(), m.readSpec())
	if err != nil {
		t.Fatal(err)
	}
	if len(board.Rows) != 1 || board.Rows[0].State != "unproved" {
		t.Fatalf("an unproved decision must be named: %+v", board.Rows)
	}
}
