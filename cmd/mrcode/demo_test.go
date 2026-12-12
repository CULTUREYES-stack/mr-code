package main

import (
	"strings"
	"testing"
)

// TestDemoFitsOneScreen covers why the demo exists: the owner must be able to see
// the whole interface at once, not read a description of it. A demo that scrolls
// hides the thing it is meant to show.
func TestDemoFitsOneScreen(t *testing.T) {
	m := demoModel()
	m.width, m.height = 92, 40
	m.refreshTranscript()
	lines := strings.Split(m.transcript, "\n")
	if len(lines) > 20 {
		t.Fatalf("the demo transcript is %d lines; it must fit one screen", len(lines))
	}
	view := m.View()
	for _, want := range []string{"Demo · sample transcript", "You", "Mr. Code", "tasks", "proven"} {
		if !strings.Contains(view, want) {
			t.Fatalf("the demo does not show %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Connected") || strings.Contains(view, "▶ worker") {
		t.Fatalf("the demo shows live status:\n%s", view)
	}
	// The owner's words and the answer must read differently.
	if !strings.Contains(view, "│ You") {
		t.Fatalf("the owner's message has no mark:\n%s", view)
	}
}
