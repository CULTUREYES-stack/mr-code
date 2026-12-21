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

// The CULTUREYES palette, taken from cultureyes.ae's style.css.
//
// The site's exact tokens: background #FCFBFD, ink #0B0C14, muted #5F6168,
// blue #1494FA, mid #4161FB, violet #8531FC, code text #EDEEF7.
//
// Small coloured text must read at 4.5:1 (WCAG AA) on its ground, which the
// exact site colours cannot do on the opposite ground (#8531FC reads 3.6 on
// #0B0C14, #1494FA reads 3.1 on #FCFBFD, #4161FB reads 4.0 on #0B0C14). So
// the terminal theme keeps the exact tokens where they read — backgrounds,
// text, the light accent #4161FB and light muted #5F6168 — and uses lighter
// tints of the same hue for the rest. brandBlue (#1494FA) and brandViolet
// (#8531FC) stay exact for the large bold C✓ mark.
//
// Dark theme, ground #0B0C14 (site ink):
//
//	role            hex      ratio  origin
//	background      #0B0C14  —      site ink
//	text            #EDEEF7  16.9   site code text
//	accent          #B68BFF  7.5    tint of site violet #8531FC
//	muted           #A2ABB5  8.4    tint of site muted #5F6168
//	tool            #5CB5FF  8.8    tint of site blue #1494FA
//	done (add)      #3FB950  7.7    tint of #1A7F37
//	danger (del)    #F47067  6.8    tint of #CF222E
//	border          #58636F  3.2    not in the readability set
//	warning         #DDB47E  10.1   not in the readability set
//
// Light theme, ground #FCFBFD (site background):
//
//	role            hex      ratio  origin
//	background      #FCFBFD  —      site background
//	text            #1B1F24  16.1   site ink
//	accent          #4161FB  4.7    site mid (exact)
//	muted           #5F6168  6.0    site muted (exact)
//	tool            #0E7490  5.2    teal, same family
//	done (add)      #1A7F37  4.9    exact
//	danger (del)    #CF222E  5.2    exact
//	border          #83919E  3.1    not in the readability set
//	warning         #B35900  4.7    not in the readability set
//
// The short tint names (#3FB950, #F47067) stay because the exact site hues
// fall under 4.5:1 on the opposite ground (#1A7F37 reads 3.84 on #0B0C14,
// #CF222E reads 3.64 there). Text, accent, muted, tool, done and danger are
// checked by theme_contrast_test.go; the other themes below are unchanged.
var themes = []theme{
	{"dark", "#B68BFF", "#A2ABB5", "#58636F", "#3FB950", "#F47067", "#DDB47E", "#5CB5FF", "#EDEEF7", "#0B0C14"},
	{"light", "#4161FB", "#5F6168", "#83919E", "#1A7F37", "#CF222E", "#B35900", "#0E7490", "#1B1F24", "#FCFBFD"},
	{"monokai", "#BED293", "#AAA89A", "#686855", "#B2CB84", "#F2777A", "#DDB182", "#8FC6D4", "#F8F8F2", "#272822"},
	{"ocean", "#8ABDE0", "#9CAFC1", "#526B80", "#86C6B0", "#E06C75", "#DFC08A", "#9FD3D8", "#DCE6EE", "#0F1C28"},
	{"nord", "#88C0D0", "#8F9BB3", "#4C566A", "#A3BE8C", "#BF616A", "#EBCB8B", "#81A1C1", "#E5E9F0", "#2E3440"},
	{"cyber", "#00FFA3", "#8A8A8A", "#3A3A3A", "#7CFF6B", "#FF5F87", "#FFD75F", "#00D7FF", "#E0E0E0", "#050505"},
	{"terminal", "#A07CFB", "#A2ABB5", "#58636F", "#91C0A5", "#E06C75", "#DDB47E", "#7FB3C8", "", ""},
}

var (
	// Blue and violet sampled from the CULTUREYES logo.
	brandBlue                       = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#1494FA"))
	brandViolet                     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#8531FC"))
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
