package main

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// Trusted lets every step go ahead; the owner's "never allow" rules and
// changes to rules files still stop. Shift+Tab never reaches it.
func TestTrustedIsALevel(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.permissionMode = "trusted"
	for _, step := range [][2]string{
		{"Run command", "Command: git push origin main"},
		{"Run command", "Command: rm -rf build"},
		{"MCP", "server: github · create_issue"},
		{"Edit file", "Path: main.go\nBefore: 1 bytes · After: 2 bytes"},
	} {
		if got := m.decide(step[0], step[1]); got != "allow" {
			t.Errorf("trusted: %s %q = %s", step[0], step[1], got)
		}
	}
	if got := m.decide("Edit file", "Path: AGENTS.md\nBefore: 1 bytes · After: 2 bytes"); got != "ask" {
		t.Errorf("a rules file edit in trusted = %s", got)
	}
	m.sessionRules = append(m.sessionRules, approvalRule{Tool: "run command", Pattern: "git push", Action: "deny"})
	if got := m.decide("Run command", "Command: git push origin main"); got != "deny" {
		t.Errorf("never allow in trusted = %s", got)
	}
	seen := map[string]bool{}
	for range 6 {
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
		m = *next.(*model)
		seen[m.permissionMode] = true
	}
	if seen["trusted"] || !seen[""] || !seen["edits"] || !seen["auto"] {
		t.Errorf("Shift+Tab went through %v", seen)
	}
}
