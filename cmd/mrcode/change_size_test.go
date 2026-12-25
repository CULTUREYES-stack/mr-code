package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	for _, tc := range []struct {
		name, tasks, unknown, undo, size string
		facts                            []string
		asks                             bool
	}{
		{"one line in shared data", task(1, "data/languages.json"), "none", "put the old line back", largeChange, []string{"2 other files use", "web/a.py", "web/b.py", "Can be undone"}, true},
		{"a new page alone", task(1, "pages/about.html"), "none", "delete the page", newWork, []string{"Mostly new files: pages/about.html"}, true},
		{"twenty small edits to a file nobody uses", twenty, "none", "undo the edits", smallChange, []string{"No other file was found", "not proof"}, false},
		{"something not known", task(1, "notes/alone.csv"), "who reads the export", "undo the edit", largeChange, []string{"Not known yet, says Mr. Code: who reads the export"}, true},
		{"cannot be undone", task(1, "notes/alone.csv"), "none", "No, the old rows are gone", largeChange, []string{"Cannot be undone, says Mr. Code"}, true},
		{"not said", task(1, "notes/alone.csv"), "", "", largeChange, []string{"did not say what is still unknown", "did not say whether it can be undone"}, true},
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
			asked := ""
			m.project.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
				if action == straightAction {
					asked = detail
				}
				return true, nil
			}
			args := map[string]string{"plan": fullPlan(tc.tasks), "straight": "a small edit", "unknown": tc.unknown, "undo": tc.undo}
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
			view := strings.Join(strings.Fields(strings.Join(m.specCardView(card, 160), " ")), " ")
			_, ask := m.remoteScreen()
			for _, want := range append([]string{"This change is " + tc.size}, tc.facts...) {
				if !strings.Contains(view, want) {
					t.Fatalf("the card does not say %q:\n%s", want, view)
				}
				if ask == nil || !strings.Contains(ask.Text, want) {
					t.Fatalf("the phone does not say %q", want)
				}
			}
			if tc.asks && !strings.Contains(asked, tc.facts[0]) {
				t.Fatalf("the question leaves out the facts: %s", asked)
			}
		})
	}
}
