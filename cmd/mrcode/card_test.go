package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestApprovalCard covers 2.3: the card says what will happen, what will not be
// touched, and whether it can be undone.
func TestApprovalCard(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 30
	m.pending = &approvalMsg{
		prompt: "edit file\nPath: cmd/mrcode/render.go\nReplace one passage",
		answer: make(chan bool, 1),
		tool:   "edit file",
		scope:  "cmd/mrcode",
		rule:   "cmd/mrcode",
	}
	view := m.View()
	for _, want := range []string{"Change a file", "Touches:", "cmd/mrcode", "Untouched:", "Undo:", "[A]"} {
		if !strings.Contains(view, want) {
			t.Fatalf("card missing %q:\n%s", want, view)
		}
	}
}

// TestApprovalCardSaysWhenItCannotBeUndone covers the promise that a risky step
// is named as risky rather than buried.
func TestApprovalCardSaysWhenItCannotBeUndone(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 30
	m.pending = &approvalMsg{
		prompt:       "run command\nCommand: rm -rf build",
		answer:       make(chan bool, 1),
		tool:         "run command",
		scope:        "one command",
		irreversible: true,
	}
	view := m.View()
	if !strings.Contains(view, "Cannot be undone") {
		t.Fatalf("an irreversible step was not named:\n%s", view)
	}
}

// TestSafeAnswerIsTheDefault covers the point the owner made: most people press
// a card to keep the work moving, not because they understood it. Enter must do
// the reversible thing, so not reading loses nothing.
func TestSafeAnswerIsTheDefault(t *testing.T) {
	m := testModel()
	answer := make(chan bool, 1)
	m.pending = &approvalMsg{prompt: "run command\nCommand: go test", answer: answer, tool: "run command"}

	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := <-answer; got {
		t.Fatal("Enter approved a step; the safe answer must be the default")
	}
	if m.pending != nil {
		t.Fatal("the card stayed open after the owner answered")
	}
	if !strings.Contains(m.status, "safe") {
		t.Fatalf("status does not confirm nothing changed: %q", m.status)
	}
}

// TestApprovalScopeNamesTheBoundary covers the card's boundary line.
func TestApprovalScopeNamesTheBoundary(t *testing.T) {
	if got := approvalScope("edit file", "Path: cmd/mrcode/tui.go\nchange"); got != "cmd/mrcode" {
		t.Fatalf("scope = %q, want the directory", got)
	}
	if got := approvalScope("run command", "Command: go test ./..."); got != "go test ./..." {
		t.Fatalf("scope = %q, want the command", got)
	}
}

// TestIrreversibleIsDetected covers what counts as undoing-impossible.
func TestIrreversibleIsDetected(t *testing.T) {
	for _, step := range []string{"rm -rf build", "git reset --hard HEAD", "git push --force"} {
		if !isIrreversible("run command", "Command: "+step) {
			t.Fatalf("%q was not treated as irreversible", step)
		}
	}
	if isIrreversible("run command", "Command: go test ./...") {
		t.Fatal("a test run was called irreversible")
	}
}
