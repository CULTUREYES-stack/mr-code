package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/glamour"
	gansi "github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// runningLines is how many of a running command's newest lines stay on screen.
// Enough to see what it is doing; not enough to push the board away.
const runningLines = 6

// openLines is how much of a finished step is shown. A build log or a diff can
// be thousands of lines; it gets a window, not the whole screen.
const openLines = 14

func (m *model) View() (frame string) {
	if m.sel.active && (m.sel.anchor != m.sel.focus || m.sel.anchorCol != m.sel.focusCol) {
		return m.sel.highlight()
	}
	defer func() { m.screen = frame }()
	m.fitInput()
	if m.width == 0 {
		return "Starting Mr. Code…"
	}
	width := max(1, m.width)
	if width < 24 || m.height < 12 {
		return ansi.Truncate("Resize terminal to continue", width, "…")
	}
	// The board is refreshed from the one evaluator before anything is drawn, so
	// the header, the cards and /proof all read the same answer.
	if m.blueprintLocked && m.project != nil {
		budget := 750 * time.Millisecond
		if m.coderModel != "" {
			budget = 10 * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(context.Background(), budget)
		if board, err := m.evaluateSpec(ctx, m.readSpec()); err == nil && (board.Total == 0 || board.WorkspaceID != "" || board.SpecID != m.board.SpecID) {
			m.board = board
		}
		cancel()
	}
	// ---- Header: brand + workspace left, live status right ----
	// On a narrow screen the name still leads, but the folder gives way first:
	// the owner needs to know what is running more than where it is.
	brand := brandBlue.Render("C") + brandViolet.Render("✓") + " " + assistantStyle.Render("Mr. Code")
	autoTag := ""
	if m.autoMode {
		autoTag = warningStyle.Render(" · AUTO")
	}
	headLeft := brand + autoTag + dimStyle.Render("  "+filepath.Base(m.root))
	if width < 56 {
		headLeft = brand + autoTag
	}
	apiStatus := m.apiStatus
	if m.checking {
		apiStatus = "Checking"
	}
	var headRight []string
	lowerAPI := strings.ToLower(apiStatus)
	switch {
	case m.busy:
		label := m.turnPhase()
		style := accentBold
		if m.pending != nil || label == "Running tool" || label == "Reconnecting" || label == "Retrying" {
			style = warningStyle.Bold(true)
		}
		started := m.phaseStarted
		if started.IsZero() {
			started = m.turnStarted
		}
		if label == "Running tool" {
			for i := len(m.blocks) - 1; i >= 0; i-- {
				if b := m.blocks[i]; b.toolState == "Running" && !b.started.IsZero() {
					started = b.started
					break
				}
			}
		}
		timing := ""
		if !started.IsZero() {
			timing = " " + time.Since(started).Truncate(time.Second).String()
		}
		if width >= 62 && !m.turnStarted.IsZero() {
			timing += " · Turn " + time.Since(m.turnStarted).Truncate(time.Second).String()
		}
		mark := "●"
		if m.pending == nil && m.frame%2 == 0 {
			mark = "◉"
		}
		if (m.coderModel != "" || m.orchestraRole != "") && m.pending == nil {
			role, _ := m.activeOrchestraRole()
			label = role + " · " + label
		}
		headRight = append(headRight, style.Render(mark+" "+label)+dimStyle.Render(timing+" · Esc stops"))
	case m.turnStopped:
		headRight = append(headRight, warningStyle.Render("Stopped · see chat"))
	case strings.Contains(lowerAPI, "fail") || strings.Contains(lowerAPI, "setup") || strings.Contains(lowerAPI, "error"):
		headRight = append(headRight, errorStyle.Render("● "+apiStatus))
	case strings.Contains(lowerAPI, "connected"):
		headRight = append(headRight, dimStyle.Render(apiStatus))
	default:
		headRight = append(headRight, dimStyle.Render(apiStatus))
	}
	if m.workerRunning {
		// The worker is the most important thing on the screen while it runs.
		// On a narrow screen its long form would be cut, so it shortens itself
		// rather than disappearing: a bare pulse and the count.
		line := "▶ " + m.workerSummary()
		if width < 60 {
			line = fmt.Sprintf("▶ %d/%d", m.board.Proven, m.board.Total)
		}
		headRight = append(headRight, dimStyle.Render(line))
	}
	if m.blueprintLocked && !m.workerRunning && m.board.Total == 0 {
		headRight = append(headRight, dimStyle.Render("Plan locked"))
	}
	title := spread(headLeft, strings.Join(headRight, dimStyle.Render(" · ")), width)
	// The reading sits on its own line, so a wrong understanding is visible
	// before any file changes and can be corrected in one sentence.
	if m.reading != "" {
		title += "\n" + dimStyle.Render("  read: ") + ansi.Truncate(m.reading, max(10, width-10), "…")
	}
	if len(m.tabs) > 1 {
		title += "\n" + m.tabBar(width)
	}
	sep := borderStyle.Render(strings.Repeat("─", width))
	clipboardStatus := strings.HasPrefix(m.status, "Copied") || m.status == "Sent to terminal clipboard" || m.status == "Clipboard unavailable"

	// ---- Footer: status pill + keybinding hints ----
	var tags []string
	activeModel := m.modelName
	if m.coderModel != "" || m.orchestraRole != "" {
		_, activeModel = m.activeOrchestraRole()
	}
	if activeModel != "" {
		_, name, namespaced := strings.Cut(activeModel, "/")
		if !namespaced {
			name = activeModel
		}
		tags = append(tags, ansi.Truncate(name, min(28, max(8, width/3)), "…"))
	}
	if m.autoMode {
		tags = append(tags, warningStyle.Render("Auto"))
	}
	if limit := m.contextLimits[activeModel]; limit > 0 && m.lastPromptTokens > 0 {
		pct := int(float64(m.lastPromptTokens) / float64(limit) * 100)
		usage := fmt.Sprintf("%d%% ctx", pct)
		if pct == 0 {
			usage = "<1% ctx"
		}
		tags = append(tags, dimStyle.Render(usage))
	}
	if cost, est := m.costInfo(); cost != "" {
		if est {
			cost += " est"
		}
		tags = append(tags, dimStyle.Render(cost))
	}
	left := strings.Join(tags, dimStyle.Render(" · "))
	switch {
	case clipboardStatus:
		left = successStyle.Render(m.status)
	case m.transcriptScrolled:
		left = accentStyle.Render("Ctrl+L") + dimStyle.Render(" follow output")
	case m.updateInstalled:
		left = successStyle.Render("Restart to use the update")
	case m.updateInstalling:
		left = accentStyle.Render("Installing update…")
	case m.updateVersion != "":
		left = warningStyle.Render("Update " + m.updateVersion + " · type /update")
	}

	// Build keybinding hints as a compact row.
	var keys []string
	keys = append(keys, accentStyle.Render("/")+dimStyle.Render(" commands"))
	keys = append(keys, accentStyle.Render("F2")+dimStyle.Render(" model"))
	if width >= 65 {
		keys = append(keys, accentStyle.Render("Ctrl+O")+dimStyle.Render(" expand"))
		keys = append(keys, accentStyle.Render("/help"))
	}
	if m.busy {
		keys = append(keys, accentStyle.Render("Esc")+dimStyle.Render(" stop"))
	}
	hints := strings.Join(keys, dimStyle.Render("  ·  "))

	// The footer is its own styled band so it reads as a control strip,
	// not part of the transcript.
	footerBox := lipgloss.NewStyle().
		Foreground(colFaint).
		Render(spread(left, hints, width))
	footer := footerBox
	panel := m.panel()
	room := max(0, m.height-m.headerRows()-1)
	if lines := strings.Split(panel, "\n"); len(lines) > room {
		panel = strings.Join(lines[:room], "\n")
	}
	if m.inline && !m.busy && len(m.blocks) > 0 && m.activityFocus == nil {
		return clampLines(lipgloss.JoinVertical(lipgloss.Left, title, sep, panel, footer), width)
	}
	if m.modelPickerStage > 2 && m.pending == nil {
		var details string
		if m.extensionDetail != "" {
			count := max(0, room-lipgloss.Height(panel))
			lines := strings.Split(wrapANSI(ansi.Strip(m.extensionDetail), max(1, width-2)), "\n")
			start := min(m.extensionOffset, max(0, len(lines)-count))
			details = strings.Join(lines[start:min(len(lines), start+count)], "\n")
		}
		if details != "" {
			panel = lipgloss.JoinVertical(lipgloss.Left, panel, details)
		}
		return clampLines(lipgloss.JoinVertical(lipgloss.Left, title, sep, panel, footer), width)
	}
	if lipgloss.Height(panel) >= room {
		return clampLines(lipgloss.JoinVertical(lipgloss.Left, title, sep, panel, footer), width)
	}
	view := m.transcriptViewport(panel)
	return clampLines(lipgloss.JoinVertical(lipgloss.Left, title, sep, view.View(), panel, footer), width)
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
	view.Height = m.transcriptHeight()
	if !m.transcriptScrolled {
		view.GotoBottom()
	} else {
		view.SetYOffset(view.YOffset)
	}
	return view
}

func (m *model) transcriptHeight() int {
	return max(1, m.height-lipgloss.Height(m.panel())-m.headerRows()-1)
}

func (m *model) panel() string {
	width := max(1, m.width)
	inner := max(1, width-4)
	var above []string
	if m.coderModel != "" || m.orchestraRole != "" {
		above = append(above, dimStyle.Render(ansi.Truncate("  Folder "+ansi.Strip(m.root), width, "…")))
	}
	if m.modelRetry != "" {
		above = append(above, warningStyle.Render(ansi.Truncate("  "+m.modelRetry, width, "…")))
	}
	if m.planReviewOpen() {
		return strings.Join(m.specCardView(*m.specCard, width), "\n")
	}
	if m.planReviewReady() && m.pending == nil && m.modelPickerStage == 0 && m.connectionStep == 0 {
		above = append(above, accentBold.Render("  Plan ready")+dimStyle.Render(" · /plan review"))
	}
	if m.blueprintLocked && m.board.Total > 0 && m.pending == nil && m.modelPickerStage == 0 && m.connectionStep == 0 {
		proof := fmt.Sprintf("  tasks · %d/%d proven", m.board.Proven, m.board.Total)
		if m.board.Next != "" {
			proof += " · next " + m.board.Next
		} else if m.board.Pending {
			proof += " · check /proof"
		}
		above = append(above, dimStyle.Render(ansi.Truncate(proof, width, "…")))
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
	if m.modelPickerStage != 0 {
		return m.modelPickerView(inner)
	}
	var body string
	switch {
	case m.connectionStep > 0:
		labels := [3]string{"API base URL (paste a URL or use the suggested one)", "Model ID (optional before browsing)", "API key (Enter uses an available key)"}
		body = accentStyle.Render(labels[m.connectionStep-1]) + "\n" + m.connectionInput.View() + "\n" + dimStyle.Render("Enter continues · Esc cancels")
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
		items := []string{m.input.View(), dimStyle.Render("  " + label)}
		if len(m.fileMatches) > 0 {
			maxItems := min(max(1, (m.height-m.headerRows()-lipgloss.Height(m.input.View())-len(above)-6)/2), len(m.fileMatches))
			for i := 0; i < min(len(m.fileMatches), maxItems); i++ {
				cursor := "  "
				if i == m.commandIndex {
					cursor = accentStyle.Render("› ")
				}
				items = append(items, ansi.Truncate(cursor+m.fileMatches[i], inner, "…"))
			}
		} else {
			maxItems := min(max(1, (m.height-m.headerRows()-lipgloss.Height(m.input.View())-len(above)-6)/2), len(m.commandMatches))
			start := 0
			if m.commandIndex >= maxItems {
				start = m.commandIndex - maxItems + 1
			}
			for i := start; i < min(len(m.commandMatches), start+maxItems); i++ {
				c := m.commandMatches[i]
				cursor := "  "
				if i == m.commandIndex {
					cursor = accentStyle.Render("› ")
				}
				items = append(items, ansi.Truncate(cursor+"/"+c.Name+"  "+dimStyle.Render(c.Description), inner, "…"))
			}
		}
		body = strings.Join(items, "\n")
	default:
		body = m.input.View()
	}
	composerBorder := colFaint
	if m.input.Value() != "" {
		composerBorder = colAccent
	}
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(composerBorder).
		Padding(0, 1).
		Width(max(1, width-2)).
		Render(body)
	rows := above
	rows = append(rows, box)
	return strings.Join(rows, "\n")
}

// renderMarkdown renders body for the terminal, wrapping at width and trimming
// trailing spaces so no line is wider than the screen.
func renderMarkdown(body string, width int) string {
	r := termRenderer(width)
	if r == nil {
		return wrapANSI(body, width)
	}
	out, err := r.Render(body)
	if err != nil {
		return wrapANSI(body, width)
	}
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

// flushTranscript keeps memory flat in very long sessions. Normal sessions never
// flush, so scrollback is not lost in practice; beyond the limit the oldest
// blocks are archived to disk to bound memory.
func (m *model) flushTranscript() {
	const keep, drop = 3000, 1500
	if len(m.blocks) <= keep {
		return
	}
	dir := filepath.Join(m.stateDir, "transcript")
	os.MkdirAll(dir, 0700)
	name := fmt.Sprintf("block-%d.txt", m.blocks[0].at.UnixNano())
	var out strings.Builder
	for _, b := range m.blocks[:drop] {
		fmt.Fprintf(&out, "[%s] %s: %s\n", b.kind, ansi.Strip(b.title), ansi.Strip(b.body))
	}
	os.WriteFile(filepath.Join(dir, name), []byte(out.String()), 0600)
	m.blocks = m.blocks[drop:]
	m.refreshTranscript()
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
	s.Code = gansi.StyleBlock{StylePrimitive: gansi.StylePrimitive{Color: mdStr(string(colAccent)), Bold: mdBool(true)}}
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
	w := max(1, m.width-2)
	if m.width == 0 {
		w = 76
	}
	var rows []string
	m.toolRows = make(map[int]int)
	row := 0
	if len(m.blocks) == 0 {
		rows = append(rows, wrapANSI(m.welcome(), w))
	}
	for i, groupEnd := 0, 0; i < len(m.blocks); i++ {
		b := m.blocks[i]
		if i >= groupEnd {
			groupEnd = m.activityEnd(i)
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
				symbol, stateStyle = "▸", warningStyle
			}
			arrow := "▸"
			open := m.toolOutputOpen(b)
			if open {
				arrow = "▾"
			}
			meta := ""
			switch {
			case b.toolState == "Running":
				meta = "Running · " + time.Since(b.started).Truncate(time.Second).String()
			default:
				meta = b.elapsed()
			}
			line := "  " + stateStyle.Render(symbol+" ") + accentStyle.Render(arrow+" ") + b.title
			if meta != "" {
				line += "  " + stateStyle.Render(meta)
			}
			if !open && b.body != "" && (m.activityMode != "compact" || b.toolState == "Running") {
				preview := strings.TrimSpace(b.body)
				if b.toolState == "Running" {
					preview = preview[strings.LastIndex(preview, "\n")+1:]
				} else {
					preview, _, _ = strings.Cut(preview, "\n")
				}
				if preview != "" {
					line += "   " + dimStyle.Render(ansi.Truncate(preview, 60, "…"))
				}
				// Show a fold hint when there is more output than the preview line,
				// so the owner knows Ctrl+O or a click will open it.
				totalLines := strings.Count(b.body, "\n") + 1
				if totalLines > 1 {
					line += "  " + dimStyle.Render("▾ " + ansi.Truncate("more output", 40, "…"))
				}
			}
			if m.activityFocus != nil && *m.activityFocus == i {
				line = reversedStyle.Render(line)
			}
			rows = append(rows, ansi.Truncate(line, w, "…"))
			row++
			if open && (b.body != "" || b.detail != "" || b.actor != "") {
				body := b.body
				if strings.Contains(body, "\n@@ ") || strings.HasPrefix(strings.TrimSpace(body), "diff --git") {
					body = colorizeDiff(body)
				}
				lines := strings.Split(wrapANSI(body, w-8), "\n")
				// Keep live output compact. Open a finished result to read
				// all the output retained by the tool.
				folded := 0
				if b.toolState == "Running" && len(lines) > runningLines {
					folded = len(lines) - runningLines
					lines = lines[folded:]
				}
				gutter := borderStyle.Render("    │  ")
				if b.detail != "" || b.actor != "" {
					for _, detail := range strings.Split(wrapANSI(strings.TrimSpace(b.actor+"\n"+b.detail), max(1, w-8)), "\n") {
						rows = append(rows, gutter+detail)
						row++
					}
				}
				if folded > 0 {
					rows = append(rows, gutter+dimStyle.Render(fmt.Sprintf("… %d earlier lines", folded)))
					row++
				}
				for _, bl := range lines {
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
		case "notice":
			marker, label, head = accentStyle.Render("· "), accentStyle, ansi.Strip(b.title)
		}
		line := "  " + marker + label.Render(head)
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
		if b.title == "Project diff" {
			body = colorizeDiff(body)
		}
		bw := max(1, min(86, w-4))
		rendered := b.cacheRender
		if !b.cacheOK || b.cacheBody != body || b.cacheWidth != bw {
			if b.title == "Project diff" {
				rendered = wrapANSI(body, w-4)
			} else {
				rendered = renderMarkdown(body, bw)
			}
			m.blocks[i].cacheBody, m.blocks[i].cacheWidth, m.blocks[i].cacheRender, m.blocks[i].cacheOK = body, bw, rendered, true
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
	m.viewport.Width = w
	m.viewport.Height = m.transcriptHeight()
	m.viewport.SetContent(m.transcript)
	if m.transcriptScrolled {
		m.viewport.SetYOffset(m.viewport.YOffset)
	} else {
		m.viewport.GotoBottom()
	}
}
