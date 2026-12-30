package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

func TestRecoveryReviewRequiresActualEvidence(t *testing.T) {
	m, _ := workerModel(t, fullPlan(oneNote))
	m.project.ApproveCommand = approveAll
	m.judgeModels = []string{"advisor"}
	m.reviewTools, _ = agent.NewToolRegistry(m.project.Tools()...)
	plan := m.readSpec()
	if passed, out, err := m.checkTask(t.Context(), plan, plan.Tasks[0], "mrcode"); err != nil || !passed {
		t.Fatalf("setup: %s %v", out, err)
	}
	closed, why, _ := workToTheEnd(t, m, reads("a.txt"), says("Looks right."), says("Looks right."), tryCall("Missing greeting", "git grep --no-index -q hello a.txt"), says("Done."))
	if closed || !strings.Contains(why, "R1") {
		t.Fatalf("incomplete advisor answered twice without a test: closed=%t, reason=%s", closed, why)
	}
}

func TestRecoveryReviewCannotOutliveFiles(t *testing.T) {
	m, root, _ := noteDone(t)
	m.mustTry, m.judgeModels = true, []string{"advisor"}
	plan := m.readSpec()
	ctx := context.WithValue(t.Context(), wholeReviewKey{}, func(context.Context, string, string) agent.Reading {
		return agent.Reading{Said: "advisor: OPEN: Missing word.\nTEST: git grep --no-index -q corrected a.txt", Read: 1}
	})
	if out, err := m.finalProof(ctx, plan); err != nil {
		t.Fatal(out, err)
	}
	m.closing(ctx, plan)
	if gap, _ := m.reviewEvidence(plan, m.project.Workspace(ctx)); !strings.Contains(gap, "A1 (Missing word.)") {
		t.Fatalf("their test ran without Main: %q", gap)
	}
	callTool(t, m.tryToBreakTool(), map[string]any{"requirement": "A1"})
	if gap, _ := m.reviewEvidence(plan, m.project.Workspace(ctx)); gap != "" {
		t.Fatal(gap)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("corrected again"), 0600); err != nil {
		t.Fatal(err)
	}
	if gap, _ := m.reviewEvidence(plan, m.project.Workspace(ctx)); !strings.Contains(gap, "advisor") {
		t.Fatalf("changed work must require a fresh review, got %q", gap)
	}
}

func TestRecoveryCompletionRequiresLivePlan(t *testing.T) {
	for _, mode := range []string{"changed lock", "failed turn", "manual close"} {
		t.Run(mode, func(t *testing.T) {
			m, _, _ := noteDone(t)
			plan := m.readSpec()
			if _, err := m.finalProof(t.Context(), plan); err != nil {
				t.Fatal(err)
			}
			j, err := m.loadJob()
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "changed lock":
				if err = os.WriteFile(m.blueprintPath(), []byte(fullPlan(oneNote)), 0600); err != nil {
					t.Fatal(err)
				}
			case "failed turn":
				err = os.ErrPermission
			case "manual close":
				m.mustTry = true
				m.handleClose()
				if m.readSpec().ID == "" {
					t.Fatal("manual close hid an unresolved proof gap")
				}
				return
			}
			m.finishPlan(t.Context(), j, &agent.Turn{Reported: true}, &err)
			if err == nil || j.board.Closed || m.readSpec().ID == "" {
				t.Fatalf("stale or failed turn filed as proven: closed=%t err=%v", j.board.Closed, err)
			}
		})
	}
}

func TestRecoveryControlMustHaveRun(t *testing.T) {
	m, root := workerModel(t, oneNote)
	m.project.StateDir = m.stateDir
	plan := m.readSpec()
	task := plan.Tasks[0]
	m.rememberFilesAtStart(t.Context(), plan, task)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"no-such-program-on-this-system", "git hash-object a.txt"} {
		task.Check = cmd
		kept := m.project.KeepFiles(t.Context())
		if cmd == "git hash-object a.txt" {
			kept = ""
		}
		if msg := m.passesWithoutWork(t.Context(), plan, task, kept, []string{"a.txt"}); msg == "" || m.failedWithoutWork(plan.ID, task) {
			t.Errorf("no comparison must not prove %s: %q", cmd, msg)
		}
	}
}

func TestRecoveryRevisionKeepsOnlyUnaffectedReceipts(t *testing.T) {
	original := chainBlueprint + "- [ ] **4** independent\n      touches d.txt\n      check: git hash-object a.txt\n"
	m, _ := specModel(t, original)
	old := m.readSpec()
	for _, id := range []string{"1", "2", "3", "4"} {
		passTask(t, m, old.ID, id)
	}
	revised := strings.Replace(original, "keep it simple", "new behavior", 1)
	if err := os.WriteFile(m.blueprintPath(), []byte(revised), 0600); err != nil {
		t.Fatal(err)
	}
	now := m.readSpec()
	m.carryProof(old, now, nil)
	board, err := m.evaluateSpec(t.Context(), now)
	if err != nil || board.Built != 1 || !board.Rows[3].Passed || board.NextID != "1" {
		t.Fatalf("the old upstream evidence reached the new chain: %s %v", board.Summary(), err)
	}
	if !strings.Contains(m.planChanges(old, now), "stay finished: 4") {
		t.Fatal("the approval card disagrees with the board")
	}
}

func TestRecoveryTestCannotBeItsOwnIndependentEvidence(t *testing.T) {
	m, _, _ := noteDone(t)
	m.judgeModels = []string{"advisor"}
	m.reviewTools, _ = agent.NewToolRegistry(m.project.Tools()...)
	closed, why, _ := workToTheEnd(t, m, reads("a.txt"), says("OPEN: verify file.\nTEST: git hash-object a.txt"), says("Done."), says("Done."), says("Done."))
	if closed || why == "" {
		t.Fatal("advisor repeated the task check and the plan closed")
	}
}

func TestRecoveryStaleTryDoesNotBlockDifferentRequirement(t *testing.T) {
	m, _ := workerModel(t, fullPlan(oneNote))
	m.mustTry = true
	plan := m.readSpec()
	if err := writeState(m.triesPath(plan.ID), []byte(`[{"Workspace":"past","For":"R2","Command":"git grep hello a.txt","Held":true}]`), false); err != nil {
		t.Fatal(err)
	}
	if against, why := m.triedFor(plan, breakTry{For: "R1", Workspace: m.project.Workspace(t.Context())}, "git grep hello a.txt"); against != "R1" || why != "" {
		t.Fatalf("a try of an earlier job blocked the new one: %s %q", against, why)
	}
}

func TestRecoveryRevisionRespectsChangedCriterionAndDependencies(t *testing.T) {
	for _, change := range []struct{ from, to string }{
		{"every task's check passes", "the output is translated"},
		{"needs 1", "needs —"},
	} {
		before := fullPlan(workerBlueprint)
		m, _ := specModel(t, before)
		old := m.readSpec()
		passTask(t, m, old.ID, "1")
		passTask(t, m, old.ID, "2")
		after := strings.Replace(before, change.from, change.to, 1)
		if after == before {
			t.Fatal("test did not change plan")
		}
		if err := os.WriteFile(m.blueprintPath(), []byte(after), 0600); err != nil {
			t.Fatal(err)
		}
		now := m.readSpec()
		m.carryProof(old, now, nil)
		b, err := m.evaluateSpec(t.Context(), now)
		if err != nil || b.Rows[1].Passed {
			t.Errorf("%s carried old proof: %s / %v", change.to, b.Summary(), err)
		}
	}
}

func TestRecoveryNoRepeatOfSameTry(t *testing.T) {
	m, _, _ := noteDone(t)
	plan := m.readSpec()
	m.mustTry = true
	command := "git grep --no-index -q corrected a.txt"
	first, err := m.runTry(t.Context(), plan, breakTry{What: "word missing"}, command, nil)
	if err != nil || first.IsError {
		t.Fatalf("first try: %+v %v", first, err)
	}
	again, err := m.runTry(t.Context(), plan, breakTry{What: "renamed guess"}, command, nil)
	if err != nil || again.Execution != nil || !strings.Contains(again.Content, "already") || len(m.readTries(plan.ID)) != 1 {
		t.Fatalf("unchanged command was executed again: %+v %v", again, err)
	}
}

func TestRecoveryReviewNeedsSuccessfulRead(t *testing.T) {
	m, _, _ := noteDone(t)
	m.judgeModels = []string{"advisor"}
	m.reviewTools, _ = agent.NewToolRegistry(m.project.Tools()...)
	closed, why, _ := workToTheEnd(t, m, reads("absent.txt"), says("OPEN: Check word.\nTEST: git grep --no-index -q corrected a.txt"), says("Done."))
	if closed || !strings.Contains(why, "without opening") {
		t.Fatalf("unsuccessful read counted as review: closed=%v, %s", closed, why)
	}
}

func TestRecoveryParallelCannotUseUnbuiltAncestor(t *testing.T) {
	m, _ := specModel(t, chainBlueprint+"- [ ] **4** independent\n  touches d.txt\n  check: git hash-object a.txt\n")
	s := m.readSpec()
	passTask(t, m, s.ID, "2")
	board, err := m.evaluateSpec(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	if got := sideBySide(s, board, []string{"1", "3"}, ownersAtOnce()); got == "" {
		t.Fatal("permitted the third task in parallel with its unbuilt ancestor")
	}
	if why := sideBySide(s, board, []string{"1", "4"}, ownersAtOnce()); why != "" {
		t.Fatal(why)
	}
}

func TestRecoveryFreshPlanCannotClaimFinishedWork(t *testing.T) {
	m, _ := workerModel(t, fullPlan(oneNote))
	if err := m.closePlan("test"); err != nil {
		t.Fatal(err)
	}
	plan := strings.Replace(fullPlan(oneNote), "[ ]", "[x]", 1)
	if _, _, err := m.proposedBlueprint(plan, false); err == nil || !strings.Contains(err.Error(), "no approved earlier task") {
		t.Fatalf("a new plan exempted its only build from its initial comparison by ticking a box: %v", err)
	}
}

// A later file may satisfy a declared integration check. It cannot turn an
// unrelated earlier failure into evidence of the first task's contribution.
func TestRecoveryJoinedCheckRequiresDeclaredConsumer(t *testing.T) {
	for _, linked := range []bool{false, true} {
		shape := ""
		if linked {
			shape = "  needs: 1\n"
		}
		m, root := workerModel(t, "- [ ] **1** Publish\n  touches: a.txt\n  check: git hash-object output.txt\n- [ ] **2** Render\n"+shape+"  touches: output.txt\n  check: git grep --no-index -q ready output.txt\n")
		plan := m.readSpec()
		ctx := t.Context()
		m.project.StateDir = m.stateDir
		m.rememberFilesAtStart(ctx, plan, plan.Tasks[0])
		if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("input"), 0600); err != nil {
			t.Fatal(err)
		}
		if pass, _, err := m.checkTask(ctx, plan, plan.Tasks[0], "mrcode"); pass || err != nil {
			t.Fatal("control must fail without output", err)
		}
		m.rememberFilesAtStart(ctx, plan, plan.Tasks[1])
		if err := os.WriteFile(filepath.Join(root, "output.txt"), []byte("ready"), 0600); err != nil {
			t.Fatal(err)
		}
		if pass, out, err := m.checkTask(ctx, plan, plan.Tasks[1], "mrcode"); !pass || err != nil {
			t.Fatalf("consumer failed %v %s", err, out)
		}
		pass, out, err := m.checkTask(ctx, plan, plan.Tasks[0], "final")
		if err != nil || pass != linked {
			t.Errorf("linked=%t, got %t: %v %s", linked, pass, err, out)
		}
		if linked && m.failedWithoutWork(plan.ID, plan.Tasks[0]) {
			t.Error("joint evidence was presented as isolated evidence")
		}
	}
}

// A command can succeed in an unversioned, non-persistent project. The
// board can show that fact but must not sign off on a missing comparison.
func TestRecoveryUnstoredStartIsNotAProvenPlan(t *testing.T) {
	m, root := workerModel(t, oneNote)
	m.project.StateDir = ""
	plan := m.readSpec()
	ctx := t.Context()
	task := plan.Tasks[0]
	m.rememberFilesAtStart(ctx, plan, task)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if ok, out, err := m.checkTask(ctx, plan, task, "mrcode"); !ok || err != nil {
		t.Fatalf("actual command was not recorded as successful: %s %v", out, err)
	}
	if _, err := m.finalProof(ctx, plan); err != nil {
		t.Fatal(err)
	}
	b, err := m.evaluateSpec(ctx, plan)
	if err != nil || b.Pending || b.Built != 1 || b.Proven != 0 || !strings.Contains(b.Open, "baseline") {
		t.Fatalf("expected built, not proven: %+v %v", b, err)
	}
	j, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	m.finishPlan(ctx, j, &agent.Turn{Reported: true}, &err)
	if err == nil || j.board.Closed || m.readSpec().ID == "" {
		t.Fatal("missing baseline was waived")
	}
}
