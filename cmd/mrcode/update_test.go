package main

import (
	"strings"
	"testing"
)

// A window that stays open looks for a new release again later, also after it
// found one; what the owner asked for starts no clock of its own.
func TestAnOpenWindowChecksForUpdatesAgain(t *testing.T) {
	t.Setenv("MRCODE_NO_UPDATE", "")
	m := testModel()
	m.stateDir = t.TempDir()
	for _, tag := range []string{"", "v9.0.0"} {
		if _, cmd := m.Update(updateMsg{tag: tag}); cmd == nil {
			t.Fatalf("%q was found, and no later check was scheduled", tag)
		}
		for _, msg := range []updateMsg{{tag: tag, requested: true}, {tag: tag, once: true}} {
			if _, cmd := m.Update(msg); cmd != nil {
				t.Fatalf("%+v started a second clock", msg)
			}
		}
	}
}

// A new version is said on the start screen, once in an open chat when no turn
// runs, and again in a new session, until the owner puts it off.
func TestANewVersionShowsOnTheScreen(t *testing.T) {
	t.Setenv("MRCODE_NO_UPDATE", "1")
	useHome(t.Setenv, t.TempDir())
	m := testModel()
	said := func() int { return strings.Count(m.transcript, "New version 9.0.0 is out") }
	m.Update(updateMsg{tag: "v9.0.0"})
	if said() != 1 || len(m.blocks) != 0 {
		t.Fatalf("the start screen says it %d times:\n%s", said(), m.transcript)
	}
	m.runCommand("/new")
	m.Update(nil)
	m.Update(nil)
	if said() != 1 {
		t.Fatalf("a new session says it %d times:\n%s", said(), m.transcript)
	}
	m.busy = true
	m.Update(updateMsg{tag: "v9.1.0"})
	if strings.Contains(m.transcript, "9.1.0") {
		t.Error("it was written into a turn")
	}
	m.Update(turnDoneMsg{})
	if strings.Count(m.transcript, "New version 9.1.0 is out") != 1 {
		t.Errorf("not said after the turn:\n%s", m.transcript)
	}
	m.runCommand("/update later")
	m.Update(updateMsg{tag: "v9.1.0"})
	m.runCommand("/new")
	m.Update(nil)
	if strings.Contains(m.transcript, "9.1.0") || m.updateVersion != "" {
		t.Error("what the owner put off came back")
	}
	later := testModel() // opened again
	if later.Update(updateMsg{tag: "v9.1.0"}); later.updateVersion != "" {
		t.Error("what the owner put off came back in a new window")
	}
	if m.Update(updateMsg{tag: "v9.2.0"}); !strings.Contains(m.transcript, "New version 9.2.0 is out") {
		t.Error("a newer one was not said")
	}
}
