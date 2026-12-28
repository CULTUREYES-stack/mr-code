package main

import (
	"context"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/charmbracelet/x/ansi"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// draftFor writes a plan draft the way the planner does, so the card can be
// built from real text.
func draftFor(t *testing.T, m *model, body string) {
	t.Helper()
	if m.sessionPath == "" {
		if err := m.saveSession(m.messages); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(m.sessionPath+".draft.md", []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

// shortStudyText is a study inside a plan that answers whatever it must find out.
const shortStudyText = `## Study
- **What you want:** the work done as asked, the rest unchanged.
- **What it is made of:** the files it names.
- **What matters most:** that it does what was asked.
- **How it was looked into:** ran ` + "`" + `ls` + "`" + `.
- **What was found:** the place is known.
- **What it is for:** its notes say it, found with ` + "`" + `ls` + "`" + `.
- **How it is today:** None could be tried here; read with ` + "`" + `ls` + "`" + `.
- **Who uses it:** the files ` + "`" + `git grep` + "`" + ` named.
- **What was not known:** nothing is left open.
- **If it goes wrong:** the old file is kept first.
- **What already exists:** None, looked with ` + "`" + `ls` + "`" + `.
- **Versions today:** None, plain files.
- **The people and their pains:** the owner, who does this by hand.
- **Similar products:** None, it is for one person.
- **Who calls it:** None, found with ` + "`" + `git grep` + "`" + `.
- **When a part fails:** the old answer stays.
- **The data itself:** None yet, looked with ` + "`" + `ls` + "`" + `.
- **Who reads the result:** the owner.
- **What follows:** go on.
- **Still open for you:** None.

`

const sampleDraft = `# Days of the week

` + shortStudyText + `## Requirements
- **R1** A program prints the days of the week, in order.
  - **C1** WHEN it runs with no argument THEN it prints Monday to Sunday, one per line. because: you asked for the week. proof: 1
- **R2** It can start from a given day.
  - **C2** WHEN it runs with "monday" THEN its first line is Tuesday. because: you start from any day. proof: 2

## Design
- One file, no dependency.
- A slice of strings, printed in order.
- Approved data: —

### Not in this plan
- Time zones and localisation.
- Not observed: it only prints fixed words.

## Tasks
- [ ] **1** print the days
      serves: R1
      needs —
      touches days.go
      scope: keep the list in order
      check: go run . | grep -c Monday
- [ ] **2** accept a start day
      serves: R2
      needs 1
      takes: the list of days, Monday first
      touches days.go, main.go
      scope: one printed line
      check: go run . monday | head -1 | grep Tuesday
`

// fullPlan wraps tasks in the parts every drafted blueprint has.
func fullPlan(tasks string) string {
	tasks = regexp.MustCompile(`(?m)^(- \[ \] \*\*[0-9.]+\*\*.*)$`).ReplaceAllString(tasks, "$1\n      serves: R1")
	tasks = regexp.MustCompile(`(?m)^(\s*needs:? *[0-9][0-9., ]*)$`).ReplaceAllString(tasks, "$1\n      takes: its file as it is")
	var proof []string
	for _, id := range regexp.MustCompile(`(?m)^- \[[ x]\] \*\*([0-9.]+)\*\*`).FindAllStringSubmatch(tasks, -1) {
		proof = append(proof, id[1])
	}
	return "# Test plan\n\n" + shortStudyText + "## Requirements\n- **R1** The work is done as asked.\n  - **C1** WHEN the work ends THEN every task's check passes. because: you asked for it. proof: " + strings.Join(proof, ", ") + "\n\n## Design\n- Plain files, nothing else changes.\n- **Approved data:** —\n\n### Not in this plan\n- Not observed: there is nothing to start or measure.\n\n## Tasks\n" + tasks
}

// askedFor puts the owner's words under every requirement of a plan.
func askedFor(plan, words string) string {
	return regexp.MustCompile(`(?m)^(- \*\*R\d+\*\* .*)$`).ReplaceAllString(plan, "${1} asked: \""+words+"\"")
}

// TestSpecCard: the owner sees the whole blueprint: requirements with their
// criteria, the design, what is not in the plan, and every task with its wires,
// scope and check.
func TestSpecCard(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.width, m.height = 96, 200
	draftFor(t, &m, sampleDraft)

	card, err := m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	if len(card.Tasks) != 2 {
		t.Fatalf("card has %d tasks, want 2", len(card.Tasks))
	}
	if len(card.Parts.Requirements) != 2 || len(card.Parts.Design) != 3 || len(card.Parts.NotInPlan) != 2 {
		t.Fatalf("parts = %+v", card.Parts)
	}
	view := strings.Join(m.specCardView(card, 96), "\n")
	for _, want := range []string{"Approve this plan?", "Requirements", "R1", "WHEN it runs with no argument", "Design", "A slice of strings", "Not in this plan", "serves R2 · needs 1 · takes the list of days", "C2 WHEN it runs", "because you start from any day", "proof: task 2: go run . monday", "scope keep the list in order", "go run . | grep -c Monday", "2 tasks"} {
		if !strings.Contains(view, want) {
			t.Fatalf("card missing %q:\n%s", want, view)
		}
	}
}

// TestApproveThenStart covers 3.2: approving saves and locks, and does not
// start the work. Starting is a separate act.
func TestApproveThenStart(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	draftFor(t, &m, sampleDraft)

	card, err := m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	m.specCard = &card
	m.draftReady = true
	m.specReview = true

	draftFor(t, &m, "newer draft")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	reopened := testModel()
	reopened.root, reopened.stateDir = m.root, m.stateDir
	if text, _, record, ok := reopened.openPlan(); !ok || text != sampleDraft || record.Project != m.root || record.Name == "" {
		t.Fatalf("a fresh session could not find the approved plan: ok=%v record=%+v", ok, record)
	}
	if _, err := os.Stat(filepath.Join(m.root, ".mrcode")); !os.IsNotExist(err) {
		t.Fatal("approving wrote into the project folder")
	}
	if !m.blueprintLocked {
		t.Fatal("approving did not lock the spec")
	}
	if m.draftReady {
		t.Fatal("the draft is still marked ready after approval")
	}
	locked, err := os.ReadFile(filepath.Join(m.stateDir, "blueprint.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(locked) != sampleDraft {
		t.Fatal("the locked blueprint is not the approved draft")
	}
	// Nothing started: the model was never asked to work.
	if m.busy {
		t.Fatal("approving started the work; starting must be separate")
	}
}

// The plan card's second answer starts the work with file changes allowed,
// as in other agents; Esc keeps talking and changes nothing.
func TestPlanCardCanStartWithEditsAllowed(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.height = 40
	draftFor(t, &m, sampleDraft)
	card, err := m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	m.specCard, m.draftReady, m.specReview = &card, true, true
	if got := m.planChoices(); strings.Join(got, ",") != "start,edits,talk" {
		t.Fatalf("answers: %v", got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.specCard == nil || m.permissionMode != "" {
		t.Fatal("Esc changed something")
	}
	m.specReview = true
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	if m.permissionMode != "edits" || !m.blueprintLocked {
		t.Fatalf("2 did not approve with edits allowed: mode=%q locked=%v", m.permissionMode, m.blueprintLocked)
	}
}

// When work sends a revised plan, the work stops and the plan card opens on
// it: the owner approves it there, the same card as any plan. The marker the
// model ends its reply with never reaches the screen.
func TestRevisedPlanDuringWorkOpensTheCard(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.width, m.height = 96, 40
	draftFor(t, &m, sampleDraft)
	m.blueprintLocked, m.working, m.busy = true, true, true
	m.addBlock("assistant", "Mr. Code", "The check can never pass on macOS.\nNEEDS_OWNER: approve the revised check.")
	m.Update(turnDoneMsg{err: errRevisedPlan})
	if !m.specReview || m.specCard == nil {
		t.Fatal("the revised plan did not open in the plan card")
	}
	if !strings.Contains(m.transcript, "The plan is revised") || strings.Contains(m.transcript, "The step failed") {
		t.Fatalf("the pause did not say why:\n%s", m.transcript)
	}
	m.specReview = false
	if screen := m.View(); strings.Contains(screen, "NEEDS_OWNER") {
		t.Fatalf("the marker reached the screen:\n%s", screen)
	}
}

// A plan taller than the screen says what is below, so tasks under the fold
// are never taken for missing.
func TestTallPlanSaysMoreIsBelow(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.width, m.height = 96, 24
	draftFor(t, &m, sampleDraft)
	card, err := m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	m.specCard, m.specReview = &card, true
	if screen := strings.Join(m.specCardView(card, m.width), "\n"); !strings.Contains(screen, "more lines below · PgDn") {
		t.Fatalf("no hint of the lines below:\n%s", screen)
	}
}

func TestPlanCardKeepsPythonFileNames(t *testing.T) {
	for in, want := range map[string]string{
		"tempconv/__init__.py must not import the CLI": "tempconv/__init__.py must not import the CLI",
		"`tempconv/__init__.py` stays small":           "tempconv/__init__.py stays small",
		"**Files:** `note.py`":                         "Files: note.py",
		"this is __very__ important":                   "this is very important",
	} {
		if got := plainMarks(in); got != want {
			t.Errorf("plainMarks(%q) = %q, want %q", in, got, want)
		}
	}
}

// A check written as a script shows each of its lines on the card.
func TestPlanCardShowsAScriptCheckLineByLine(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.width, m.height = 120, 60
	draftFor(t, &m, "# Count\n\nObjective: count words.\n\n- [ ] **1** Count\n      touches: wc.py\n      scope: count\n      check: sh -e -c '\n[ \"$(python3 wc.py a)\" = 2 ]\ntest -x wc.py\n'\n")
	card, err := m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	view := ansi.Strip(strings.Join(m.specCardView(card, 120), "\n"))
	for _, want := range []string{"check  sh -e -c '", "  [ \"$(python3 wc.py a)\" = 2 ]", "  test -x wc.py"} {
		if !strings.Contains(view, want) {
			t.Fatalf("the card lost %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "count words. [") {
		t.Fatalf("the goal took the script's lines:\n%s", view)
	}
}

// A decision that starts with a link stays a decision.
func TestADecisionWithALinkStaysADecision(t *testing.T) {
	_, decisions, _ := readSpecSections("# P\n\nObjective: x.\n\nDecisions:\n- [Go docs](https://go.dev) say so.\n\n- [ ] **1** a\n      check: true\n")
	if len(decisions) != 1 {
		t.Fatalf("decisions = %q", decisions)
	}
}

// A plan approved before the full blueprint still shows on its old card.
func TestAnOldPlanKeepsItsCard(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.width, m.height = 96, 200
	draftFor(t, &m, "Objective: print hello.\n\nDecisions:\n- One file.\n\n- [ ] **1** hello\n      touches: a.go\n      check: go run .\n")
	card, err := m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	view := strings.Join(m.specCardView(card, 96), "\n")
	for _, want := range []string{"Goal", "print hello", "Decisions", "One file"} {
		if !strings.Contains(view, want) {
			t.Fatalf("old card missing %q:\n%s", want, view)
		}
	}
}

// A card the owner closed does not jump back after every reply. A changed
// plan opens again by itself.
func TestAClosedPlanCardStaysClosed(t *testing.T) {
	for name, key := range map[string]tea.KeyMsg{"not yet": {Type: tea.KeyRunes, Runes: []rune("3")}, "esc": {Type: tea.KeyEsc}} {
		t.Run(name, func(t *testing.T) {
			m := testModel()
			m.stateDir = t.TempDir()
			m.width, m.height = 96, 40
			draftFor(t, &m, sampleDraft)
			m.blueprintLocked = true
			m.Update(turnDoneMsg{err: errRevisedPlan})
			m.specSelfOpened = time.Time{}
			if got := m.planChoices(); got[2] != "talk" || !m.specReview {
				t.Fatalf("the card is not open with Not yet third: %v", got)
			}
			m.Update(key)
			m.Update(turnDoneMsg{})
			if m.specReview {
				t.Fatal("the closed card jumped back after a reply")
			}
			m.runTaskCommand("plan", "/plan review")
			if !m.specReview {
				t.Fatal("/plan review no longer opens it")
			}
			m.leaveCard()
			draftFor(t, &m, strings.Replace(sampleDraft, "\n", "\nOne more line.\n", 1))
			m.Update(turnDoneMsg{})
			if !m.specReview {
				t.Fatal("a changed plan did not open")
			}
		})
	}
}

// Both screens tell the owner the same things before a yes, and nothing of how
// Mr. Code works.
func TestBothCardsTellTheOwnerOnlyWhatIsTheirs(t *testing.T) {
	m, _ := workerModel(t, oneNote)
	m.judgeModels = nil
	m.adviseOnce(context.Background(), "study", "x")
	if m.beginText("unread.study") != "" {
		t.Fatal("a team without advisors is shown as a warning")
	}
	facts := "2 files name what changes: a.go\nCannot be undone: it drops the old rows\nNot known yet: who reads it\nApproved data: 2 files\nMakes new files: b.go"
	for _, kind := range []string{"study", "design", ""} {
		card := specCard{Kind: kind, blueprint: []byte(sampleDraft), Parts: spec.ReadBlueprint(sampleDraft), Tasks: spec.Parse(sampleDraft).Tasks, Size: largeChange, SizeFacts: facts,
			Unread: "ada: no credit", Why: "The colour changes.", Straight: "it is small", Replaces: "\"Old\" (1/3 built)"}
		m.specCard, m.draftReady, m.specReview, m.height = &card, true, true, 0
		_, ask := m.remoteScreen()
		for where, shown := range map[string]string{"terminal": ansi.Strip(strings.Join(m.specCardView(card, 160), "\n")), "phone": ask.Text} {
			for _, want := range []string{"ada: no credit", "The colour changes.", "Cannot be undone: it drops the old rows", "Not known yet: who reads it", "Approved data: 2 files", "It has no study", "\"Old\" (1/3 built)"} {
				if strings.Count(shown, want) != 1 {
					t.Errorf("%s, %q card: %q is there %d times:\n%s", where, kind, want, strings.Count(shown, want), shown)
				}
			}
			for _, own := range []string{"2 files name", "Makes new files", "This change is", "The team", "How it is worked on", "it is small", "Project kind"} {
				if strings.Contains(shown, own) {
					t.Errorf("%s, %q card shows %q", where, kind, own)
				}
			}
			if kind == "" {
				for _, want := range []string{"Requirements", "Design", "Not in this plan", "Tasks", "R1", "C2", "go run . monday"} {
					if !strings.Contains(shown, want) {
						t.Errorf("%s: the plan lacks %q:\n%s", where, want, shown)
					}
				}
				if where == "phone" && (strings.Contains(shown, "- [ ]") || strings.Contains(shown, "touches:")) {
					t.Errorf("the phone shows the plan's file as written:\n%s", shown)
				}
			}
		}
	}
}

// A letter begins a message and never approves the plan, however its card was opened.
func TestALetterNeverApprovesThePlan(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	draftFor(t, &m, sampleDraft)
	card, err := m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	m.specCard, m.draftReady, m.specReview = &card, true, true
	m.input.Focus()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if _, _, _, ok := m.openPlan(); ok || m.input.Value() != "y" {
		t.Fatalf("approved %v, typed %q", ok, m.input.Value())
	}
}

// The card shows what is there: a check with its own spaces, a pattern with
// its stars, a goal that begins with "Task", and Arabic across the whole line.
func TestTheCardShowsWordsAsTheyAre(t *testing.T) {
	for in, want := range map[string]string{"**Bold** and **more**": "Bold and more", "src/**/x and lib/**": "src/**/x and lib/**", "**/*.go": "**/*.go", "**C1**: `go`": "C1: go"} {
		if got := plainMarks(in); got != want {
			t.Errorf("%q is shown as %q", in, got)
		}
	}
	if lines := wrapText(strings.Repeat("كلمة ", 12), 60); len(lines) != 1 {
		t.Errorf("Arabic is cut early: %q", lines)
	}
	if goal, _, _ := readSpecSections("## Objective\nTask manager for my shop\n## Tasks\n- [ ] **1** x"); goal != "Task manager for my shop" {
		t.Errorf("the goal is lost: %q", goal)
	}
	m, _ := workerModel(t, oneNote)
	m.height = 0 // the whole card
	check := "if true; then\n    echo 'a   b'\nfi"
	view := ansi.Strip(strings.Join(m.specCardView(specCard{Tasks: []spec.Task{{ID: "1", Name: "x", Check: check}}}, 100), "\n"))
	if !strings.Contains(view, "    echo 'a   b'") {
		t.Errorf("the check is not shown as it runs:\n%s", view)
	}
}
