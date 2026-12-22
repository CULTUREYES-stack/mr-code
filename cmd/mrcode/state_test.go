package main

import (
	"os/exec"

	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
)

// TestStateTellsTheTruth covers the point of the command: it reports where the
// project stands from git and the disk, never from what an earlier report said.
func TestStateTellsTheTruth(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	for _, args := range [][]string{{"init"}, {"-c", "user.name=T", "-c", "user.email=t@t", "add", "-A"}, {"-c", "user.name=T", "-c", "user.email=t@t", "commit", "--allow-empty", "-m", "first"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = m.root
		_ = cmd.Run()
	}
	report := ansi.Strip(infoRows(m.stateRows()))
	if !strings.Contains(report, "Branch") || !strings.Contains(report, "Commit") {
		t.Fatalf("the state does not name the commit:\n%s", report)
	}
	// A repo with no upstream says so; it does not claim to be pushed.
	if !strings.Contains(report, "Pushed") {
		t.Fatalf("the state does not say whether it is pushed:\n%s", report)
	}
	if strings.Contains(report, "✓ pushed") {
		t.Fatalf("a repo with no upstream was called pushed:\n%s", report)
	}
}

// TestStateAdmitsWhatItCannotKnow covers the other half: with no git at all, the
// report says so instead of pretending.
func TestStateAdmitsWhatItCannotKnow(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	report := ansi.Strip(infoRows(m.stateRows()))
	if !strings.Contains(report, "not a git repository") {
		t.Fatalf("a folder with no git was not reported honestly:\n%s", report)
	}
}
