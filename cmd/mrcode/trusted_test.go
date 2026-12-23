package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

// Trusted lets every step go ahead; only the owner's "never allow" rules
// stop one. Shift+Tab reaches it.
func TestTrustedIsALevel(t *testing.T) {
	ownSettings(t)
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
		{scopeAction, "Path: other.go"},
		{straightAction, "a plan"},
		{tools.ReadChatsAction, "chats"},
		{generalRuleAction, "a rule"},
	} {
		if got := m.decide(step[0], step[1]); got != "allow" {
			t.Errorf("trusted is a green light, but %s = %s", step[0], got)
		}
	}
	// What a proof stands on is never taken as a yes.
	for _, action := range []string{testWatchAction, strayKeyAction, shipPrivateAction} {
		if got := m.decide(action, "x"); got != "ask" {
			t.Errorf("%s went ahead without the owner: %s", action, got)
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
// it as it was. A project with no level of its own starts with the one set
// last, anywhere; a project that has its own keeps it when another changes.
func TestTheLevelStaysWithTheProject(t *testing.T) {
	ownSettings(t)
	m := testModel()
	m.stateDir = t.TempDir()
	if _, set := m.savedLevel(); set {
		t.Fatal("a first start has a level nobody set")
	}
	m.handleAuto([]string{"/permissions", "trusted"})
	again := testModel()
	again.stateDir = m.stateDir
	if level, set := again.savedLevel(); level != "trusted" || !set {
		t.Fatalf("coming back: %q", level)
	}
	other := testModel()
	other.stateDir = t.TempDir()
	if level, _ := other.savedLevel(); level != "trusted" {
		t.Fatalf("a new project started with %q, not the level set last", level)
	}
	home := testModel()
	home.launch, home.stateDir = true, t.TempDir()
	if level, _ := home.savedLevel(); level != "trusted" {
		t.Fatalf("the home folder started with %q", level)
	}
	other.handleAuto([]string{"/permissions", "edits"})
	if level, _ := again.savedLevel(); level != "trusted" {
		t.Fatalf("a change in another project changed this one's own level to %q", level)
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
	ownSettings(t) // the level it saves stays its own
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

// The home folder has no team of its own: one left there by an older version
// never comes back, and a change made there is where every project without
// its own starts.
func TestTheHomeFolderUsesTheSharedTeam(t *testing.T) {
	ownSettings(t)
	home := testModel()
	home.launch, home.stateDir = true, t.TempDir()
	stale, _ := json.Marshal(providerProfile{BaseURL: "https://openrouter.ai/api/v1", Model: "main", Judges: "glm\nnemotron"})
	if err := os.WriteFile(filepath.Join(home.stateDir, "provider.json"), stale, 0o600); err != nil {
		t.Fatal(err)
	}
	shared, _ := json.Marshal(providerProfile{BaseURL: "https://openrouter.ai/api/v1", Model: "main", Judges: "nemotron"})
	if err := writeState(lastProviderPath(), shared, false); err != nil {
		t.Fatal(err)
	}
	if got := home.startupProvider().Judges; got != "nemotron" {
		t.Fatalf("the home folder started with the advisors %q", got)
	}
	home.baseURL, home.modelName, home.judgeModels = "https://openrouter.ai/api/v1", "main", []string{"nemotron", "kimi"}
	if err := home.saveProvider(); err != nil {
		t.Fatal(err)
	}
	project := testModel()
	project.stateDir = t.TempDir()
	if got := project.startupProvider().Judges; got != "nemotron\nkimi" {
		t.Fatalf("a project without its own team started with %q", got)
	}
}

// "Always allow" on a card holds in every project; one about this project's
// own files holds here only.
func TestAlwaysHoldsEverywhere(t *testing.T) {
	ownSettings(t)
	if !ruleEverywhere("run command") || !ruleEverywhere("mcp") || !ruleEverywhere("read folder") || ruleEverywhere("edit file") || ruleEverywhere(normalizeTool(scopeAction)) {
		t.Fatal("the kinds of step that hold everywhere are wrong")
	}
	m := testModel()
	m.stateDir = t.TempDir()
	if err := m.addRule("run command", "go test", "allow", ruleEverywhere("run command")); err != nil {
		t.Fatal(err)
	}
	other := testModel()
	other.stateDir = t.TempDir()
	if action, _ := other.checkRule("run command", "Command: go test ./..."); action != "allow" {
		t.Fatalf("another project: %q", action)
	}
}
