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

func (m *model) View() string {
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
		if board, err := m.evaluateSpec(context.Background(), m.readSpec()); err == nil {
			m.board = board
		}
	}
	// ---- Header: brand + workspace left, live status right ----
	// On a narrow screen the name still leads, but the folder gives way first:
	// the owner needs to know what is running more than where it is.
	brand := accentBold.Render("C✓ Mr. Code")
	headLeft := brand + dimStyle.Render("  "+filepath.Base(m.root))
	if width < 56 {
		headLeft = accentBold.Render("C✓")
	}
	apiStatus := m.apiStatus
	if m.checking {
		apiStatus = "Checking"
	}
	var headRight []string
	lowerAPI := strings.ToLower(apiStatus)
	switch {
	case m.busy:
		elapsed := ""
		if !m.turnStarted.IsZero() {
			elapsed = " " + time.Since(m.turnStarted).Truncate(time.Second).String()
		}
		label := "Working"
		if strings.HasPrefix(m.status, "Waiting for model") || strings.HasPrefix(m.status, "Waiting for review") {
			label = "Thinking…"
		}
		headRight = append(headRight, warningStyle.Render("● "+label+elapsed))
	case strings.Contains(lowerAPI, "fail") || strings.Contains(lowerAPI, "setup") || strings.Contains(lowerAPI, "error"):
		headRight = append(headRight, errorStyle.Render("● "+apiStatus))
	case strings.Contains(lowerAPI, "connected"):
		headRight = append(headRight, successStyle.Render("● "+apiStatus))
	default:
		headRight = append(headRight, dimStyle.Render("● "+apiStatus))
	}
	if m.workerRunning {
		// The worker is the most important thing on the screen while it runs.
		// On a narrow screen its long form would be cut, so it shortens itself
		// rather than disappearing: a bare pulse and the count.
		line := "▶ " + m.workerSummary()
		if width < 60 {
			line = fmt.Sprintf("▶ %d/%d", m.board.Proven, m.board.Total)
		}
		headRight = append(headRight, warningStyle.Render(line))
	}
	if m.blueprintLocked {
		if m.workerRunning {
			// the count is already in the worker line
		} else if m.board.Total > 0 {
			// The header carries the job: how much is proven, and what is next.
			headRight = append(headRight, successStyle.Render(fmt.Sprintf("%d/%d proven", m.board.Proven, m.board.Total)))
		} else {
			headRight = append(headRight, accentStyle.Render("locked"))
		}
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

	// The spec card takes the screen when a draft is ready: the owner approves
	// what they can see, not a transcript they have to scroll.
	if m.specCard != nil && m.draftReady && !m.blueprintLocked && m.pending == nil {
		footer := dimStyle.Render("  /lock draft also approves · Esc keeps the draft")
		return clampLines(strings.Join(append(m.specCardView(*m.specCard, width), footer), "\n"), width)
	}
	// ---- Footer: update notice + keybinding hints ----
	hints := dimStyle.Render("/ commands") + dimStyle.Render("   F2 model   Ctrl+O tools   ? help")
	footer := hints
	if m.draftReady && !m.blueprintLocked {
		footer = accentBold.Render("Plan ready · /lock draft to approve") + dimStyle.Render("   │   ") + hints
	} else if m.updateInstalled {
		footer = successStyle.Render("Update installed · restart Mr. Code") + dimStyle.Render("   │   ") + hints
	} else if m.updateVersion != "" {
		footer = warningStyle.Render("Update "+m.updateVersion+" · type /update") + dimStyle.Render("   │   ") + hints
	}
	var tags []string
	mode, modeStyle := "ASK", dimStyle
	if m.autoMode {
		mode, modeStyle = "AUTO", warningStyle
	}
	tags = append(tags, dimStyle.Render("mode ")+modeStyle.Render(mode)+dimStyle.Render(" (/auto)"))
	if m.modelName != "" {
		tags = append(tags, accentStyle.Render(m.modelName))
	}
	if limit := m.contextLimits[m.modelName]; limit > 0 && m.lastPromptTokens > 0 {
		pct := int(float64(m.lastPromptTokens) / float64(limit) * 100)
		tags = append(tags, dimStyle.Render(fmt.Sprintf("ctx %d%%", pct)))
	}
	if cost, est := m.costInfo(); cost != "" {
		if est {
			cost += " est"
		}
		tags = append(tags, dimStyle.Render(cost))
	}
	if len(tags) > 0 {
		footer = strings.Join(tags, dimStyle.Render(" · ")) + dimStyle.Render("   │   ") + footer
	}
	footer = ansi.Truncate(footer, width, "…")
	panel := m.panel()
	room := max(0, m.height-m.headerRows()-1)
	if lines := strings.Split(panel, "\n"); len(lines) > room {
		panel = strings.Join(lines[:room], "\n")
	}
	if m.inline && !m.busy && len(m.blocks) > 0 {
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
	// The locked board sits above the composer, so the owner sees the job while
	// working: what is done, what is moving, what is next.
	if m.blueprintLocked && m.pending == nil && m.modelPickerStage == 0 && m.connectionStep == 0 {
		above = append(above, m.boardView(m.board, width)...)
	}
	if len(m.queued) > 0 {
		for _, q := range m.queued {
			above = append(above, mutedStyle.Render("▹ "+ansi.Truncate(q, inner-4, "…")))
		}
		if m.busy {
			above = append(above, mutedStyle.Render("Tab: steer now · Enter: send after turn"))
		}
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
			maxItems := min(max(1, (m.height-9)/2), len(m.fileMatches))
			for i := 0; i < min(len(m.fileMatches), maxItems); i++ {
				cursor := "  "
				if i == m.commandIndex {
					cursor = accentStyle.Render("› ")
				}
				items = append(items, ansi.Truncate(cursor+m.fileMatches[i], inner, "…"))
			}
		} else {
			maxItems := min(max(1, (m.height-9)/2), len(m.commandMatches))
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
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colAccent).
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

// macStyles themes glamour with the app palette. Body text stays on the
// terminal's default foreground so it is readable on light and dark
// backgrounds; the palette shows in headings, code, lists and links.
func macStyles() gansi.StyleConfig {
	s := styles.DarkStyleConfig
	accent, fn := string(colAccent), string(colAssistant)
	str, num, danger, dim := "#57A773", "#C8933E", "#E05561", "#7A828E"

	s.Document.Margin = mdUint(1)
	s.Document.Color = nil
	s.Text = gansi.StylePrimitive{}
	s.Heading.Color, s.Heading.Bold = mdStr(accent), mdBool(true)
	for _, h := range []*gansi.StyleBlock{&s.H1, &s.H2, &s.H3, &s.H4, &s.H5, &s.H6} {
		h.Color, h.Bold = mdStr(accent), mdBool(true)
		h.BackgroundColor, h.Suffix = nil, ""
		h.Prefix = "▍ "
	}
	s.Strong = gansi.StylePrimitive{Bold: mdBool(true)}
	s.Emph = gansi.StylePrimitive{Italic: mdBool(true)}
	s.Code.Color, s.Code.BackgroundColor = mdStr(str), nil
	s.Code.Prefix, s.Code.Suffix = "", ""
	s.CodeBlock.Color = nil
	s.CodeBlock.Margin, s.CodeBlock.Indent = mdUint(1), mdUint(1)
	s.Link.Color, s.Link.Underline = mdStr(accent), mdBool(true)
	s.LinkText.Color = mdStr(accent)
	s.Item.Color = mdStr(accent)
	s.Enumeration.Color = mdStr(accent)
	s.HorizontalRule.Color = mdStr(dim)
	s.BlockQuote.Color = mdStr(dim)
	s.CodeBlock.Chroma = &gansi.Chroma{
		Error:               gansi.StylePrimitive{Color: mdStr(danger)},
		Comment:             gansi.StylePrimitive{Color: mdStr(dim), Italic: mdBool(true)},
		CommentPreproc:      gansi.StylePrimitive{Color: mdStr(num)},
		Keyword:             gansi.StylePrimitive{Color: mdStr(accent)},
		KeywordReserved:     gansi.StylePrimitive{Color: mdStr(accent)},
		KeywordNamespace:    gansi.StylePrimitive{Color: mdStr(fn)},
		KeywordType:         gansi.StylePrimitive{Color: mdStr(fn)},
		Operator:            gansi.StylePrimitive{Color: mdStr(dim)},
		Punctuation:         gansi.StylePrimitive{Color: mdStr(dim)},
		NameBuiltin:         gansi.StylePrimitive{Color: mdStr(num)},
		NameTag:             gansi.StylePrimitive{Color: mdStr(danger)},
		NameAttribute:       gansi.StylePrimitive{Color: mdStr(num)},
		NameClass:           gansi.StylePrimitive{Bold: mdBool(true)},
		NameConstant:        gansi.StylePrimitive{Color: mdStr(num)},
		NameDecorator:       gansi.StylePrimitive{Color: mdStr(str)},
		NameException:       gansi.StylePrimitive{Color: mdStr(danger)},
		NameFunction:        gansi.StylePrimitive{Color: mdStr(fn)},
		Literal:             gansi.StylePrimitive{Color: mdStr(str)},
		LiteralNumber:       gansi.StylePrimitive{Color: mdStr(num)},
		LiteralDate:         gansi.StylePrimitive{Color: mdStr(num)},
		LiteralString:       gansi.StylePrimitive{Color: mdStr(str)},
		LiteralStringEscape: gansi.StylePrimitive{Color: mdStr(danger)},
		GenericDeleted:      gansi.StylePrimitive{Color: mdStr(danger)},
		GenericEmph:         gansi.StylePrimitive{Italic: mdBool(true)},
		GenericInserted:     gansi.StylePrimitive{Color: mdStr(str)},
		GenericStrong:       gansi.StylePrimitive{Bold: mdBool(true)},
		GenericSubheading:   gansi.StylePrimitive{Color: mdStr(accent)},
	}
	return s
}

func termRenderer(width int) *glamour.TermRenderer {
	mdMu.Lock()
	defer mdMu.Unlock()
	if mdRend == nil || mdWidth != width {
		r, err := glamour.NewTermRenderer(
			glamour.WithStyles(macStyles()),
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
	for i, b := range m.blocks {
		// A run of tool steps stays together with no gap between them; every
		// other kind is a new thought and gets space above it.
		if b.kind != "tool" && len(rows) > 0 {
			rows = append(rows, "")
			row++
		}
		if b.kind == "tool" {
			m.toolRows[row] = i
			row++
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
			if b.open {
				arrow = "▾"
			}
			if b.toolState == "Running" {
				arrow = "▾"
			}
			meta := ""
			switch {
			case b.toolState == "Running":
				meta = "Running · " + time.Since(b.started).Truncate(time.Second).String()
			default:
				meta = b.elapsed()
			}
			line := "    " + stateStyle.Render(symbol+" ") + dimStyle.Render(arrow+" ") + accentStyle.Render(b.title)
			if meta != "" {
				line += "  " + dimStyle.Render(meta)
			}
			if !b.open && b.body != "" {
				preview := strings.TrimSpace(b.body)
				if b.toolState == "Running" {
					preview = preview[strings.LastIndex(preview, "\n")+1:]
				} else {
					preview, _, _ = strings.Cut(preview, "\n")
				}
				if preview != "" {
					line += "   " + dimStyle.Render(ansi.Truncate(preview, 60, "…"))
				}
			}
			rows = append(rows, ansi.Truncate(line, w, "…"))
			row++
			if b.open && b.body != "" {
				body := b.body
				if strings.Contains(body, "\n@@ ") || strings.HasPrefix(strings.TrimSpace(body), "diff --git") {
					body = colorizeDiff(body)
				}
				lines := strings.Split(wrapANSI(body, w-8), "\n")
				// A step never spreads. A running command shows its newest lines;
				// a finished one shows a window with a count of what is folded
				// away, so a long build log cannot push the board off screen.
				limit := openLines
				switch b.toolState {
				case "Running":
					limit = runningLines
				case "Failed":
					// A failure is the one thing the owner must read in full: the
					// reason is usually one line inside a long log.
					limit = len(lines)
				}
				folded := 0
				if len(lines) > limit {
					folded = len(lines) - limit
					lines = lines[len(lines)-limit:]
				}
				style := borderStyle
				if b.toolState == "Failed" {
					style = errorStyle
				}
				if b.detail != "" {
					rows = append(rows, style.Render("    │  "+b.detail))
					row++
				}
				if folded > 0 {
					rows = append(rows, style.Render(fmt.Sprintf("    │  … %d earlier line(s) folded · Ctrl+O closes this step", folded)))
					row++
				}
				for _, bl := range lines {
					rows = append(rows, style.Render("    │  "+bl))
					row++
				}
			}
			continue
		}
		// Words: the owner's message, the answer, or a notice. The owner's own
		// words are never rendered as markdown back at them.
		marker, label, head := borderStyle.Render("│ "), assistantStyle, "Mr. Code"
		switch b.kind {
		case "user":
			marker, label, head = userStyle.Render("│ "), userStyle, "You"
		case "notice":
			marker, label, head = accentStyle.Render("· "), accentStyle, ansi.Strip(b.title)
		}
		line := "  " + marker + label.Render(head)
		if !b.at.IsZero() {
			line += dimStyle.Render("   " + b.at.Local().Format("15:04"))
		}
		rows = append(rows, ansi.Truncate(line, w, "…"))
		row++
		if b.body == "" {
			continue
		}
		if b.kind == "user" {
			for _, bl := range strings.Split(wrapANSI(b.body, w-4), "\n") {
				rows = append(rows, "     "+userStyle.Render(bl))
				row++
			}
			continue
		}
		body := b.body
		if b.title == "Project diff" {
			body = colorizeDiff(body)
		}
		bw := w - 4
		rendered := b.cacheRender
		if !b.cacheOK || b.cacheBody != body || b.cacheWidth != bw {
			rendered = renderMarkdown(body, bw)
			m.blocks[i].cacheBody, m.blocks[i].cacheWidth, m.blocks[i].cacheRender, m.blocks[i].cacheOK = body, bw, rendered, true
		}
		// An answer's body carries the same bar as the owner's message, so the
		// two read as one conversation rather than two different documents.
		var barred []string
		for _, bl := range strings.Split(rendered, "\n") {
			barred = append(barred, "  "+bl)
		}
		rows = append(rows, strings.Join(barred, "\n"))
		row += len(barred)
	}
	// The selection is applied last, to the finished rows, so a drag survives
	// every redraw and never disturbs the layout.
	if m.sel.active {
		for i := range rows {
			rows[i] = m.highlight(i, rows[i])
		}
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
