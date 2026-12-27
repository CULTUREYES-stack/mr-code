package main

import (
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// footerItems are the parts of the footer the owner can show or hide in
// /settings, kept for every project. The model and Esc stop always show.
var footerItems = []struct {
	name, about string
	on          bool
}{
	{"context", "how full the model's context is", true},
	{"cost", "what the chat has cost, and the limit", true},
	{"keys", "the keys: / commands, F2 model, Ctrl+O, /help", true},
	{"branch", "the git branch", false},
	{"folder", "the project folder's name", false},
}

// footerShown holds the owner's choices; an item not in it keeps its default.
var footerShown = map[string]bool{}

func footerPath() string { return filepath.Join(filepath.Dir(settingsPath()), "footer") }

func footerShows(name string) bool {
	if on, chosen := footerShown[name]; chosen {
		return on
	}
	for _, item := range footerItems {
		if item.name == name {
			return item.on
		}
	}
	return false
}

// loadFooter reads lines such as "branch on" or "keys off".
func loadFooter() {
	data, err := os.ReadFile(footerPath())
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		if name, value, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			footerShown[name] = value == "on"
		}
	}
}

func (m *model) footerMenu() {
	var items []menuItem
	for _, item := range footerItems {
		name, shown := item.name, footerShows(item.name)
		state := "off"
		if shown {
			state = "on"
		}
		items = append(items, menuItem{label: name + " · " + state, detail: item.about, current: shown, pick: func(m *model) tea.Cmd {
			m.setFooter(name, !shown)
			m.footerMenu()
			return nil
		}})
	}
	m.openMenu("Footer: pick an item to show or hide it", items)
}

func (m *model) setFooter(name string, on bool) {
	footerShown[name] = on
	var b strings.Builder
	for _, item := range footerItems {
		state := "off"
		if footerShows(item.name) {
			state = "on"
		}
		b.WriteString(item.name + " " + state + "\n")
	}
	err := writeState(footerPath(), []byte(b.String()), false)
	if err != nil {
		m.addBlock("notice", "Footer", strings.TrimSpace(notKept(err)))
	}
	m.refreshBranch()
}

// refreshBranch reads the branch once, when it is shown, so drawing the
// screen never waits for git.
func (m *model) refreshBranch() {
	m.footerBranch = ""
	if footerShows("branch") && m.root != "" {
		m.footerBranch = m.git("rev-parse", "--abbrev-ref", "HEAD")
	}
}
