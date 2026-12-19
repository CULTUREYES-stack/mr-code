package main

import (
	"strings"
	"testing"
)

// A tip shows once, only while its helper is off, turns nothing on, and the
// owner can hide all of them.
func TestTipsShowOnceAndTurnNothingOn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	defer func() { tips.seen, tips.loaded, tipsOn = nil, false, true }()
	tips.seen, tips.loaded, tipsOn = nil, false, true
	defer func(e, c, v bool) { editErrors, commitTasks, vimTyping = e, c, v }(editErrors, commitTasks, vimTyping)
	editErrors, commitTasks, vimTyping = false, false, false

	first := tipFor("edit")
	if !strings.Contains(first, "Errors after edits") || tipFor("edit") != "" {
		t.Fatalf("not once: %q", first)
	}
	if editErrors {
		t.Fatal("a tip turned its helper on")
	}
	commitTasks = true
	if tipFor("proven") != "" {
		t.Fatal("a tip for a helper already on")
	}
	// Seen tips stay seen in a new window.
	tips.seen, tips.loaded = nil, false
	if tipFor("edit") != "" {
		t.Fatal("a seen tip came back")
	}
	setTips(false)
	tips.seen, tips.loaded = nil, false
	if tipFor("draft") != "" || tipsOn {
		t.Fatal("tips were hidden but showed")
	}
}
