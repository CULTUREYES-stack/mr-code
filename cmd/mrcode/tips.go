package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	tea "github.com/charmbracelet/bubbletea"
)

// Tips tell the owner of a helper they can turn on, at the moment
// it would help. A tip never turns anything on.

var tips struct {
	sync.Mutex
	loaded bool
}

// tipsOn: the owner can turn tips off in /settings.
var tipsOn = true

func tipsPath() string { return filepath.Join(filepath.Dir(settingsPath()), "tips-seen") }

// takeTip says whether tips show: the owner's choice in /settings, kept across windows.
func takeTip() bool {
	tips.Lock()
	defer tips.Unlock()
	if !tips.loaded {
		tips.loaded = true
		if data, err := os.ReadFile(tipsPath()); err == nil {
			tipsOn = !slices.Contains(strings.Fields(string(data)), "off")
		}
	}
	return tipsOn
}

// shownTip is the tip that fits what Mr. Code did last; it shows under the
// work while he works, never in the chat.
var shownTip atomic.Value

func currentTip() string {
	text, _ := shownTip.Load().(string)
	return text
}

// saveTips keeps the owner's choice; tips.mu is held.
func saveTips() {
	var choice string
	if !tipsOn {
		choice = "off\n"
	}
	_ = os.MkdirAll(filepath.Dir(tipsPath()), 0o700)
	_ = os.WriteFile(tipsPath(), []byte(choice), 0o600)
}

func setTips(on bool) {
	takeTip() // loads the choice first
	tips.Lock()
	defer tips.Unlock()
	tipsOn = on
	if !on {
		shownTip.Store("")
	}
	saveTips()
}

// tipFor is the tip for a moment, or "" when tips are off or its helper is
// already on. It shows each time its moment comes.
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
	if text == "" || !takeTip() {
		return ""
	}
	return "Tip: " + text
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
		{label: "On", detail: "a line under the work while Mr. Code works, about a helper that fits what he is doing", current: tipsOn, pick: func(m *model) tea.Cmd { on(m); return nil }},
		{label: "Off", current: !tipsOn, pick: func(m *model) tea.Cmd { off(m); return nil }},
	})
}

// tipNow shows a tip, from the screen's update or a turn's work.
func (m *model) tipNow(moment string) {
	if m.headless {
		return
	}
	if text := tipFor(moment); text != "" {
		shownTip.Store(text)
	}
}

// tipLine draws a tip as the chat draws one: "Tip" in the tip colour, the
// command it names in the accent, the rest quiet.
func tipLine(tip string) string {
	words := strings.Split(strings.TrimPrefix(tip, "Tip: "), " ")
	for i, w := range words {
		if strings.HasPrefix(w, "/") && len(w) > 1 {
			words[i] = accentStyle.Render(w)
		} else {
			words[i] = mutedStyle.Render(w)
		}
	}
	return mutedStyle.Render("  ⎿ ") + toolStyle.Render("Tip") + mutedStyle.Render(": ") + strings.Join(words, mutedStyle.Render(" "))
}
