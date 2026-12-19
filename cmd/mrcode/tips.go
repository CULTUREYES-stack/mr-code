package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
)

// Tips tell the owner, once each, of a helper they can turn on, at the moment
// it would help. A tip never turns anything on.

var tips struct {
	sync.Mutex
	seen   map[string]bool
	loaded bool
}

// tipsOn: the owner can turn tips off in /settings.
var tipsOn = true

func tipsPath() string { return filepath.Join(filepath.Dir(settingsPath()), "tips-seen") }

// takeTip says whether the tip is still to be shown, and marks it shown.
func takeTip(name string) bool {
	if !tipsOn {
		return false
	}
	tips.Lock()
	defer tips.Unlock()
	if !tips.loaded {
		tips.seen, tips.loaded = map[string]bool{}, true
		if data, err := os.ReadFile(tipsPath()); err == nil {
			for _, line := range strings.Fields(string(data)) {
				tips.seen[line] = true
			}
			tipsOn = !tips.seen["off"]
		}
		if !tipsOn {
			return false
		}
	}
	if tips.seen[name] {
		return false
	}
	tips.seen[name] = true
	saveTips()
	return true
}

// saveTips keeps what was shown; tips.mu is held.
func saveTips() {
	var names []string
	for name := range tips.seen {
		names = append(names, name)
	}
	_ = os.MkdirAll(filepath.Dir(tipsPath()), 0o700)
	_ = os.WriteFile(tipsPath(), []byte(strings.Join(names, "\n")+"\n"), 0o600)
}

func setTips(on bool) {
	takeTip("") // loads what was shown
	tips.Lock()
	defer tips.Unlock()
	tipsOn = on
	if on {
		delete(tips.seen, "off")
	} else {
		tips.seen["off"] = true
	}
	saveTips()
}

// tipFor is the tip for a moment, or "" when it was shown or its helper is
// already on.
func tipFor(moment string) string {
	var text string
	switch moment {
	case "edit":
		if !editErrors {
			text = "/settings → Errors after edits: the language server checks each edit for errors."
		}
	case "proven":
		if !commitTasks {
			text = "/settings → A commit for each proven task: each task's own files, committed when it is proven."
		}
	case "plan":
		text = "/schedule add daily 02:00 continue works on this plan at set times, also while Mr. Code is closed."
	case "closed":
		text = "/review has a model read all the changes, with read-only tools."
	case "draft":
		if !vimTyping {
			text = "/settings → Typing: vim keys in the message box."
		}
	case "repeat":
		text = "/shortcut ctrl+t /command gives a command you use often its own key."
	}
	if text == "" || !takeTip(moment) {
		return ""
	}
	return "Tip: " + text + " (Off until you turn it on. /settings → Tips hides these.)"
}

func (m *model) tipsMenu() {
	set := func(on bool) func(*model) {
		return func(m *model) {
			setTips(on)
			m.addBlock("notice", "Tips", "Tips: "+onOff(on)+".")
		}
	}
	on, off := set(true), set(false)
	m.openMenu("Tips", []menuItem{
		{label: "On", detail: "once each, a line about a helper you can turn on, when it would help", current: tipsOn, pick: func(m *model) tea.Cmd { on(m); return nil }},
		{label: "Off", current: !tipsOn, pick: func(m *model) tea.Cmd { off(m); return nil }},
	})
}

// tipNow shows a tip from the screen's own update.
func (m *model) tipNow(moment string) {
	if m.headless {
		return
	}
	if text := tipFor(moment); text != "" {
		m.addBlock("notice", "Tip", text)
	}
}

// tipLater shows a tip from a turn's work, under the step it follows.
func (m *model) tipLater(moment string) {
	if m.headless || m.streamQueue == nil {
		return
	}
	if text := tipFor(moment); text != "" {
		m.streamQueue <- streamMsg{kind: "mrcode", text: text}
	}
}
