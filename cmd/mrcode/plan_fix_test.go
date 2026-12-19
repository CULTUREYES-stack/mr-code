package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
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
	m, _ := workerModel(t, "")
	for name, c := range map[string]struct{ from, to, want string }{
		"a pattern that could match a secret": {"git hash-object a.txt", "find dist -path '*_expo/static/js/*' | grep -q .", "can never run"},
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

// Mr. Code mends its own check alone, the owner is told, and the
// other tasks keep their proof; everything else waits for the owner.
func TestOnlyWhatTheOwnerGetsNeedsTheirYes(t *testing.T) {
	m, root := workerModel(t, fullPlan(twoTasks))
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	var said []string
	m.notify = func(text string) { said = append(said, text) }
	plan := m.readSpec()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	if passed, out, err := m.checkTask(context.Background(), plan, plan.Tasks[0], "mrcode"); err != nil || !passed {
		t.Fatalf("%s %v", out, err)
	}
	mended := strings.Replace(fullPlan(twoTasks), "check: git hash-object b.txt", "check: git hash-object -- b.txt", 1)
	result := proposeFor(t, m, mended, "")
	if result.IsError || !strings.Contains(result.Content, "needs no approval") {
		t.Fatalf("%+v", result)
	}
	if _, waiting := m.waitingDraft(); waiting {
		t.Fatal("a correction of the plan's own check opened the card")
	}
	if now := m.readSpec(); now.ID != plan.ID || now.Tasks[1].Check != "git hash-object -- b.txt" || now.Tasks[1].AllowsPath("docs/b.md") {
		t.Fatalf("the open plan was not mended: %+v", now.Tasks[1])
	}
	if len(said) == 0 || !strings.Contains(strings.Join(said, "\n"), "was `git hash-object b.txt` and is now") {
		t.Fatalf("the owner was not told: %q", said)
	}
	board, err := m.evaluateSpec(context.Background(), m.readSpec())
	if err != nil || board.Built != 1 || board.NextID != "2" {
		t.Fatalf("%s %v", board.Summary(), err)
	}
	// Each of these changes what the owner gets, or opens too much.
	for name, changed := range map[string]string{
		"a requirement": strings.Replace(mended, "The work is done as asked.", "Half the work is done.", 1),
		"a scope":       strings.Replace(mended, "the second note", "no note", 1),
		"a task less":   mended[:strings.Index(mended, "- [ ] **2**")],
		"everything":    strings.Replace(mended, "touches: b.txt", "touches: ., b.txt", 1),
		"a whole area":  strings.Replace(mended, "touches: b.txt", "touches: src, b.txt", 1),
		"a rules file":  strings.Replace(mended, "touches: b.txt", "touches: AGENTS.md, b.txt", 1),
		"a file taken":  strings.Replace(mended, "touches: b.txt", "touches: other.txt", 1),
	} {
		if _, _, ok := ownCorrection(mended, changed); ok {
			t.Errorf("%s was changed without the owner", name)
		}
	}
	if got := proposeFor(t, m, strings.Replace(mended, "the second note", "no note", 1), ""); !got.IsError || !strings.Contains(got.Content, "why") {
		t.Fatalf("a revised plan came without its reason: %+v", got)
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

// A finished task left ticked stays finished when only its words changed; one
// written open under a new scope, or ticked with another check, is work again.
func TestAFinishedTaskInOtherWordsStaysFinished(t *testing.T) {
	first := func(box, scope, check string) string {
		plan := strings.Replace(fullPlan(twoTasks), "- [ ] **1**", "- ["+box+"] **1**", 1)
		plan = strings.Replace(plan, "the first note", scope, 1)
		plan = strings.Replace(plan, "check: git hash-object a.txt", "check: "+check, 1)
		return strings.Replace(plan, "the second note", "the second note, longer", 1)
	}
	for name, c := range map[string]struct {
		plan, says string
		built      int
	}{
		"ticked, other words":   {first("x", "note one", "git hash-object a.txt"), "changed: 2 · stay finished: 1 · finished, only reworded: 1", 1},
		"open, new scope":       {first(" ", "note one, signed", "git hash-object a.txt"), "changed: 1, 2", 0},
		"ticked, one more file": {strings.Replace(first("x", "note one", "git hash-object a.txt"), "touches: a.txt", "touches: a.txt, c.txt", 1), "changed: 1, 2", 0},
		"ticked, other check":   {first("x", "the first note", "git hash-object ./a.txt"), "changed: 1, 2", 0},
	} {
		m, root := workerModel(t, fullPlan(twoTasks))
		m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
		old := m.readSpec()
		if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0600); err != nil {
			t.Fatal(err)
		}
		if passed, out, err := m.checkTask(context.Background(), old, old.Tasks[0], "mrcode"); err != nil || !passed {
			t.Fatalf("%s %v", out, err)
		}
		got := proposeFor(t, m, c.plan, "The second note is longer.")
		if got.IsError || !strings.Contains(got.Content, "("+c.says+")") {
			t.Fatalf("%s: %+v", name, got)
		}
		if err := m.approveSpec([]byte(c.plan)); err != nil {
			t.Fatal(err)
		}
		if board, err := m.evaluateSpec(context.Background(), m.readSpec()); err != nil || board.Built != c.built {
			t.Fatalf("%s: %s %v", name, board.Summary(), err)
		}
	}
}

// Work goes on under the mended check in the same turn.
func TestTheWorkFollowsAMendedCheck(t *testing.T) {
	one := fullPlan("- [ ] **1** Note a\n  touches: a.txt\n  scope: the first note\n  check: git hash-object missing.txt\n")
	m, _ := workerModel(t, one)
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.project.ApproveCommand = approveAll
	registry, _ := agent.NewToolRegistry(append(m.project.Tools(), m.proposePlanTool(func(int) {}))...)
	mended, _ := json.Marshal(map[string]string{"plan": strings.Replace(one, "missing.txt", "a.txt", 1)})
	p := &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "w", Name: "write_file", Arguments: []byte(`{"path":"a.txt","content":"a"}`)}}}},
		{{TextDelta: "Done."}},
		{{ToolCalls: []provider.ToolCall{{ID: "p", Name: "propose_plan", Arguments: mended}}}},
		{{TextDelta: "The check is mended."}},
		{{TextDelta: "The note is written."}},
	}}
	work := agent.Agent{Provider: p, Tools: registry}
	m.drivePlan(&work, m.readSpec())
	turn, err := work.RunTurn(context.Background(), nil, "write it")
	if err != nil || !turn.Reported {
		t.Fatalf("reported=%v err=%v", turn.Reported, err)
	}
	if board, _ := m.evaluateSpec(context.Background(), m.readSpec()); board.Pending {
		t.Fatal(board.Summary())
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
		got := m.planHints(spec.Spec{Tasks: []spec.Task{task}})
		if want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("%s\ngot %q, want %q", check, got, want)
		}
	}
	task.Check, task.Scope = "", "change `src/price.ts`"
	if got := m.planHints(spec.Spec{Tasks: []spec.Task{task}}); !strings.Contains(got, "src/price.ts, which its touches leave out") {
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

// A check Mr. Code wrote itself was never approved by the owner: it runs as
// any command does, by the owner's permission level, and asks at theirs.
func TestAMendedCheckGoesByTheOwnersLevel(t *testing.T) {
	one := fullPlan("- [ ] **1** Note a\n  touches: a.txt\n  scope: the first note\n  check: git hash-object missing.txt\n")
	m, _ := workerModel(t, one)
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	var asked []string
	m.project.ApproveCommand = func(_ context.Context, _, detail string) (bool, error) {
		asked = append(asked, detail)
		return true, nil
	}
	registry, _ := agent.NewToolRegistry(append(m.project.Tools(), m.proposePlanTool(func(int) {}))...)
	mended, _ := json.Marshal(map[string]string{"plan": strings.Replace(one, "missing.txt", "a.txt", 1)})
	p := &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "w", Name: "write_file", Arguments: []byte(`{"path":"a.txt","content":"a"}`)}}}},
		{{TextDelta: "Done."}},
		{{ToolCalls: []provider.ToolCall{{ID: "p", Name: "propose_plan", Arguments: mended}}}},
		{{TextDelta: "The check is mended."}},
		{{TextDelta: "The note is written."}},
	}}
	work := agent.Agent{Provider: p, Tools: registry}
	m.drivePlan(&work, m.readSpec())
	if _, err := work.RunTurn(context.Background(), nil, "write it"); err != nil {
		t.Fatal(err)
	}
	if !m.mendedCheck(m.readSpec().ID, "git hash-object a.txt") || m.mendedCheck(m.readSpec().ID, "git hash-object missing.txt") {
		t.Fatal("the mended check was not kept apart")
	}
	if !slices.ContainsFunc(asked, func(detail string) bool { return strings.Contains(detail, "git hash-object a.txt") }) {
		t.Fatalf("the mended check ran without the owner's level: %q", asked)
	}
	if slices.ContainsFunc(asked, func(detail string) bool { return strings.Contains(detail, "git hash-object missing.txt") }) {
		t.Fatalf("the approved check asked again: %q", asked)
	}
}
