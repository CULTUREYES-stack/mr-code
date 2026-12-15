package spec

import (
	"strings"
	"testing"
)

const fullDraft = `# Add search to notes

Status: draft for the owner.

## Requirements
- **R1** A note can be found by a word in it.
  - WHEN the owner runs "note search milk" THEN every note containing milk is listed.
  - WHEN no note matches THEN it says "no notes found" and exits 0.
- **R2.** Search ignores case.
  1. WHEN the owner searches "MILK" THEN notes with "milk" are listed.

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
}

func TestAThinBlueprintIsSentBackWithItsGaps(t *testing.T) {
	for name, c := range map[string]struct{ text, gap string }{
		"no requirements": {"# P\n\n- [ ] **1** a\n      serves: R1\n      check: true\n", "a Requirements part"},
		"no criteria":     {"# P\n\n## Requirements\n- **R1** x\n\n## Design\n- d\n\n## Tasks\n- [ ] **1** a\n      serves: R1\n      check: true\n", "criteria for R1"},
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
	text := "# P\n\nPART 1 — REQUIREMENTS\n\n### R1. One\n2. WHEN x THEN y\n\nPART 2 — DESIGN\n\n- d\n\nPART 3 — TASKS\n\n- [ ] **1** a\n      serves: R1\n      check: true\n"
	if err := Complete(text); err != nil {
		t.Fatal(err)
	}
}
