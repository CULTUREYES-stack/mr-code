package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func (m *model) getImportSnapshot() string {
	var items []string
	home, _ := os.UserHomeDir()
	configDir, _ := os.UserConfigDir()
	if configDir == "" {
		configDir = filepath.Join(home, ".config")
	}
	paths := []string{
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(configDir, "opencode", "opencode.json"),
		filepath.Join(m.root, "CLAUDE.md"),
		filepath.Join(m.root, "AGENTS.md"),
	}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		switch {
		case strings.HasSuffix(p, "settings.json") || strings.HasSuffix(p, "opencode.json"):
			var settings struct{ Model string }
			if json.Unmarshal(data, &settings) == nil && settings.Model != "" {
				items = append(items, filepath.Base(filepath.Dir(p))+": model="+settings.Model)
			}
		case strings.HasSuffix(p, ".md"):
			items = append(items, filepath.Base(p)+": instruction file found")
		}
	}
	mcpProfiles := discoverMCP(m.root, home, configDir)
	for name := range mcpProfiles {
		items = append(items, "MCP: "+name)
	}
	if len(items) == 0 {
		return "No settings or MCP servers found from other agents."
	}
	return "Found from other agents:\n" + strings.Join(items, "\n") + "\n\nUse /connect, /model, /mcps, and /lock to set these up in Mr. Code."
}

func (m *model) importCmd() tea.Cmd {
	return func() tea.Msg {
		return streamMsg{kind: "text", text: m.getImportSnapshot()}
	}
}
