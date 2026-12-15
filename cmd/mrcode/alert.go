package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// alertMode is off, bell, desktop or both: chosen in /settings, kept for
// every project.
var alertMode = "both"

var alertModes = []struct{ name, about string }{
	{"both", "a bell, and a desktop notification while you are in another window"},
	{"desktop", "a desktop notification while you are in another window"},
	{"bell", "the terminal's bell only"},
	{"off", "no alerts"},
}

func alertsPath() string { return filepath.Join(filepath.Dir(settingsPath()), "alerts") }

func loadAlerts() {
	data, err := os.ReadFile(alertsPath())
	if err != nil {
		return
	}
	value := strings.TrimSpace(string(data))
	for _, mode := range alertModes {
		if mode.name == value {
			alertMode = value
		}
	}
}

func (m *model) setAlerts(value string) {
	alertMode = value
	_ = os.MkdirAll(filepath.Dir(alertsPath()), 0o700)
	_ = os.WriteFile(alertsPath(), []byte(value+"\n"), 0o600)
	m.addBlock("notice", "Alerts", "Alerts: "+value+".")
}

func (m *model) alertsMenu() {
	var items []menuItem
	for _, mode := range alertModes {
		name := mode.name
		items = append(items, menuItem{label: name, detail: mode.about, current: name == alertMode, pick: func(m *model) tea.Cmd { m.setAlerts(name); return nil }})
	}
	m.openMenu("Alerts when work finishes or needs you", items)
}

// alertSequence is what the terminal is sent: a bell when chosen, and a
// desktop notification only while the window is not in front.
func alertSequence(mode string, focused bool, title, body string) string {
	var b strings.Builder
	if mode == "bell" || mode == "both" {
		b.WriteString("\a")
	}
	if (mode == "desktop" || mode == "both") && !focused {
		clean := func(s string) string {
			return strings.Map(func(r rune) rune {
				if r < 0x20 || r == 0x7f {
					return ' '
				}
				return r
			}, s)
		}
		title, body = clean(title), clean(body)
		var osc string
		term := os.Getenv("TERM")
		if strings.Contains(term, "kitty") || strings.HasPrefix(term, "foot") || strings.Contains(term, "rxvt") {
			osc = "\x1b]777;notify;" + strings.ReplaceAll(title, ";", ",") + ";" + body + "\x1b\\"
		} else {
			osc = "\x1b]9;" + title + ": " + body + "\x1b\\"
		}
		if os.Getenv("TMUX") != "" {
			osc = "\x1bPtmux;" + strings.ReplaceAll(osc, "\x1b", "\x1b\x1b") + "\x1b\\"
		}
		b.WriteString(osc)
	}
	return b.String()
}

var alertOut io.Writer = os.Stdout

// alert tells the owner something waits for them, naming the project and
// the chat.
func (m *model) alert(what string) {
	if alertMode == "off" || alertOut == nil {
		return
	}
	where := "Mr. Code"
	if m.root != "" && !m.launch {
		where += " · " + filepath.Base(m.root)
	}
	if m.sessionPath != "" {
		if name, _ := readName(strings.TrimSuffix(m.sessionPath, ".json") + ".name"); name != "" {
			where += " · " + name
		}
	}
	if seq := alertSequence(alertMode, m.focused, where, what); seq != "" {
		_, _ = io.WriteString(alertOut, seq)
	}
}
