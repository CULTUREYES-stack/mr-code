package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

const pagePlan = "- [ ] **1** Answer in English\n  touches: page\n  scope: the page\n  check: git grep --no-index -q en page\n"

// Only a check that failed on a task's own work, and passed once its files
// changed, is kept. What a model says, a check that failed before any work and
// a pass with nothing changed are not.
func TestOnlyWhatChecksShowedIsKept(t *testing.T) {
	m, root := projectWithPlan(t, pagePlan)
	plan := m.readSpec()
	task := plan.Tasks[0]
	m.rememberFilesAtStart(t.Context(), plan, task)
	check := func(want bool) {
		t.Helper()
		if passed, said, err := m.checkTask(t.Context(), plan, task, ""); err != nil || passed != want {
			t.Fatalf("the check: %t %s %v", passed, said, err)
		}
	}
	check(false) // Nothing is built yet.
	putFile(t, root, "page", "en")
	check(true)
	if facts := m.learnedFacts(); len(facts) != 0 {
		t.Fatalf("it failed only because nothing was there: %+v", facts)
	}
	putFile(t, root, "page", "fr")
	check(false)
	putFile(t, root, "other", "x")
	putFile(t, root, "page", "en, again")
	check(true)
	facts := m.learnedFacts()
	if len(facts) != 1 || facts[0].Check != task.Check || (facts[0].Said != "" && runtime.GOOS != "windows") || strings.Contains(facts[0].Said, "<S S=") || strings.Join(facts[0].Files, " ") != "page" {
		t.Fatalf("kept: %+v", facts)
	}
	if said := lastSaid("sandboxed: x\nok 1\nwant 3, got 2\n\nThe network was closed for this command, local ports included."); said != "want 3, got 2" {
		t.Errorf("what it printed last: %q", said)
	}
	// The same files that failed now pass: nothing in them shows why.
	data, _ := json.Marshal(failedCheck{Said: "flaky", Files: func() map[string]string { s, _ := m.project.FileSums(t.Context()); return s }()})
	if err := writeState(m.failedPath(task), data, false); err != nil {
		t.Fatal(err)
	}
	check(true)
	if got := m.learnedFacts(); len(got) != 1 {
		t.Fatalf("kept with nothing changed: %+v", got)
	}

	// It is given where these files are worked on again, and nowhere else.
	if got := m.learnedFor([]string{"page"}, "", false); !strings.Contains(got, "`"+task.Check+"` failed") || !strings.Contains(got, "changed: page (1 outside its task changed too)") {
		t.Errorf("not given for its file: %q", got)
	}
	for name, got := range map[string]string{
		"another file": m.learnedFor([]string{"other"}, "", false),
	} {
		if got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
	if err := os.Remove(filepath.Join(root, "page")); err != nil {
		t.Fatal(err)
	}
	if got := m.learnedFor([]string{"page"}, "", false); got != "" {
		t.Errorf("its file is gone: %q", got)
	}
}

// The owner's words on a card are kept as written, with keys hidden, and given
// when a change is judged; never more than a few, and a Coder is not given them.
func TestTheOwnersCardWordsAreKept(t *testing.T) {
	m, _ := projectWithPlan(t, "")
	if err := writeState(m.beginPath("study.draft.md"), []byte(sampleStudy), false); err != nil {
		t.Fatal(err)
	}
	card, _ := m.waitingBegin()
	m.specCard, m.draftReady, m.specReview = &card, true, true
	m.specChoice = slices.Index(m.planChoices(), "talk")
	m.answerPlan("Farmers read this on a phone, never a laptop.")
	facts := m.learnedFacts()
	if len(facts) != 1 || facts[0].Owner != "Farmers read this on a phone, never a laptop." || facts[0].Card != "study" {
		t.Fatalf("kept: %+v", facts)
	}
	m.answerPlan("")
	for _, words := range []string{"two", "three sk-" + strings.Repeat("a1", 12), "four " + strings.Repeat("long ", 100)} {
		m.learnOwner("plan", words)
	}
	got := callTool(t, m.judgeChangeTool(), map[string]any{"files": []string{"page"}, "unknown": []string{}, "can_undo": true, "undo": "git"}).Content
	if strings.Count(got, "the owner wrote on the") != learnedGiven || strings.Contains(got, "laptop") || !strings.Contains(got, `on the plan card: "three `) || strings.Contains(got, "a1a1a1") || strings.Contains(got, strings.Repeat("long ", 80)) {
		t.Errorf("given: %s", got)
	}
	if got := m.learnedFor([]string{"page"}, "", false); got != "" {
		t.Errorf("a Coder is given: %q", got)
	}
}

// The program itself, twice in one project: what a check showed in the first
// work reaches the model in the next one, and what the model claimed does not.
func TestTheNextWorkIsGivenWhatTheLastOneShowed(t *testing.T) {
	ownSettings(t)
	m, root := projectWithPlan(t, pagePlan)
	var mu sync.Mutex
	step, given := 0, ""
	server := localModel(t, func(_ int, body string) []frame {
		mu.Lock()
		defer mu.Unlock()
		step++
		switch step {
		case 1:
			return callsTool("s", "start_work", frame{})
		case 2:
			return callsTool("w", "write_file", frame{"path": "page", "content": "fr"})
		case 4:
			return callsTool("r", "read_file", frame{"path": "page"})
		case 5:
			return callsTool("w2", "edit_file", frame{"path": "page", "old": "fr", "new": "en"})
		case 101:
			return callsTool("j", "judge_change", frame{"files": []string{"page"}, "unknown": []string{}, "can_undo": true, "undo": "git"})
		case 102:
			given = body
		}
		return saysText("Done. I learned that the MOON-CACHE must be cleared.")
	})
	m.baseURL, m.modelName = server, "local"
	if err := m.saveProvider(); err != nil {
		t.Fatal(err)
	}
	first := runProgram(t, root, server, nil, "-p", "--trusted", "-c", "continue")
	if len(m.learnedFacts()) != 1 {
		t.Fatalf("the first work kept %+v: %+v", m.learnedFacts(), first)
	}
	mu.Lock()
	step = 100
	mu.Unlock()
	second := runProgram(t, root, server, nil, "-p", "--trusted", "now add Arabic to the page")
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(given, "passed once these changed: page") {
		t.Fatalf("the next work is not given it: %+v", second)
	}
	if data, _ := os.ReadFile(m.learnedPath()); strings.Contains(string(data), "MOON") {
		t.Error("a model's claim was kept")
	}
}

// Tasks that share one check do not learn from each other's failures, and a
// Coder's brief carries what an earlier task showed about its files.
func TestTasksThatShareACheckAreKeptApart(t *testing.T) {
	const check = "git grep --no-index -q en page"
	m, root := projectWithPlan(t, "- [ ] **1** The page\n  touches: page\n  scope: the page\n  check: "+check+"\n- [ ] **2** Its style\n  touches: style, page\n  scope: the style\n  check: "+check+"\n")
	plan := m.readSpec()
	for _, task := range plan.Tasks {
		m.rememberFilesAtStart(t.Context(), plan, task)
	}
	step := func(task int, page, style string) {
		t.Helper()
		putFile(t, root, "page", page)
		putFile(t, root, "style", style)
		if _, _, err := m.checkTask(t.Context(), plan, plan.Tasks[task], ""); err != nil {
			t.Fatal(err)
		}
	}
	step(0, "fr", "a")
	step(1, "en", "b")
	if got := m.learnedFacts(); len(got) != 0 {
		t.Fatalf("task 2 passed on task 1's failure: %+v", got)
	}
	step(0, "en, again", "b")
	if got := m.learnedFacts(); len(got) != 1 || strings.Join(got[0].Files, " ") != "page" {
		t.Fatalf("task 1's own: %+v", got)
	}
	// The same check failing the same way about other files is another fact.
	step(1, "fr", "c")
	step(1, "en", "d")
	if got := m.learnedFacts(); len(got) != 2 {
		t.Fatalf("one fact took the place of another: %+v", got)
	}
	board, err := m.evaluateSpec(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if brief := m.taskBrief(plan, board, plan.Tasks[1]); !strings.Contains(brief, "`"+check+"` failed") {
		t.Errorf("the next task's brief: %s", brief)
	}
}

// What a plan showed is for later work only once the plan was proven whole.
func TestWhatAPlanShowedWaitsForItsProof(t *testing.T) {
	m, _ := workerModel(t, oneNote)
	open := m.readSpec().ID
	keep := func() {
		if err := m.keepLearned(learnedFact{Check: "c", Files: []string{"a.txt"}, Plan: open}); err != nil {
			t.Fatal(err)
		}
	}
	keep()
	if len(m.learnedFacts()) != 1 {
		t.Fatal("its own plan does not hear it")
	}
	if err := m.closePlan("closed by the owner"); err != nil {
		t.Fatal(err)
	}
	if got := m.learnedFacts(); len(got) != 0 {
		t.Fatalf("an unproven plan taught %+v", got)
	}
	was := m.learnedAll()[0]
	m.learnedMoves(open, spec.Spec{ID: "other", Tasks: []spec.Task{{ID: "1", Check: "another check"}}})
	if m.learnedAll()[0].Plan != open {
		t.Fatal("a plan with another check took it over")
	}
	m.learnedMoves(open, spec.Spec{ID: "next", Tasks: []spec.Task{{ID: "1", Check: was.Check}}})
	if m.learnedAll()[0].Plan != "next" {
		t.Fatal("the plan that goes on did not get it")
	}
	m.learnedMoves("next", spec.Spec{})
	if len(m.learnedFacts()) != 1 {
		t.Fatal("a proven plan taught nothing")
	}
	was.Plan = "a later plan"
	if err := m.keepLearned(was); err != nil || len(m.learnedFacts()) != 1 {
		t.Fatalf("seen again in an open plan, the proven lesson was lost: %v", err)
	}
}

// The owner sees all that was learned, newest first, and removes one of it.
func TestTheOwnerRemovesWhatWasLearned(t *testing.T) {
	m, _ := workerModel(t, "")
	m.learnOwner("plan", "keep it blue")
	m.learnOwner("plan", "no pop-ups")
	m.learnedMenu()
	if m.menu == nil || len(m.menu.items) != 2 || !strings.Contains(m.menu.items[0].label, "no pop-ups") {
		t.Fatalf("the list: %+v", m.menu)
	}
	m.menu.items[0].pick(m)
	if m.menu.index != 1 {
		t.Fatal("removing is chosen before the owner chose it")
	}
	m.menu.items[0].pick(m)
	if given := m.learnedFor(nil, "", true); strings.Contains(given, "no pop-ups") || !strings.Contains(given, "keep it blue") {
		t.Fatalf("after removing: %q", given)
	}
}

// It says which lines mended it, reaches a failure that says nearly the same in
// other files and no other, and goes when the same failure comes back twice.
func TestWhatWasLearnedSaysHowAndGoesWhenItDoesNotHelp(t *testing.T) {
	m, root := projectWithPlan(t, "- [ ] **1** Save orders\n  touches: page, .env\n  scope: the page\n  check: git grep --no-index -q en page\n")
	plan := m.readSpec()
	task := plan.Tasks[0]
	m.rememberFilesAtStart(t.Context(), plan, task)
	run := func(status, page string) {
		t.Helper()
		putFile(t, root, "page", "top\n"+page+"\nend\n")
		m.learnFrom(provider.Execution{Plan: plan.ID, Task: "1", Command: task.Check, Status: status, Said: "database is locked", ProofVersion: currentProofVersion})
	}
	putFile(t, root, ".env", "TOKEN=abc")
	run("failed", "open twice")
	if data, _ := os.ReadFile(m.failedPath(task)); strings.Contains(string(data), "TOKEN") || !strings.Contains(string(data), "open twice") {
		t.Fatalf("what is kept of the files: %s", data)
	}
	run("passed", "open once")
	if facts := m.learnedFacts(); len(facts) != 1 || facts[0].How != `in page "open twice" became "open once"` {
		t.Fatalf("kept: %+v", facts)
	}
	if got := m.learnedFor([]string{"other"}, "sqlite: database is locked while saving an order", false); !strings.Contains(got, "open once") {
		t.Errorf("a failure like it hears nothing: %q", got)
	}
	if got := m.learnedFor([]string{"other"}, "the header has the wrong colour", false); got != "" {
		t.Errorf("another failure hears it: %q", got)
	}
	run("failed", "open twice again")
	run("failed", "open twice again") // Nothing changed: the same failure, seen once more.
	if len(m.learnedFacts()) != 1 {
		t.Fatal("dropped after one failure")
	}
	run("failed", "open three times")
	if facts := m.learnedFacts(); len(facts) != 0 {
		t.Errorf("it did not help and stays: %+v", facts)
	}
}

// A finished job leaves which of its checks were slow to the next plan, until
// a later job shows it quick.
func TestTheNextPlanKnowsTheSlowChecks(t *testing.T) {
	m, _ := projectWithPlan(t, pagePlan)
	plan := m.readSpec()
	check := plan.Tasks[0].Check
	for _, took := range []int{970, 1025} {
		if err := m.recordExecution(provider.Execution{Plan: plan.ID, Task: "1", Command: check, Status: "passed", Seconds: took, ProofVersion: currentProofVersion}); err != nil {
			t.Fatal(err)
		}
	}
	m.learnJob(plan)
	if said := m.learnedFor(nil, "", true); !strings.Contains(said, "17m5s a run") || !strings.Contains(said, "33m15s in all, over its 2 runs") {
		t.Fatal(said)
	}
	if said := m.learnedFor(plan.Tasks[0].Touches, "", false); said != "" {
		t.Fatalf("the Coder is told: %s", said)
	}
	quick := plan
	quick.ID = "another"
	if err := m.recordExecution(provider.Execution{Plan: quick.ID, Task: "1", Command: check, Status: "passed", Seconds: 3, ProofVersion: currentProofVersion}); err != nil {
		t.Fatal(err)
	}
	m.learnJob(quick)
	if said := m.learnedFor(nil, "", true); said != "" {
		t.Fatal(said)
	}
}

// Every slow check is told, not only the newest few.
func TestEverySlowCheckIsTold(t *testing.T) {
	m, _ := projectWithPlan(t, pagePlan)
	for i := range 5 {
		plan := m.readSpec()
		plan.ID, plan.Tasks = fmt.Sprintf("plan-%d", i), plan.Tasks[:1:1]
		plan.Tasks[0].Check = fmt.Sprintf("echo slow-%d", i)
		if err := m.recordExecution(provider.Execution{Plan: plan.ID, Task: plan.Tasks[0].ID, Command: plan.Tasks[0].Check, Status: "passed", Seconds: 970, ProofVersion: currentProofVersion}); err != nil {
			t.Fatal(err)
		}
		m.learnJob(plan)
	}
	for i := range learnedKept + 5 {
		m.learnOwner("plan", fmt.Sprintf("word %d", i))
	}
	if said := m.learnedFor(nil, "", true); strings.Count(said, "slow-") != 5 || len(m.learnedFacts()) != learnedKept {
		t.Fatal(said)
	}
}
