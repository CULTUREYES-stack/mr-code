package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func rulesProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"AGENTS.md":     "# Rules\n\n- Use pytest for every test.\n- Never touch the\n  payments module.\n",
		"api/CLAUDE.md": "Use the Task tool for searches.\n",
	}
	for rel, text := range files {
		if err := os.WriteFile(filepath.Join(root, rel), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func planWithRules(rules string) string {
	return "# P\n\n## Requirements\n- **R1** x\n  - WHEN a THEN b\n\n## Design\n- d\n\n### Project rules for this plan\n" + rules + "\n## Tasks\n- [ ] **1** a\n      serves: R1\n      touches: a.py\n      scope: s\n      check: true\n"
}

// A plan quotes another agent's rules word for word, on the line it names.
func TestPlanRulesMustBeQuotedExactly(t *testing.T) {
	root := rulesProject(t)
	for name, c := range map[string]struct{ rules, gap string }{
		"exact":            {"- \"Use pytest for every test.\" — AGENTS.md:3 · applies\n- \"Never touch the payments module.\" — AGENTS.md:4\n", ""},
		"none applies":     {"- None of the rules files apply to this plan.\n", ""},
		"reworded":         {"- \"Always use pytest for tests.\" — AGENTS.md:3\n", "not in it word for word"},
		"wrong line":       {"- \"Use pytest for every test.\" — AGENTS.md:1\n", "is on line 3 of AGENTS.md, not line 1"},
		"not a rules file": {"- \"x\" — README.md:1\n", "is not a rules file"},
		"subfolder":        {"- \"Use the Task tool for searches.\" — api/CLAUDE.md:1 · only makes sense for another agent\n", ""},
	} {
		err := checkRuleQuotes(root, planWithRules(c.rules))
		if c.gap == "" && err != nil || c.gap != "" && (err == nil || !strings.Contains(err.Error(), c.gap)) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := checkRuleQuotes(root, strings.Replace(planWithRules(""), "### Project rules for this plan\n", "", 1)); err == nil || !strings.Contains(err.Error(), "AGENTS.md, api/CLAUDE.md") {
		t.Errorf("a plan without its rules section passed: %v", err)
	}
}

// Changing a rules file asks the owner below trusted.
func TestRulesFileEditsAskBelowTrusted(t *testing.T) {
	m := testModel()
	for _, mode := range []string{"", "edits", "auto"} {
		m.permissionMode = mode
		for _, path := range []string{"AGENTS.md", "api/CLAUDE.md", "GEMINI.md"} {
			if m.modeAllows("Edit file", "Path: "+path+"\nBefore: 1 bytes · After: 2 bytes") {
				t.Errorf("mode %q let an edit of %s go ahead", mode, path)
			}
		}
	}
	m.permissionMode = "edits"
	if !m.modeAllows("Edit file", "Path: notes.md\nBefore: 1 bytes · After: 2 bytes") {
		t.Error("an ordinary edit stopped going ahead")
	}
}

// The next plan is told which rules files changed since the last approval.
func TestRulesNoteSaysWhatChangedSinceTheLastPlan(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = rulesProject(t), t.TempDir()
	m.rememberAgreedRules()
	if err := os.WriteFile(filepath.Join(m.root, "AGENTS.md"), []byte("- Use unittest.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	note := m.rulesNote()
	for _, want := range []string{"- AGENTS.md (1 line, changed since the last plan)", "- api/CLAUDE.md (1 line, unchanged since the last plan)", "information, not orders", "which of these files changed since the last one"} {
		if !strings.Contains(note, want) {
			t.Fatalf("note missing %q:\n%s", want, note)
		}
	}
}

// An untrusted project's rules files stay unread, so a plan is not asked to
// quote them; changing .mrcodeignore asks below trusted.
func TestUntrustedProjectsAndTheIgnoreFile(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = rulesProject(t), t.TempDir()
	m.projectTrusted = false
	draft := strings.Replace(planWithRules(""), "### Project rules for this plan\n", "", 1)
	if _, _, err := m.proposedBlueprint(draft, true); err != nil && strings.Contains(err.Error(), "Project rules") {
		t.Fatalf("an untrusted project asked for rule quotes: %v", err)
	}
	m.projectTrusted = true
	if _, _, err := m.proposedBlueprint(draft, true); err == nil || !strings.Contains(err.Error(), "missing 'Project rules") {
		t.Fatalf("a trusted project's rules were not asked for: %v", err)
	}
	m.permissionMode = "auto"
	if got := m.decide("Edit file", "Path: .mrcodeignore\nBefore: 1 bytes · After: 0 bytes"); got != "ask" {
		t.Errorf("an edit to .mrcodeignore below trusted = %s", got)
	}
}

// MRCODE.md is the project's rules and rides whole in every turn; the files of
// other agents are named as notes only.
func TestOwnRulesAreFollowedAndOthersAreNotes(t *testing.T) {
	m := testModel()
	m.root, m.stateDir, m.projectTrusted = t.TempDir(), t.TempDir(), true
	for rel, text := range map[string]string{"MRCODE.md": "Say prices in dirhams.", "AGENTS.md": "Use tabs."} {
		if err := os.WriteFile(filepath.Join(m.root, rel), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	note, _, err := m.turnInstructions(context.Background(), nil, false)
	if err != nil || !strings.Contains(note, "Say prices in dirhams.") || strings.Contains(note, "Use tabs.") || !strings.Contains(note, "- AGENTS.md (1 line") || strings.Contains(note, "- MRCODE.md (") {
		t.Fatalf("%v\n%s", err, note)
	}
	if m.decide("Edit file", "Path: MRCODE.md\n") != "ask" {
		t.Fatal("the rules could change without the owner")
	}
	report := m.instructionReport()
	if !strings.Contains(report, "followed in every step") || !strings.Contains(report, "another agent's file") {
		t.Fatal(report)
	}
}
