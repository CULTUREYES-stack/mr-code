package main

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// A shortcut the owner made sends its text as Enter does; a plain letter
// can never be one.
func TestAShortcutSendsItsText(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	defer func() { shortcuts = map[string]string{} }()
	m := demoModel()
	m.handleShortcut("/shortcut x /help")
	m.handleShortcut("/shortcut ctrl+r /help")
	if len(shortcuts) != 0 {
		t.Fatal("a plain letter or a key Mr. Code uses became a shortcut")
	}
	m.handleShortcut("/shortcut ctrl+t /windows")
	shortcuts = map[string]string{}
	loadKeys()
	if shortcuts["ctrl+t"] != "/windows" {
		t.Fatalf("not kept: %v", shortcuts)
	}
	m.input.SetValue("half a sentence")
	before := len(m.blocks)
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	if m.input.Value() != "half a sentence" || len(m.blocks) == before && m.menu == nil && m.infoCard == nil {
		t.Fatalf("not sent, or the message being written is gone: box %q", m.input.Value())
	}
}

// Vim typing: Esc in a draft goes to normal mode, where keys move and edit
// instead of typing; i types again.
func TestVimTypingMovesAndEdits(t *testing.T) {
	defer func(on bool) { vimTyping = on }(vimTyping)
	vimTyping = true
	m := demoModel()
	m.busy = false
	m.input.SetValue("one two\nthree")
	key := func(s string) {
		if s == "esc" {
			m.Update(tea.KeyMsg{Type: tea.KeyEsc})
			return
		}
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
	}
	key("esc")
	if !m.vimNormal {
		t.Fatal("Esc did not go to normal mode")
	}
	key("d")
	key("d")
	if m.input.Value() != "one two" {
		t.Fatalf("dd left %q", m.input.Value())
	}
	key("0")
	key("x")
	key("A")
	key("!")
	if m.input.Value() != "ne two!" || m.vimNormal {
		t.Fatalf("got %q normal=%v", m.input.Value(), m.vimNormal)
	}
	// Sent from normal mode, the next message is typed as usual.
	key("esc")
	m.input.SetValue("")
	key("a")
	if m.vimNormal || m.input.Value() != "a" {
		t.Fatalf("normal mode stayed after the box emptied: %q", m.input.Value())
	}
}
