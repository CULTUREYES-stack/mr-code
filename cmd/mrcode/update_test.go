package main

import "testing"

// A window that stays open looks for a new release again later; once one is
// found, or when the owner asked, nothing more is scheduled.
func TestAnOpenWindowChecksForUpdatesAgain(t *testing.T) {
	t.Setenv("MRCODE_NO_UPDATE", "")
	m := testModel()
	m.stateDir = t.TempDir()
	if _, cmd := m.Update(updateMsg{}); cmd == nil {
		t.Fatal("nothing new was found, and no later check was scheduled")
	}
	if _, cmd := m.Update(updateMsg{requested: true}); cmd != nil {
		t.Fatal("the owner's own check started a second schedule")
	}
	if _, cmd := m.Update(updateMsg{tag: "v9.0.0"}); cmd != nil {
		t.Fatal("a found update kept checking")
	}
}
