package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// How big a change is comes from who uses it, what is unknown and whether it
// can be undone, never from the number of tasks; the card lists the facts.
func TestAChangeIsJudgedByFactsNotByItsTasks(t *testing.T) {
	task := func(n int, file string) string {
		return fmt.Sprintf("- [ ] **%d** Edit part %d\n  serves: R1\n  needs: —\n  touches: %s\n  scope: one edit\n  check: git hash-object a.txt\n", n, n, file)
	}
	var twenty string
	for n := 1; n <= 20; n++ {
		twenty += task(n, "notes/alone.csv")
	}
	yes, no := true, false
	for _, tc := range []struct {
		name, tasks string
		unknown     any
		can         *bool
		undo, size  string
		facts       []string
		asks        bool
	}{
		{"one line in shared data", task(1, "data/languages.json"), []string{}, &yes, "put the old line back", largeChange, []string{"2 files name what changes", "web/a.py", "web/b.py", "Can be undone"}, false},
		{"the same with its users in the plan", task(1, "data/languages.json, web"), []string{}, &yes, "put the old line back", largeChange, []string{"2 files name what changes"}, false},
		{"a new page alone", task(1, "pages/about.html"), []string{}, &yes, "delete the page", newWork, []string{"Makes new files: pages/about.html"}, true},
		{"twenty small edits to a file nobody uses", twenty, []string{}, &yes, "undo the edits", smallChange, []string{"No other file was found", "not proof"}, false},
		{"something not known", task(1, "notes/alone.csv"), []string{"who reads the export"}, &yes, "undo the edit", largeChange, []string{"Not known yet: who reads the export"}, true},
		{"not known, in one line", task(1, "notes/alone.csv"), "who reads the export", &yes, "undo the edit", largeChange, []string{"Not known yet"}, true},
		{"cannot be undone, in any words", task(1, "notes/alone.csv"), []string{}, &no, "It drops the old rows", largeChange, []string{"Cannot be undone: It drops the old rows"}, true},
		{"not said", task(1, "notes/alone.csv"), nil, nil, "It cannot be undone", largeChange, []string{"Not said: what is still unknown", "Not said: whether it can be undone"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, root := workerModel(t, "")
			for name, text := range map[string]string{
				"data/languages.json": "{}\n", "web/a.py": "open('data/languages.json')\n", "web/b.py": "open('data/languages.json')\n", "notes/alone.csv": "1,2\n",
			} {
				full := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, []byte(text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			m.setProjectKind("app", "owner", "")
			if err := m.saveSession(nil); err != nil {
				t.Fatal(err)
			}
			chose(t, m, fullPlanKind)
			asked := ""
			m.project.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
				if action == straightAction {
					asked = detail
				}
				return true, nil
			}
			body := fullPlan(tc.tasks)
			if strings.Contains(tc.facts[0], "name what changes") {
				if got := callTool(t, m.proposePlanTool(func(int) {}), map[string]any{"plan": body, "straight": "a small edit", "unknown": tc.unknown, "can_undo": tc.can, "undo": tc.undo}); got.IsError || !strings.Contains(got.Content, "keep getting (web/a.py, web/b.py)") {
					t.Fatalf("Main is not told the plan forgets who uses it: %+v", got)
				}
				body = strings.Replace(body, "\n\n## Design", "\n  - **C2** WHEN web/a.py reads it THEN it gets what it gets today. because: `web/a.py` uses it. proof: 1\n\n## Design", 1)
			}
			args := map[string]any{"plan": body, "straight": "a small edit", "unknown": tc.unknown, "can_undo": tc.can, "undo": tc.undo}
			if got := callTool(t, m.proposePlanTool(func(int) {}), args); got.IsError {
				t.Fatal(got.Content)
			}
			if (asked != "") != tc.asks {
				t.Fatalf("asked the owner: %q", asked)
			}
			card, waiting := m.waitingPlan()
			if !waiting || card.Size != tc.size {
				t.Fatalf("waiting %t, size %q: %s", waiting, card.Size, card.SizeFacts)
			}
			m.specCard, m.draftReady, m.height = &card, true, 0
			for _, want := range tc.facts {
				if !strings.Contains(card.SizeFacts, want) {
					t.Fatalf("not kept with the plan: %q\n%s", want, card.SizeFacts)
				}
			}
			// The owner is told what the yes rests on, and not his own notes.
			if own := strings.HasPrefix(tc.facts[0], "Makes new files"); tc.asks && strings.Contains(asked, tc.facts[0]) == own {
				t.Fatalf("the question leaves out what the owner answers for, or shows his notes: %s", asked)
			}
			if err := m.approveSpec(card.blueprint); err != nil {
				t.Fatal(err)
			}
			if _, _, record, open := m.openPlan(); !open || record.Size != tc.size || !strings.Contains(record.SizeFacts, tc.facts[0]) {
				t.Fatalf("the approved plan lost why it is %s: %+v", tc.size, record)
			}
		})
	}
}

// Naming more files never makes a change smaller.
func TestALongerListIsNeverJudgedSmaller(t *testing.T) {
	m, root := workerModel(t, "")
	writeFiles(t, root, "alone.csv", "shared.json", "web/a.py")
	if err := os.WriteFile(filepath.Join(root, "web", "a.py"), []byte("open('shared.json')\n"), 0600); err != nil {
		t.Fatal(err)
	}
	yes := true
	said := saidOfChange{Unknown: answers{}, CanUndo: &yes, Undo: "undo it"}
	rank := map[string]int{smallChange: 0, newWork: 1, largeChange: 2}
	all := []string{"alone.csv", "new.html", "shared.json", "web", "."}
	for set := 1; set < 1<<len(all); set++ {
		var areas []string
		for i, area := range all {
			if set&(1<<i) != 0 {
				areas = append(areas, area)
			}
		}
		was := m.judgeChange(context.Background(), areas, said)
		for _, area := range all {
			now := m.judgeChange(context.Background(), append(areas[:len(areas):len(areas)], area), said)
			if rank[now.Size] < rank[was.Size] || was.Study && !now.Study {
				t.Fatalf("%v is %s, and with %s it is %s", areas, was.Size, area, now.Size)
			}
		}
	}
}

// A file that names what the project stands on is never a small change, and a
// condition counts as looking after the users only when it names one of them.
func TestWhatTheProjectStandsOnIsNeverSmall(t *testing.T) {
	m, root := workerModel(t, oneNote)
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module x\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if judged := m.judgeChange(context.Background(), []string{"go.mod"}, saidOfChange{}); !judged.Study {
		t.Fatalf("%+v", judged)
	}
	judged := changeSize{Uses: []string{"shop.go"}}
	if namesUser(judged, "the colour stays") || !namesUser(judged, "shop.go still gets its price") {
		t.Fatal("a condition that names no user was taken for one")
	}
}

// A direct order on a file others use hears who, once, and no step waits for it.
func TestADirectOrderHearsWhoUsesTheFile(t *testing.T) {
	m, root := workerModel(t, oneNote)
	for name, text := range map[string]string{"price.py": "def price():\n    return 1\n", "shop.py": "from price import price\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	work := agent.Agent{}
	m.tellUsers(&work)
	call := provider.ToolCall{Name: "edit_file", Arguments: json.RawMessage(`{"path":"price.py"}`)}
	told := 0
	step := func(call provider.ToolCall) {
		result := agent.ToolResult{Content: "Done."}
		if err := errors.Join(work.BeforeTool(context.Background(), call), func() error { return work.AfterTool(context.Background(), call, &result) }()); err != nil {
			t.Fatal(err)
		}
		told += strings.Count(result.Content, "shop.py")
	}
	step(call)
	look := provider.ToolCall{Name: "list_files", Arguments: json.RawMessage(`{}`)}
	for until := time.Now().Add(10 * time.Second); told == 0 && time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		step(look)
	}
	if told != 1 {
		t.Fatalf("told %d times who uses the file", told)
	}
	step(call)
	if step(look); told != 1 {
		t.Error("told again after the second change")
	}
}

// What an order without a plan did is there for the next conversation, and is
// not repeated in its own.
func TestTheNextConversationKnowsTheLastOrder(t *testing.T) {
	m, _ := workerModel(t, "")
	did := &stepsTaken{}
	m.keepLastWork("what is this?", did, nil)
	if m.sessionPath += ".next"; m.lastWorkWords() != "" {
		t.Fatal("a question was kept as work")
	}
	did.wrote, did.ran = []string{"price.py"}, []string{"pytest (failed)"}
	m.keepLastWork("Fix the price\nplease", did, errors.New("the provider went away"))
	if got := m.lastWorkWords(); got != "" {
		t.Fatalf("its own conversation hears it again: %q", got)
	}
	m.sessionPath += ".new"
	got := m.lastWorkWords()
	for _, want := range []string{"Fix the price", "price.py", "pytest (failed)", "the provider went away"} {
		if !strings.Contains(got, want) {
			t.Errorf("without %q: %q", want, got)
		}
	}
}

// Reading with git never takes the project from another window; changing does.
func TestGitThatOnlyReadsHoldsNothing(t *testing.T) {
	for raw, reads := range map[string]bool{`{"action":"status"}`: true, `{"action":"git log -3"}`: true, `{"action":"commit","args":["-m","x"]}`: false, `{"action":"checkout main"}`: false, `{}`: false} {
		if tools.GitReads([]byte(raw)) != reads {
			t.Errorf("%s: reads is not %t", raw, reads)
		}
	}
}

// What is only the plan's form is a note for Main: the plan is saved, the
// owner's yes is taken, and a plan nothing can check is still refused.
func TestTheFormOfAPlanNeverStopsIt(t *testing.T) {
	m, root := workerModel(t, "")
	writeFiles(t, root, "notes/alone.csv")
	m.setProjectKind("app", "owner", "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	chose(t, m, fullPlanKind)
	m.project.ApproveCommand = approveAll
	task := "- [ ] **1** Edit it\n  needs: —\n  touches: notes/alone.csv\n  check: git hash-object a.txt\n"
	propose := func(tasks string) agent.ToolResult {
		return callTool(t, m.proposePlanTool(func(int) {}), map[string]any{"plan": strings.Replace(fullPlan(tasks), "      serves: R1\n", "", 1), "straight": "a small edit", "unknown": []string{}, "can_undo": true, "undo": "undo it"})
	}
	if got := propose(strings.Replace(task, "  check: git hash-object a.txt\n", "", 1)); !got.IsError {
		t.Fatalf("a task with no check was saved: %+v", got)
	}
	got := propose(task)
	if got.IsError || !strings.Contains(got.Content, "you decide") || !strings.Contains(got.Content, "'scope:'") || !strings.Contains(got.Content, "a 'serves:' line on task 1") {
		t.Fatalf("%+v", got)
	}
	card, waiting := m.waitingPlan()
	if !waiting {
		t.Fatal("no card waits")
	}
	m.specCard, m.draftReady, m.height = &card, true, 0
	if err := m.approveSpec(card.blueprint); err != nil {
		t.Fatalf("the owner's yes was refused for form: %v", err)
	}
}
