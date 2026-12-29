package main

import (
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/glamour"
	gansi "github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"sync/atomic"
)

// runningLines is how many of a running command's newest lines stay on screen.
// Enough to see what it is doing; not enough to push the board away.
const runningLines = 6

// foldedLines is how much of a folded message stays on screen.
const foldedLines = 3

func (m *model) View() (frame string) {
	defer func() {
		if _, _, typed := m.inputSelected(); typed || m.sel.active || m.sel.completed {
			frame = m.highlightSelection(frame)
		}
		if noColor {
			frame = dropColors(frame)
		}
		frame = controls.Replace(frame)
		m.screen = frame
		if !noColor && !m.inline {
			frame = m.paint(frame)
		}
	}()
	m.fitInput()
	if m.width == 0 {
		return "Starting Mr. Code…"
	}
	width := max(1, m.width)
	if width < 24 || m.height < 12 {
		return ansi.Truncate("Resize terminal to continue", width, "…")
	}
	// The board is kept current by refreshBoard, called when proof can change.
	// It is never re-evaluated here: doing that on every frame ran git on every
	// keystroke, which made typing feel slow.
	// ---- Header: brand + workspace left, live status right ----
	// On a narrow screen the name still leads, but the folder gives way first:
	// the owner needs to know what is running more than where it is.
	brand := brandBlue.Render("C") + brandViolet.Render("✓") + " " + assistantStyle.Render("Mr. Code")
	apiStatus := m.apiStatus
	if m.checking {
		apiStatus = "Checking"
	}
	// Row 1: the connection, always. Row 2: what is happening now.
	var connection barItem
	lowerAPI := strings.ToLower(apiStatus)
	switch {
	case strings.Contains(lowerAPI, "fail") || strings.Contains(lowerAPI, "setup") || strings.Contains(lowerAPI, "error") || strings.Contains(lowerAPI, "invalid"):
		connection = barItem{errorStyle.Render("● " + apiStatus), 0}
	case strings.Contains(lowerAPI, "connected") && m.modelName == "":
		connection = barItem{warningStyle.Render("●") + dimStyle.Render(" No model · /model"), 0}
	case strings.Contains(lowerAPI, "connected"):
		connection = barItem{successStyle.Render("●") + dimStyle.Render(" "+apiStatus), 0}
	case apiStatus != "":
		connection = barItem{warningStyle.Render("●") + dimStyle.Render(" "+apiStatus), 0}
	}
	var headRight []barItem
	switch {
	case m.busy:
		label, warn, started, silent := m.turnFact()
		style := accentBold
		if warn {
			style = warningStyle.Bold(true)
		}
		timing := ""
		if !started.IsZero() {
			timing = " " + time.Since(started).Truncate(time.Second).String()
		}
		if silent {
			timing = " for" + timing
		}
		if width >= 62 && !m.turnStarted.IsZero() && !m.working {
			// While work runs, its own clock is on this line already.
			timing += " · Turn " + time.Since(m.turnStarted).Truncate(time.Second).String()
		}
		mark := "●"
		if m.pending == nil && m.frame%2 == 0 {
			mark = "◉"
		}
		headRight = append(headRight, barItem{style.Render(mark+" "+label) + dimStyle.Render(timing), 0})
	case m.planReviewOpen():
		headRight = append(headRight, barItem{warningStyle.Render("● Waiting for you"), 0})
	case m.turnStopped:
		headRight = append(headRight, barItem{warningStyle.Render("● Stopped · see chat"), 0})
	}
	if m.working {
		// The work is the most important thing on the screen while it runs.
		// On a narrow screen its long form would be cut, so it shortens itself
		// rather than disappearing: a bare pulse and the count.
		line := "▶ " + m.workSummary()
		if width < 60 {
			line = "▶ " + m.board.Count()
		}
		headRight = append(headRight, barItem{dimStyle.Render(line), 1})
	}
	if m.sessionPlan != "" && !m.working && m.board.Total == 0 {
		headRight = append(headRight, barItem{dimStyle.Render("Plan approved"), 2})
	}
	// The level shows once, here.
	var permission []barItem
	if tag := map[string]string{"auto": "Auto", "edits": "Edits", "trusted": "Trusted"}[m.permissionMode]; tag != "" {
		permission = append(permission, barItem{warningStyle.Render(tag), 0})
	}
	// The name stays; the project's name takes the room the connection
	// leaves, shortened rather than pushed off.
	_, right := fitBar([]barItem{{brand, 0}}, []barItem{connection}, width)
	headLeft := brand
	if room := width - lipgloss.Width(brand) - lipgloss.Width(right) - 5; room >= 6 {
		headLeft += dimStyle.Render(" · " + ansi.Truncate(filepath.Base(m.root), room, "…"))
	}
	// On a narrow screen the second row drops whole parts, never the step.
	now, tag := fitBar(headRight, permission, width-2)
	title := spread(headLeft, right, width) + "\n" + spread("  "+now, tag, width)
	// The reading sits on its own line, so a wrong understanding is visible
	// before any file changes and can be corrected in one sentence.
	if m.reading != "" {
		title += "\n" + dimStyle.Render("  read: ") + ansi.Truncate(m.reading, max(10, width-10), "…")
	}
	if len(m.tabs) > 1 {
		title += "\n" + m.tabBar(width)
	}
	sep := borderStyle.Render(strings.Repeat("─", width))
	// A notice for the owner shows in the footer. What a running turn is
	// doing shows on its activity line instead, and "Ready" says nothing.
	notice := m.status != "" && m.status != "Ready" && !strings.HasPrefix(m.status, "Waiting for your") && (!m.busy || m.turnPhase() == "Working")

	// ---- Footer: what is running on the left, keys on the right ----
	// Each part has a rank; on a narrow screen the highest rank goes first,
	// whole, so nothing is cut mid-word. Links and the model always stay.
	var tags []barItem
	for _, link := range m.footerLinks() {
		tags = append(tags, barItem{accentBold.Render(link.label), 0})
	}
	var model, notices []barItem
	_, activeModel := m.activeOrchestraRole()
	if activeModel != "" {
		shown := m.servingModel(activeModel)
		_, name, namespaced := strings.Cut(shown, "/")
		if !namespaced {
			name = shown
		}
		if shown != activeModel {
			name = "backup: " + shortModel(shown)
		}
		model = []barItem{{dimStyle.Render(ansi.Truncate(name, min(40, max(8, width/3)), "…")), 0}}
	}
	if limit := m.contextLimits[activeModel]; limit > 0 && m.promptUsed() > 0 && footerShows("context") {
		pct := int(float64(m.promptUsed()) / float64(limit) * 100)
		usage := fmt.Sprintf("%d%% ctx", pct)
		if pct == 0 {
			usage = "<1% ctx"
		}
		tags = append(tags, barItem{level(float64(pct) / 100).Render(usage), 4})
	}
	if m.footerBranch != "" && footerShows("branch") {
		tags = append(tags, barItem{dimStyle.Render("⎇ " + ansi.Truncate(m.footerBranch, 24, "…")), 5})
	}
	if footerShows("folder") && m.root != "" {
		tags = append(tags, barItem{dimStyle.Render(ansi.Truncate(filepath.Base(m.root), 24, "…")), 7})
	}
	if cost, est := m.spendLine(); cost != "" && footerShows("cost") {
		if est {
			cost += " est"
		}
		tags = append(tags, barItem{level(m.spendShare()).Render(cost), 6})
	}
	if m.vimNormal {
		tags = append(tags, barItem{accentBold.Render("NORMAL"), 0})
	}
	// The model stays in view; a passing notice joins it, never replaces it.
	switch {
	case notice:
		notices = append(notices, barItem{warningStyle.Render(m.status), 0})
	case m.updateInstalled:
		ready := "Update ready · /restart"
		if m.updateReady != "" {
			ready = m.updateReady + " ready · /restart"
		}
		notices = append(notices, barItem{successStyle.Render(ready), 0})
	case m.updateInstalling:
		notices = append(notices, barItem{toolStyle.Render("Installing update…"), 0})
	case m.updateVersion != "":
		notices = append(notices, barItem{warningStyle.Render("Update " + m.updateVersion + " · /update"), 0})
	}

	// While he works, stopping him is the first key and the last to go.
	var keys []barItem
	if m.busy {
		keys = append(keys, barItem{accentStyle.Render("Esc") + dimStyle.Render(" stop"), 0})
	}
	if footerShows("keys") {
		keys = append(keys,
			barItem{accentStyle.Render("/") + dimStyle.Render(" commands"), 3},
			barItem{accentStyle.Render("F2") + dimStyle.Render(" model"), 5},
			barItem{accentStyle.Render("Ctrl+O") + dimStyle.Render(" expand"), 7},
			barItem{accentStyle.Render("/help"), 8})
	}
	running, shown := fitBar(tags, model, width)
	hints, passing := fitBar(keys, notices, width)

	// The footer is its own styled band so it reads as a control strip,
	// not part of the transcript: two rows, always, so nothing jumps.
	footer := lipgloss.NewStyle().
		Foreground(colFaint).
		Render(spread(running, shown, width) + "\n" + spread(hints, passing, width))
	panel, view, chat := m.chatAndPanel()
	if !chat {
		return clampLines(lipgloss.JoinVertical(lipgloss.Left, title, sep, panel, footer), width)
	}
	return clampLines(lipgloss.JoinVertical(lipgloss.Left, title, sep, view.View(), panel, footer), width)
}

// chatAndPanel are the two parts between the header and the footer as they are
// drawn: the panel cut to its room, and the chat above it when it is shown.
func (m *model) chatAndPanel() (string, viewport.Model, bool) {
	panel := m.panel()
	room := max(0, m.height-m.headerRows()-footerRows)
	panelRoom := room
	if m.planReviewOpen() {
		panelRoom = max(0, room-5)
	}
	if lines := strings.Split(panel, "\n"); len(lines) > panelRoom {
		panel = strings.Join(lines[:panelRoom], "\n")
	}
	if !m.planReviewOpen() && (m.inline && !m.busy && len(m.blocks) > 0 && m.activityFocus == nil || lipgloss.Height(panel) >= room) {
		return panel, viewport.Model{}, false
	}
	return panel, m.transcriptViewport(panel), true
}

// latestButton sits in the input box's top border while the chat is
// scrolled up: it covers no text and moves nothing. A click on it goes back
// to the newest message.
const latestButton = " ↓ Latest "

func (m *model) withLatest(box string, border lipgloss.Color) string {
	if !m.transcriptScrolled || m.inline && !m.busy {
		return box
	}
	lines := strings.Split(box, "\n")
	width := ansi.StringWidth(lines[0])
	label := ansi.StringWidth(latestButton)
	if width < label+8 {
		return box
	}
	line := lipgloss.NewStyle().Foreground(border)
	lines[0] = line.Render("╭"+strings.Repeat("─", width-label-4)) +
		lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("0")).Background(accent).Render(latestButton) +
		line.Render("──╮")
	return strings.Join(lines, "\n")
}

// onLatest is a click on the Latest button, wherever the screen has it.
func (m *model) onLatest(x, y int) bool {
	if !m.transcriptScrolled || m.inline && !m.busy {
		return false
	}
	rows := strings.Split(m.View(), "\n")
	if y < 0 || y >= len(rows) {
		return false
	}
	row := ansi.Strip(rows[y])
	at := strings.Index(row, latestButton)
	if at < 0 {
		return false
	}
	at = ansi.StringWidth(row[:at])
	return x >= at && x < at+ansi.StringWidth(latestButton)
}

// airy says a card has room for an empty row under its title and above its
// keys.
func (m *model) airy() bool { return m.height >= 24 }

// cardRoom is how many rows of its own a list or a card may show.
func (m *model) cardRoom() int {
	if m.airy() {
		return max(3, m.height/2-6)
	}
	return max(3, m.height/2-4)
}

// card is the one frame of every list and card: its title, its rows, and the
// keys that work in it.
func (m *model) card(head string, rows []string, keys string, width int) string {
	lines := append([]string{head}, rows...)
	if m.airy() {
		lines = append(append([]string{head, ""}, rows...), "")
	}
	return screenBox(strings.Join(append(lines, dimStyle.Render(keys)), "\n"), width, colAccent)
}

// rowCursor marks the chosen row of every list.
func rowCursor(chosen bool) string {
	if chosen {
		return accentStyle.Render("❯ ")
	}
	return "  "
}

func screenBox(content string, width int, color lipgloss.Color) string {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, max(1, width-4), "…")
	}
	return lipgloss.NewStyle().Width(max(1, width-2)).Padding(0, 1).Border(lipgloss.RoundedBorder()).BorderForeground(color).Render(strings.Join(lines, "\n"))
}

func (m *model) transcriptViewport(panel string) viewport.Model {
	view := m.viewport
	view.Width = max(1, m.width-2)
	view.Height = max(1, m.height-lipgloss.Height(panel)-m.headerRows()-footerRows)
	if !m.transcriptScrolled {
		view.GotoBottom()
	} else {
		view.SetYOffset(view.YOffset)
	}
	return view
}

// footerLink is a word at the start of the footer that opens something when
// clicked.
type footerLink struct {
	label string
	open  func(*model)
}

// footerLinks are the plan waiting for the owner and the commands running in
// the background, first in the footer.
func (m *model) footerLinks() []footerLink {
	var links []footerLink
	if m.planReviewReady() && !m.planReviewOpen() && m.pending == nil {
		links = append(links, footerLink{"Plan ready", func(m *model) {
			m.specReview, m.specSelfOpened = true, time.Time{}
			m.approvalOffset = 0
		}})
	}
	if m.transcriptScrolled {
		links = append(links, footerLink{"Ctrl+L follow output", (*model).followOutput})
	}
	if m.project != nil {
		running := 0
		for _, v := range m.project.Shells() {
			if v.Running {
				running++
			}
		}
		// The command running in the turn counts too: "main" is that one.
		main := false
		for i := len(m.blocks) - 1; i >= 0 && m.busy; i-- {
			if b := m.blocks[i]; b.toolName == "run_command" && b.toolState == "Running" {
				main = true
				break
			}
		}
		label := ""
		switch {
		case main && running > 0:
			label = fmt.Sprintf("main + %d %s running", running, plural(running, "shell"))
		case main:
			label = "main shell running"
		case running > 0:
			label = fmt.Sprintf("%d %s running", running, plural(running, "shell"))
		}
		if label != "" {
			links = append(links, footerLink{label, func(m *model) { m.shellsMenu() }})
		}
	}
	return links
}

// followOutput goes back to the bottom of the chat and follows what comes.
func (m *model) followOutput() {
	m.activityFocus = nil
	m.refreshTranscript()
	m.transcriptScrolled = false
	m.viewport.GotoBottom()
}

// footerRows is the footer's height: what runs and the model, then the keys.
const footerRows = 2

// clickFooter opens the footer link under column x of its first row.
func (m *model) clickFooter(x int) bool {
	at := 0
	for _, link := range m.footerLinks() {
		width := ansi.StringWidth(link.label)
		if x >= at && x < at+width {
			link.open(m)
			return true
		}
		at += width + 3
	}
	return false
}

// planLineRow is the screen row of the "plan ready" line above the input.
func (m *model) planLineRow() int {
	row := m.headerRows() + m.transcriptHeight()
	if m.modelRetry != "" {
		row++
	}
	return row
}

func (m *model) transcriptHeight() int {
	return max(1, m.height-lipgloss.Height(m.panel())-m.headerRows()-footerRows)
}

func (m *model) panel() string {
	width := max(1, m.width)
	inner := max(1, width-4)
	var above []string
	if m.modelRetry != "" {
		above = append(above, warningStyle.Render(ansi.Truncate("  "+m.modelRetry, width, "…")))
	}
	if m.planReviewOpen() {
		return strings.Join(m.specCardView(*m.specCard, width), "\n")
	}
	if m.planReviewReady() && m.pending == nil && m.modelPickerStage == 0 && m.connectionStep == 0 {
		above = append(above, accentBold.Render("  "+m.specCard.ready())+dimStyle.Render(" · /plan review or click to open it"))
	}
	if m.blueprintLocked && m.board.Total > 0 && m.pending == nil && m.modelPickerStage == 0 && m.connectionStep == 0 {
		// The plan's tasks stay in sight, ticked as they are built.
		above = append(above, m.taskLines(m.board, width, 6)...)
	}
	if m.infoCard != nil && m.pending == nil && m.menu == nil && m.modelPickerStage == 0 {
		above = append(above, m.cardView(width)...)
	}
	if m.side != nil && m.pending == nil && m.menu == nil && m.modelPickerStage == 0 {
		above = append(above, m.sideView(width)...)
	}
	if line := m.waitingLine(); line != "" {
		above = append(above, warningStyle.Render(ansi.Truncate(line, width, "…")))
	}
	if tip := currentTip(); m.busy && tip != "" {
		above = append(above, ansi.Truncate(tipLine(tip), width, "…"))
	}
	if len(m.queued) > 0 {
		queue := fmt.Sprintf("  %d queued", len(m.queued))
		if m.busy {
			queue += " · Tab steers now"
		}
		above = append(above, mutedStyle.Render(ansi.Truncate(queue, width, "…")))
	}
	if m.pending != nil {
		return m.approvalView(width)
	}
	if m.menu != nil {
		return m.menuView(inner)
	}
	if m.modelPickerStage != 0 {
		return m.modelPickerView(inner)
	}
	var body string
	switch {
	case m.connectionStep > 0:
		body = accentBold.Render(m.connectLabel()) + "\n" + m.connectionInput.View() + "\n" + dimStyle.Render("Enter continues · Esc cancels")
		if m.connectionStep == 3 && m.connectionDraft.BaseURL == openRouterURL {
			body += "\n" + dimStyle.Render("Ctrl+B: where to create an OpenRouter key")
		}
		if m.connectionStep == 1 && len(m.messages) > 0 {
			body += "\n" + dimStyle.Render("Later turns send this conversation to the active provider.")
		}
	case m.showCommands:
		label := "Commands"
		if len(m.fileMatches) > 0 {
			label = "Files"
		}
		items := []string{m.input.View(), "  " + accentBold.Render(label)}
		if len(m.fileMatches) > 0 {
			maxItems := min(max(1, (m.height-m.headerRows()-lipgloss.Height(m.input.View())-len(above)-6)/2), len(m.fileMatches))
			start := max(0, m.commandIndex-maxItems+1)
			for i := start; i < min(len(m.fileMatches), start+maxItems); i++ {
				name := m.fileMatches[i]
				if i == m.commandIndex {
					name = accentBold.Render(name)
				}
				items = append(items, ansi.Truncate(rowCursor(i == m.commandIndex)+name, inner, "…"))
			}
		} else {
			maxItems := min(max(1, (m.height-m.headerRows()-lipgloss.Height(m.input.View())-len(above)-6)/2), len(m.commandMatches))
			start := 0
			if m.commandIndex >= maxItems {
				start = m.commandIndex - maxItems + 1
			}
			for i := start; i < min(len(m.commandMatches), start+maxItems); i++ {
				c := m.commandMatches[i]
				name := "/" + c.Name
				if i == m.commandIndex {
					name = accentBold.Render(name)
				}
				items = append(items, ansi.Truncate(rowCursor(i == m.commandIndex)+name+"  "+dimStyle.Render(c.Description), inner, "…"))
			}
		}
		body = strings.Join(items, "\n")
	default:
		body = m.input.View()
	}
	composerBorder := colFaint
	if m.input.Value() != "" || m.connectionStep > 0 {
		composerBorder = colAccent
	}
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(composerBorder).
		Padding(0, 1).
		Width(max(1, width-2)).
		Render(body)
	rows := above
	rows = append(rows, m.withLatest(box, composerBorder))
	return strings.Join(rows, "\n")
}

// renderMarkdown renders body for the terminal, wrapping at width and trimming
// trailing spaces so no line is wider than the screen.
func renderMarkdown(body string, width int) string {
	// A fenced code block is laid out here, not by the markdown library,
	// which cuts a long line and drops characters where it folds: each line
	// is kept whole and folds at the chat's width.
	var parts []string
	var text, code []string
	inCode, fence := false, ""
	for _, line := range strings.Split(body, "\n") {
		mark := strings.TrimSpace(line)
		if mark = mark[:min(3, len(mark))]; (mark == "```" || mark == "~~~") && (!inCode || mark == fence) {
			fence = mark
			if inCode {
				parts = append(parts, codeBlock(code, width))
				code = nil
			} else if strings.TrimSpace(strings.Join(text, "")) != "" {
				parts = append(parts, renderText(strings.Join(text, "\n"), width))
			}
			text, inCode = nil, !inCode
			continue
		}
		if inCode {
			code = append(code, line)
		} else {
			text = append(text, line)
		}
	}
	if inCode {
		parts = append(parts, codeBlock(code, width))
	} else if strings.TrimSpace(strings.Join(text, "")) != "" {
		parts = append(parts, renderText(strings.Join(text, "\n"), width))
	}
	return strings.Join(parts, "\n\n")
}

// grow lays out a reply that is still being written. When it ends, it is laid
// out whole.
func (b *transcriptBlock) grow(body string, width int) string {
	if b.grownWidth != width || !strings.HasPrefix(body, b.grown) {
		b.grown, b.grownRender, b.grownWidth = "", "", width
	}
	rest := body[len(b.grown):]
	add := func(part string) string {
		out := markKnown(renderMarkdown(part, width))
		if out != "" && b.grownRender != "" {
			return b.grownRender + "\n\n" + out
		}
		return b.grownRender + out
	}
	if n := settled(rest); n > 0 {
		b.grownRender = add(rest[:n])
		b.grown, rest = body[:len(b.grown)+n], rest[n:]
	}
	return add(rest)
}

// settled is how much of text no later word can change the look of: up to the
// end of a code block, or to a new paragraph.
func settled(text string) int {
	end, at := 0, 0
	fence, blank, heading := "", false, false
	for {
		n := strings.IndexByte(text[at:], '\n')
		if n < 0 {
			break
		}
		line := text[at : at+n]
		mark := strings.TrimSpace(line)
		if mark = mark[:min(3, len(mark))]; mark == "```" || mark == "~~~" {
			switch fence {
			case "":
				end, fence = at, mark
			case mark:
				end, fence = at+n+1, ""
			}
		} else if fence == "" && blank && !heading && line != "" && unicode.IsLetter([]rune(line)[0]) {
			end = at
		}
		// A heading stands right on top of what follows it.
		if blank = mark == ""; !blank {
			heading = fence == "" && mark[0] == '#'
		}
		at += n + 1
	}
	return end
}

// codeBlock shows code two spaces in, each line whole: one wider than the
// chat goes on in the next rows at the same place.
func codeBlock(lines []string, width int) string {
	inner := max(1, width-2)
	var out []string
	for _, line := range lines {
		line = strings.ReplaceAll(line, "\t", "    ")
		if line == "" {
			out = append(out, "")
			continue
		}
		for _, row := range strings.Split(wrapANSI(line, inner), "\n") {
			out = append(out, "  "+row)
		}
	}
	return strings.Join(out, "\n")
}

func renderText(body string, width int) string {
	r := termRenderer(width)
	if r == nil {
		return wrapANSI(body, width)
	}
	out, err := r.Render(cutLongWords(keepCodeWhole(showAngles(body)), width))
	if err != nil {
		return wrapANSI(body, width)
	}
	out = restoreHeld(out)
	lines := strings.Split(strings.Trim(out, "\n"), "\n")
	for i, ln := range lines {
		ln = ansi.Truncate(ln, width, "…")
		if visible := strings.TrimRight(ansi.Strip(ln), " "); visible == "" {
			lines[i] = ""
		} else {
			lines[i] = ansi.Truncate(ln, ansi.StringWidth(visible), "")
		}
	}
	return strings.Join(lines, "\n")
}

// cutLongWords breaks a word of a thousand letters or more into rows: the
// markdown library measures a word again for each of its letters, and cuts
// off what does not fit.
func cutLongWords(body string, width int) string {
	row := max(8, width-8)
	return longWord.ReplaceAllStringFunc(body, func(word string) string {
		var rows []string
		for rest := []rune(word); len(rest) > 0; {
			n := min(row, len(rest))
			rows, rest = append(rows, string(rest[:n])), rest[n:]
		}
		return strings.Join(rows, " ")
	})
}

var longWord = regexp.MustCompile(`\S{1000}\S*`)

// The markdown library's line wrapping splits text wrongly in two cases: a
// space inside `inline code`, and a hyphen inside a word or flag (it counts
// the hyphen wrong, so a line runs one character long and a word lands alone
// on the next line). Both stand in as private characters while the text is
// laid out, and are restored after.
const (
	codeSpace = "\uE000"
	wordDash  = "\uE001"
)

func keepCodeWhole(body string) string {
	lines := strings.Split(body, "\n")
	fence := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		if strings.Contains(line, "`") {
			parts := strings.Split(line, "`")
			for j := 1; j < len(parts)-1; j += 2 {
				parts[j] = strings.ReplaceAll(parts[j], " ", codeSpace)
			}
			line = strings.Join(parts, "`")
		}
		lines[i] = holdDashes(line)
	}
	return strings.Join(lines, "\n")
}

// holdDashes holds a hyphen that joins a word or starts a flag ("file-format",
// "-q"); a list dash, a rule or a table line keeps its own.
func holdDashes(line string) string {
	runes := []rune(line)
	lead := len(runes) - len([]rune(strings.TrimLeft(line, " \t")))
	var b strings.Builder
	for i, r := range runes {
		if r == '-' && i > lead && i+1 < len(runes) && (unicode.IsLetter(runes[i+1]) || unicode.IsDigit(runes[i+1])) {
			b.WriteString(wordDash)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func restoreHeld(out string) string {
	return strings.NewReplacer(codeSpace, " ", wordDash, "-").Replace(out)
}

var (
	mdMu    sync.Mutex
	mdWidth int
	mdRend  *glamour.TermRenderer
)

func mdStr(s string) *string { return &s }
func mdBool(b bool) *bool    { return &b }
func mdUint(u uint) *uint    { return &u }

// Chat inherits the terminal foreground. Accent is reserved for links.
func chatStyles() gansi.StyleConfig {
	s := styles.DarkStyleConfig
	s.Document.Margin, s.Document.Color = mdUint(0), nil
	s.Text = gansi.StylePrimitive{}
	s.Heading = gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Bold: mdBool(true)}}
	for _, h := range []*gansi.StyleBlock{&s.H1, &s.H2, &s.H3, &s.H4, &s.H5, &s.H6} {
		*h = s.Heading
	}
	s.Strong = gansi.StylePrimitive{Bold: mdBool(true)}
	s.Emph = gansi.StylePrimitive{Italic: mdBool(true)}
	s.Code = gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Color: mdStr(string(colAccent)), Bold: mdBool(false)}}
	s.CodeBlock.Color = nil
	s.CodeBlock.Chroma = nil
	s.Link.Color, s.Link.Underline = mdStr(string(colAccent)), mdBool(true)
	s.LinkText.Color = s.Link.Color
	s.Item.Color, s.Enumeration.Color = nil, nil
	s.BlockQuote.Color = mdStr(string(colDim))
	return s
}

func termRenderer(width int) *glamour.TermRenderer {
	mdMu.Lock()
	defer mdMu.Unlock()
	if mdRend == nil || mdWidth != width {
		r, err := glamour.NewTermRenderer(
			glamour.WithStyles(chatStyles()),
			glamour.WithWordWrap(width),
			glamour.WithPreservedNewLines(),
			glamour.WithColorProfile(lipgloss.ColorProfile()),
		)
		if err != nil {
			return nil
		}
		mdRend, mdWidth = r, width
	}
	return mdRend
}

// refreshTranscript builds the transcript from the blocks. Each block renders
// once and caches its body, so a long session does not redo the work every
// frame — that caching is what keeps the screen from flickering.
func (m *model) refreshTranscript() {
	m.drawn = drawnChat{}
	m.drawChat()
	m.stale = false
}

// drawnChat is the part of the chat above the words that are coming in: the
// blocks before the one at end, as they were drawn.
type drawnChat struct {
	end, width, rows int
	text             string
}

// drawEnd draws again only the end of the chat, where a reply grows.
func (m *model) drawEnd() {
	m.stale = true // a clock above may have moved: the next tick draws it all
	m.drawChat()
}

// chatEnd is where the end of the chat that can still change begins: the last
// block, with the steps right before it, which fold together.
func (m *model) chatEnd() int {
	end := len(m.blocks) - 1
	if m.streamBlock > 0 {
		end = min(end, m.streamBlock-1)
	}
	for end > 0 && m.blocks[end].kind == "tool" && m.blocks[end-1].kind == "tool" && !m.bubble(m.blocks[end]) {
		end--
	}
	return end
}

func (m *model) drawChat() {
	w := max(1, m.width-2)
	if m.width == 0 {
		w = 76
	}
	var rows []string
	row, from, end := 0, 0, m.chatEnd()
	if m.drawn.width == w && m.drawn.end == end && end > 0 {
		from, row, rows = end, m.drawn.rows, []string{m.drawn.text}
		maps.DeleteFunc(m.toolRows, func(at, _ int) bool { return at >= row })
	} else {
		m.toolRows = make(map[int]int)
	}
	if len(m.blocks) == 0 {
		rows = append(rows, wrapANSI(m.welcome(), w))
	}
	for i, groupEnd := from, from; i < len(m.blocks); i++ {
		if i == end && i > from && len(rows) > 0 {
			rows = []string{strings.Join(rows, "\n")}
			m.drawn = drawnChat{end: end, width: w, rows: row, text: rows[0]}
		}
		b := m.blocks[i]
		if i >= groupEnd {
			groupEnd = m.activityEnd(i)
			if end, own := m.ownRun(i, groupEnd); own {
				i = end - 1
				continue
			}
			if len(rows) > 0 && i > 0 && b.kind == "tool" && !m.bubble(b) && m.bubble(m.blocks[i-1]) {
				rows = append(rows, "") // a line of its own after a bubble
				row++
			}
			if groupEnd > i {
				id := ^i
				m.toolRows[row] = id
				arrow := "▸ "
				if b.groupOpen {
					arrow = "▾ "
				}
				title := m.activitySummary(i, groupEnd)
				line := "  " + accentStyle.Render(arrow) + title
				if m.activityFocus != nil && *m.activityFocus == id {
					line = reversedStyle.Render(line)
				}
				rows = append(rows, ansi.Truncate(line, w, "…"))
				row++
				if !b.groupOpen {
					i = groupEnd - 1
					continue
				}
			}
		}
		if m.ownStep(b) {
			continue
		}
		if m.bubble(b) && len(rows) > 0 {
			rows = append(rows, "")
			row++
		}
		if m.bubble(b) && b.toolName == "thinking" {
			m.toolRows[row] = i
			lines := m.thinkingRows(b, w)
			if m.activityFocus != nil && *m.activityFocus == i {
				lines[0] = reversedStyle.Render(lines[0])
			}
			rows, row = append(rows, lines...), row+len(lines)
			continue
		}
		// A run of tool steps stays together with no gap between them; every
		// other kind is a new thought and gets space above it.
		if b.kind != "tool" && len(rows) > 0 {
			rows = append(rows, "")
			row++
		}
		if b.kind == "tool" {
			m.toolRows[row] = i
			// The fold arrow says whether the body is shown; the state symbol
			// says what happened. Neither is inferred from the other.
			symbol, stateStyle := "·", dimStyle
			switch b.toolState {
			case "Done":
				symbol, stateStyle = "✓", successStyle
			case "Failed":
				symbol, stateStyle = "✗", errorStyle
			case "Running":
				// Not "▸": that is the fold arrow next to it.
				symbol, stateStyle = "●", warningStyle
			}
			if b.toolName == "thinking" { // folded: see bubble
				// Thinking is not an action that passes or fails.
				symbol, stateStyle = "·", dimStyle
			}
			arrow := "▸"
			open := m.toolOutputOpen(b)
			// A step that runs shows what it says, open, as thinking does.
			live := b.toolState == "Running" && b.body != "" && m.activityMode != "compact"
			if open || live {
				arrow = "▾"
			}
			meta := ""
			switch {
			case b.toolState == "Running" && m.pending != nil:
				meta = "waiting for you"
			case b.toolState == "Running":
				meta = "Running · " + time.Since(b.started).Truncate(time.Second).String()
			default:
				meta = b.elapsed()
				if done := doneClock(b); done != "" {
					if meta != "" {
						meta += " · "
					}
					meta += done
				}
			}
			var brief []string
			more := false
			if m.bubble(b) && !open && !live {
				brief, more = briefRows(b, max(1, w-8))
			}
			line := "  " + stateStyle.Render(symbol+" ") + accentStyle.Render(arrow+" ") + toolStyle.Render(b.title)
			if meta != "" {
				line += "  " + stateStyle.Render(meta)
			}
			// What a step that steers the work answers is for the model: it opens, and is not previewed.
			if !open && !live && b.body != "" && !workTools[b.toolName] && (m.activityMode != "compact" || b.toolState == "Running") {
				preview := stepPreview(b)
				if len(brief) > 0 && !strings.HasPrefix(preview, "+") {
					preview = "" // its lines are below
				}
				if preview != "" {
					line += "   " + dimStyle.Render(ansi.Truncate(preview, 60, "…"))
				}
				// Show a fold hint when there is more output than the preview line,
				// so the owner knows Ctrl+O or a click will open it.
				if more || len(brief) == 0 && strings.Contains(b.body, "\n") {
					line += "  " + dimStyle.Render("▸ more output")
				}
			}
			if m.activityFocus != nil && *m.activityFocus == i {
				line = reversedStyle.Render(line)
			}
			rows = append(rows, ansi.Truncate(line, w, "…"))
			row++
			for _, bl := range brief {
				rows = append(rows, accentStyle.Render("    │  ")+bl)
				row++
			}
			if live || open && (b.body != "" || b.detail != "" || b.actor != "") {
				body := b.body
				if strings.Contains(body, "\n@@ ") || strings.HasPrefix(strings.TrimSpace(body), "diff --git") {
					body = colorizeDiff(body)
				}
				// Of live output the newest lines stay on screen. Open a finished
				// result to read all the output retained by the tool.
				lines, earlier := lastRows(strings.TrimRight(body, "\n"), max(1, w-8), m.liveRows(), true, b.toolState != "Running")
				gutter := accentStyle.Render("    │  ")
				if open && (b.detail != "" || b.actor != "") {
					for _, detail := range strings.Split(wrapANSI(strings.TrimSpace(b.actor+"\n"+b.detail), max(1, w-8)), "\n") {
						rows = append(rows, gutter+detail)
						row++
					}
				}
				if earlier && open {
					rows = append(rows, gutter+dimStyle.Render("… earlier lines"))
					row++
				}
				for _, bl := range lines {
					if live {
						bl = dimStyle.Render(bl)
					}
					rows = append(rows, gutter+bl)
					row++
				}
			}
			continue
		}
		// Words: the owner's message, the answer, or a notice. The owner's own
		// words are never rendered as markdown back at them.
		marker, label, head := accentStyle.Render("│ "), assistantStyle, "Mr. Code"
		switch b.kind {
		case "user":
			marker, label, head = userStyle.Render("│ "), userStyle, "You"
			if b.title == waitingTitle {
				marker, label, head = warningStyle.Render("│ "), warningStyle, waitingTitle
			}
		case "notice":
			// A notice reads as one, apart from the conversation; a tip has
			// its own colour.
			marker, label, head = warningStyle.Render("· "), warningStyle, ansi.Strip(b.title)
			if b.title == "Tip" {
				marker, label = toolStyle.Render("· "), toolStyle
			}
		}
		line := "  " + marker + label.Render(head)
		if b.folds && m.toolOutputOpen(b) {
			m.toolRows[row] = i
			line = "  " + accentStyle.Render("▾ ") + label.Render(head)
			if m.activityFocus != nil && *m.activityFocus == i {
				line = reversedStyle.Render(line)
			}
		}
		if clock := messageClock(b); clock != "" {
			line += dimStyle.Render(" · " + clock)
		}
		if m.busy && i+1 == m.streamBlock && b.kind == "assistant" {
			line += dimStyle.Render("  · responding")
		}

		rows = append(rows, ansi.Truncate(line, w, "…"))
		row++
		if b.body == "" {
			continue
		}
		if b.kind == "user" {
			for _, bl := range strings.Split(wrapANSI(b.body, max(1, min(84, w-5))), "\n") {
				rows = append(rows, "    "+bl)
				row++
			}
			continue
		}
		body := b.body
		if b.kind == "assistant" {
			// The marker is for Mr. Code; the owner reads the question.
			body = strings.Replace(body, "NEEDS_OWNER:", "", 1)
		}
		// A change shown as lines stays lines, never a list or a paragraph.
		diff := b.kind == "notice" && strings.Contains(body, "\n@@ ")
		if diff {
			body = colorizeDiff(body)
		}
		// A card with a QR block (the /remote-control guide card) is printed
		// literally: every line of the body verbatim, in order, with the
		// sentinel line left out. No markdown and no wrapping, so the QR
		// modules stay square and the accent colours stay on the address and
		// code.
		hasQR := false
		if b.kind == "notice" && !diff {
			if _, _, _, ok := splitQRBody(body); ok {
				hasQR = true
			}
		}
		bw := max(1, min(86, w-4))
		rendered := b.cacheRender
		if b.kind == "assistant" && m.busy && i+1 == m.streamBlock {
			rendered = m.blocks[i].grow(body, bw)
		} else if !b.cacheOK || b.cacheBody != body || b.cacheWidth != bw {
			if hasQR {
				var out []string
				for _, line := range strings.Split(body, "\n") {
					if line != qrSentinel {
						out = append(out, line)
					}
				}
				rendered = strings.Join(out, "\n")
			} else if diff {
				rendered = wrapANSI(body, w-4)
			} else {
				rendered = markKnown(renderMarkdown(body, bw))
			}
			m.blocks[i].cacheBody, m.blocks[i].cacheWidth, m.blocks[i].cacheRender, m.blocks[i].cacheOK = body, bw, rendered, true
		}
		if total := strings.Count(rendered, "\n") + 1; b.folds && !m.toolOutputOpen(b) && (b.toMain || total > foldedLines+1) {
			first := strings.TrimLeft(rendered, "\n")
			lines := strings.Split(first, "\n")
			shown := foldedLines
			if b.toMain {
				shown = 1
			}
			for _, bl := range lines[:min(shown, len(lines))] {
				rows = append(rows, "    "+bl)
				row++
			}
			m.toolRows[row] = i
			hint := "    " + accentStyle.Render("▸ ") + dimStyle.Render(fmt.Sprintf("all %d lines · click or Ctrl+O to open", total))
			if m.activityFocus != nil && *m.activityFocus == i {
				hint = reversedStyle.Render(hint)
			}
			rows = append(rows, ansi.Truncate(hint, w, "…"))
			row++
			continue
		}
		// An answer's body carries the same bar as the owner's message, so the
		// two read as one conversation rather than two different documents.
		var barred []string
		for _, bl := range strings.Split(rendered, "\n") {
			barred = append(barred, "    "+bl)
		}
		rows = append(rows, strings.Join(barred, "\n"))
		row += len(barred)
	}
	m.transcript = strings.Join(rows, "\n")
	if s := m.sel; s.chat && s.completed {
		// Rows above it folded or opened: the mark would sit on other words.
		if lines := m.chatLines(); s.anchor >= len(lines) || lines[s.anchor] != s.rows[s.anchor] {
			m.sel = selection{}
		}
	}
	m.viewport.Width = w
	m.viewport.Height = m.transcriptHeight()
	m.viewport.SetContent(m.transcript)
	if m.transcriptScrolled {
		m.viewport.SetYOffset(m.viewport.YOffset)
	} else {
		m.viewport.GotoBottom()
	}
}

// bubble says whether b keeps a few of its lines on screen: the model's
// thinking, a command, a change to a file.
func (m *model) bubble(b transcriptBlock) bool {
	switch b.toolName {
	case "thinking", "run_command", "edit_file", "write_file":
		return thinkingLines > 0 && m.activityMode != "compact"
	}
	return false
}

// briefRows are the few lines a finished step keeps on screen: the lines a
// change took away and put in, else the last ones a command wrote.
func briefRows(b transcriptBlock, w int) ([]string, bool) {
	body := strings.TrimSpace(b.body)
	if _, diff, ok := strings.Cut(body, "\n@@ "); ok {
		_, diff, _ = strings.Cut(diff, "\n") // the rest of its own line
		var rows []string
		most := 2 * thinkingLines // the old lines and the new ones
		for line := range strings.SplitSeq(diff, "\n") {
			if !strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "-") {
				continue
			}
			if len(rows) == most {
				return rows, true
			}
			style := diffAddStyle
			if line[0] == '-' {
				style = diffDelStyle
			}
			rows = append(rows, style.Render(ansi.Truncate(strings.ReplaceAll(line, "\t", "    "), w, "…")))
		}
		return rows, false
	}
	if b.toolName != "run_command" && b.toolState != "Failed" {
		return nil, false // "Wrote a.go" says what the name says
	}
	if first, rest, _ := strings.Cut(body, "\n"); strings.HasPrefix(first, "not sandboxed:") {
		body = rest
	}
	body = strings.TrimSpace(strings.TrimSuffix(body, "(exit 0)"))
	if body == "" {
		return nil, false
	}
	rows, more := lastRows(body, w, thinkingLines, false, false)
	for i, row := range rows {
		rows[i] = dimStyle.Render(row)
	}
	return rows, more
}

// liveRows is how many of the newest lines of what goes on now stay on
// screen, thinking or a command: as many as the window has good room for.
func (m *model) liveRows() int { return max(thinkingLines, runningLines, m.transcriptHeight()*2/5) }

// thinkingRows are the model's thinking as it reads on screen: while it
// thinks, the newest lines, as many as the window has good room for; after
// that its last ones; opened, all of it.
func (m *model) thinkingRows(b transcriptBlock, w int) []string {
	running, open := b.toolState == "Running", m.toolOutputOpen(b)
	title, arrow, most, took := "Thought", "▸ ", thinkingLines, b.elapsed()
	if running {
		title, took = "Thinking", time.Since(b.started).Truncate(time.Second).String()
		most = m.liveRows()
	}
	if running || open {
		arrow = "▾ "
	}
	lines, more := lastRows(strings.TrimSpace(b.body), max(1, w-8), most, running, open)
	line := "  " + accentStyle.Render("· "+arrow) + toolStyle.Render(title)
	if took != "" {
		line += "  " + dimStyle.Render(took)
	}
	if more && !running {
		line += dimStyle.Render("  · click or Ctrl+O to open it all")
	}
	rows := []string{ansi.Truncate(line, w, "…")}
	bar := accentStyle.Render("    │  ")
	for _, line := range lines {
		rows = append(rows, bar+dimStyle.Render(line))
	}
	return rows
}

// lastRows are the last rows of text, or all of them, and whether there are
// more above. Only the end of a long text is laid out. Few rows have no room
// for empty ones, unless spaced.
func lastRows(text string, width, most int, spaced, all bool) ([]string, bool) {
	more := false
	if room := len(text) - 2*most*width*utf8.UTFMax; !all && room > 0 {
		if at := strings.LastIndexByte(text[:room], '\n'); at >= 0 {
			text, more = text[at+1:], true
		}
	}
	rows := strings.Split(wrapANSI(text, width), "\n")
	if !all && !spaced {
		rows = slices.DeleteFunc(rows, func(row string) bool { return strings.TrimSpace(row) == "" })
	}
	if !all && len(rows) > most {
		rows, more = rows[len(rows)-most:], true
	}
	return rows, more
}

// barItem is one part of the footer; a higher rank leaves first when the
// screen is narrow. Rank 0 always stays.
type barItem struct {
	text string
	rank int
}

// fitBar joins the footer's two sides, dropping whole parts, highest rank
// first, until both fit the width.
func fitBar(left, right []barItem, width int) (string, string) {
	join := func(items []barItem, sep string) string {
		var parts []string
		for _, item := range items {
			parts = append(parts, item.text)
		}
		return strings.Join(parts, dimStyle.Render(sep))
	}
	for {
		l, r := join(left, " · "), join(right, " · ")
		if lipgloss.Width(l)+lipgloss.Width(r)+2 <= width {
			return l, r
		}
		side, at, top := &left, -1, 0
		for _, list := range []*[]barItem{&left, &right} {
			for i, item := range *list {
				if item.rank > top {
					side, at, top = list, i, item.rank
				}
			}
		}
		if at < 0 {
			return l, r
		}
		*side = append((*side)[:at:at], (*side)[at+1:]...)
	}
}

// showAngles keeps words in angle brackets, such as /import <file>, on the
// screen: outside code, the markdown library takes them for HTML and drops
// them.
func showAngles(body string) string {
	if !strings.Contains(body, "<") {
		return body
	}
	lines := strings.Split(body, "\n")
	fenced := false
	for i, line := range lines {
		if trimmed := strings.TrimLeft(line, " \t"); strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
			continue
		}
		if fenced || strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			continue
		}
		parts := strings.Split(line, "`")
		for j := 0; j < len(parts); j += 2 {
			var b strings.Builder
			for k := 0; k < len(parts[j]); k++ {
				c := parts[j][k]
				if c == '<' && k+1 < len(parts[j]) {
					if n := parts[j][k+1]; n == '/' || n == '!' || n == '?' || n >= 'a' && n <= 'z' || n >= 'A' && n <= 'Z' {
						b.WriteByte('\\')
					}
				}
				b.WriteByte(c)
			}
			parts[j] = b.String()
		}
		lines[i] = strings.Join(parts, "`")
	}
	return strings.Join(lines, "\n")
}

// messageClock is when a message of the owner or Mr. Code, or a notice, was
// written: the time today, the day and time before that. A tip has none.
func messageClock(b transcriptBlock) string {
	if b.at.IsZero() || b.kind != "user" && b.kind != "assistant" && b.kind != "notice" || b.kind == "notice" && b.title == "Tip" {
		return ""
	}
	return clockText(b.at)
}

// doneClock is when a finished step ended, said with how it ended:
// "done at 14:32", "failed at 14:32", "stopped at 14:32".
func doneClock(b transcriptBlock) string {
	if b.kind != "tool" || b.ended.IsZero() || b.toolState == "Running" {
		return ""
	}
	word := "done at "
	switch b.toolState {
	case "Failed":
		word = "failed at "
	case "Interrupted":
		word = "stopped at "
	case "declined":
		word = "declined at "
	}
	return word + clockText(b.ended)
}

// clockText is a moment as the chat shows it: the time today, the day and
// time before that.
func clockText(t time.Time) string {
	at, now := t.Local(), time.Now()
	if y, m, d := at.Date(); y == now.Year() && m == now.Month() && d == now.Day() {
		return at.Format("15:04")
	}
	if at.Year() == now.Year() {
		return at.Format("Jan 2 15:04")
	}
	return at.Format("Jan 2 2006 15:04")
}

// knownCommand finds a Mr. Code command written in an answer or a notice:
// /name after a space, a bracket, a quote or a colour code, and nothing else,
// so a path such as /Users/... is never one.
var knownCommand = func() *regexp.Regexp {
	var names []string
	for _, c := range slashCommands {
		names = append(names, regexp.QuoteMeta(c.Name))
	}
	sort.Slice(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	return regexp.MustCompile("(^|[\\s(\"'`]|\x1b\\[[0-9;]*m)(/(?:" + strings.Join(names, "|") + "))([^\\w/.-]|\\.(?:\\s|$)|$)")
}()

// amount is a sum of money: $12, $0.35, $1,240.50.
var amount = regexp.MustCompile(`\$[0-9][0-9,]*(?:\.[0-9]+)?`)

// markKnown colours what the owner should be able to spot in the words:
// commands in teal and money in green. The rest keeps its own look.
func markKnown(text string) string {
	// One by one, so the space that ends one command can start the next.
	var out strings.Builder
	for {
		at := knownCommand.FindStringSubmatchIndex(text)
		if at == nil {
			out.WriteString(text)
			break
		}
		out.WriteString(text[:at[4]] + toolStyle.Render(text[at[4]:at[5]]))
		text = text[at[5]:]
	}
	text = out.String()
	return amount.ReplaceAllStringFunc(text, func(found string) string { return successStyle.Render(found) })
}

// connectLabel names what the current connect step asks for.
func (m *model) connectLabel() string {
	labels := [3]string{"API base URL (paste a URL or use the suggested one)", "Model ID (Enter opens the list)", "API key (Enter uses an available key)"}
	if help, ok := cloudHelp[m.connectionKind]; ok {
		labels[0] = help.label
		if m.connectionKind == "azure" {
			labels[1] = "Deployment name"
		}
	}
	return labels[min(max(m.connectionStep, 1), 3)-1]
}

// turnFact is what the turn is doing now and since when, the one reading the
// terminal and the phone both show. silent: the model has not answered since
// then; Mr. Code keeps waiting, the owner sees it and decides.
func (m *model) turnFact() (label string, warn bool, since time.Time, silent bool) {
	label = m.turnPhase()
	verifying := label == "Verifying"
	warn = m.pending != nil || label == "Running tool" || label == "Reconnecting" || label == "Retrying"
	since = m.phaseStarted
	if since.IsZero() {
		since = m.turnStarted
	}
	if check := m.checkWaitedFor(); check != nil {
		since = check.started // a check has its own clock
	}
	member := m.waitsFor()
	if member != nil && member.role == ownName {
		member = nil
	}
	if member != nil && label == "Running tool" && member.steps.Load() == 0 {
		label, warn = "Thinking", false // what runs is Main's waiting for it
	}
	if label == "Running tool" {
		for i := len(m.blocks) - 1; i >= 0; i-- {
			if b := m.blocks[i]; b.toolState == "Running" && !b.started.IsZero() {
				since = b.started
				break
			}
		}
	}
	role, active := m.activeOrchestraRole()
	heard := since
	if member != nil {
		heard = time.Unix(0, member.heard.Load())
	} else if at := time.Unix(0, atomic.LoadInt64(&m.heardAt)); at.After(heard) {
		heard = at
	}
	if label == "Thinking" && !since.IsZero() && time.Since(heard) >= time.Minute {
		if active == "" {
			active = m.modelName
		}
		label, warn, since, silent = "No response from "+active, true, heard, true
	}
	if (m.coderModel != "" || m.orchestraRole != "" || member != nil) && m.pending == nil {
		if verifying {
			// Mr. Code runs the check, not the Coder.
			role = "Mr. Code"
		}
		label = role + " · " + label
	}
	return label, warn, since, silent
}
