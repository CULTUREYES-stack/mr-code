package main

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

type theme struct {
	name                            string
	accent, muted, border, add, del lipgloss.Color
	warning                         lipgloss.Color
}

var themes = []theme{
	{"dark", "#71AFFF", "#A2ABB5", "#58636F", "#91C0A5", "#7D39FA", "#DDB47E"},
	{"light", "#155AB7", "#536170", "#83919E", "#27664A", "#7D39FA", "#80520F"},
	{"monokai", "#BED293", "#AAA89A", "#686855", "#B2CB84", "#7D39FA", "#DDB182"},
	{"ocean", "#8ABDE0", "#9CAFC1", "#526B80", "#86C6B0", "#7D39FA", "#DFC08A"},
	{"nord", "#88C0D0", "#4C566A", "#3B4252", "#8FBCBB", "#B48EAD", "#D8DEE9"},
	{"cyber", "#00FFA3", "#4A4A4A", "#1A1A1A", "#FF00FF", "#00FFFF", "#FFFFFF"},
}

var (
	// Blue and violet sampled from the CULTUREYES logo.
	brandBlue                       = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#2982FB"))
	brandViolet                     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#7D39FA"))
	colAccent, colFaint, colWarning lipgloss.Color
	accent, colDim                  lipgloss.Color
	userStyle, assistantStyle       lipgloss.Style
	mutedStyle, dimStyle            lipgloss.Style
	errorStyle, successStyle        lipgloss.Style
	borderStyle, warningStyle       lipgloss.Style
	accentStyle, accentBold         lipgloss.Style
)

func init() {
	m := model{}
	m.applyTheme("dark")
}

func (m *model) applyTheme(name string) string {
	for _, t := range themes {
		if t.name != name {
			continue
		}
		colAccent, colFaint, colWarning, accent, colDim = t.accent, t.border, t.warning, t.accent, t.muted
		userStyle = lipgloss.NewStyle().Bold(true)
		assistantStyle = userStyle.Foreground(t.accent)
		mutedStyle = lipgloss.NewStyle().Foreground(t.muted)
		dimStyle = mutedStyle
		errorStyle = lipgloss.NewStyle().Foreground(t.del)
		successStyle = lipgloss.NewStyle().Foreground(t.add)
		warningStyle = lipgloss.NewStyle().Foreground(t.warning)
		borderStyle = lipgloss.NewStyle().Foreground(t.border)
		accentStyle = lipgloss.NewStyle().Foreground(t.accent)
		accentBold = accentStyle.Bold(true)
		diffAddStyle, diffDelStyle = successStyle, errorStyle
		tabActive, tabInactive = accentBold, mutedStyle
		reversedStyle = lipgloss.NewStyle().Reverse(true)
		m.themeName = t.name
		mdMu.Lock()
		mdRend = nil
		mdMu.Unlock()
		for i := range m.blocks {
			m.blocks[i].cacheOK = false
		}
		if m.width > 0 {
			m.refreshTranscript()
		}
		return "Theme: " + name
	}
	names := make([]string, 0, len(themes))
	for _, t := range themes {
		names = append(names, t.name)
	}
	return "Themes: " + strings.Join(names, ", ")
}
