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
		m.approvalOffset = min(m.approvalOffset, max(0, len(lines)-page))
		start := m.approvalOffset
		body := strings.Join(lines[start:min(len(lines), start+page)], "\n")
		keys := m.questionInput.View() + "\n" + dimStyle.Render("Enter answers · Esc skips")
		return screenBox(accentBold.Render("? Question")+"\n"+body+"\n"+keys, width, colAccent)
	}
	prompt := ansi.Strip(m.pending.prompt)
	if _, details, ok := strings.Cut(prompt, "\n"); ok {
		prompt = details
	}
	lines := strings.Split(wrapANSI(prompt, max(1, width-6)), "\n")
	page := max(1, m.height/2-3)
	m.approvalOffset = min(m.approvalOffset, max(0, len(lines)-page))
	start := m.approvalOffset
	end := min(len(lines), start+page)

	// Build the approval card in clear sections: what, where, risk, and how to answer.
	var facts []string
	if (m.coderModel != "" || m.orchestraRole != "") && m.busy {
		role, model := m.activeOrchestraRole()
		facts = append(facts, accentStyle.Render("Actor")+dimStyle.Render("  "+role+" · "+ansi.Strip(model)))
	}
	facts = append(facts, accentStyle.Render("Workspace")+dimStyle.Render("  "+ansi.Strip(m.root)))
	if m.pending.scope != "" {
		facts = append(facts, accentStyle.Render("Touches")+dimStyle.Render("  "+m.pending.scope))
	}
	if m.pending.irreversible {
		facts = append(facts, errorStyle.Render("⚠ Cannot be undone"))
	} else if m.pending.tool == "edit file" {
		facts = append(facts, dimStyle.Render("Undo: /undo"))
	}
	if len(lines) > page {
		facts = append(facts, dimStyle.Render(fmt.Sprintf("Lines %d–%d of %d   PgUp/PgDn", start+1, end, len(lines))))
	}

	// Primary action: [Y] Allow once. Secondary: [N] Decline. Optional: [A] Always allow (all projects).
	keys := accentStyle.Render("[Y]") + " Allow once    " + dimStyle.Render("[Enter/N] Decline")
	if m.pending.rule != "" {
		keys += "\n" + accentStyle.Render("[A]") + " Always allow (" + m.pending.rule + ")   " + dimStyle.Render("saved to all projects")
	}
	title := assistantStyle.Render(m.pending.title())
	card := strings.Join(append(append([]string{title}, lines[start:end]...), append(facts, keys)...), "\n")
	return screenBox(card, width, colFaint)
}

// title names the step in plain words, so the owner knows what they are
// approving without reading the whole body.
func (a *approvalMsg) title() string {
	switch a.tool {
	case "edit file":
		return "Change a file"
	case "run command":
		return "Run a command"
	case "assign model":
		return "Assign a model"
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
	if line < 0 || line >= view.Height || m.inline && !m.busy && m.activityFocus == nil {
		return
	}
	if i, ok := m.toolRows[view.YOffset+line]; ok {
		m.toggleTool(i)
	}
}

func (m *model) toggleTool(index int) {
	if index < 0 {
		block := &m.blocks[^index]
		block.groupOpen = !block.groupOpen
	} else {
		block := &m.blocks[index]
		open := m.toolOutputOpen(*block)
		block.open, block.foldedInFull = !open, open
	}
	m.refreshTranscript()
	m.revealActivity(index)
}

func (m *model) revealActivity(index int) {
	view := m.transcriptViewport(m.panel())
	for row, i := range m.toolRows {
		if i == index && (row < view.YOffset || row >= view.YOffset+view.Height) {
			m.viewport.SetYOffset(row)
			m.transcriptScrolled = !m.viewport.AtBottom()
			break
		}
	}
}
