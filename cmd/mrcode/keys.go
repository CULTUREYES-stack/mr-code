package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Shortcuts the owner made: a key types its text and sends it, as Enter
// does. Kept for every project.
var shortcuts = map[string]string{}

// vimTyping: Esc in a draft goes to vim's normal mode. Off by default.
var vimTyping = false

func keysPath(name string) string { return filepath.Join(filepath.Dir(settingsPath()), name) }

func loadKeys() {
	if data, err := os.ReadFile(keysPath("shortcuts")); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if key, text, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
				shortcuts[key] = text
			}
		}
	}
	if data, err := os.ReadFile(keysPath("typing")); err == nil {
		vimTyping = strings.TrimSpace(string(data)) == "vim"
	}
}

func saveShortcuts() {
	var lines []string
	for key, text := range shortcuts {
		lines = append(lines, key+" "+text)
	}
	sort.Strings(lines)
	_ = os.MkdirAll(filepath.Dir(keysPath("shortcuts")), 0o700)
	_ = os.WriteFile(keysPath("shortcuts"), []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

// A shortcut is a key with Ctrl or Alt, or a function key, so typing is
// never taken; Ctrl+C always stays the way out.
var shortcutKey = regexp.MustCompile(`^((ctrl|alt)\+.+|f([1-9]|1[0-2]))$`)

// takenKeys are keys Mr. Code or the message box already answer.
var takenKeys = strings.Fields("ctrl+a ctrl+b ctrl+c ctrl+d ctrl+e ctrl+f ctrl+g ctrl+h ctrl+i ctrl+j ctrl+k ctrl+l ctrl+m ctrl+n ctrl+o ctrl+p ctrl+r ctrl+s ctrl+u ctrl+v ctrl+w ctrl+up ctrl+down ctrl+home ctrl+end alt+left alt+right alt+b alt+f alt+d alt+backspace alt+enter")

// handleShortcut is /shortcut: list them, add one, or take one away.
func (m *model) handleShortcut(text string) {
	key, typed, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(text, "/shortcut")), " ")
	key, typed = strings.ToLower(key), strings.TrimSpace(typed)
	switch {
	case key == "":
		var lines []string
		for k, t := range shortcuts {
			lines = append(lines, k+" → "+t)
		}
		sort.Strings(lines)
		if len(lines) == 0 {
			lines = append(lines, "No shortcuts yet.")
		}
		m.addBlock("notice", "Shortcuts", strings.Join(lines, "\n")+"\n\n/shortcut ctrl+t /tab new makes one; /shortcut ctrl+t takes it away.")
	case !shortcutKey.MatchString(key):
		m.addBlock("notice", "Shortcuts", key+" cannot be a shortcut: use Ctrl or Alt with a key, or F1 to F12.")
	case slices.Contains(takenKeys, key):
		m.addBlock("notice", "Shortcuts", key+" is already Mr. Code's or the message box's: pick another, such as ctrl+t, alt+1 or f5.")
	case typed == "":
		delete(shortcuts, key)
		saveShortcuts()
		m.addBlock("notice", "Shortcuts", key+" is no shortcut now.")
	default:
		shortcuts[key] = typed
		saveShortcuts()
		m.addBlock("notice", "Shortcuts", key+" now sends: "+typed)
	}
}

func (m *model) typingMenu() {
	set := func(vim bool) func(*model) tea.Cmd {
		return func(m *model) tea.Cmd {
			vimTyping, m.vimNormal = vim, false
			mode := "normal"
			if vim {
				mode = "vim"
			}
			_ = os.MkdirAll(filepath.Dir(keysPath("typing")), 0o700)
			_ = os.WriteFile(keysPath("typing"), []byte(mode+"\n"), 0o600)
			m.addBlock("notice", "Typing", "Typing: "+mode+".")
			return nil
		}
	}
	m.openMenu("Typing in the message box", []menuItem{
		{label: "Normal", detail: "type as in any text box", current: !vimTyping, pick: set(false)},
		{label: "Vim", detail: "Esc in a draft: h j k l w b 0 $ x dd D, i a I A o O to type again", current: vimTyping, pick: set(true)},
	})
}

func (m *model) shortcutsMenu() {
	var items []menuItem
	keys := make([]string, 0, len(shortcuts))
	for key := range shortcuts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		items = append(items, menuItem{label: key, detail: shortcuts[key] + " · pick to take it away", pick: func(m *model) tea.Cmd {
			m.handleShortcut("/shortcut " + key)
			return nil
		}})
	}
	items = append(items, menuItem{label: "Add a shortcut…", detail: "a key and what it sends, such as ctrl+t /tab new", pick: func(m *model) tea.Cmd {
		m.input.SetValue("/shortcut ")
		m.input.CursorEnd()
		return nil
	}})
	m.openMenu("Shortcuts", items)
}

// ownKeys runs the owner's shortcuts and vim's normal mode before the usual
// keys.
func (m *model) ownKeys(msg tea.KeyMsg) (tea.Cmd, bool) {
	if text, ok := shortcuts[msg.String()]; ok && !msg.Paste {
		m.vimNormal = false
		// Sent by itself: a message half written stays in the box.
		draft := m.input.Value()
		m.input.Reset()
		m.showCommands = false
		m.saveHistory(text)
		_, cmd := m.submitLine(text)
		if draft != "" && m.input.Value() == "" {
			m.input.SetValue(draft)
			m.input.CursorEnd()
		}
		return cmd, true
	}
	if !vimTyping {
		if msg.Type == tea.KeyEsc && m.input.Value() != "" && !m.busy {
			m.tipNow("draft")
		}
		return nil, false
	}
	if m.vimNormal && m.input.Value() == "" {
		// Sent or emptied: the next message is typed as usual.
		m.vimNormal, m.vimPending = false, ""
	}
	if !m.vimNormal {
		if msg.Type == tea.KeyEsc && m.input.Value() != "" && !m.busy {
			m.vimNormal = true
			m.input, _ = m.input.Update(tea.KeyMsg{Type: tea.KeyLeft})
			return nil, true
		}
		return nil, false
	}
	if msg.Type == tea.KeyEsc {
		m.vimPending = ""
		return nil, true
	}
	if msg.Type != tea.KeyRunes || msg.Paste {
		// Enter sends and arrows move, as in typing.
		return nil, false
	}
	press := func(keys ...tea.KeyMsg) {
		for _, key := range keys {
			m.input, _ = m.input.Update(key)
		}
	}
	left, right := tea.KeyMsg{Type: tea.KeyLeft}, tea.KeyMsg{Type: tea.KeyRight}
	home, end := tea.KeyMsg{Type: tea.KeyHome}, tea.KeyMsg{Type: tea.KeyEnd}
	typing := func() { m.vimNormal = false }
	key := string(msg.Runes)
	if m.vimPending == "d" {
		m.vimPending = ""
		if key == "d" {
			lines := strings.Split(m.input.Value(), "\n")
			row := min(m.input.Line(), len(lines)-1)
			lines = append(lines[:row], lines[row+1:]...)
			m.input.SetValue(strings.Join(lines, "\n"))
			for range max(0, len(lines)-1-row) {
				press(tea.KeyMsg{Type: tea.KeyUp})
			}
			press(home)
		}
		return nil, true
	}
	switch key {
	case "h":
		press(left)
	case "l":
		press(right)
	case "j":
		press(tea.KeyMsg{Type: tea.KeyDown})
	case "k":
		press(tea.KeyMsg{Type: tea.KeyUp})
	case "w":
		press(tea.KeyMsg{Type: tea.KeyRight, Alt: true})
	case "b":
		press(tea.KeyMsg{Type: tea.KeyLeft, Alt: true})
	case "0":
		press(home)
	case "$":
		press(end)
	case "x":
		press(tea.KeyMsg{Type: tea.KeyDelete})
	case "D":
		press(tea.KeyMsg{Type: tea.KeyCtrlK})
	case "d":
		m.vimPending = "d"
	case "i":
		typing()
	case "a":
		press(right)
		typing()
	case "I":
		press(home)
		typing()
	case "A":
		press(end)
		typing()
	case "o":
		press(end)
		m.input.InsertString("\n")
		typing()
	case "O":
		press(home)
		m.input.InsertString("\n")
		press(tea.KeyMsg{Type: tea.KeyUp})
		typing()
	}
	m.updateCommandPicker()
	return nil, true
}
