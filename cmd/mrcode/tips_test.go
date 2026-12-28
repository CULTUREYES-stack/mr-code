package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// A tip shows each time its moment comes, only while its helper is off, under
// the work and never in the chat; it turns nothing on, and the owner can hide
// all of them.
func TestTipsFitTheMomentAndTurnNothingOn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	defer func() { tips.loaded, tipsOn = false, true; shownTip.Store("") }()
	tips.loaded, tipsOn = false, true
	defer func(e, c, v bool) { editErrors, commitTasks, vimTyping = e, c, v }(editErrors, commitTasks, vimTyping)
	editErrors, commitTasks, vimTyping = false, false, false

	first := tipFor("edit")
	if !strings.Contains(first, "Errors after edits") || tipFor("edit") != first {
		t.Fatalf("the tip did not come again when its moment came again: %q", first)
	}
	if editErrors {
		t.Fatal("a tip turned its helper on")
	}
	commitTasks = true
	if tipFor("proven") != "" {
		t.Fatal("a tip for a helper already on")
	}

	m := testModel()
	m.width, m.height = 100, 30
	m.tipNow("edit")
	if strings.Contains(m.transcript, "Errors after edits") {
		t.Fatal("a tip went into the chat")
	}
	m.busy = true
	if !strings.Contains(m.View(), "Errors after edits") {
		t.Fatal("the tip is not under the work while Mr. Code works")
	}
	m.busy = false
	if strings.Contains(m.View(), "Errors after edits") {
		t.Fatal("the tip stayed when Mr. Code was not working")
	}

	setTips(false)
	tips.loaded = false
	if tipFor("draft") != "" || tipsOn {
		t.Fatal("tips were hidden but showed")
	}
}

// A tip belongs to its turn: when the turn ends it is gone, so a tip about a
// helper the owner just turned on does not stay under every later turn.
func TestATipEndsWithItsTurn(t *testing.T) {
	m := testModel()
	shownTip.Store("Tip: a helper")
	m.Update(turnDoneMsg{})
	if currentTip() != "" {
		t.Fatalf("the tip stayed after its turn: %q", currentTip())
	}
}

// A tip has colour: "Tip" in the tip colour, the command in the accent.
func TestTipLineHasItsColours(t *testing.T) {
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(before)
	m := &model{}
	m.applyTheme("light")
	defer m.applyTheme("dark")
	segs := styledLine(tipLine("Tip: /review has a model read all the changes."), m.colourRoles())
	roles := map[string]string{}
	for _, s := range segs {
		roles[strings.TrimSpace(s.T)] = s.R
	}
	if roles["Tip"] != "tool" || roles["/review"] != "accent" || segs[len(segs)-1].R != "dim" {
		t.Fatalf("tip pieces = %+v", segs)
	}
	if plain := ansi.Strip(tipLine("Tip: /review has a model read all the changes.")); plain != "  ⎿ Tip: /review has a model read all the changes." {
		t.Fatalf("tip words = %q", plain)
	}
}

// Each list of a setting turns it on and off, not only opens.
func TestOnOffListsDoWhatTheySay(t *testing.T) {
	ownSettings(t)
	defer func(was bool) { tipsOn = was }(tipsOn)
	m := testModel()
	m.stateDir = t.TempDir()
	for name, one := range map[string]struct {
		open func()
		on   func() bool
	}{
		"mouse": {m.mouseMenu, func() bool { return m.mouseOn }},
		"tips":  {m.tipsMenu, func() bool { return tipsOn }},
		"usage": {m.usageNoteMenu, usageNoteOn},
	} {
		for i, want := range []bool{true, false} {
			one.open()
			m.menu.items[i].pick(&m)
			if one.on() != want {
				t.Errorf("%s: row %d left it %t", name, i, one.on())
			}
		}
	}
	m.themeMenu()
	m.menu.items[2].pick(&m)
	if m.themeName != themes[2].name {
		t.Errorf("the theme is %q", m.themeName)
	}
	m.applyTheme("dark")
}
