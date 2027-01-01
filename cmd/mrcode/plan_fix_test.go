package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

const twoTasks = "- [ ] **1** Note a\n  touches: a.txt\n  scope: the first note\n  check: git hash-object a.txt\n" +
	"- [ ] **2** Note b\n  needs: 1\n  touches: b.txt\n  scope: the second note\n  check: git hash-object b.txt\n"

// A plan that could never be worked comes back to the model, not to the owner.
func TestAPlanThatCannotRunIsSentBack(t *testing.T) {
	m, root := workerModel(t, "")
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ from, to, want string }{
		"a pattern that could match a secret": {"git hash-object a.txt", "cat .e* | grep -q .", "can never run"},
		"a secret file in the list":           {"touches: a.txt", "touches: a.txt, .env", "protected file"},
		"a sentence in the list":              {"touches: a.txt", "touches: a.txt and the vendor file (a package copy) it needs", "sentence"},
		"two paths without a comma":           {"touches: a.txt", "touches: a.txt src/b.go", "more than one path"},
		"a pattern in the list":               {"touches: a.txt", "touches: src/*.ts", "pattern"},
		"another folder":                      {"touches: a.txt", "touches: ../other/a.txt", "outside the project"},
		"git's own folder":                    {"touches: a.txt", "touches: .git/config", "no task may change it"},
	} {
		plan := fullPlan(strings.Replace(twoTasks, c.from, c.to, 1))
		if _, _, err := m.proposedBlueprint(plan, true); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err := m.proposedBlueprint(fullPlan(strings.Replace(twoTasks, "touches: a.txt", "touches: a.txt, My Notes/first draft.txt, src", 1)), true); err != nil {
		t.Errorf("a path with a space was refused: %v", err)
	}
}

func proposeFor(t *testing.T, m *model, plan, why string) agent.ToolResult {
	t.Helper()
	args, _ := json.Marshal(map[string]string{"plan": plan, "why": why})
	result, err := m.proposePlanTool(func(int) {}).Call(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// Once the owner approved a plan, no word of it changes without their yes, a
// check least of all: the card shows the old check beside the new one, at
// every permission level, and until then the plan stands as it was.
func TestOnlyTheOwnerChangesACheck(t *testing.T) {
	m, root := workerModel(t, fullPlan(twoTasks))
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.permissionMode = "trusted"
	plan := m.readSpec()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	if passed, out, err := m.checkTask(context.Background(), plan, plan.Tasks[0], "mrcode"); err != nil || !passed {
		t.Fatalf("%s %v", out, err)
	}
	weaker := strings.Replace(fullPlan(twoTasks), "check: git hash-object b.txt", "check: true", 1)
	if got := proposeFor(t, m, weaker, ""); !got.IsError || !strings.Contains(got.Content, "why") {
		t.Fatalf("another check came without its reason: %+v", got)
	}
	if got := proposeFor(t, m, weaker, "The check could not run."); got.IsError {
		t.Fatalf("%+v", got)
	}
	card, waiting := m.waitingDraft()
	if !waiting || !strings.Contains(card.Changes, "Task 2's check was: git hash-object b.txt\nand would be: true") {
		t.Fatalf("the owner does not see both checks: waiting %t, %q", waiting, card.Changes)
	}
	if now := m.readSpec(); now.ID != plan.ID || now.Tasks[1].Check != "git hash-object b.txt" {
		t.Fatalf("the check changed before their yes: %+v", now.Tasks[1])
	}
	if err := m.approveSpec(card.blueprint); err != nil {
		t.Fatal(err)
	}
	board, err := m.evaluateSpec(context.Background(), m.readSpec())
	if err != nil || board.Built != 1 || board.NextID != "2" || m.readSpec().Tasks[1].Check != "true" {
		t.Fatalf("%s %v", board.Summary(), err)
	}
}

// A finished task stays finished when the owner approves a plan that leaves
// it as it was, and the card opens with why the plan changed.
func TestFinishedTasksStayFinishedUnderANewPlan(t *testing.T) {
	m, root := workerModel(t, fullPlan(twoTasks))
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.width, m.height = 96, 200
	old := m.readSpec()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	if passed, out, err := m.checkTask(context.Background(), old, old.Tasks[0], "mrcode"); err != nil || !passed {
		t.Fatalf("%s %v", out, err)
	}
	revised := strings.Replace(fullPlan(twoTasks), "the second note", "the second note, in two lines", 1)
	if got := proposeFor(t, m, revised, "The second note was too short.\nIt now has two lines."); got.IsError {
		t.Fatalf("%+v", got)
	}
	card, waiting := m.waitingDraft()
	if !waiting {
		t.Fatal("the revised plan does not wait for the owner")
	}
	view := strings.Join(m.specCardView(card, 96), "\n")
	why, tasks := strings.Index(view, "The second note was too short."), strings.Index(view, "Requirements")
	if why < 0 || why > tasks || !strings.Contains(view, "changed: 2 · stay finished: 1") {
		t.Fatalf("the card does not open with why and what changed:\n%s", view)
	}
	if err := m.approveSpec(card.blueprint); err != nil {
		t.Fatal(err)
	}
	board, err := m.evaluateSpec(context.Background(), m.readSpec())
	if err != nil || board.SpecID == old.ID || board.Built != 1 || board.NextID != "2" {
		t.Fatalf("%s %v", board.Summary(), err)
	}
}

// A finished task stays finished with its own words and check. One asked for
// something else is built again: the model is told to say so, and a plan that
// ticks it anyway opens its box.
func TestAFinishedTaskIsTheOneThatWasBuilt(t *testing.T) {
	const check = "git grep --no-index -q marhaba a.txt"
	first := func(box, scope, check string) string {
		plan := strings.Replace(fullPlan(twoTasks), "- [ ] **1**", "- ["+box+"] **1**", 1)
		plan = strings.Replace(plan, "the first note", scope, 1)
		plan = strings.Replace(plan, "check: git hash-object a.txt", "check: "+check, 1)
		return strings.Replace(plan, "the second note", "the second note, longer", 1)
	}
	for name, c := range map[string]struct {
		plan, refused string
		built         int
	}{
		"ticked, as it was":         {first("x", "the first note", check), "", 1},
		"ticked, other punctuation": {first("x", "The first note.", check), "", 1},
		"ticked, other words":       {first("x", "note one, in Arabic", check), "its scope or its files", 0},
		"open, new scope":           {first(" ", "note one, signed", check), "", 0},
		"ticked, one more file":     {strings.Replace(first("x", "the first note", check), "touches: a.txt", "touches: a.txt, c.txt", 1), "its scope or its files", 0},
		"ticked, other check":       {first("x", "the first note", "git grep --no-index -q . a.txt"), "its check is not the one", 0},
	} {
		m, root := workerModel(t, strings.Replace(fullPlan(twoTasks), "check: git hash-object a.txt", "check: "+check, 1))
		m.sessionPath, m.project.StateDir = filepath.Join(m.stateDir, "session-a.json"), m.stateDir
		ctx, old := context.Background(), m.readSpec()
		m.rememberFilesAtStart(ctx, old, old.Tasks[0])
		if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("marhaba"), 0600); err != nil {
			t.Fatal(err)
		}
		if passed, out, err := m.checkTask(ctx, old, old.Tasks[0], "mrcode"); err != nil || !passed {
			t.Fatalf("%s %v", out, err)
		}
		if got := proposeFor(t, m, c.plan, "The second note is longer."); got.IsError != (c.refused != "") || !strings.Contains(got.Content, c.refused) {
			t.Fatalf("%s: %+v", name, got)
		}
		if err := m.approveSpec([]byte(c.plan)); err != nil {
			t.Fatal(err)
		}
		plan := m.readSpec()
		if board, err := m.evaluateSpec(ctx, plan); err != nil || board.Built != c.built {
			t.Fatalf("%s: %s %v", name, board.Summary(), err)
		}
		// What was built before does not prove what is asked for now.
		if name == "ticked, other words" || name == "open, new scope" {
			m.rememberFilesAtStart(ctx, plan, plan.Tasks[0])
			if passed, out, err := m.checkTask(ctx, plan, plan.Tasks[0], "mrcode"); err != nil || passed {
				t.Errorf("%s: the old work proved the new scope: %s %v", name, out, err)
			}
			if _, err := m.finalProof(ctx, plan); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if board, _ := m.evaluateSpec(ctx, plan); board.Proven != 0 {
				t.Errorf("%s: the final proof took the old work: %s", name, board.Summary())
			}
		}
	}
}

// A built task whose file is gone is open again, until it is back or its
// check passes without it.
func TestABuiltTaskWithoutItsFileIsOpenAgain(t *testing.T) {
	m, root := workerModel(t, "- [ ] **1** A\n  touches a.txt\n  scope: a\n  check: git hash-object a.txt")
	ctx, plan := context.Background(), m.readSpec()
	row := func() string {
		board, err := m.evaluateSpec(ctx, plan)
		if err != nil {
			t.Fatal(err)
		}
		return board.Rows[0].State
	}
	if passed, out, err := m.checkTask(ctx, plan, plan.Tasks[0], "mrcode"); err != nil || !passed || row() != "built" {
		t.Fatalf("%s %v %s", out, err, row())
	}
	file := filepath.Join(root, "a.txt")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if row() != "reopened" {
		t.Fatalf("the file is gone and the board says %s", row())
	}
	if err := os.WriteFile(file, []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if row() != "built" {
		t.Fatalf("the file is back and the board says %s", row())
	}
}

// A later task that moves an earlier one's file, as its own list allows, does
// not open that task again.
func TestATaskMayMoveAnEarlierTasksFile(t *testing.T) {
	m, root := workerModel(t, "- [ ] **1** A\n  touches a.txt\n  scope: a\n  check: git hash-object a.txt\n- [ ] **2** Move it\n  touches a.txt, c.txt\n  scope: a.txt becomes c.txt\n  check: git hash-object c.txt")
	ctx, plan := context.Background(), m.readSpec()
	state := func(id string) string {
		if passed, out, err := m.checkTask(ctx, plan, plan.Tasks[id[0]-'1'], "mrcode"); err != nil || !passed {
			t.Fatalf("%s %v", out, err)
		}
		board, err := m.evaluateSpec(ctx, plan)
		if err != nil {
			t.Fatal(err)
		}
		return board.Rows[0].State
	}
	if got := state("1"); got != "built" {
		t.Fatal(got)
	}
	if err := os.Rename(filepath.Join(root, "a.txt"), filepath.Join(root, "c.txt")); err != nil {
		t.Fatal(err)
	}
	if got := state("2"); got != "built" {
		t.Fatalf("task 1 is %s after task 2 moved its file", got)
	}
}

// A check that cannot run stops the work for the owner's yes; the work never
// goes on under one they have not seen.
func TestTheWorkWaitsForAChangedCheck(t *testing.T) {
	one := fullPlan("- [ ] **1** Note a\n  touches: a.txt\n  scope: the first note\n  check: git hash-object missing.txt\n")
	m, _ := workerModel(t, one)
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.project.ApproveCommand = approveAll
	registry, _ := agent.NewToolRegistry(append(m.project.Tools(), m.proposePlanTool(func(int) {}))...)
	mended, _ := json.Marshal(map[string]string{"plan": strings.Replace(one, "missing.txt", "a.txt", 1), "why": "The check named a file that is not made."})
	p := &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "w", Name: "write_file", Arguments: []byte(`{"path":"a.txt","content":"a"}`)}}}},
		{{TextDelta: "Done."}},
		{{ToolCalls: []provider.ToolCall{{ID: "p", Name: "propose_plan", Arguments: mended}}}},
		{{TextDelta: "NEEDS_OWNER: the check needs your yes."}},
	}}
	work := agent.Agent{Provider: p, Tools: registry}
	m.drivePlan(&work, m.readSpec())
	turn, err := work.RunTurn(context.Background(), nil, "write it")
	if turn.Reported || err != nil && !errors.Is(err, errRevisedPlan) {
		t.Fatalf("reported=%v err=%v", turn.Reported, err)
	}
	if now := m.readSpec(); now.Tasks[0].Check != "git hash-object missing.txt" {
		t.Fatalf("the check changed: %q", now.Tasks[0].Check)
	}
	if board, _ := m.evaluateSpec(context.Background(), m.readSpec()); !board.Pending || !m.revisedPlanWaits() {
		t.Fatal("the work did not wait for the owner: " + board.Summary())
	}
	// Another conversation does not build on it either, and shows the same card.
	first := m.sessionPath
	// Not even the one where the plan being replaced was approved, whose own
	// draft is still there.
	old := m.sessionPath[:len(m.sessionPath)-len("a.json")] + "c.json"
	for end, text := range map[string]string{".draft.md": one, ".plan": m.readSpec().ID} {
		if err := os.WriteFile(old+end, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m.sessionPath = old
	if !m.revisedPlanWaits() {
		t.Fatal("the conversation that approved the old plan goes on building it")
	}
	m.sessionPath, m.sessionPlan = filepath.Join(m.stateDir, "session-b.json"), ""
	card, waits := m.waitingPlan()
	if !waits || !m.revisedPlanWaits() {
		t.Fatal("another conversation goes on with the plan being replaced")
	}
	if err := m.approveSpec(card.blueprint); err != nil {
		t.Fatal(err)
	}
	if m.revisedPlanWaits() || m.readSpec().Tasks[0].Check != "git hash-object a.txt" {
		t.Fatal("the yes in another conversation did not hold")
	}
	for _, m.sessionPath = range []string{first, old} {
		if m.draftWaits() {
			t.Fatal("what was answered in one conversation still waits in " + m.sessionPath)
		}
	}
}

// The yes given where the old plan was approved leaves nothing waiting there.
func TestARevisionAnsweredWhereTheOldPlanWas(t *testing.T) {
	one := fullPlan("- [ ] **1** Note a\n  touches: a.txt\n  scope: the first note\n  check: git hash-object a.txt\n")
	m, _ := projectWithPlan(t, "")
	if err := m.saveSession([]provider.Message{{Role: "user", Content: "Make it."}}); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(m.keepDraft(one), m.approveSpec([]byte(one))); err != nil {
		t.Fatal(err)
	}
	first := m.sessionPath
	m.sessionPath = filepath.Join(m.stateDir, "session-other.json")
	if err := m.keepDraft(strings.Replace(one, "the first note", "another note", 1)); err != nil {
		t.Fatal(err)
	}
	m.sessionPath = first
	card, waits := m.waitingPlan()
	if !waits {
		t.Fatal("the revision does not wait where the old plan was approved")
	}
	if err := m.approveSpec(card.blueprint); err != nil {
		t.Fatal(err)
	}
	if m.draftWaits() || m.revisedPlanWaits() {
		t.Fatal("the old plan waits again after its revision was approved")
	}
	// A box ticked for work that is not built is opened at the yes, and the
	// draft is answered all the same.
	ticked := strings.Replace(strings.Replace(one, "the first note", "a third note", 1), "- [ ] **1**", "- [x] **1**", 1)
	if err := errors.Join(m.keepDraft(ticked), m.approveSpec([]byte(ticked))); err != nil || fileReadable(first+".draft.md") {
		t.Fatalf("an approved draft stays behind: %v", err)
	}
	// Two conversations revise: the newer one waits, and one answer is enough.
	drafts := func() []string { found, _ := filepath.Glob(filepath.Join(m.stateDir, "*.draft.md")); return found }
	for _, chat := range []string{"session-x.json", "session-y.json"} {
		m.sessionPath = filepath.Join(m.stateDir, chat)
		if err := m.keepDraft(strings.Replace(one, "the first note", "a note from "+chat, 1)); err != nil {
			t.Fatal(err)
		}
	}
	m.sessionPath = first
	if card, waits := m.waitingPlan(); !waits || !strings.Contains(string(card.blueprint), "session-y") || len(drafts()) != 1 {
		t.Fatalf("the newer revision is not the one that waits: %v", drafts())
	}
	if err := m.setAside(""); err != nil || m.draftWaits() || len(drafts()) != 0 {
		t.Fatalf("a no left something waiting: %v %v", drafts(), err)
	}
}

// A release before 1.6 left the approved draft in its conversation. Opened
// again, that conversation follows the revision approved elsewhere since.
func TestAnApprovedDraftOfAnOlderReleaseNeverWaits(t *testing.T) {
	one := fullPlan("- [ ] **1** Note a\n  touches: a.txt\n  scope: the first note\n  check: git hash-object a.txt\n")
	m, _ := projectWithPlan(t, one)
	first, old := m.sessionPath, m.readSpec().ID
	m.sessionPath = filepath.Join(m.stateDir, "session-other.json")
	if err := m.approveSpec([]byte(strings.Replace(one, "the first note", "another note", 1))); err != nil {
		t.Fatal(err)
	}
	for end, text := range map[string]string{".draft.md": one, ".plan": old} {
		if err := os.WriteFile(first+end, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Remove(m.beginPath("revision"))
	m.sessionPath = first
	m.restoreSessionPlan()
	// What a work turn does as it links the conversation to the open plan.
	if err := os.WriteFile(first+".plan", []byte(m.readSpec().ID), 0600); err != nil {
		t.Fatal(err)
	}
	if m.draftReady || m.draftWaits() {
		t.Fatal("the old plan is offered again")
	}
	// Approving something else leaves a draft nobody answered.
	if err := errors.Join(m.closePlan("done"), m.keepDraft(strings.Replace(one, "the first note", "an unanswered note", 1)), m.approveSpec([]byte(one))); err != nil {
		t.Fatal(err)
	}
	if !fileReadable(first + ".draft.md") {
		t.Fatal("a draft nobody answered is gone")
	}
}

// A check seen to fail without its task's work stays seen, through later tasks
// and a revised plan.
func TestACheckSeenFailingStaysSeen(t *testing.T) {
	m, root := workerModel(t, fullPlan(twoTasks))
	plan := m.readSpec()
	task := plan.Tasks[0]
	passTask(t, m, plan.ID, task.ID)
	one := 1
	data, _ := json.Marshal(withoutWork{Workspace: m.project.Workspace(context.Background()), Check: task.Check, Baseline: "kept", ExitCode: &one})
	if err := writeState(m.withoutWorkPath(plan.ID, task.ID), data, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "later.txt"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if !m.failedWithoutWork(plan.ID, task) {
		t.Fatal("a later task made it unseen")
	}
	revised := plan
	revised.ID = "revised"
	m.carryProof(plan, revised, nil)
	if !m.failedWithoutWork(revised.ID, task) {
		t.Fatal("a revised plan made it unseen")
	}
}

// What the last look found to mend waits for the owner with the plan still
// open, so approving it keeps every finished task finished.
func TestAPlanWithSomethingToMendStaysOpen(t *testing.T) {
	m, root := workerModel(t, fullPlan(twoTasks))
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	old := m.readSpec()
	if err := os.WriteFile(m.sessionPath+".plan", []byte(old.ID), 0600); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		if passed, out, err := m.checkTask(context.Background(), old, old.Tasks[i], "mrcode"); err != nil || !passed {
			t.Fatalf("%s %v", out, err)
		}
	}
	if final, err := m.finalProof(context.Background(), old); err != nil {
		t.Fatal(final, err)
	}
	mend := twoTasks + "- [ ] **3** Mend the overlap\n  needs: 2\n  touches: c.txt\n  scope: names and amounts apart\n  check: git hash-object c.txt\n"
	if got := proposeFor(t, m, fullPlan(mend), "Names and amounts overlap."); got.IsError {
		t.Fatalf("%+v", got)
	}
	j, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	turn := agent.Turn{Reported: true, AssistantText: "One thing to mend."}
	var runErr error
	m.finishPlan(context.Background(), j, &turn, &runErr)
	if !errors.Is(runErr, errRevisedPlan) || j.board.Closed || j.board.Pending {
		t.Fatalf("closed=%v pending=%v err=%v", j.board.Closed, j.board.Pending, runErr)
	}
	m.working = true
	m.width, m.height = 96, 60
	next, _ := m.Update(turnDoneMsg{turn: turn, err: runErr, board: j.board, taskStatus: j.board.Summary()})
	after := next.(*model)
	if !after.planReviewOpen() || !after.blueprintLocked {
		t.Fatalf("the card did not open on the open plan: card=%v locked=%v", after.planReviewOpen(), after.blueprintLocked)
	}
	if view := ansi.Strip(after.View()); !strings.Contains(view, "Waiting for you") || strings.Contains(view, "Stopped") {
		t.Fatalf("the header does not say who is waited for:\n%s", view)
	}
	if err := after.approveSpec(after.specCard.blueprint); err != nil {
		t.Fatal(err)
	}
	board, err := after.evaluateSpec(context.Background(), after.readSpec())
	if err != nil || board.Built != 2 || board.NextID != "3" {
		t.Fatalf("%s %v", board.Summary(), err)
	}
}

// Left as it is, the finished plan closes and the change that waited is gone.
func TestClosingAsItIsDropsTheWaitingChange(t *testing.T) {
	m, root := workerModel(t, fullPlan(twoTasks))
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.width, m.height = 96, 60
	plan := m.readSpec()
	for i, name := range []string{"a.txt", "b.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		if passed, out, err := m.checkTask(context.Background(), plan, plan.Tasks[i], "mrcode"); err != nil || !passed {
			t.Fatalf("%s %v", out, err)
		}
	}
	if final, err := m.finalProof(context.Background(), plan); err != nil {
		t.Fatal(final, err)
	}
	if got := proposeFor(t, m, strings.Replace(fullPlan(twoTasks), "the second note", "the second note, longer", 1), "It was short."); got.IsError {
		t.Fatalf("%+v", got)
	}
	if _, waiting := m.waitingDraft(); !waiting {
		t.Fatal("nothing waits")
	}
	m.handleClose()
	if _, waiting := m.waitingDraft(); waiting || m.planReviewOpen() || m.readSpec().ID != "" {
		t.Fatalf("the change still waits after /close:\n%s", m.transcript)
	}
}

// In a project of several apps a check runs inside one app's folder, so its
// files are looked for there; a file no folder has is still named.
func TestPlanHintsLookInsideTheAppTheCheckRunsIn(t *testing.T) {
	m := testModel()
	m.root = t.TempDir()
	if err := os.MkdirAll(filepath.Join(m.root, "apps/shop/test"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.root, "apps/shop/test/cart.test.ts"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	task := spec.Task{ID: "1", Touches: []string{"apps/shop/src/cart.ts", "apps/shop/test/new.test.ts"}, Scope: "change `src/cart.ts`"}
	for check, want := range map[string]string{
		"pnpm --filter @demo/shop exec tsx test/cart.test.ts": "",
		"cd apps/shop && npx tsx test/new.test.ts":            "",
		"npx tsx test/cart.test.ts":                           "test/cart.test.ts, which is not in the project root",
		"pnpm --filter @demo/shop exec tsx test/gone.test.ts": "test/gone.test.ts, which is not in the project root",
	} {
		task.Check = check
		got := m.planHints(spec.Spec{Tasks: []spec.Task{task}}, "")
		if want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("%s\ngot %q, want %q", check, got, want)
		}
	}
	task.Check, task.Scope = "", "change `src/price.ts`"
	if got := m.planHints(spec.Spec{Tasks: []spec.Task{task}}, ""); !strings.Contains(got, "src/price.ts, which its touches leave out") {
		t.Errorf("a file the task may not touch was not named: %q", got)
	}
}

// A revision may not silently add a file or a whole subtree.
func TestPlanExpansionWaitsForApproval(t *testing.T) {
	for _, path := range []string{"shared.txt", "docs/guide"} {
		m, _ := workerModel(t, fullPlan(twoTasks))
		m.sessionPath = filepath.Join(m.stateDir, "session-x.json")
		revised := strings.Replace(fullPlan(twoTasks), "touches: a.txt", "touches: a.txt, "+path, 1)
		if result := proposeFor(t, m, revised, "Also update the guide."); result.IsError {
			t.Fatal(result)
		}
		if _, waiting := m.waitingDraft(); !waiting || m.readSpec().Tasks[0].AllowsPath(path+"/other.txt") || m.readSpec().Tasks[0].AllowsPath(path) {
			t.Fatalf("%s added without approval", path)
		}
	}
}

// A check an earlier version wrote itself was never approved by the owner: it
// runs as any command does, by the owner's permission level.
func TestACheckTheOwnerNeverSawGoesByTheirLevel(t *testing.T) {
	m, root := workerModel(t, fullPlan(twoTasks))
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	var asked []string
	m.project.ApproveCommand = func(_ context.Context, _, detail string) (bool, error) {
		asked = append(asked, detail)
		return true, nil
	}
	plan := m.readSpec()
	for _, mended := range []bool{false, true} {
		if mended {
			if err := writeState(m.mendedPath(plan.ID), []byte("git hash-object a.txt\n"), false); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := m.checkTask(context.Background(), plan, plan.Tasks[0], "mrcode"); err != nil || len(asked) > 0 != mended {
			t.Fatalf("mended %t: asked %q, %v", mended, asked, err)
		}
	}
}

// A plan with several faults hears them all in one answer, so one new version
// can mend them.
func TestAPlanHearsEveryFaultAtOnce(t *testing.T) {
	m, root := workerModel(t, "")
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	m.sessionPath = filepath.Join(m.stateDir, "session-1.json")
	chose(t, m, fullPlanKind)
	plan := fullPlan(strings.NewReplacer("git hash-object a.txt", "cat .e* | grep -q .", "touches: b.txt", "touches: ../b.txt", "scope: the second note\n", "").Replace(twoTasks))
	plan = strings.Replace(plan, "## Design\n- Plain files, nothing else changes.\n- **Approved data:** —\n", "## Design\n", 1)
	got := callTool(t, m.proposePlanTool(func(int) { t.Error("saved") }), map[string]any{"plan": plan, "straight": "two small notes", "unknown": []string{}, "can_undo": true, "undo": "git"}).Content
	for _, want := range []string{"a Design part", "can never run", "task 2 has no 'scope:' line", "outside the project"} {
		if !strings.Contains(got, want) {
			t.Errorf("not told of %q:\n%s", want, got)
		}
	}
}

// A plan's command that reads data nobody approved is pointed at, also when a
// script it starts reads it.
func TestDataAPlanReadsAndDoesNotNameIsPointedAt(t *testing.T) {
	m, root := workerModel(t, oneNote)
	m.setProjectKind("data", "owner", "")
	for name, text := range map[string]string{"sales.csv": "a,b\n", "read.py": "open('sales.csv')\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	plan := spec.Spec{Tasks: []spec.Task{{ID: "1", Check: "python3 read.py", Touches: []string{"a.txt"}}}}
	if got := m.unlistedData(plan, ""); len(got) != 1 || !strings.Contains(got[0], "sales.csv") {
		t.Fatalf("%q", got)
	}
	if got := m.unlistedData(plan, "# X\n## Design\n- Approved data: `sales.csv`\n"); len(got) != 0 {
		t.Fatalf("named, and still pointed at: %q", got)
	}
}

// What the owner decided themself goes on to the plan that replaces this one.
func TestWhatTheOwnerClosedStaysClosed(t *testing.T) {
	m, _ := workerModel(t, oneNote)
	old := m.readSpec()
	if err := writeState(m.decidedPath(old.ID), []byte("- the wide logo\n"), false); err != nil {
		t.Fatal(err)
	}
	m.carryProof(old, spec.Spec{ID: "next"}, nil)
	if got := m.ownerDecided("next"); !strings.Contains(got, "the wide logo") {
		t.Fatalf("%q", got)
	}
}

// One wrong line is one line sent: the rest of the plan stays as it was, and
// words that are not there, or there twice, change nothing.
func TestAPlanIsCorrectedByItsLines(t *testing.T) {
	m, _ := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "s.json")
	if _, err := m.pieceSent("plan", "", false, wordChanges{{"a", "b"}}); err == nil {
		t.Fatal("changed a plan that was never sent")
	}
	whole := "one line\ntwo line\nthree\n"
	if got, err := m.pieceSent("plan", whole, false, nil); err != nil || got != whole {
		t.Fatalf("%q %v", got, err)
	}
	for _, sent := range []string{`[{"old":"two line","new":"2"}]`, `{"old":"two line","new":"2"}`, `"[{\"old\":\"two line\",\"new\":\"2\"}]"`} {
		var changes wordChanges
		if err := json.Unmarshal([]byte(sent), &changes); err != nil {
			t.Fatal(sent, err)
		}
		m.keepSent("plan", sentPiece{m.sessionPath, "", whole})
		if got, err := m.pieceSent("plan", "", false, changes); err != nil || got != "one line\n2\nthree\n" {
			t.Fatalf("%s: %q %v", sent, got, err)
		}
	}
	// Sent once more, what is in already is not refused and not made twice.
	for old, text := range map[string]string{"two line": "2", "three": "three and four"} {
		m.keepSent("plan", sentPiece{m.sessionPath, "", whole})
		want := strings.Replace(whole, old, text, 1)
		for range 2 {
			if got, err := m.pieceSent("plan", "", false, wordChanges{{old, text}}); err != nil || got != want {
				t.Fatalf("%q sent again: %q %v", text, got, err)
			}
		}
	}
	// Spaces no one sees at the end of a line do not refuse it.
	m.keepSent("plan", sentPiece{m.sessionPath, "", "one  \ntwo\nthree\n"})
	if got, err := m.pieceSent("plan", "", false, wordChanges{{"one\ntwo", "1"}}); err != nil || got != "1\nthree\n" {
		t.Fatalf("%q %v", got, err)
	}
	m.keepSent("plan", sentPiece{m.sessionPath, "", whole})
	for _, old := range []string{"line", "four", ""} {
		if _, err := m.pieceSent("plan", "", false, wordChanges{{"three", "3"}, {old, "x"}}); err == nil {
			t.Fatalf("%q was taken", old)
		}
	}
	if m.lastPiece("plan", "") != whole {
		t.Fatal("a refused change was kept in part")
	}
	if got, err := m.pieceSent("plan", "", true, nil); err != nil || got != whole {
		t.Fatalf("the last one, unchanged: %q %v", got, err)
	}
	m.sessionPath = "another chat"
	if m.lastPiece("plan", "") != "" {
		t.Fatal("another chat's plan was changed")
	}
}

// A set of changes with one bad line: what fits goes in and shows in the
// owner's card, the bad line comes back with its reason, and the next
// correction is accepted against what the owner sees. The same for the study
// and the design, and a piece refused whole is never the base of a change.
func TestWhatFitsOfAChangeGoesIn(t *testing.T) {
	changesOf := func(changes ...[2]string) []map[string]string {
		var list []map[string]string
		for _, one := range changes {
			list = append(list, map[string]string{"old": one[0], "new": one[1]})
		}
		return list
	}
	m, _ := workerModel(t, fullPlan(twoTasks))
	m.setProjectKind("app", "owner", "")
	judged(t, m)
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	plan := m.proposePlanTool(func(int) {})
	change := func(changes ...[2]string) agent.ToolResult {
		return callTool(t, plan, map[string]any{"changes": changesOf(changes...), "why": "She speaks and does not type.", "unknown": []string{}, "can_undo": true, "undo": "git"})
	}
	if got := change([2]string{"the second note", "a spoken note"}, [2]string{"not in the plan", "x"}); !got.IsError || !strings.Contains(got.Content, `"not in the plan"`) {
		t.Fatalf("the bad line is not named: %s", got.Content)
	}
	card, waiting := m.waitingDraft()
	if !waiting || !strings.Contains(string(card.blueprint), "a spoken note") || strings.Contains(string(card.blueprint), "the second note") {
		t.Fatalf("what fits is not on the card: %s", card.blueprint)
	}
	if got := change([2]string{"the first note", "a typed note"}); got.IsError {
		t.Fatalf("the next correction was refused: %s", got.Content)
	}
	if card, _ = m.waitingDraft(); !strings.Contains(string(card.blueprint), "a spoken note") || !strings.Contains(string(card.blueprint), "a typed note") {
		t.Fatalf("the next correction did not build on the card: %s", card.blueprint)
	}
	whole := map[string]any{"plan": strings.Replace(fullPlan(twoTasks), "touches: a.txt", "touches: ../a.txt", 1), "why": "She speaks.", "unknown": []string{}, "can_undo": true, "undo": "git"}
	if got := callTool(t, plan, whole); !got.IsError || !strings.Contains(got.Content, "outside the project") {
		t.Fatalf("%s", got.Content)
	}
	if got := change([2]string{"Note b", "Note two"}); got.IsError {
		t.Fatalf("a plan refused whole became the base: %s", got.Content)
	}
	if card, _ = m.waitingDraft(); !strings.Contains(string(card.blueprint), "Note two") || strings.Contains(string(card.blueprint), "../a.txt") {
		t.Fatalf("the refused plan was kept: %s", card.blueprint)
	}

	m2, _ := workerModel(t, "")
	m2.setProjectKind("app", "owner", "")
	judged(t, m2)
	if err := m2.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	begin := m2.proposeBeginTools(true, func(string) {})
	study, design := begin[0], begin[1]
	if got := callTool(t, study, map[string]string{"text": sampleStudy}); got.IsError {
		t.Fatal(got.Content)
	}
	if got := callTool(t, study, map[string]any{"changes": changesOf([2]string{"the slow voice was settled", "the slow voice was chosen"}, [2]string{"not in the study", "x"})}); !got.IsError || !strings.Contains(got.Content, `"not in the study"`) {
		t.Fatalf("the study's bad line is not named: %s", got.Content)
	}
	if text := m2.beginText("study.draft.md"); !strings.Contains(text, "the slow voice was chosen") || strings.Contains(text, "the slow voice was settled") {
		t.Fatalf("what fits is not in the study the owner sees: %s", text)
	}
	if got := callTool(t, study, map[string]any{"changes": changesOf([2]string{"the day still shows", "the day still stands"})}); got.IsError {
		t.Fatalf("the study's next correction was refused: %s", got.Content)
	}
	if text := m2.beginText("study.draft.md"); !strings.Contains(text, "the slow voice was chosen") || !strings.Contains(text, "the day still stands") {
		t.Fatalf("the study's next correction did not build on the draft: %s", text)
	}
	card, waiting = m2.waitingDraft()
	if !waiting || card.Kind != "study" {
		t.Fatalf("%+v", card)
	}
	m2.specCard, m2.draftReady = &card, true
	m2.approvePlanCard(false)
	if _, err := m2.choose(fullPlanKind); err != nil {
		t.Fatal(err)
	}
	if got := callTool(t, design, map[string]string{"text": sampleDesign}); got.IsError {
		t.Fatal(got.Content)
	}
	if got := callTool(t, design, map[string]any{"changes": changesOf([2]string{"Black on white.", "White on black."}, [2]string{"not in the design", "x"})}); !got.IsError || !strings.Contains(got.Content, `"not in the design"`) {
		t.Fatalf("the design's bad line is not named: %s", got.Content)
	}
	if text := m2.beginText("design.draft.md"); !strings.Contains(text, "White on black.") || strings.Contains(text, "Black on white.") {
		t.Fatalf("what fits is not in the design the owner sees: %s", text)
	}
	if got := callTool(t, design, map[string]any{"changes": changesOf([2]string{"The one page.", "The one page, and its voice."})}); got.IsError {
		t.Fatalf("the design's next correction was refused: %s", got.Content)
	}
	if text := m2.beginText("design.draft.md"); !strings.Contains(text, "White on black.") || !strings.Contains(text, "The one page, and its voice.") {
		t.Fatalf("the design's next correction did not build on the draft: %s", text)
	}
}

// A task the final proof opened only for what ships has nothing to build once
// the plan tells that differently; one whose own check failed stays open.
func TestAShippingLineSendsNoCoder(t *testing.T) {
	for _, c := range []struct{ ships, broken, built bool }{{true, false, true}, {false, false, false}, {true, true, false}} {
		m, _ := workerModel(t, oneNote)
		old, zero := m.readSpec(), 0
		task := old.Tasks[0]
		note := func(status, by string, code *int) {
			if err := m.recordExecution(provider.Execution{Plan: old.ID, Task: task.ID, Command: task.Check, Status: status, By: by, ExitCode: code, ProofVersion: currentProofVersion}); err != nil {
				t.Fatal(err)
			}
		}
		note("passed", "mrcode", &zero)
		if c.broken {
			one := 1
			note("failed", "final", &one)
		}
		note(reopenedStatus, "final", nil)
		revised := old
		revised.ID = "next"
		m.carryProof(old, revised, nil, c.ships)
		if run, ran, _ := m.lastCheck("next", task.ID); (ran && run.Status == "passed") != c.built {
			t.Errorf("%+v: %t %s", c, ran, run.Status)
		}
	}
}

// A corrected line is followed to what it touches: what it took away and still
// stands elsewhere, in the plan or in the approved design, is shown.
func TestAChangedLineIsFollowedToWhatItTouches(t *testing.T) {
	m, _ := workerModel(t, "")
	putFile(t, m.stateDir, "start/design.md", "## Parts\nThe build writes dist/app.js for D1.\nNothing else.")
	whole := "touches: out/app.js\ncheck: node dist/app.js\nscope: small\n"
	got := m.stillSaid("plan", whole, wordChanges{{"touches: dist/app.js", "touches: out/app.js"}})
	for _, want := range []string{"dist/app.js · design: The build writes", "dist/app.js · plan: check: node"} {
		if !strings.Contains(got, want) {
			t.Errorf("not followed to %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "small") || strings.Contains(got, "Nothing else") {
		t.Errorf("lines it does not touch: %s", got)
	}
	if got := m.stillSaid("plan", whole, wordChanges{{"scope: tiny", "scope: small"}}); got != "" {
		t.Errorf("nothing it touches: %s", got)
	}
}

// A check written as a sentence is told when the plan is made, not when it runs.
func TestACheckThatIsASentenceIsTold(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the word is looked up by a Unix shell")
	}
	m, _ := workerModel(t, "")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "installed-later"), []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for check, told := range map[string]bool{"oneword: git status": true, "installed-later --all": false, "git status": false, "cd . && git status": false, "A=1 git status": false, "! git status": false} {
		got := m.planHints(spec.Spec{Tasks: []spec.Task{{ID: "1", Check: check}}}, "")
		if strings.Contains(got, "no such program") != told {
			t.Errorf("%q: %s", check, got)
		}
	}
}

// A check written in words is told also when its first word is a program.
func TestACheckInWordsIsASentence(t *testing.T) {
	for check, sentence := range map[string]bool{
		"make sure the page opens":                       true,
		"open the page and see that it works.":           true,
		"make sure the sign-in page opens":               true,
		"make sure the page shows 3 items":               true,
		"make sure it works":                             true,
		"make lint test build docs":                      false,
		"go test ./...":                                  false,
		"npm run build":                                  false,
		`git grep -q "the page and the menu" index.html`: false,
		"pytest tests -k the and a":                      false,
	} {
		if isSentence(check) != sentence {
			t.Errorf("%q: %t", check, !sentence)
		}
	}
}

// The same on Windows, where its own shell looks the word up.
func TestWindowsKnowsItsPrograms(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell looks the word up")
	}
	m, _ := workerModel(t, "")
	for check, missing := range map[string]bool{"oneword: git status": true, "git status": false, "Get-ChildItem": false, "if ($true) { git status }": false} {
		if got := m.project.NoProgram(t.Context(), check); (got != "") != missing {
			t.Errorf("%q: %q", check, got)
		}
	}
}
