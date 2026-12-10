package main

import "testing"

// An edit approval must save a directory scope, so a second file in the same
// directory does not ask again.
func TestEditApprovalScope(t *testing.T) {
	m := &model{root: t.TempDir(), stateDir: t.TempDir()}
	detail := "Path: cmd/mrcode/tui.go\nReplace one passage"
	rule := rulePattern("edit file", detail)
	if rule != "cmd/mrcode" {
		t.Fatalf("scope=%q, want the directory cmd/mrcode", rule)
	}
	m.addRule(normalizeTool("edit file"), rule, "allow")
	if action, found := m.checkRule("edit file", "Path: cmd/mrcode/main.go\nAnother passage"); !found || action != "allow" {
		t.Fatalf("second file in the same directory asked again: found=%v action=%q", found, action)
	}
	if _, found := m.checkRule("edit file", "Path: internal/agent/agent.go\nElsewhere"); found {
		t.Fatal("a file in another directory was allowed without asking")
	}
}
