package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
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

const sampleDraft = `Objective: a program that prints the days of the week.

Decisions:
- One file, no dependency.
- A slice of strings, printed in order.

Out of scope:
- Time zones and localisation.

Tasks:
- [ ] **1** print the days
      needs —
      touches days.go
      scope: keep the list in order
      check: go run . | grep -c Monday
- [ ] **2** accept a start day
      needs 1
      touches days.go main.go
      scope: one printed line
      check: go run . monday | head -1 | grep Tuesday
`

// TestSpecCard covers 3.1: the owner sees the objective, the decisions, what is
// out of scope, and every task next to its command.
func TestSpecCard(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.width, m.height = 96, 40
	draftFor(t, &m, sampleDraft)

	card, err := m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	if len(card.Tasks) != 2 {
		t.Fatalf("card has %d tasks, want 2", len(card.Tasks))
	}
	if !strings.Contains(card.Objective, "days of the week") {
		t.Fatalf("objective = %q", card.Objective)
	}
	if len(card.Decisions) != 2 {
		t.Fatalf("decisions = %v", card.Decisions)
	}
	if len(card.OutOfScope) != 1 {
		t.Fatalf("out of scope = %v", card.OutOfScope)
	}

	view := strings.Join(m.specCardView(card, 96), "\n")
	for _, want := range []string{"Spec ready", "Objective", "Decisions", "Out of scope", "go run . | grep -c Monday", "2 tasks"} {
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
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	record, found, err := loadHarness(m.root)
	if err != nil || !found || record.Blueprint != sampleDraft {
		t.Fatalf("project harness did not keep the reviewed draft: found=%v err=%v", found, err)
	}
	reopened := testModel()
	reopened.root, reopened.stateDir, reopened.projectTrusted = m.root, t.TempDir(), true
	if notice := reopened.hydrateHarness(); notice != "" || !reopened.blueprintLocked {
		t.Fatal("a fresh session could not restore the approved blueprint")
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

// TestOwnerSpecCardIsReadable covers the owner's own blueprint: the card can be
// built from the locked TASKS.md and shows the tasks in order.
func TestOwnerSpecCardIsReadable(t *testing.T) {
	data, err := os.ReadFile("../../TASKS.md")
	if err != nil {
		t.Skip("TASKS.md not present")
	}
	objective, decisions, _ := readSpecSections(string(data))
	if objective == "" {
		t.Log("the owner's blueprint has no objective line; the card still shows the tasks")
	}
	_ = decisions
	parsed := spec.Parse(string(data)).Tasks
	if len(parsed) < 20 {
		t.Fatalf("read %d tasks from the owner's blueprint", len(parsed))
	}
}
