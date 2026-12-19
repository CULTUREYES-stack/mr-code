package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	diffAddStyle  lipgloss.Style
	diffDelStyle  lipgloss.Style
	reversedStyle lipgloss.Style
	tabActive     lipgloss.Style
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
		keys := m.questionInput.View() + "\n\n" + dimStyle.Render("  Enter answers · Esc skips")
		if len(m.pending.options) > 0 {
			var rows []string
			for i, option := range m.pending.options {
				number := fmt.Sprintf("%d. ", i+1)
				option = ansi.Truncate(option, max(10, width-14), "…")
				if i == m.pending.choice && m.questionInput.Value() == "" {
					rows = append(rows, "  "+accentStyle.Render("❯ "+number)+accentBold.Render(option))
				} else {
					rows = append(rows, "    "+dimStyle.Render(number)+option)
				}
			}
			keys = strings.Join(rows, "\n") + "\n\n" + m.questionInput.View() + "\n\n" + dimStyle.Render("  ↑↓ choose, or type your own answer · Enter answers · Esc skips")
		}
		if m.pending.secret != "" {
			keys = m.questionInput.View() + "\n\n" + dimStyle.Render(wrapANSI("  Only dots show. It is used in this session, by the commands that run here. It is never saved, shown or sent to the model.", max(1, width-8))) + "\n\n" + dimStyle.Render("  Enter gives it · Esc skips")
			return screenBox(assistantStyle.Render("⚿ A key is needed · "+m.pending.secret)+"\n\n"+body+"\n\n"+keys, width, colAccent)
		}
		return screenBox(assistantStyle.Render("? Mr. Code asks")+"\n\n"+body+"\n\n"+keys, width, colAccent)
	}
	prompt := ansi.Strip(m.pending.prompt)
	if _, details, ok := strings.Cut(prompt, "\n"); ok {
		prompt = details
	}
	// A diff reads as its changed lines; git's own header lines are noise.
	var kept []string
	for _, line := range strings.Split(prompt, "\n") {
		if strings.HasPrefix(line, "diff --git ") || strings.HasPrefix(line, "index ") || strings.HasPrefix(line, "--- a/") || strings.HasPrefix(line, "+++ b/") || line == "--- /dev/null" || line == "+++ /dev/null" {
			continue
		}
		kept = append(kept, line)
	}
	prompt = strings.Join(kept, "\n")

	// The body reads as what will happen: the command or the file stands
	// out, a diff is colored, and where it runs goes on one quiet line.
	var body, where []string
	for _, line := range strings.Split(prompt, "\n") {
		switch {
		case strings.HasPrefix(line, "Command: "):
			body = append(body, accentBold.Render("$ "+strings.TrimPrefix(line, "Command: ")))
		case strings.HasPrefix(line, "Path: "):
			body = append(body, accentStyle.Render("✎ "+strings.TrimPrefix(line, "Path: ")))
		case strings.HasPrefix(line, "Working directory: "):
			dir := strings.TrimPrefix(line, "Working directory: ")
			if dir == m.root {
				dir = filepath.Base(m.root)
			}
			where = append(where, "in "+dir)
		case strings.HasPrefix(line, "Network: "):
			where = append(where, "network "+strings.TrimPrefix(line, "Network: "))
		case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			body = append(body, successStyle.Render(line))
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			body = append(body, errorStyle.Render(line))
		case strings.HasPrefix(line, "@@"):
			body = append(body, dimStyle.Render(line))
		default:
			body = append(body, line)
		}
	}
	lines := strings.Split(wrapANSI(strings.Join(body, "\n"), max(1, width-8)), "\n")
	page := max(1, m.height/2-6)
	m.approvalOffset = min(m.approvalOffset, max(0, len(lines)-page))
	start := m.approvalOffset
	end := min(len(lines), start+page)
	for i := start; i < end; i++ {
		lines[i] = "  " + lines[i]
	}

	if (m.coderModel != "" || m.orchestraRole != "") && m.busy {
		role, model := m.activeOrchestraRole()
		where = append([]string{"asked by " + role + " · " + ansi.Strip(model)}, where...)
	}
	if len(where) == 0 {
		where = append(where, "in "+filepath.Base(m.root))
	}
	repeats := strings.Contains(prompt, "Command: "+m.pending.scope) || strings.Contains(prompt+"\n", "Path: "+m.pending.scope+"\n")
	// A command is shown whole above; only a file's folder needs naming here.
	if m.pending.scope != "" && m.pending.tool != "run command" && m.pending.tool != outsideSandbox && !repeats {
		where = append(where, "touches "+m.pending.scope)
	}
	if m.pending.tool == "edit file" && !m.pending.irreversible {
		where = append(where, "/undo takes it back")
	}
	if len(lines) > page {
		where = append(where, fmt.Sprintf("lines %d–%d of %d · PgUp/PgDn", start+1, end, len(lines)))
	}

	// Where "always" holds, as it is saved: a file change in this project,
	// any other step in every project.
	everywhere := " in this project"
	if ruleEverywhere(m.pending.tool) {
		everywhere = " in every project"
	}
	labels := map[string]string{
		"allow":   "Yes, once",
		"session": "Yes, and allow " + ansi.Truncate(m.pending.sessionLabel(), max(10, width-50), "…") + " for this session",
		"always":  "Yes, and always allow " + ansi.Truncate(m.pending.rule, max(10, width-50), "…") + everywhere,
		"decline": "No, and tell Mr. Code what to do instead",
	}
	if m.pending.tool == "read folder" {
		labels["session"] = "Yes, look in it for this session"
		labels["always"] = "Yes, and always, from every project"
	}
	question := "Go ahead?"
	if m.pending.tool == normalizeTool(testWatchAction) {
		question = "Accept these test changes?"
		labels["allow"] = "Accept: the tests may stay as they are now"
		labels["decline"] = "Send back: the model puts the tests back or fixes the code"
	}
	if m.pending.tool == normalizeTool(plannedFileAction) {
		question = "Build it in the plan's work, or change it now?"
		labels["allow"] = "Change it now, outside the plan"
		labels["decline"] = "Go on with the plan's work; it builds this file there"
	}
	if m.pending.tool == normalizeTool(scopeAction) {
		question = "Let this task change it?"
		labels["allow"] = "Yes, this file"
		labels["session"] = "Yes, and any other project file it needs, for this session"
		labels["always"] = "Yes, and always any project file a task needs here"
		labels["decline"] = "No, keep to the plan"
	}
	if m.pending.tool == normalizeTool(straightAction) {
		question = "Go straight to the plan?"
		labels["allow"] = "Yes, straight to the plan"
		labels["decline"] = "No, study and design it with me first"
	}
	if m.pending.tool == normalizeTool(tools.ReadChatsAction) {
		question = "May Mr. Code read them?"
		labels["allow"] = "Yes, for this session"
		labels["decline"] = "No, keep them private"
	}
	if m.pending.tool == outsideSandbox {
		question = "Let it run with your whole account?"
		labels["session"] = "Yes, and allow " + ansi.Truncate(m.pending.sessionLabel(), max(10, width-70), "…") + " outside the sandbox for this session"
		labels["always"] = "Yes, and always allow " + ansi.Truncate(m.pending.rule, max(10, width-70), "…") + " outside the sandbox" + everywhere
	}
	current := m.pending.highlighted()
	var options []string
	for i, choice := range m.pending.approvalChoices() {
		number := fmt.Sprintf("%d. ", i+1)
		line := "    " + dimStyle.Render(number) + labels[choice]
		if choice == current {
			line = "  " + accentStyle.Render("❯ "+number) + accentBold.Render(labels[choice])
		}
		options = append(options, line)
	}

	border, tag := colAccent, ""
	if m.pending.tool == "read folder" {
		tag = successStyle.Render("only reads")
	}
	if m.pending.tool == "edit file" {
		tag = successStyle.Render("can be undone")
	}
	if m.pending.irreversible {
		border, tag = colWarning, warningStyle.Bold(true).Render("⚠ cannot be undone")
	}
	title := assistantStyle.Render("● " + m.pending.title())
	gap := max(1, width-6-lipgloss.Width(title)-lipgloss.Width(tag))
	card := []string{title + strings.Repeat(" ", gap) + tag, ""}
	card = append(card, lines[start:end]...)
	card = append(card, "", "  "+dimStyle.Render(strings.Join(where, " · ")), "", "  "+question)
	card = append(card, options...)
	card = append(card, "", dimStyle.Render("  ↑↓ or 1–"+fmt.Sprint(len(options))+" · Enter confirms · Esc stops"))
	return screenBox(strings.Join(card, "\n"), width, border)
}

// title names the step in plain words, so the owner knows what they are
// approving without reading the whole body.
func (a *approvalMsg) title() string {
	switch a.tool {
	case normalizeTool(testWatchAction):
		return "Review test changes"
	case normalizeTool(tools.ReadChatsAction):
		return "Read another agent's private chats"
	case normalizeTool(tools.LookAction):
		return "Open the app and look at it"
	case useSite:
		return "Use a website"
	case ownerBrowser:
		return "Use your own browser, with your sign-ins"
	case addExtension:
		return "Add Mr. Code's extension to your browser"
	case wholeComputer:
		return "Use this computer: screen, mouse and keyboard"
	case outsideSandbox:
		return "Run a command outside the sandbox"
	case normalizeTool(straightAction):
		return "No study, no design"
	case normalizeTool(scopeAction):
		return "Change a file this task does not list"
	case normalizeTool(plannedFileAction):
		return "Change a file the plan builds"
	case "edit file":
		return "Change a file"
	case "run command":
		return "Run a command"
	case "assign model":
		return "Assign a model"
	case "web":
		return "Use the web"
	case "read folder":
		return "Look in another folder"
	case "open project":
		return "Open a project"
	case "create folder":
		return "Create a folder"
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
		m.activityFocus = &i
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
