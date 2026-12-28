package spec

import (
	"slices"
	"strings"
	"testing"
)

const fullDraft = `# Add search to notes

Status: draft for the owner.

## Requirements
- **R1** A note can be found by a word in it.
  - **C1** WHEN the owner runs "note search milk" THEN every note containing milk is listed.
    because: note.py:12 only lists. proof: 1
  - **C2** WHEN no note matches THEN it says "no notes found" and exits 0. because: you asked for it proof: task 1
- **R2.** Search ignores case.
  1. **C3** WHEN the owner searches "MILK" THEN notes with "milk" are listed. because: notes mix both. proof: 1 (tests 2.1)

## Design
- Search reads the notes file once and filters lines; no index, the file is small.
- Nothing else in the CLI changes.

### Project rules for this plan
- "Use pytest for every test." — AGENTS.md:3 · applies to this plan
- 4 lines of these files are not used in this plan.

### Not in this plan
- Search by date.

## Tasks
- [ ] **1** Search command
      serves: R1, R2
      needs: —
      touches: note.py, tests/test_search.py
      scope: case-insensitive match
      check: python3 -m pytest -q tests/test_search.py
`

func TestTheFullBlueprintIsRead(t *testing.T) {
	b := ReadBlueprint(fullDraft)
	if len(b.Requirements) != 2 || b.Requirements[0].ID != "R1" || len(b.Requirements[0].Criteria) != 2 || b.Requirements[1].ID != "R2" || len(b.Requirements[1].Criteria) != 1 {
		t.Fatalf("requirements = %+v", b.Requirements)
	}
	if !strings.HasPrefix(b.Requirements[1].Text, "Search ignores case") {
		t.Fatalf("R2 text = %q", b.Requirements[1].Text)
	}
	if len(b.Design) != 2 || len(b.NotInPlan) != 1 {
		t.Fatalf("design = %q, not in plan = %q", b.Design, b.NotInPlan)
	}
	if len(b.Rules) != 1 || b.Rules[0].File != "AGENTS.md" || b.Rules[0].Line != 3 || b.Rules[0].Quote != "Use pytest for every test." || len(b.RulesNote) != 1 {
		t.Fatalf("rules = %+v %q", b.Rules, b.RulesNote)
	}
	s := Parse(fullDraft)
	if len(s.Tasks) != 1 || strings.Join(s.Tasks[0].Serves, ",") != "R1,R2" || s.Tasks[0].Scope != "case-insensitive match" {
		t.Fatalf("task = %+v", s.Tasks)
	}
	if err := Complete(fullDraft); err != nil {
		t.Fatal(err)
	}
	all := b.Conditions()
	if len(all) != 3 || all[0].Because != "note.py:12 only lists." || !strings.HasSuffix(all[0].Text, "is listed.") {
		t.Fatalf("conditions = %+v", all)
	}
	for _, c := range all {
		if strings.Join(c.Proof, ",") != "1" {
			t.Fatalf("%s is proved by %q", c.ID, c.Proof)
		}
	}
}

func TestAConditionIsReadInEitherOrder(t *testing.T) {
	for _, line := range []string{
		"- **C1** WHEN a THEN b because: 3 users asked proof: 1, 2.1 (seen in 9)",
		"1. **C1** WHEN a THEN b proof: tasks 1 and 2.1 because: 3 users asked",
	} {
		c, ok := ReadCondition(line)
		if !ok || c.Text != "WHEN a THEN b" || c.Because != "3 users asked" || strings.Join(c.Proof, ",") != "1,2.1" {
			t.Fatalf("%q read as %+v", line, c)
		}
	}
}

// Every condition has a fact under it and a task that shows it, and a task
// that builds on another says what it takes from it. All that is missing is
// said at once.
func TestEveryConditionHasItsFactAndItsProof(t *testing.T) {
	more := fullDraft + "- [ ] **2** Dates\n      serves: R1\n      needs: 1\n      touches: note.py\n      scope: dates\n      check: true\n"
	if err := Complete(more); err == nil || !strings.Contains(err.Error(), "a 'takes:' line on task 2: what it uses from task 1") {
		t.Fatalf("a join without a name: %v", err)
	}
	if err := Complete(strings.Replace(more, "needs: 1\n", "needs: 1\n      takes: the search, one note a line\n", 1)); err != nil {
		t.Fatal(err)
	}
	if got := Parse(strings.Replace(more, "scope: dates\n", "scope: dates that\n      takes the day first\n", 1)).Tasks[1]; got.Takes != "" || !strings.HasSuffix(got.Scope, "takes the day first") {
		t.Fatalf("a sentence of the scope was read as a field: %+v", got)
	}
	broken := strings.NewReplacer(" because: you asked for it proof: task 1", "", "**C3** WHEN", "**C1** WHEN", "proof: 1 (tests 2.1)", "proof: 7").Replace(fullDraft)
	err := Complete(broken)
	for _, want := range []string{"'because:' and the fact it rests on in C2", "'proof:' and the task whose check shows it in C2", "a number of its own for the second C1", "task 7, which C1 names"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("want %q, got %v", want, err)
		}
	}
	// What must be true is the same, so its proof still counts.
	bare := strings.NewReplacer("**C1** ", "", "**C2** ", "", "**C3** ", "", "\n    because: note.py:12 only lists. proof: 1", "", " because: you asked for it proof: task 1", "", " because: notes mix both. proof: 1 (tests 2.1)", "").Replace(fullDraft)
	if was, now := Parse(bare).Tasks[0].Obligation, Parse(fullDraft).Tasks[0].Obligation; was != now {
		t.Fatalf("numbering the conditions opened finished work again:\n%s\n%s", was, now)
	}
	if was, now := Parse(strings.Replace(fullDraft, "exits 0", "exits 1", 1)).Tasks[0].Obligation, Parse(fullDraft).Tasks[0].Obligation; was == now {
		t.Fatal("a changed condition kept its old proof")
	}
}

func TestAThinBlueprintIsSentBackWithItsGaps(t *testing.T) {
	for name, c := range map[string]struct{ text, gap string }{
		"no requirements": {"# P\n\n- [ ] **1** a\n      serves: R1\n      check: true\n", "a Requirements part"},
		"no criteria":     {"# P\n\n## Requirements\n- **R1** x\n\n## Design\n- d\n\n## Tasks\n- [ ] **1** a\n      serves: R1\n      check: true\n", "numbered conditions for R1"},
		"no design":       {"# P\n\n## Requirements\n- **R1** x\n  - WHEN a THEN b\n\n## Tasks\n- [ ] **1** a\n      serves: R1\n      check: true\n", "a Design part"},
		"unserved":        {"# P\n\n## Requirements\n- **R1** x\n  - WHEN a THEN b\n- **R2** y\n  - WHEN c THEN d\n\n## Design\n- d\n\n## Tasks\n- [ ] **1** a\n      serves: R1\n      check: true\n", "a task that serves R2"},
		"serves nothing":  {"# P\n\n## Requirements\n- **R1** x\n  - WHEN a THEN b\n\n## Design\n- d\n\n## Tasks\n- [ ] **1** a\n      check: true\n", "'serves:' line on task 1"},
		"unknown":         {"# P\n\n## Requirements\n- **R1** x\n  - WHEN a THEN b\n\n## Design\n- d\n\n## Tasks\n- [ ] **1** a\n      serves: R1, R9\n      check: true\n", "requirement R9"},
	} {
		err := Complete(c.text)
		if err == nil || !strings.Contains(err.Error(), c.gap) {
			t.Errorf("%s: %v, want %q", name, err, c.gap)
		}
	}
}

func TestPartHeadingsAreReadInEveryUsualForm(t *testing.T) {
	text := "# P\n\nPART 1 — REQUIREMENTS\n\n### R1. One\n2. **C1** WHEN x THEN y because: z proof: 1\n\nPART 2 — DESIGN\n\n- d\n\nPART 3 — TASKS\n\n- [ ] **1** a\n      serves: R1\n      check: true\n"
	if err := Complete(text); err != nil {
		t.Fatal(err)
	}
}

// What never ships is read whole however the line is written: wrapped, or as a
// list under it. Named and left empty, it says nothing.
func TestWhatNeverShipsIsReadWhole(t *testing.T) {
	for name, c := range map[string]struct {
		design string
		never  []string
		says   bool
	}{
		"wrapped":       {"- Never ships: `.env`,\n  `notes/`, `keys/`\n- Storage: one file", []string{".env", "notes/", "keys/"}, true},
		"list under it": {"- **Never ships:**\n  - `.env` — the keys\n  - `notes/`\n- `src/app.js` draws it", []string{".env", "notes/"}, true},
		"plain lines":   {"Never ships: `.env`\nShips: dist\nStorage: one file", []string{".env"}, true},
		"other bullet":  {"- Never ships: `.env`\n- `src/app.js` draws it", []string{".env"}, true},
		"left empty":    {"- Never ships:\n- Ships: dist", nil, false},
		"nothing":       {"- Never ships: —\n- Ships: dist", nil, true},
	} {
		b := ReadBlueprint("# X\n\n## Design\n" + c.design + "\n\n## Tasks\n- [ ] **1** Make it\n")
		if !slices.Equal(b.NeverShips, c.never) || b.SaysShips != c.says {
			t.Errorf("%s: %q, said %t", name, b.NeverShips, b.SaysShips)
		}
	}
}

// A plan reads the same with Windows line ends, a "./" before a path, and its
// parts under "# "; a sentence that ends in a colon opens no part, and a block
// left open that hides tasks is said.
func TestAPlanIsReadAsItWasMeant(t *testing.T) {
	s := Parse("- [ ] **1** Build it\r\n  touches: ./src/a.go\r\n  check:\r\n  ```sh\r\n  go build\r\n  go test\r\n  ```\r\n")
	if got := s.Tasks[0]; got.Check != "go build\ngo test" || !got.AllowsPath("src/a.go") || got.AllowsPath("src/b.go") {
		t.Errorf("%q %q", got.Check, got.Touches)
	}
	b := ReadBlueprint("# Shop\n# Requirements\n- **R1** It opens.\nTasks that exist today:\n- **R2** It closes.\n# Design\n- One file.\n")
	if len(b.Requirements) != 2 || len(b.Design) != 1 {
		t.Errorf("%+v", b)
	}
	if err := Parse("- [ ] **1** A\n  check: `true`\n```\nleft open\n- [ ] **2** B\n").Validate(); err == nil || !strings.Contains(err.Error(), "task 2") {
		t.Errorf("a hidden task is not said: %v", err)
	}
	if err := Parse("- [ ] **1** A\n  check: `true`\n```\nleft open\n").Validate(); err != nil {
		t.Errorf("nothing is hidden: %v", err)
	}
}
