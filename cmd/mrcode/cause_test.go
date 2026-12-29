package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

// failTask records a failed check of a task on files of its own.
func failTask(t *testing.T, m *model, task spec.Task, workspace string) {
	t.Helper()
	code := 1
	if err := m.recordExecution(provider.Execution{Plan: m.readSpec().ID, Task: task.ID, Command: task.Check, Status: "failed", Said: "want en, got fr", ExitCode: &code, Workspace: workspace, ProofVersion: currentProofVersion}); err != nil {
		t.Fatal(err)
	}
}

// causeModel is an open plan of one task that rests on D1, with its approved
// study and design.
func causeModel(t *testing.T) (*model, string) {
	t.Helper()
	m, root := workerModel(t, fullPlan("- [ ] **1** Change it\n  touches: locale.json\n  scope: D1, K1\n  check: git hash-object locale.json\n"))
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.project.StateDir = m.stateDir
	m.project.ApproveCommand = approveAll
	m.setProjectKind("service", "owner", "")
	for name, text := range map[string]string{"study.md": sampleStudy, "design.md": serviceDesign} {
		if err := writeState(m.beginPath(name), []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}
	return m, root
}

// tryWrite lets a model at work send one write, and reports what came back and
// whether the file is there.
func tryWrite(t *testing.T, m *model, root string) (string, bool) {
	t.Helper()
	registry, err := agent.NewToolRegistry(m.workToolset()...)
	if err != nil {
		t.Fatal(err)
	}
	p := &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "w", Name: "write_file", Arguments: []byte(`{"path":"locale.json","content":"{}"}`)}}}},
		{{TextDelta: "NEEDS_OWNER: which one?"}},
	}}
	work := agent.Agent{Provider: p, Tools: registry}
	m.drivePlan(&work, m.readSpec())
	turn, _ := work.RunTurn(context.Background(), nil, "go on")
	said := ""
	for _, message := range turn.Messages {
		said += message.Content + "\n"
	}
	_, err = os.Stat(filepath.Join(root, "locale.json"))
	_ = os.Remove(filepath.Join(root, "locale.json"))
	return said, err == nil
}

// A check that failed twice on changed files is not simply built again: Main
// first says where the fault is, with the design's own words in front of it.
func TestAFailingCheckIsGivenACause(t *testing.T) {
	m, root := causeModel(t)
	task := m.readSpec().Tasks[0]
	name := m.nameCauseTool()
	failTask(t, m, task, "one")
	failTask(t, m, task, "one")
	if said, built := tryWrite(t, m, root); !built {
		t.Fatalf("two failures on the same files are one: %s", said)
	}
	failTask(t, m, task, "two")
	said, built := tryWrite(t, m, root)
	if built {
		t.Fatal("it was built again without a cause")
	}
	for _, want := range []string{"failed its proof 2 times", causeTool, "want en, got fr", "D1 is wrong if a caller keeps its own copy"} {
		if !strings.Contains(said, want) {
			t.Errorf("the model is not told %q:\n%s", want, said)
		}
	}
	for _, tc := range []struct{ id, fault, line, shown, want string }{
		{"9", "code", "", "x", "no task 9"},
		{"1", "luck", "", "x", "one of"},
		{"1", "code", "", " ", "what showed it"},
		{"1", "design", "D7", "x", "which line"},
	} {
		if got := callTool(t, name, map[string]string{"task_id": tc.id, "fault": tc.fault, "line": tc.line, "shown": tc.shown}); !got.IsError || !strings.Contains(got.Content, tc.want) {
			t.Errorf("want %q, got %+v", tc.want, got)
		}
	}
	if got := callTool(t, name, map[string]string{"task_id": "1", "fault": "code", "shown": "The default is read too late."}); got.IsError {
		t.Fatal(got.Content)
	}
	if said, built := tryWrite(t, m, root); !built {
		t.Fatalf("the code was named and the work did not go on: %s", said)
	}
	failTask(t, m, task, "three")
	if _, built := tryWrite(t, m, root); !built {
		t.Fatal("the count did not start again after the cause")
	}
	failTask(t, m, task, "four")
	if _, built := tryWrite(t, m, root); built {
		t.Fatal("two more failures asked for nothing")
	}
	board, err := m.evaluateSpec(t.Context(), m.readSpec())
	if err != nil || !strings.Contains(board.Details, "the fault was in the code: The default is read too late.") {
		t.Fatalf("/proof does not say it: %v\n%s", err, board.Details)
	}
}

// Each fault is told to the owner and opens its own step; the building is held
// until that step is answered or called off.
func TestAFaultOpensItsOwnStep(t *testing.T) {
	for fault, next := range map[string]string{"check": "propose_plan", "plan": "propose_plan", "design": "propose_design", "study": "propose_study", "owner": "NEEDS_OWNER"} {
		t.Run(fault, func(t *testing.T) {
			m, root := causeModel(t)
			shown := ""
			m.notify = func(text string) { shown += text + "\n" }
			got := callTool(t, m.nameCauseTool(), map[string]string{"task_id": "1", "fault": fault, "line": "D1", "shown": "jobs/mail.py keeps its own copy"})
			if got.IsError || !strings.Contains(got.Content, next) {
				t.Fatalf("%+v", got)
			}
			if !strings.Contains(shown, "jobs/mail.py keeps its own copy.") {
				t.Fatalf("the owner is not told: %q", shown)
			}
			said, built := tryWrite(t, m, root)
			if fault == "owner" {
				if !built {
					t.Fatalf("the owner's next words did not let the work go on: %s", said)
				}
				return
			}
			if built || !strings.Contains(said, next) {
				t.Fatalf("built %t: %s", built, said)
			}
			if title, text := m.cancelStart(); title != "Cancelled" || !strings.Contains(text, "The open plan stays as it was") {
				t.Fatalf("%s: %s", title, text)
			}
			if said, built := tryWrite(t, m, root); !built {
				t.Fatalf("the owner kept the plan and the work is still held: %s", said)
			}
		})
	}
	m, _ := workerModel(t, fullPlan("- [ ] **1** Change it\n  touches: locale.json\n  scope: more\n  check: git hash-object locale.json\n"))
	for _, fault := range []string{"design", "study"} {
		if got := callTool(t, m.nameCauseTool(), map[string]string{"task_id": "1", "fault": fault, "line": "D1", "shown": "x"}); !got.IsError || !strings.Contains(got.Content, "Name the plan") {
			t.Fatalf("a plan without a %s was sent to it: %+v", fault, got)
		}
	}
}

// In the work the study is corrected only when the fault is in it. Its card
// pauses the work, and after the yes the design comes next, then the plan.
func TestAWrongStudyIsOpenedFromTheWork(t *testing.T) {
	m, root := causeModel(t)
	study := m.restudyTool()
	if got := callTool(t, study, map[string]string{"text": sampleStudy}); !got.IsError || !strings.Contains(got.Content, causeTool) {
		t.Fatalf("a study was opened without a reason: %+v", got)
	}
	m.working = true // as judged before the plan was approved
	if err := m.keepJudged(changeSize{Size: "large", Facts: "Used by jobs/mail.py."}); err != nil {
		t.Fatal(err)
	}
	if got := callTool(t, m.nameCauseTool(), map[string]string{"task_id": "1", "fault": "study", "shown": "The mail job has its own readers."}); got.IsError {
		t.Fatal(got.Content)
	}
	_ = os.Remove(m.beginPath("size"))
	if got := callTool(t, study, map[string]string{"text": sampleStudy}); got.IsError {
		t.Fatal(got.Content)
	}
	if !m.revisedPlanWaits() {
		t.Fatal("the work goes on while the corrected study waits")
	}
	card, _ := m.waitingBegin()
	m.specCard, m.draftReady = &card, true
	m.width, m.height = 110, 0
	view := strings.Join(strings.Fields(strings.Join(m.specCardView(card, 160), " ")), " ")
	_, ask := m.remoteScreen()
	if want := "Task 1 showed it: The mail job has its own readers."; !strings.Contains(view, want) || ask == nil || !strings.Contains(ask.Text, want) {
		t.Fatalf("a card does not say why the study is open again:\n%s", view)
	}
	m.approveBegin()
	if !strings.HasPrefix(card.waits(), "The study") || m.beginText("design.kept.md") == "" {
		t.Fatal("the design the plan was made for was not kept")
	}
	if said, built := tryWrite(t, m, root); built || !strings.Contains(said, "approved the corrected study. Correct only the design's wrong lines: propose_design with changes") {
		t.Fatalf("built %t: %s", built, said)
	}
}

// A changed contract takes away the proof of what stands on it and nothing
// else, and the card says why in the same words the board acts on.
func TestAChangedContractDropsOnlyWhatStoodOnIt(t *testing.T) {
	original := strings.Replace(chainBlueprint, "      needs 1\n", "      needs 1\n      takes: a list of names\n", 1) + "- [ ] **4** independent\n      needs 1\n      takes: a list of names\n      touches d.txt\n      check: git hash-object a.txt\n"
	m, _ := specModel(t, original)
	old := m.readSpec()
	for _, id := range []string{"1", "2", "3", "4"} {
		passTask(t, m, old.ID, id)
	}
	if err := os.WriteFile(m.blueprintPath(), []byte(strings.Replace(original, "takes: a list of names", "takes: names with their language", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	now := m.readSpec()
	if now.ID == old.ID || now.Tasks[1].Takes == old.Tasks[1].Takes {
		t.Fatal("the plan did not change")
	}
	changes := m.planChanges(old, now) + planDetails(old, now)
	m.carryProof(old, now, nil)
	board, err := m.evaluateSpec(t.Context(), now)
	if err != nil || !board.Rows[0].Passed || board.Rows[1].Passed || board.Rows[2].Passed || !board.Rows[3].Passed {
		t.Fatalf("%v\n%s", err, board.Details)
	}
	for _, want := range []string{"changed: 2", "3 (stands on 2, which takes something else from the tasks before it)", "stay finished: 1, 4", "names with their language"} {
		if !strings.Contains(changes, want) {
			t.Errorf("the card lacks %q: %s", want, changes)
		}
	}
}

// A changed decision opens the finished tasks that rest on it, also when the
// plan's own words stay as they were; one no task names is said on the card.
func TestAChangedDecisionOpensWhatRestedOnIt(t *testing.T) {
	plan := fullPlan("- [ ] **1** Read it\n  touches: a.txt\n  scope: D1\n  check: git hash-object a.txt\n- [ ] **2** Beside it\n  touches: b.txt\n  scope: more\n  check: git hash-object a.txt\n")
	m, _ := specModel(t, plan)
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	old := m.readSpec()
	passTask(t, m, old.ID, "1")
	passTask(t, m, old.ID, "2")
	if err := m.keepCause(old.ID, faultCause{Task: "1", Where: "design", Line: "D1", Shown: "It is copied."}); err != nil {
		t.Fatal(err)
	}
	before := serviceDesign + "\n## What was decided\n- **D2** one file. instead of: two. wrong if: it grows"
	after := strings.Replace(strings.Replace(before, "is read at each request", "is sent to callers", 1), "one file", "two files", 1)
	for name, text := range map[string]string{"design.kept.md": before, "design.md": after, "redesigned": old.ID} {
		if err := writeState(m.beginPath(name), []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}
	changes := m.planChanges(old, old) + m.unnamedDecisions()
	for _, want := range []string{"proven again: 1 (rests on D1, which changed)", "stay finished: 2", "rests on D2, which changed"} {
		if !strings.Contains(changes, want) {
			t.Errorf("the card lacks %q: %s", want, changes)
		}
	}
	fallen, _ := m.fallenDesign()
	m.carryProof(old, old, fallen)
	board, err := m.evaluateSpec(t.Context(), old)
	if err != nil || board.Rows[0].Passed || !board.Rows[1].Passed {
		t.Fatalf("%v\n%s", err, board.Details)
	}
	if board.Reopened || board.Rows[0].Tries != 0 {
		t.Fatalf("a changed decision opened the files of other tasks: %+v", board.Rows[0])
	}
	if _, held := m.openCause(old.ID, time.Time{}); held {
		t.Fatal("the same plan approved again is still held by the fault it answered")
	}
	if !strings.Contains(board.Details, "the fault was in the design D1: It is copied.") {
		t.Fatalf("the record lost the fault:\n%s", board.Details)
	}
}

// With nobody watching, a fault in the plan ends the run waiting for a yes, and
// nothing is built past it.
func TestAnUnwatchedRunStopsAtTheFault(t *testing.T) {
	m, root := causeModel(t)
	m.headless = true
	registry, err := agent.NewToolRegistry(m.workToolset()...)
	if err != nil {
		t.Fatal(err)
	}
	named, _ := json.Marshal(map[string]string{"task_id": "1", "fault": "plan", "shown": "The file is made elsewhere."})
	p := &scriptProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{ID: "n", Name: causeTool, Arguments: named}}}},
		{{ToolCalls: []provider.ToolCall{{ID: "w", Name: "write_file", Arguments: []byte(`{"path":"locale.json","content":"{}"}`)}}}},
		{{TextDelta: "NEEDS_OWNER: the plan is wrong."}},
	}}
	work := agent.Agent{Provider: p, Tools: registry}
	m.drivePlan(&work, m.readSpec())
	if _, err := work.RunTurn(context.Background(), nil, "go on"); err != nil && !errors.Is(err, errRevisedPlan) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "locale.json")); err == nil {
		t.Fatal("it was built past the fault")
	}
	if _, held := m.openCause(m.readSpec().ID, time.Time{}); !held {
		t.Fatal("nothing waits for the owner's yes")
	}
}

// The program itself: two failed attempts, then a third is refused until the
// fault is named; the corrected design waits for the owner and the run ends.
// A model that names the fault and sends nothing does not run for ever.
func TestAnUnwatchedRunNamesTheFault(t *testing.T) {
	redone := strings.Replace(serviceDesign, "is read at each request, as api/users.py does", "is sent to every caller", 1)
	for name, c := range map[string]struct {
		fault, sends string
		code         int
		said         string
	}{
		"design":     {"design", "propose_design", 4, "a corrected design waits for your approval"},
		"study":      {"study", "propose_study", 4, "a corrected study waits for your approval"},
		"never sent": {"design", "", 1, ""},
	} {
		t.Run(name, func(t *testing.T) {
			ownSettings(t)
			m, root := projectWithPlan(t, "- [ ] **1** Answer in their language\n  touches: page\n  scope: D1\n  check: git grep --no-index -q en page\n")
			m.setProjectKind("service", "owner", "")
			for file, text := range map[string]string{"study.md": sampleStudy, "design.md": serviceDesign} {
				if err := writeState(m.beginPath(file), []byte(text), false); err != nil {
					t.Fatal(err)
				}
			}
			m.working = true // as judged before the plan was approved
			if err := m.keepJudged(changeSize{Size: "large", Facts: "Used by jobs/mail.py."}); err != nil {
				t.Fatal(err)
			}
			refused, step := false, 0
			server := localModel(t, func(n int, body string) []frame {
				refused = refused || strings.Contains(body, "Tool error: Task 1 failed its proof")
				if n > 60 {
					t.Error("it runs on and on")
				}
				step++
				switch step {
				case 1:
					return callsTool("s", "start_work", frame{})
				case 2:
					return callsTool("w", "write_file", frame{"path": "page", "content": "fr one"})
				case 4:
					return callsTool("w2", "write_file", frame{"path": "page", "content": "fr two"})
				case 6:
					return callsTool("w3", "write_file", frame{"path": "page", "content": "fr three"})
				case 7:
					return callsTool("n", causeTool, frame{"task_id": "1", "fault": c.fault, "line": "D1", "shown": "jobs/mail.py keeps its own copy."})
				case 8:
					switch c.sends {
					case "propose_design":
						return callsTool("d", c.sends, frame{"text": redone, "why": "D1: jobs/mail.py keeps its own copy."})
					case "propose_study":
						return callsTool("d", c.sends, frame{"text": sampleStudy})
					}
				}
				return saysText("Done.")
			})
			m.baseURL, m.modelName = server, "local"
			if err := m.saveProvider(); err != nil {
				t.Fatal(err)
			}
			out := runProgram(t, root, server, nil, "--trusted", "-c", "run", "go on")
			page, _ := os.ReadFile(filepath.Join(root, "page"))
			if out.code != c.code || out.timedOut || !strings.Contains(out.stderr, c.said) || !refused || string(page) != "fr two" {
				t.Fatalf("refused %t, page %q: %+v", refused, page, out)
			}
			if !strings.Contains(out.stdout+out.stderr, map[string]string{"design": "the fault is in the design, D1: jobs/mail.py", "study": "the fault is in the study: jobs/mail.py"}[c.fault]) {
				t.Errorf("the owner is not told: %+v", out)
			}
		})
	}
}

// Naming a line of the design tells the owner which finished tasks it does not
// touch, shows only the decisions the task rests on, and holds the corrected
// design to that line.
func TestAFaultReachesOnlyWhatRestsOnIt(t *testing.T) {
	plan := carry(fullPlan("- [ ] **1** Keep the choice\n  touches: a.txt\n  scope: the first\n  check: git hash-object a.txt\n- [ ] **2** Beside it\n  touches: b.txt\n  scope: D1\n  check: git hash-object a.txt\n- [ ] **3** On its own\n  touches: c.txt\n  scope: more\n  check: git hash-object a.txt\n"), "K1")
	m, _ := specModel(t, plan)
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.project.StateDir = m.stateDir
	m.setProjectKind("service", "owner", "")
	design := strings.Replace(serviceDesign, "\n## How you will", "\n- **D2** one file. instead of: two. wrong if: it grows\n## How you will", 1)
	for name, text := range map[string]string{"study.md": sampleStudy, "design.md": design} {
		if err := writeState(m.beginPath(name), []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"1", "2", "3"} {
		passTask(t, m, m.readSpec().ID, id)
	}
	if mine, all := m.wrongIfs("2"), m.wrongIfs("3"); len(mine) != 1 || !strings.HasPrefix(mine[0], "D1 ") || len(all) != 2 {
		t.Fatalf("task 2 rests on D1, task 3 names none: %q, %q", mine, all)
	}
	for line, stay := range map[string]string{"K1": "Not touched by it: 2, 3.", "D1": "Not touched by it: 1, 3."} {
		at := "1"
		if line == "D1" {
			at = "2"
		}
		if said := m.staysAfter(t.Context(), m.readSpec(), faultCause{Task: at, Where: "design", Line: line}); !strings.Contains(said, stay) {
			t.Errorf("%s: %q", line, said)
		}
	}
	// The line reaches a finished task the failed one does not stand on.
	if said := m.staysAfter(t.Context(), m.readSpec(), faultCause{Task: "3", Where: "design", Line: "K1"}); !strings.Contains(said, "Not touched by it: 2.") {
		t.Errorf("what proves K1 is called untouched: %q", said)
	}
	if got := callTool(t, m.nameCauseTool(), map[string]string{"task_id": "1", "fault": "design", "line": "D2", "shown": "It grew."}); got.IsError {
		t.Fatal(got.Content)
	}
	if got := callTool(t, m.restudyTool(), map[string]string{"text": sampleStudy}); !got.IsError || !strings.Contains(got.Content, causeTool) {
		t.Fatalf("the study was opened for a fault in the design: %+v", got)
	}
	other := strings.Replace(design, "is read at each request", "is sent to every caller", 1)
	if err := m.redesignFault(other, "D1: it is copied."); err == nil || !strings.Contains(err.Error(), "D2") {
		t.Fatalf("a design that leaves the named line as it was is taken: %v", err)
	}
}

// Approving the revised plan on its card takes the tick from what rested on
// the changed decision, and the card said so, on the phone as here.
func TestTheApprovedPlanDropsWhatTheDecisionHeld(t *testing.T) {
	tasks := "- [ ] **1** Read it\n  touches: a.txt\n  scope: D1\n  check: git hash-object a.txt\n- [ ] **2** Beside it\n  touches: b.txt\n  scope: the second\n  check: git hash-object a.txt\n- [ ] **3** Last\n  touches: c.txt\n  scope: the third\n  check: git hash-object a.txt\n"
	m, _ := specModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.project.StateDir = m.stateDir
	m.setProjectKind("service", "owner", "")
	if err := writeState(m.beginPath("design.md"), []byte(serviceDesign), false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.blueprintPath(), []byte(m.fromDesign(carry(fullPlan(tasks), "K1", "F1"))), 0600); err != nil {
		t.Fatal(err)
	}
	old := m.readSpec()
	for _, id := range []string{"1", "2"} {
		passTask(t, m, old.ID, id)
	}
	after := strings.Replace(serviceDesign, "is read at each request", "is sent to callers", 1)
	for name, text := range map[string]string{m.beginPath("design.kept.md"): serviceDesign, m.beginPath("design.md"): after, m.beginPath("redesigned"): old.ID} {
		if err := writeState(name, []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}
	revised := m.fromDesign(carry(fullPlan(strings.Replace(tasks, "the third", "the third, for callers", 1)), "K1", "F1"))
	if err := m.keepDraft(revised); err != nil {
		t.Fatal(err)
	}
	card, waiting := m.waitingPlan()
	if !waiting {
		t.Fatal("no plan waits")
	}
	m.specCard, m.draftReady, m.width, m.height = &card, true, 110, 0
	view := strings.Join(strings.Fields(strings.Join(m.specCardView(card, 160), " ")), " ")
	_, ask := m.remoteScreen()
	for _, want := range []string{"rests on D1, which changed"} {
		if !strings.Contains(view, want) || ask == nil || !strings.Contains(ask.Text, want) {
			t.Errorf("a card lacks %q:\n%s", want, view)
		}
	}
	if err := m.approveSpec(card.blueprint); err != nil {
		t.Fatal(err)
	}
	board, err := m.evaluateSpec(t.Context(), m.readSpec())
	if err != nil || m.readSpec().ID == old.ID || board.Rows[0].Passed || !board.Rows[1].Passed {
		t.Fatalf("%v\n%s", err, board.Details)
	}
}

// Work that could not be shown twice, on changed files, asks for a cause too.
func TestWorkNeverShownAsksForACause(t *testing.T) {
	m, _ := causeModel(t)
	plan := m.readSpec()
	for _, files := range []string{"one", "two"} {
		if err := m.recordExecution(provider.Execution{Plan: plan.ID, Task: "1", Command: plan.Tasks[0].Check, Status: unprovenStatus, Said: "no card could be seen", Workspace: files, ProofVersion: currentProofVersion}); err != nil {
			t.Fatal(err)
		}
	}
	if due, err := m.causeDue(plan, []string{"1"}, time.Now()); err != nil || !strings.Contains(due, "no card could be seen") {
		t.Fatalf("%v %q", err, due)
	}
}

// A project studied before changes were judged can still correct its study.
func TestAnOldStudyCanBeCorrected(t *testing.T) {
	m, _ := causeModel(t)
	offered := func() bool {
		registry, err := agent.NewToolRegistry(m.workToolset()...)
		return err == nil && registry.Lookup("judge_change") != nil
	}
	if !offered() {
		t.Fatal("the study asks for a tool the work does not have")
	}
	m.working = true
	if err := m.keepJudged(changeSize{Size: "large", Facts: "Used."}); err != nil {
		t.Fatal(err)
	}
	if offered() {
		t.Fatal("a judged change carries the tool for nothing")
	}
}

// A task set aside holds nobody else: the others are built, and only the task
// that keeps failing waits for its cause, by whichever way it is handed over.
func TestOnlyTheFailingTaskWaitsForItsCause(t *testing.T) {
	limitTries(t, 2)
	m, _ := workerModel(t, "- [ ] **1** First\n  touches a.txt\n  scope: one\n  check: git hash-object a.txt\n- [ ] **2** Second\n  touches b.txt\n  scope: two\n  check: git hash-object b.txt\n")
	m.project.ApproveCommand = approveAll
	plan := m.readSpec()
	failTask(t, m, plan.Tasks[0], "one")
	failTask(t, m, plan.Tasks[0], "two")
	registry, err := agent.NewToolRegistry(m.workToolset()...)
	if err != nil {
		t.Fatal(err)
	}
	work := agent.Agent{Provider: &scriptProvider{}, Tools: registry}
	m.drivePlan(&work, plan)
	report, _, err := work.Progress(t.Context(), nil)
	if err != nil || !strings.Contains(report, "Current task 2") || !strings.Contains(report, "Set aside after failing: 1.") {
		t.Fatalf("%v\n%s", err, report)
	}
	if got := callTool(t, m.nameCauseTool(), map[string]string{"task_id": "1", "fault": "code", "shown": "It was not written."}); got.IsError {
		t.Fatal(got.Content)
	}
	if report, _, err := work.Progress(t.Context(), nil); err != nil || strings.Contains(report, "Set aside after failing") {
		t.Fatalf("the question comes again after its answer: %v\n%s", err, report)
	}
	failTask(t, m, plan.Tasks[0], "three")
	failTask(t, m, plan.Tasks[0], "four")
	for args, held := range map[string]bool{
		`{"task_id":"2","instructions":"x"}`:                                false,
		`{"task_id":"1","instructions":"x"}`:                                true,
		`{"handoffs":[{"task_id":"2","instructions":"x"},{"task_id":"1"}]}`: true,
	} {
		name := "delegate_task"
		if strings.Contains(args, "handoffs") {
			name = "delegate_tasks"
		}
		err := work.BeforeTool(t.Context(), provider.ToolCall{ID: "d", Name: name, Arguments: []byte(args)})
		if got := err != nil && strings.Contains(err.Error(), causeTool); got != held {
			t.Errorf("%s: held %t, want %t: %v", args, got, held, err)
		}
	}
	if err := work.BeforeTool(t.Context(), provider.ToolCall{ID: "w", Name: "write_file", Arguments: []byte(`{"path":"b.txt","content":"x"}`)}); err != nil {
		t.Errorf("the task beside it is held: %v", err)
	}
}

// With a Coder set, Main's handoff of a task that keeps failing comes back
// refused before the Coder is asked, and goes through once the fault is named.
func TestTheCoderWaitsForTheCause(t *testing.T) {
	m, root := workerModel(t, "- [ ] **1** Make b\n  touches b.txt\n  scope: create b\n  check: git hash-object b.txt")
	m.project.ApproveCommand = approveAll
	m.coderModel = "coder"
	task := m.readSpec().Tasks[0]
	failTask(t, m, task, "one")
	failTask(t, m, task, "two")
	registry, err := agent.NewToolRegistry(m.workToolset()...)
	if err != nil {
		t.Fatal(err)
	}
	if m.reviewTools, err = agent.NewToolRegistry(registry.Lookup("read_file")); err != nil {
		t.Fatal(err)
	}
	call := func(id, name, args string) []provider.Event {
		return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: []byte(args)}}}}
	}
	hand := `{"task_id":"1","model_id":"","instructions":"Create b.txt."}`
	p := &scriptProvider{responses: [][]provider.Event{
		call("d1", "delegate_task", hand),
		call("n", causeTool, `{"task_id":"1","fault":"code","shown":"It was never written."}`),
		call("d2", "delegate_task", hand),
		call("w", "write_file", `{"path":"b.txt","content":"b"}`),
		{{TextDelta: "READY: b.txt exists."}},
		{{TextDelta: "NEEDS_OWNER: anything else?"}},
	}}
	work := agent.Agent{Provider: p, Model: "main", Tools: registry}
	m.drivePlan(&work, m.readSpec())
	turn, err := m.runOrchestra(context.Background(), &work, nil, "finish the job", nil)
	if err != nil {
		t.Fatal(err)
	}
	refused := false
	for _, message := range turn.Messages {
		if message.ToolCallID == "d1" {
			refused = strings.Contains(message.Content, "Task 1 failed its proof") && strings.Contains(message.Content, causeTool)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "b.txt")); err != nil || !refused {
		t.Fatalf("refused %t, built %v, %+v", refused, err, turn.Messages)
	}
}

// Words a check failed on are not handed over again; other words are.
func TestTheSameWordsAreNotHandedOverTwice(t *testing.T) {
	m, _ := workerModel(t, "- [ ] **1** Make b\n  touches b.txt\n  scope: create b\n  check: git hash-object b.txt")
	plan := m.readSpec()
	task := plan.Tasks[0]
	m.handOver(plan.ID, "1", "Create  b.txt.")
	if why := m.failedWords(plan.ID, task, "Create b.txt."); why != "" {
		t.Fatalf("refused before any check failed: %s", why)
	}
	failTask(t, m, task, "one")
	if m.failedWords(plan.ID, task, "Create b.txt.") == "" {
		t.Fatal("the words its check failed on go out again")
	}
	if why := m.failedWords(plan.ID, task, "Write b.txt in the root, not in src."); why != "" {
		t.Fatal(why)
	}
}
