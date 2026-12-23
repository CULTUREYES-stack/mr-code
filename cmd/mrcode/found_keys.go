package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

// Keys found in files and output are hidden unless the owner chose to show
// them; the choice is kept for every project.
func foundKeysPath() string { return filepath.Join(filepath.Dir(settingsPath()), "found-keys") }

func loadFoundKeys() {
	if data, err := os.ReadFile(foundKeysPath()); err == nil {
		tools.HideFoundKeys = strings.TrimSpace(string(data)) != "shown"
	}
}

func foundKeysLabel() string {
	if tools.HideFoundKeys {
		return "hidden"
	}
	return "shown"
}

func (m *model) foundKeysMenu() {
	set := func(hide bool) func(*model) tea.Cmd {
		return func(m *model) tea.Cmd {
			tools.HideFoundKeys = hide
			_ = os.MkdirAll(filepath.Dir(foundKeysPath()), 0o700)
			_ = os.WriteFile(foundKeysPath(), []byte(foundKeysLabel()+"\n"), 0o600)
			m.addBlock("notice", "Keys found", "Keys found in files and output: "+foundKeysLabel()+".")
			return nil
		}
	}
	m.openMenu("Keys found in files and output", []menuItem{
		{label: "Hidden", detail: "models, the screen and saved chats see a name; no key goes into code, a build or a commit", current: tools.HideFoundKeys, pick: set(true)},
		{label: "Shown", detail: "as they are, and nothing keeps them out of files", current: !tools.HideFoundKeys, pick: set(false)},
	})
}
