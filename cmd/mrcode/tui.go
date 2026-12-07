package main

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	keywordStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("141")).Bold(true)
	stringStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("179"))
	commentStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	diffAddStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("114"))
	diffDelStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	tabActive    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("111"))
	tabInactive  = mutedStyle
	goKW         = regexp.MustCompile(`\b(func|package|import|return|if|else|for|range|switch|case|type|struct|interface|map|chan|go|defer|select|var|const|break|continue|fallthrough|goto)\b`)
	goStr        = regexp.MustCompile(`"[^"]*"|` + "`" + `[^` + "`" + `]*` + "`")
	goComment    = regexp.MustCompile(`//.*$`)
)

func highlightGo(s string) string {
	s = goStr.ReplaceAllStringFunc(s, func(m string) string { return stringStyle.Render(m) })
	s = goComment.ReplaceAllStringFunc(s, func(m string) string { return commentStyle.Render(m) })
	s = goKW.ReplaceAllStringFunc(s, func(m string) string { return keywordStyle.Render(m) })
	return s
}

func colorizeDiff(s string) string {
	var out strings.Builder
	for _, line := range strings.Split(s, "\n") {
		trimmed := ansi.Strip(line)
		if strings.HasPrefix(trimmed, "+") && !strings.HasPrefix(trimmed, "+++") {
			out.WriteString(diffAddStyle.Render(line) + "\n")
		} else if strings.HasPrefix(trimmed, "-") && !strings.HasPrefix(trimmed, "---") {
			out.WriteString(diffDelStyle.Render(line) + "\n")
		} else {
			out.WriteString(line + "\n")
		}
	}
	return out.String()
}

func (m *model) approvalView(width int) string {
	lines := strings.Split(wrapANSI(ansi.Strip(m.pending.prompt), max(1, width-8)), "\n")
	page := max(1, m.height/2-2)
	start := min(m.approvalOffset, max(0, len(lines)-page))
	body := strings.Join(lines[start:min(len(lines), start+page)], "\n")
	title := warningStyle.Bold(true).Render("⚑ Approval required")
	border := colWarning
	keys := accentStyle.Render("[Y]") + " approve    " + accentStyle.Render("[N]") + " deny"
	if m.pending.rulePattern != "" {
		label := "always allow"
		if strings.Contains(strings.ToLower(m.pending.ruleTool), "edit") {
			label = "always allow this folder"
		}
		keys += "    " + accentStyle.Render("[A]") + " " + label
	}
	if m.pending.reply != nil {
		title = accentBold.Render("? Question")
		border = colAccent
		keys = m.questionInput.View() + "\n" + dimStyle.Render("Enter answers · Esc skips")
	}
	if len(lines) > page {
		keys += dimStyle.Render("    PgUp/PgDn")
	}
	return screenBox(title+"\n"+body+"\n"+keys, width, border)
}

func (m *model) tabBar(width int) string {
	var tabs []string
	for i, t := range m.tabs {
		label := fmt.Sprintf("%d", i+1)
		if len(t.messages) > 0 {
			label += " *"
		}
		style := tabInactive
		if i == m.tabIndex {
			style = tabActive
		}
		tabs = append(tabs, style.Render(label))
	}
	return mutedStyle.Render(strings.Repeat("─", min(3, width))) + " " + strings.Join(tabs, " │ ")
}

func (m *model) clickTool(y int) {
	view := m.transcriptViewport(m.panel())
	line := y - m.headerRows()
	if line < 0 || line >= view.Height || m.inline && !m.busy {
		return
	}
	if i, ok := m.toolRows[view.YOffset+line]; ok && m.blocks[i].toolState != "Running" {
		m.blocks[i].open = !m.blocks[i].open
		m.refreshTranscript()
	}
}
