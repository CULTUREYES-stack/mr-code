package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

type theme struct {
	name                                 string
	accent, muted, user, assistant, tool lipgloss.Color
	errColor, border                     lipgloss.Color
}

var themes = []theme{
	{"dark", "#7A8BFF", "#5C6370", "#7BD88F", "#8EA2FF", "#E6B673", "#FF7A85", "#3A3F4B"},
	{"light", "#3B5BDB", "#6B7280", "#1F9D55", "#3451C6", "#B5731F", "#C0392B", "#C9CDD6"},
	{"monokai", "#A6E22E", "#75715E", "#A6E22E", "#66D9EF", "#FD971F", "#F92672", "#49483E"},
	{"ocean", "#4FC3F7", "#607D8B", "#00E676", "#4FC3F7", "#FFB74D", "#FF5252", "#37474F"},
}

func (m *model) applyTheme(name string) string {
	for _, t := range themes {
		if t.name != name {
			continue
		}
		colAccent = t.accent
		colUser = t.user
		colAssistant = t.assistant
		colTool = t.tool
		colError = t.errColor
		accent = t.accent
		muted = t.muted
		userStyle = lipgloss.NewStyle().Bold(true).Foreground(t.user)
		assistantStyle = lipgloss.NewStyle().Bold(true).Foreground(t.assistant)
		toolStyle = lipgloss.NewStyle().Foreground(t.tool)
		mutedStyle = lipgloss.NewStyle().Foreground(t.muted)
		dimStyle = lipgloss.NewStyle().Foreground(t.muted)
		errorStyle = lipgloss.NewStyle().Foreground(t.errColor)
		borderStyle = lipgloss.NewStyle().Foreground(t.border)
		accentStyle = lipgloss.NewStyle().Foreground(t.accent)
		accentBold = lipgloss.NewStyle().Bold(true).Foreground(t.accent)
		m.refreshTranscript()
		var names []string
		for _, th := range themes {
			marker := "  "
			if th.name == name {
				marker = "• "
			}
			names = append(names, marker+th.name)
		}
		return fmt.Sprintf("Theme set to %s\n%s", name, strings.Join(names, " · "))
	}
	return "Unknown theme: " + name + ". Available: dark, light, monokai, ocean"
}
