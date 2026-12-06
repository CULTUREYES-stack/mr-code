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
	{"dark", "69", "245", "86", "111", "214", "203", "69"},
	{"light", "25", "240", "22", "25", "208", "160", "25"},
	{"monokai", "141", "245", "155", "141", "214", "197", "141"},
	{"ocean", "39", "248", "42", "39", "208", "203", "39"},
}

func (m *model) applyTheme(name string) string {
	for _, t := range themes {
		if t.name == name {
			accent = t.accent
			muted = t.muted
			userStyle = lipgloss.NewStyle().Bold(true).Foreground(t.user)
			assistantStyle = lipgloss.NewStyle().Bold(true).Foreground(t.assistant)
			toolStyle = lipgloss.NewStyle().Foreground(t.tool)
			mutedStyle = lipgloss.NewStyle().Foreground(t.muted)
			errorStyle = lipgloss.NewStyle().Foreground(t.errColor)
			borderStyle = lipgloss.NewStyle().Foreground(t.border)
			m.refreshTranscript()
			var names []string
			for _, th := range themes {
				marker := " "
				if th.name == name {
					marker = "*"
				}
				names = append(names, fmt.Sprintf("%s%s", marker, th.name))
			}
			return fmt.Sprintf("Theme: %s\n%s", name, strings.Join(names, " | "))
		}
	}
	return "Unknown theme: " + name + ". Available: dark, light, monokai, ocean"
}