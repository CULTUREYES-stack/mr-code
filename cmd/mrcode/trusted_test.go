package main

import (
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

// Trusted lets every step go ahead; only the owner's "never allow" rules
// stop one. Shift+Tab reaches it.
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
	for _, step := range [][2]string{
		{"Edit file", "Path: AGENTS.md\nBefore: 1 bytes · After: 2 bytes"},
		{tools.OutsideSandboxAction, "Command: gh pr list"},
		{tools.OwnerBrowserAction, "https://shop.example · /"},
		{tools.ComputerAction, "Look at the screen"},
		{testWatchAction, "weaker tests"},
		{scopeAction, "Path: other.go"},
		{straightAction, "a plan"},
		{tools.ReadChatsAction, "chats"},
		{generalRuleAction, "a rule"},
	} {
		if got := m.decide(step[0], step[1]); got != "allow" {
			t.Errorf("trusted is a green light, but %s = %s", step[0], got)
		}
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
	if !seen["trusted"] || !seen[""] || !seen["edits"] || !seen["auto"] {
		t.Errorf("Shift+Tab went through %v", seen)
	}
}

// The level the owner sets is kept with the project: coming back to it sets
// it as it was, and another project keeps its own.
func TestTheLevelStaysWithTheProject(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.handleAuto([]string{"/permissions", "trusted"})
	again := testModel()
	again.stateDir = m.stateDir
	if level, set := again.savedLevel(); level != "trusted" || !set {
		t.Fatalf("coming back: %q", level)
	}
	other := testModel()
	other.stateDir = t.TempDir()
	if _, set := other.savedLevel(); set {
		t.Fatal("another project took this one's level")
	}
	m.handleAuto([]string{"/permissions", "ask"})
	if level, set := again.savedLevel(); level != "" || !set {
		t.Fatal("going back to ask each time was not kept")
	}
}

// The card, the level and the saved rules are one: "always" on a card is
// kept with the project and lets the next one go ahead after a restart,
// whatever kind of step it is, and a saved level does the same for all.
func TestTheCardTheLevelAndTheRulesAreWired(t *testing.T) {
	state := t.TempDir()
	for _, step := range [][2]string{
		{"Edit file", "Path: MRCODE.md\nBefore: 1 bytes · After: 2 bytes"},
		{tools.OutsideSandboxAction, "Working directory: /p\nWhy: needs gh's login\nCommand: gh pr list"},
		{tools.ComputerAction, "Look at the screen"},
	} {
		m := testModel()
		m.stateDir = state
		m.width, m.height = 100, 40
		if got := m.decide(step[0], step[1]); got != "ask" {
			t.Fatalf("%s asked nothing at ask each time: %s", step[0], got)
		}
		rules, label := ruleScope(step[0], step[1])
		answer := make(chan bool, 1)
		m.pending = &approvalMsg{prompt: step[0] + "\n" + step[1], answer: answer, tool: normalizeTool(step[0]), rules: rules, rule: label}
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
		if !<-answer {
			t.Fatalf("%s: always was not a yes", step[0])
		}
		next := testModel()
		next.stateDir = state
		if got := next.decide(step[0], step[1]); got != "allow" {
			t.Errorf("%s: always on the card did not hold after a restart: %s", step[0], got)
		}
	}
	m := testModel()
	m.stateDir = t.TempDir()
	m.handleAuto([]string{"/permissions", "trusted"})
	next := testModel()
	next.stateDir = m.stateDir
	next.permissionMode, _ = next.savedLevel()
	if got := next.decide(tools.OwnerBrowserAction, "https://shop.example · /"); got != "allow" {
		t.Errorf("a saved trusted level did not hold after a restart: %s", got)
	}
}
