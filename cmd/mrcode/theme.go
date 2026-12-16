package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

type theme struct {
	name                            string
	accent, muted, border, add, del lipgloss.Color
	warning, tool                   lipgloss.Color
	// text and back are the words and the background of the whole screen.
	// Empty keeps the terminal's own.
	text, back lipgloss.Color
}

// The accent is CULTUREYES violet. On a dark terminal its text is a lighter
// tint of it (#A07CFB, 5.4:1), since #7D39FA itself is 3.0:1 there; on a light
// one it is #7D39FA (5.5:1). Errors and deleted lines are a soft red, never
// violet. Tool names have their own calm color.
var themes = []theme{
	{"dark", "#A07CFB", "#A2ABB5", "#58636F", "#91C0A5", "#E06C75", "#DDB47E", "#7FB3C8", "#E4E7EB", "#14161B"},
	{"light", "#7D39FA", "#536170", "#83919E", "#27664A", "#C2414B", "#80520F", "#2A677D", "#1B1F24", "#FBFBFD"},
	{"monokai", "#BED293", "#AAA89A", "#686855", "#B2CB84", "#F2777A", "#DDB182", "#8FC6D4", "#F8F8F2", "#272822"},
	{"ocean", "#8ABDE0", "#9CAFC1", "#526B80", "#86C6B0", "#E06C75", "#DFC08A", "#9FD3D8", "#DCE6EE", "#0F1C28"},
	{"nord", "#88C0D0", "#8F9BB3", "#4C566A", "#A3BE8C", "#BF616A", "#EBCB8B", "#81A1C1", "#E5E9F0", "#2E3440"},
	{"cyber", "#00FFA3", "#8A8A8A", "#3A3A3A", "#7CFF6B", "#FF5F87", "#FFD75F", "#00D7FF", "#E0E0E0", "#050505"},
	{"terminal", "#A07CFB", "#A2ABB5", "#58636F", "#91C0A5", "#E06C75", "#DDB47E", "#7FB3C8", "", ""},
}

var (
	// Blue and violet sampled from the CULTUREYES logo.
	brandBlue                       = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#2982FB"))
	brandViolet                     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#7D39FA"))
	colAccent, colFaint, colWarning lipgloss.Color
	accent, colDim                  lipgloss.Color
	colText, colBack                lipgloss.Color
	userStyle, assistantStyle       lipgloss.Style
	mutedStyle, dimStyle            lipgloss.Style
	errorStyle, successStyle        lipgloss.Style
	borderStyle, warningStyle       lipgloss.Style
	accentStyle, accentBold         lipgloss.Style
	toolStyle                       lipgloss.Style
)

// themePath keeps the owner's chosen look for every project.
func themePath() string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "theme")
}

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
		toolStyle = lipgloss.NewStyle().Foreground(t.tool)
		diffAddStyle, diffDelStyle = successStyle, errorStyle
		tabActive, tabInactive = accentBold, mutedStyle
		reversedStyle = lipgloss.NewStyle().Reverse(true)
		colText, colBack = t.text, t.back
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

// paint gives every row of the screen the theme's background and text color.
// A style that ends inside a row goes back to them, not to the terminal's own.
func (m *model) paint(frame string) string {
	profile := lipgloss.ColorProfile()
	if colBack == "" || profile == termenv.Ascii {
		return frame
	}
	fore, back := "\x1b["+profile.Color(string(colText)).Sequence(false)+"m", "\x1b["+profile.Color(string(colBack)).Sequence(true)+"m"
	base := back + fore
	again := strings.NewReplacer("\x1b[0m", "\x1b[0m"+base, "\x1b[m", "\x1b[m"+base, "\x1b[39m", fore, "\x1b[49m", back)
	rows := strings.Split(frame, "\n")
	for i, row := range rows {
		rows[i] = base + again.Replace(row) + strings.Repeat(" ", max(0, m.width-ansi.StringWidth(row))) + "\x1b[0m"
	}
	return strings.Join(rows, "\n")
}
