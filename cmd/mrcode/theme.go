package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

type theme struct {
	name                                 string
	accent, muted, user, assistant, tool lipgloss.Color
	errColor, border, add, del           lipgloss.Color
}

var themes = []theme{
	{"dark", "#7A8BFF", "#5C6370", "#7BD88F", "#8EA2FF", "#E6B673", "#FF7A85", "#3A3F4B", "#7BD88F", "#FF7A85"},
	{"light", "#3B5BDB", "#6B7280", "#1F9D55", "#3451C6", "#B5731F", "#C0392B", "#C9CDD6", "#1F9D55", "#C0392B"},
	{"monokai", "#A6E22E", "#75715E", "#A6E22E", "#66D9EF", "#FD971F", "#F92672", "#49483E", "#A6E22E", "#F92672"},
	{"ocean", "#4FC3F7", "#607D8B", "#00E676", "#4FC3F7", "#FFB74D", "#FF5252", "#37474F", "#00E676", "#FF5252"},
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
		userStyle = lipgloss.NewStyle().Bold(true).Foreground(t.user)
		assistantStyle = lipgloss.NewStyle().Bold(true).Foreground(t.assistant)
		toolStyle = lipgloss.NewStyle().Foreground(t.tool)
		mutedStyle = lipgloss.NewStyle().Foreground(t.muted)
		dimStyle = lipgloss.NewStyle().Foreground(t.muted)
		errorStyle = lipgloss.NewStyle().Foreground(t.errColor)
		borderStyle = lipgloss.NewStyle().Foreground(t.border)
		accentStyle = lipgloss.NewStyle().Foreground(t.accent)
		accentBold = lipgloss.NewStyle().Bold(true).Foreground(t.accent)
		// Diff colours come from the theme too, so a diff never renders plain.
		diffAddStyle = lipgloss.NewStyle().Foreground(t.add)
		diffDelStyle = lipgloss.NewStyle().Foreground(t.del)
		// Selection is the terminal's own reverse video, so it reads the same in
		// every theme and never fights the palette.
		reversedStyle = lipgloss.NewStyle().Reverse(true)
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

// init gives the diff styles their colours before the first frame. Without it a
// diff renders with no colour until someone runs /theme.
func init() {
	diffAddStyle = lipgloss.NewStyle().Foreground(themes[0].add)
	diffDelStyle = lipgloss.NewStyle().Foreground(themes[0].del)
	reversedStyle = lipgloss.NewStyle().Reverse(true)
}
