package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

func (m *model) skills(parts []string) (string, error) {
	if len(parts) == 2 && parts[1] == "off" {
		m.activeSkills = nil
		return "All project skill instructions cleared for this session.", nil
	}
	if len(parts) == 2 && parts[1] == "list" {
		if len(m.activeSkills) == 0 {
			return "No skills active. Use /skills use <name> to activate one.", nil
		}
		lines := []string{"Active skills:"}
		for _, s := range m.activeSkills {
			// Show the first line of each skill as its name.
			firstLine := strings.SplitN(s, "\n", 2)[0]
			lines = append(lines, "  • "+firstLine)
		}
		lines = append(lines, "\nUse /skills off to clear all, or /skills show <name> to view a skill file.")
		return strings.Join(lines, "\n"), nil
	}
	root, err := os.OpenRoot(m.root)
	if err != nil {
		return "", err
	}
	defer root.Close()
	type skillLocation struct {
		root         *os.Root
		path, source string
	}
	paths := make(map[string]skillLocation)
	files, err := root.Open(".")
	if err != nil {
		return "", err
	}
	entries, err := files.ReadDir(-1)
	files.Close()
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.EqualFold(entry.Name(), "skills.md") {
			paths["project"] = skillLocation{root, entry.Name(), "project"}
			break
		}
	}
	type catalog struct {
		root         *os.Root
		path, source string
	}
	catalogs := []catalog{
		{root, ".agents/skills", "project"}, {root, "skills", "project"},
		{root, ".claude/skills", "project Claude Code"}, {root, ".github/skills", "project GitHub Copilot"},
	}
	if home, err := os.UserHomeDir(); err == nil {
		if device, err := os.OpenRoot(home); err == nil {
			defer device.Close()
			catalogs = append(catalogs, catalog{device, ".agents/skills", "device"},
				catalog{device, ".claude/skills", "device Claude Code"}, catalog{device, ".codex/skills", "device Codex"},
				catalog{device, ".cursor/skills", "device Cursor"})
		}
	}
	for _, source := range catalogs {
		folder, err := source.root.Open(source.path)
		if err != nil {
			continue
		}
		entries, err := folder.ReadDir(-1)
		folder.Close()
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if _, exists := paths[name]; exists {
				continue
			}
			path := filepath.Join(source.path, name, "SKILL.md")
			if file, err := source.root.Stat(path); err == nil && file.Mode().IsRegular() {
				paths[name] = skillLocation{source.root, path, source.source}
			}
		}
	}
	switch {
	case len(parts) == 1 || (len(parts) >= 2 && (parts[1] == "list" || parts[1] == "browse")):
		filter := ""
		if len(parts) > 2 {
			filter = strings.ToLower(strings.Join(parts[2:], " "))
		}
		var rows []string
		var choices []extensionChoice
		for name, location := range paths {
			if strings.Contains(strings.ToLower(name+" "+location.source), filter) {
				rows = append(rows, name+" · "+location.source)
				choices = append(choices, extensionChoice{name, location.source, "/skills use " + name})
			}
		}
		if len(parts) >= 2 && parts[1] == "browse" {
			sort.Slice(choices, func(i, j int) bool { return choices[i].name < choices[j].name })
			m.extensionChoices = choices
		}
		sort.Strings(rows)
		return fmt.Sprintf("%d skills\n%s\n\n/skills list [filter] · /skills show <name> · /skills use <name> · /skills off", len(rows), strings.Join(rows, "\n")), nil
	case len(parts) == 3 && (parts[1] == "show" || parts[1] == "use"):
		location, found := paths[parts[2]]
		if !found {
			return "", fmt.Errorf("skill %q not found; use /skills to list available skills", parts[2])
		}
		body, err := projectText(location.root, []string{location.path}, false)
		if err != nil {
			return "", err
		}
		if parts[1] == "use" {
			// Avoid activating the same skill twice.
			for _, s := range m.activeSkills {
				if s == body {
					return "Already active: " + parts[2] + " · " + location.source, nil
				}
			}
			m.activeSkills = append(m.activeSkills, body)
			if m.busy {
				return "Active from your next turn: " + parts[2] + " · " + location.source, nil
			}
			return "Active for this session: " + parts[2] + " · " + location.source, nil
		}
		return ansi.Strip(body), nil
	default:
		return "", errors.New("use /skills, /skills show <name>, /skills use <name>, or /skills off")
	}
}
