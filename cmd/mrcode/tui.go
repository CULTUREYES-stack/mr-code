package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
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
		end := min(len(lines), start+page)
		body := "  " + strings.Join(lines[start:end], "\n  ")
		if len(lines) > page {
			// More of the question is below or above: say so, and how to read it.
			body += "\n\n" + dimStyle.Render(fmt.Sprintf("  lines %d–%d of %d · PgUp/PgDn", start+1, end, len(lines)))
		}
		keys := m.questionInput.View() + "\n\n" + dimStyle.Render("  Enter answers · Esc skips")
		if len(m.pending.options) > 0 {
			var rows []string
			for i, option := range m.pending.options {
				number := fmt.Sprintf("%d. ", i+1)
				// A long answer is shown whole, its next lines under its first word.
				chosen := i == m.pending.choice && m.questionInput.Value() == ""
				for n, part := range strings.Split(wrapANSI(option, max(10, width-14)), "\n") {
					switch {
					case n > 0 && chosen:
						rows = append(rows, "       "+accentBold.Render(part))
					case n > 0:
						rows = append(rows, "       "+part)
					case chosen:
						rows = append(rows, "  "+accentStyle.Render("❯ "+number)+accentBold.Render(part))
					default:
						rows = append(rows, "    "+dimStyle.Render(number)+part)
					}
				}
			}
			keys = strings.Join(rows, "\n") + "\n\n" + m.questionInput.View() + "\n\n" + dimStyle.Render("  ↑↓ choose, or type your own answer · Enter answers · Esc skips")
		}
		if m.pending.secret != "" {
			keys = m.questionInput.View() + "\n\n" + dimStyle.Render("  "+strings.ReplaceAll(wrapANSI("Only dots show. The commands that run here use it; the model never sees it. It is kept only in this project's .env, if the app needs it.", max(1, width-8)), "\n", "\n  ")) + "\n\n" + dimStyle.Render("  Enter gives it · Esc skips")
			return screenBox(assistantStyle.Render("⚿ A key is needed · "+m.pending.secret)+"\n\n"+body+"\n\n"+keys, width, colAccent)
		}
		return screenBox(assistantStyle.Render("? Mr. Code asks")+"\n\n"+body+"\n\n"+keys, width, colAccent)
	}
	d := m.approvalCard(m.pending, width)
	var body []string
	for _, line := range d.Body {
		switch line.Kind {
		case "command":
			body = append(body, accentBold.Render(line.Text))
		case "path":
			body = append(body, accentStyle.Render(line.Text))
		case "add":
			body = append(body, successStyle.Render(line.Text))
		case "del":
			body = append(body, errorStyle.Render(line.Text))
		case "hunk":
			body = append(body, dimStyle.Render(line.Text))
		default:
			body = append(body, line.Text)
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
	where := append([]string(nil), d.Where...)
	if len(lines) > page {
		where = append(where, fmt.Sprintf("lines %d–%d of %d · PgUp/PgDn", start+1, end, len(lines)))
	}
	var options []string
	for i, opt := range d.Options {
		number := fmt.Sprintf("%d. ", i+1)
		line := "    " + dimStyle.Render(number) + opt.Label
		if opt.Value == d.Highlighted {
			line = "  " + accentStyle.Render("❯ "+number) + accentBold.Render(opt.Label)
		}
		options = append(options, line)
	}
	border, tag := colAccent, ""
	if d.Tag != "" {
		if d.Irreversible {
			border, tag = colWarning, warningStyle.Bold(true).Render(d.Tag)
		} else {
			tag = successStyle.Render(d.Tag)
		}
	}
	title := assistantStyle.Render("● " + d.Title)
	gap := max(1, width-6-lipgloss.Width(title)-lipgloss.Width(tag))
	card := []string{title + strings.Repeat(" ", gap) + tag, ""}
	card = append(card, lines[start:end]...)
	card = append(card, "", "  "+dimStyle.Render(strings.Join(where, " · ")), "", "  "+d.Question)
	card = append(card, options...)
	hint := "↑↓ or 1–" + fmt.Sprint(len(options)) + " · Space adds your words · Enter confirms · Esc stops"
	if m.cardWriting {
		card = append(card, "", m.questionInput.View())
		hint = writingHint + " · Esc stops"
	}
	card = append(card, "", dimStyle.Render("  "+hint))
	return screenBox(strings.Join(card, "\n"), width, border)
}

// cardLine is one line of an approval card's body, with the kind the
// terminal colours it by and the phone renders it by.
type cardLine struct{ Kind, Text string }

// cardOption is one answer on the card: its label as the terminal shows it,
// and the value the terminal keys, the bridge and the phone all agree on.
type cardOption struct{ Label, Value string }

// approvalCardData is every piece of an approval card, built once by
// approvalCard so the terminal card and the phone's ask line say the same
// thing. The terminal adds its paging marker when the body is longer than
// the page; the phone never shows it.
type approvalCardData struct {
	Title        string
	Tag          string
	Question     string
	Body         []cardLine
	Where        []string
	Options      []cardOption
	Highlighted  string
	Irreversible bool
	Prompt       string
}

// approvalCard cleans a pending approval into the card's own pieces: the
// action line dropped, git's header lines dropped, `Command: …` as `$ …`,
// `Path: …` as `✎ …`, added and removed lines marked, `Working directory:`
// and `Network:` moved to the where line, and every option in the order
// approvalChoices lists them.
func (m *model) approvalCard(a *approvalMsg, width int) approvalCardData {
	labels, question := approvalCardText(a, width)
	d := approvalCardData{
		Title:        a.title(),
		Tag:          approvalTag(a.tool, a.irreversible),
		Question:     question,
		Highlighted:  a.highlighted(),
		Irreversible: a.irreversible,
		Prompt:       ansi.Strip(a.prompt),
	}
	prompt := d.Prompt
	if _, details, ok := strings.Cut(prompt, "\n"); ok {
		prompt = details
	}
	// A diff reads as its changed lines; git's own header lines are noise.
	var kept []string
	// A command is shown as it is, every line of it, and a character that
	// would move the cursor or turn the text around is shown, not obeyed.
	prompt, script := strings.Map(shownMark, prompt), ""
	if at := strings.Index("\n"+prompt, "\nCommand: "); at >= 0 {
		if end := strings.IndexByte(prompt[at:], '\n'); end >= 0 {
			prompt, script = prompt[:at+end], prompt[at+end+1:]
		}
	}
	for _, line := range strings.Split(prompt, "\n") {
		if strings.HasPrefix(line, "diff --git ") || strings.HasPrefix(line, "index ") || strings.HasPrefix(line, "--- a/") || strings.HasPrefix(line, "+++ b/") || line == "--- /dev/null" || line == "+++ /dev/null" {
			continue
		}
		kept = append(kept, line)
	}
	prompt = strings.Join(kept, "\n")
	// The body reads as what will happen: the command or the file stands
	// out, a diff is colored, and where it runs goes on one quiet line.
	for _, line := range strings.Split(prompt, "\n") {
		switch {
		case strings.HasPrefix(line, "Command: "):
			d.Body = append(d.Body, cardLine{"command", "$ " + strings.TrimPrefix(line, "Command: ")})
		case strings.HasPrefix(line, "Path: "):
			d.Body = append(d.Body, cardLine{"path", "✎ " + strings.TrimPrefix(line, "Path: ")})
		case strings.HasPrefix(line, "Working directory: "):
			dir := strings.TrimPrefix(line, "Working directory: ")
			if dir == m.root {
				dir = filepath.Base(m.root)
			}
			d.Where = append(d.Where, "in "+dir)
		case strings.HasPrefix(line, "Network: "):
			d.Where = append(d.Where, "network "+strings.TrimPrefix(line, "Network: "))
		case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			d.Body = append(d.Body, cardLine{"add", line})
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
			d.Body = append(d.Body, cardLine{"del", line})
		case strings.HasPrefix(line, "@@"):
			d.Body = append(d.Body, cardLine{"hunk", line})
		default:
			d.Body = append(d.Body, cardLine{"text", line})
		}
	}
	if script != "" {
		for _, line := range strings.Split(script, "\n") {
			d.Body = append(d.Body, cardLine{"text", line})
		}
	}
	if len(a.rule) > max(10, width-50) && slices.Contains(a.approvalChoices(), "always") {
		d.Body = append(d.Body, cardLine{"text", "\n\"Always allow\" would save: " + a.rule})
	}
	if len(d.Where) == 0 {
		d.Where = append(d.Where, "in "+filepath.Base(m.root))
	}
	repeats := strings.Contains(prompt, "Command: "+a.scope) || strings.Contains(prompt+"\n", "Path: "+a.scope+"\n")
	// A command is shown whole above; only a file's folder needs naming here.
	if a.scope != "" && a.tool != "run command" && a.tool != outsideSandbox && !repeats {
		d.Where = append(d.Where, "touches "+a.scope)
	}
	if a.tool == "edit file" && !a.irreversible {
		d.Where = append(d.Where, "/undo takes it back")
	}
	for _, choice := range a.approvalChoices() {
		d.Options = append(d.Options, cardOption{Label: labels[choice], Value: choice})
	}
	return d
}

// shownMark gives a control character a visible sign, for a card.
func shownMark(r rune) rune {
	switch {
	case r == '\n' || r == '\t':
		return r
	case r < 0x20:
		return 0x2400 + r
	case r == 0x7f || r >= 0x80 && r < 0xa0 || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069:
		return '␦'
	}
	return r
}

// approvalCardText is the card's own words in one place: the answer labels
// (the terminal keys and the phone buttons read the same map) and the
// question above them, chosen by the kind of step the card is for.
func approvalCardText(a *approvalMsg, width int) (map[string]string, string) {
	// Where "always" holds, as it is saved: a file change in this project,
	// any other step in every project.
	everywhere := " in this project"
	if ruleEverywhere(a.tool) {
		everywhere = " in every project"
	}
	labels := map[string]string{
		"allow":   "Yes, once",
		"session": "Yes, and allow " + ansi.Truncate(a.sessionLabel(), max(10, width-50), "…") + " for this session",
		"always":  "Yes, and always allow " + ansi.Truncate(a.rule, max(10, width-50), "…") + everywhere,
		"decline": "No, and tell Mr. Code what to do instead",
	}
	if a.tool == "read folder" {
		labels["session"] = "Yes, look in it for this session"
		labels["always"] = "Yes, and always, from every project"
	}
	question := "Go ahead?"
	if a.tool == normalizeTool(testWatchAction) {
		question = "Accept these test changes?"
		labels["allow"] = "Accept: the tests may stay as they are now"
		labels["decline"] = "Send back: the model puts the tests back or fixes the code"
	}
	if a.tool == normalizeTool(buildKeysAction) {
		question = "May it use your real keys?"
		labels["allow"] = "Yes, this command may use them"
		labels["decline"] = "No, build it without them"
	}
	if a.tool == normalizeTool(shipPrivateAction) {
		question = "Let it ship like this?"
		labels["allow"] = "Yes, ship it as it is"
		labels["decline"] = "No, take it out first"
	}
	if a.tool == normalizeTool(changedDataAction) {
		question = "Go on with the data as it is now?"
		labels["allow"] = "Yes, this is the approved data from now on"
		labels["decline"] = "No, do not use it"
	}
	if a.tool == normalizeTool(putDataBackAction) {
		question = "Put it back as you approved it, and go on?"
		labels["allow"] = "Yes, put it back; keep what is there now to one side"
		labels["decline"] = "No, stop here"
	}
	if a.tool == normalizeTool(strayKeyAction) {
		question = "Let it stay there?"
		labels["allow"] = "Yes, it may stay"
		labels["decline"] = "No, take it out"
	}
	if a.tool == normalizeTool(plannedFileAction) {
		question = "Build it in the plan's work, or change it now?"
		labels["allow"] = "Change it now, outside the plan"
		labels["decline"] = "Go on with the plan's work; it builds this file there"
	}
	if a.tool == normalizeTool(scopeAction) {
		question = "Let this task change it?"
		labels["allow"] = "Yes, this file"
		labels["session"] = "Yes, and any other project file it needs, for this session"
		labels["always"] = "Yes, and always any project file a task needs here"
		labels["decline"] = "No, keep to the plan"
	}
	if a.tool == normalizeTool(straightAction) {
		question = "Go straight to the plan?"
		labels["allow"] = "Yes, straight to the plan"
		labels["decline"] = "No, design it with me first"
	}
	if a.tool == normalizeTool(tools.ReadChatsAction) {
		question = "May Mr. Code read them?"
		labels["allow"] = "Yes, for this session"
		labels["decline"] = "No, keep them private"
	}
	if a.tool == outsideSandbox {
		question = "Let it run with your whole account?"
		labels["session"] = "Yes, and allow " + ansi.Truncate(a.sessionLabel(), max(10, width-70), "…") + " outside the sandbox for this session"
		labels["always"] = "Yes, and always allow " + ansi.Truncate(a.rule, max(10, width-70), "…") + " outside the sandbox" + everywhere
	}
	return labels, question
}

// approvalTag is the card's tag in plain words: whether the step can be
// undone. The terminal colours it; the phone shows it as it is.
func approvalTag(tool string, irreversible bool) string {
	if irreversible {
		return "⚠ cannot be undone"
	}
	if tool == "edit file" {
		return "can be undone"
	}
	if tool == "read folder" {
		return "only reads"
	}
	return ""
}

// title names the step in plain words, so the owner knows what they are
// approving without reading the whole body.
func (a *approvalMsg) title() string {
	switch a.tool {
	case normalizeTool(testWatchAction):
		return "Review test changes"
	case normalizeTool(buildKeysAction):
		return "Building what ships needs your real keys"
	case normalizeTool(shipPrivateAction):
		return "Something private could be in what ships"
	case normalizeTool(changedDataAction):
		return "The data changed after you approved it"
	case normalizeTool(putDataBackAction):
		return "A copy of the approved data is kept"
	case normalizeTool(strayKeyAction):
		return "A key is in a file that is not for keys"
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
		return "No map and design"
	case normalizeTool(scopeAction):
		return "Change a file this task does not list"
	case normalizeTool(plannedFileAction):
		return "Change a file the plan builds"
	case "edit file":
		return "Change a file"
	case "run command":
		return "Run a command"
	case "assign model":
		return "Main asks for another model"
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
	// Any other step says what it is, in its own words.
	if action := strings.TrimSpace(firstLine(a.prompt, "")); action != "" {
		return action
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

const writingHint = "↑↓ choose · Enter confirms and sends your words"

// cardWordsKey takes the keys of the words an owner adds to their answer:
// Space opens the line, and until then a card's own keys answer it.
func (m *model) cardWordsKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	if !m.cardWriting {
		if msg.Type != tea.KeySpace {
			return nil, false
		}
		m.cardWriting = true
		m.questionInput = textinput.New()
		m.questionInput.CharLimit = 0
		m.questionInput.Width = max(1, m.width-10)
		m.questionInput.Placeholder = "your words go with the answer"
		return m.questionInput.Focus(), true
	}
	switch msg.Type {
	case tea.KeyEnter, tea.KeyEsc, tea.KeyCtrlC, tea.KeyUp, tea.KeyDown, tea.KeyTab, tea.KeyShiftTab, tea.KeyPgUp, tea.KeyPgDown:
		return nil, false
	case tea.KeyBackspace:
		if m.questionInput.Value() == "" {
			m.closeCardWords()
			return nil, true
		}
	}
	var cmd tea.Cmd
	m.questionInput, cmd = m.questionInput.Update(msg)
	return cmd, true
}

func (m *model) cardWords() string {
	if !m.cardWriting {
		return ""
	}
	return strings.TrimSpace(m.questionInput.Value())
}

func (m *model) closeCardWords() {
	if m.cardWriting {
		m.cardWriting = false
		m.questionInput.Reset()
	}
}

// keepCardWords puts words back in the message box when their card goes
// without them.
func (m *model) keepCardWords() {
	words := m.cardWords()
	m.closeCardWords()
	m.backToBox(words)
}

func (m *model) backToBox(words string) {
	if words == "" {
		return
	}
	if draft := m.input.Value(); draft != "" {
		words = draft + "\n" + words
	}
	m.input.SetValue(words)
	m.input.CursorEnd()
}

// sayWords passes the words written with an answer to Main, as a message
// typed now would go: into the turn that runs, or as the next one.
func (m *model) sayWords(words string) tea.Cmd {
	if words = strings.TrimSpace(words); words == "" {
		return nil
	}
	draft := m.input.Value()
	m.input.Reset()
	cmd := m.queueEnter(words)
	if back := m.input.Value(); back != "" && draft != "" {
		draft += "\n" + back
	} else if back != "" {
		draft = back
	}
	m.input.SetValue(draft)
	m.input.CursorEnd()
	return cmd
}

func withWords(cmd, said tea.Cmd) tea.Cmd {
	if said == nil {
		return cmd
	}
	return tea.Batch(cmd, said)
}
