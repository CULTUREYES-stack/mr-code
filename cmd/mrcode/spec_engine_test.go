package main

import (
	"context"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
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
      check: git hash-object a.txt
- [ ] **2** second
      needs 1
      touches b.txt
      check: git hash-object a.txt
- [ ] **3** third
      needs 2
      touches c.txt
      check: git hash-object a.txt
`

// passTask records a passing result for a task against the current workspace.
func passTask(t *testing.T, m *model, specID, taskID string) {
	t.Helper()
	ws := m.project.Workspace(context.Background())
	code := 0
	if err := m.recordTaskEvidence(taskID, provider.Execution{
		Plan: specID, Command: "git hash-object a.txt", Status: "passed", ExitCode: &code, Workspace: ws,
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

// The whole plan is proven only by the final proof: every check passing on
// the same files. Built tasks stay built while work goes on; a later change
// undoes the proof, and a failing check opens its task again.
func TestWholePlanIsProvenOnlyByTheFinalProof(t *testing.T) {
	m, root := specModel(t, chainBlueprint)
	s := m.readSpec()
	passTask(t, m, s.ID, "1")
	passTask(t, m, s.ID, "2")
	passTask(t, m, s.ID, "3")
	ctx := context.Background()
	board, err := m.evaluateSpec(ctx, s)
	if err != nil || !board.Pending || !board.FinalDue || board.Built != 3 || board.Proven != 0 {
		t.Fatalf("three built tasks are not yet a proven plan: %s %v", board.Summary(), err)
	}
	if _, err := m.finalProof(ctx, s); err != nil {
		t.Fatal(err)
	}
	if board, err = m.evaluateSpec(ctx, s); err != nil || board.Pending || board.Proven != 3 {
		t.Fatalf("the final proof did not prove the plan: %s %v", board.Summary(), err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if board, err = m.evaluateSpec(ctx, s); err != nil || !board.Pending || board.Proven != 0 || board.Built != 3 {
		t.Fatalf("a change after the final proof must undo it, not the built tasks: %s %v", board.Summary(), err)
	}
	code := 1
	if err := m.recordTaskEvidence("1", provider.Execution{
		Plan: s.ID, Command: "git hash-object a.txt", Status: "failed", ExitCode: &code,
		Workspace: m.project.Workspace(ctx),
	}); err != nil {
		t.Fatal(err)
	}
	if board, err = m.evaluateSpec(ctx, s); err != nil || board.NextID != "1" || !board.Reopened || board.Rows[0].State != "reopened" {
		t.Fatalf("a task that broke must open again: %+v %v", board.Rows, err)
	}
}

// limitTries sets the owner's limit for one test.
func limitTries(t *testing.T, n int) {
	t.Helper()
	was := maxTries
	maxTries = n
	t.Cleanup(func() { maxTries = was })
}

// With no limit set, a failing task stays the current one.
func TestATaskIsNotSetAsideWithoutALimit(t *testing.T) {
	m, root := specModel(t, chainBlueprint)
	s, code := m.readSpec(), 1
	for _, content := range []string{"one", "two", "three", "four"} {
		if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := m.recordTaskEvidence("1", provider.Execution{Plan: s.ID, Command: "git hash-object a.txt", Status: "failed", ExitCode: &code, Workspace: m.project.Workspace(context.Background())}); err != nil {
			t.Fatal(err)
		}
	}
	board, err := m.evaluateSpec(context.Background(), s)
	if err != nil || len(board.Aside) != 0 || board.NextID != "1" || !strings.Contains(board.Details, "failed 4 times") {
		t.Fatalf("%v %s\n%s", err, board.Summary(), board.Details)
	}
}

// Two failed tries on changed files set a task aside; the work moves on to
// tasks that can go ahead, and the final proof still needs every task.
func TestATaskIsSetAsideAfterTwoTries(t *testing.T) {
	limitTries(t, 2)
	m, root := specModel(t, chainBlueprint)
	s := m.readSpec()
	ctx := context.Background()
	code := 1
	for i, content := range []string{"one", "two", "three"} {
		if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := m.recordTaskEvidence("1", provider.Execution{Plan: s.ID, Command: "git hash-object a.txt", Status: "failed", ExitCode: &code, Workspace: m.project.Workspace(ctx)}); err != nil {
			t.Fatal(err)
		}
		// The same files again are not another try.
		if err := m.recordTaskEvidence("1", provider.Execution{Plan: s.ID, Command: "git hash-object a.txt", Status: "failed", ExitCode: &code, Workspace: m.project.Workspace(ctx)}); err != nil {
			t.Fatal(err)
		}
		board, err := m.evaluateSpec(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		aside := len(board.Aside) == 1 && board.Aside[0] == "1"
		if aside != (i+1 >= maxTries) || aside && board.NextID != "2" {
			t.Fatalf("after %d tries: %s", i+1, board.Summary())
		}
	}
}

func TestNextTaskFollowsThePlanOrder(t *testing.T) {
	m, _ := specModel(t, chainBlueprint)
	s := m.readSpec()
	passTask(t, m, s.ID, "2")

	board, err := m.evaluateSpec(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if board.NextID != "1" || board.Rows[1].State != "built" || board.Rows[2].State != "waiting" {
		t.Fatalf("the plan order was not followed: %+v", board.Rows)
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
		Plan: s.ID, Command: "git hash-object a.txt", Status: "passed", ExitCode: &code,
		Workspace: m.project.Workspace(context.Background()),
	}); err != nil {
		t.Fatal(err)
	}
	board, err := m.evaluateSpec(context.Background(), s)
	if err != nil || board.Built != 0 || !board.Pending {
		t.Fatalf("legacy result counted as current proof: %+v, %v", board, err)
	}
	passTask(t, m, s.ID, "1")
	board, err = m.evaluateSpec(context.Background(), s)
	if err != nil || board.Built != 1 || board.NextID != "2" {
		t.Fatalf("one execution should prove only its own task: %+v, %v", board, err)
	}
}

// TestBlastRadius covers 1.4: a passing task re-checks the tasks right next
// to it and those sharing its files, never the unrelated ones; a task that
// broke and was mended re-checks its whole chain.
func TestBlastRadius(t *testing.T) {
	blueprint := chainBlueprint + `- [ ] **9** unrelated
      needs —
      touches other.txt
      check: git hash-object a.txt
- [ ] **10** shares a.txt
      needs —
      touches a.txt
      check: git hash-object a.txt
`
	m, _ := specModel(t, blueprint)
	s := m.readSpec()
	task := func(id string) spec.Task { t, _ := s.Task(id); return t }
	if got := strings.Join(recheckSet(s, task("2"), false), ","); got != "1,3" {
		t.Fatalf("task 2 re-checks %s, want its neighbours 1,3", got)
	}
	if got := strings.Join(recheckSet(s, task("1"), false), ","); got != "2,10" {
		t.Fatalf("task 1 re-checks %s, want 2 (next) and 10 (shares a.txt)", got)
	}
	// Only a task that broke may change its chain's files to mend it.
	if allowedNow(s, task("3"), false)("a.txt") || !allowedNow(s, task("3"), true)("a.txt") || allowedNow(s, task("3"), true)("other.txt") {
		t.Fatal("a task may change its chain's files only once it broke, and never unrelated ones")
	}
	// Mended, task 3 may change a.txt, so task 10 sharing it is checked too.
	if got := strings.Join(recheckSet(s, task("3"), true), ","); got != "1,2,10" {
		t.Fatalf("mended task 3 re-checks %s, want its chain 1,2 and 10", got)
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
	if board.Built != proven {
		t.Fatalf("count says %d, rows say %d: two answers from one evaluator", board.Built, proven)
	}
	if !strings.Contains(board.Summary(), "1/3") {
		t.Fatalf("summary = %q, want the proven count", board.Summary())
	}
	if !strings.Contains(board.Details, "✓ 1") {
		t.Fatalf("details do not show the proven task:\n%s", board.Details)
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
	if len(board.Rows) != 1 || board.Rows[0].State != "judged" || len(board.Judged) != 1 {
		t.Fatalf("an unproved decision must be named: %+v", board.Rows)
	}
}
