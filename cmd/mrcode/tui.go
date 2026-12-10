package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	diffAddStyle  lipgloss.Style
	diffDelStyle  lipgloss.Style
	reversedStyle lipgloss.Style
	tabActive     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("111"))
	tabInactive   = mutedStyle
)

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
	if m.pending.reply != nil {
		lines := strings.Split(wrapANSI(ansi.Strip(m.pending.prompt), max(1, width-8)), "\n")
		page := max(1, m.height/2-2)
		start := min(m.approvalOffset, max(0, len(lines)-page))
		body := strings.Join(lines[start:min(len(lines), start+page)], "\n")
		keys := m.questionInput.View() + "\n" + dimStyle.Render("Enter answers · Esc skips")
		return screenBox(accentBold.Render("? Question")+"\n"+body+"\n"+keys, width, colAccent)
	}
	// The card states what will happen, what will not be touched, and what
	// cannot be undone. The safe answer is the default: Enter does the
	// reversible thing, so an owner who does not read it still cannot lose
	// anything.
	lines := strings.Split(wrapANSI(ansi.Strip(m.pending.prompt), max(1, width-8)), "\n")
	page := max(1, m.height/2-3)
	start := min(m.approvalOffset, max(0, len(lines)-page))
	body := strings.Join(lines[start:min(len(lines), start+page)], "\n")

	var facts []string
	facts = append(facts, dimStyle.Render("Touches:  ")+ansi.Truncate(m.pending.scope, max(8, width-16), "…"))
	facts = append(facts, dimStyle.Render("Untouched: ")+dimStyle.Render("everything else in this project"))
	if m.pending.irreversible {
		facts = append(facts, errorStyle.Render("Cannot be undone. Read the step above before answering."))
	} else {
		facts = append(facts, dimStyle.Render("Undo: /undo restores the previous state"))
	}

	keys := accentStyle.Render("[Enter]") + " no, keep it safe    " +
		accentStyle.Render("[Y]") + " do it    " +
		accentStyle.Render("[N]") + " no    "
	if m.pending.rule != "" {
		keys += accentStyle.Render("[A]") + " always: " + ansi.Truncate(m.pending.rule, max(8, width/3), "…")
	} else {
		keys += dimStyle.Render("[A] not available for this step")
	}
	if len(lines) > page {
		keys += dimStyle.Render("   PgUp/PgDn")
	}
	title := warningStyle.Bold(true).Render("⚑ " + m.pending.title())
	card := title + "\n" + body + "\n" + strings.Join(facts, "\n") + "\n" + keys
	return screenBox(card, width, colWarning)
}

// title names the step in plain words, so the owner knows what they are
// approving without reading the whole body.
func (a *approvalMsg) title() string {
	switch a.tool {
	case "edit file":
		return "Change a file"
	case "run command":
		return "Run a command"
	case "web":
		return "Reach the network"
	case "mcp":
		return "Use a connected tool"
	}
	return "Approve a step"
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
