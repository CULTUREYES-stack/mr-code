package main

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// While work runs, what a command shows opens in its own card above the
// input instead of the conversation, so the work is never interrupted and
// its conversation stays its own. Esc closes the card; PgUp/PgDn scroll it.
type infoCard struct {
	title, body string
	offset      int
	// tabbed is the Status · Usage · State card; tab is the one shown.
	tabbed bool
	tab    int
	// rows are the tab's rows as the body was drawn from them, for the phone.
	rows [][2]string
}

// infoTabs are /status, /usage and /state, one card with a tab each.
var infoTabs = []string{"Status", "Usage", "State"}

// openInfo opens the Status · Usage · State card on one tab, beside the
// conversation and never in it.
func (m *model) openInfo(tab int) {
	tab = (tab + len(infoTabs)) % len(infoTabs)
	rows := m.statusRows()
	switch tab {
	case 1:
		rows = m.usageRows()
	case 2:
		rows = m.stateRows()
	}
	m.infoCard = &infoCard{title: infoTabs[tab], body: infoRows(rows), tabbed: true, tab: tab, rows: rows}
}

// infoRows lines up a card's rows: a quiet label, then its value; a row
// with no value is left out.
func infoRows(rows [][2]string) string {
	var lines []string
	for _, row := range rows {
		if strings.TrimSpace(row[1]) == "" {
			continue
		}
		value := strings.ReplaceAll(row[1], "\n", "\n"+strings.Repeat(" ", 15))
		lines = append(lines, dimStyle.Render(fmt.Sprintf("%-14s", row[0]))+" "+value)
	}
	if len(lines) == 0 {
		return dimStyle.Render("Nothing yet.")
	}
	return strings.Join(lines, "\n")
}

// meter is a small thermometer for a share of a limit, from 0 to 1: green
// while there is room, amber past 70%, red past 90%.
func meter(share float64) string { return bar(share, level(share)) }

// level colours a share of a limit: green with room, amber past 70%, red past 90%.
func level(share float64) lipgloss.Style {
	switch {
	case share >= 0.9:
		return errorStyle
	case share >= 0.7:
		return warningStyle
	}
	return successStyle
}

// bar draws a share from 0 to 1 in one colour.
func bar(share float64, style lipgloss.Style) string {
	const width = 16
	share = min(1, max(0, share))
	full := int(share*width + 0.5)
	return style.Render(strings.Repeat("█", full)) + borderStyle.Render(strings.Repeat("░", width-full)) + " " + style.Render(fmt.Sprintf("%3.0f%%", share*100))
}

// thousands writes a count with separators: 412,345.
func thousands(n int) string {
	text := fmt.Sprint(n)
	for i := len(text) - 3; i > 0 && text[i-1] != '-'; i -= 3 {
		text = text[:i] + "," + text[i:]
	}
	return text
}

// stateText is the State tab: the project's git and plan, coloured by how
// they stand.
// stateRows are the rows of that card: the terminal and the phone draw them.
func (m *model) stateRows() [][2]string {
	s := m.readState()
	rows := [][2]string{{"Folder", m.shortPaths(s.Folder)}}
	if s.Branch == "" {
		rows = append(rows, [2]string{"Git", dimStyle.Render("not a git repository")})
	} else {
		rows = append(rows, [2]string{"Branch", toolStyle.Render(s.Branch)}, [2]string{"Commit", warningStyle.Render(s.Commit) + "  " + s.Subject})
		if !s.When.IsZero() {
			rows = append(rows, [2]string{"When", s.When.Local().Format("2 January 2006, 15:04")})
		}
		pushed := warningStyle.Render(s.Pushed)
		if s.Pushed == "" {
			pushed = warningStyle.Render("unknown: no upstream")
		} else if s.Pushed == "pushed" {
			pushed = successStyle.Render("✓ pushed")
		}
		changes := successStyle.Render("✓ none")
		if s.Dirty > 0 || s.Untracked > 0 {
			changes = warningStyle.Render(fmt.Sprintf("%d modified, %d untracked", s.Dirty, s.Untracked))
		}
		rows = append(rows, [2]string{"Pushed", pushed}, [2]string{"Changes", changes})
	}
	if s.Blueprint == "" {
		rows = append(rows, [2]string{"Plan", dimStyle.Render("not locked")})
	} else {
		var done, total int
		tasks := s.Proven
		if _, err := fmt.Sscanf(s.Proven, "%d/%d", &done, &total); err == nil && total > 0 {
			tasks = meter(float64(done)/float64(total)) + "  " + s.Proven
		}
		rows = append(rows, [2]string{"Plan", toolStyle.Render(s.Blueprint[:12])}, [2]string{"Tasks", tasks}, [2]string{"Next", s.Next})
	}
	return rows
}

// runCommand runs a typed or picked command. During work its notes go to
// the card; when Mr. Code is idle they go into the conversation as before.
func (m *model) runCommand(text string) (*model, tea.Cmd) {
	if !strings.HasPrefix(text, "/") {
		return nil, nil
	}
	m.cardMode = m.busy || m.working
	defer func() {
		if m.cardMode {
			// A setting the command changed shows at once.
			m.refreshTranscript()
		}
		m.cardMode = false
	}()
	return m.runCommandNow(text)
}

// showCard puts a note in the card; a second note in the same command is
// added under the first.
func (m *model) showCard(title, body string) {
	if m.infoCard != nil && m.cardMode && !m.infoCard.tabbed && m.infoCard.title != title {
		m.infoCard.body += "\n\n" + accentBold.Render(title) + "\n" + body
		return
	}
	m.infoCard = &infoCard{title: title, body: body}
}

// waitsForWork says, in the card, why a command that changes what the work
// is using does not run while it runs, and what to do.
func (m *model) waitsForWork(command string) {
	if m.switching && !m.busy && !m.working {
		m.status = "Connecting · try /" + command + " again in a moment"
		return
	}
	m.addBlock("notice", "/"+command+" waits for the work", "/"+command+" changes what the running work is using, so it does not run in the middle of it. Esc stops the work; then /"+command+" runs at once. Everything that only shows something works while the work runs.")
}

// cardBodyLines lays out a card body at width: every line wraps except a QR
// block, whose lines stay whole (wrapping them would break the modules) and
// whose sentinel line is left out.
func cardBodyLines(body string, width int) []string {
	inner := max(1, width-6)
	before, block, after, ok := splitQRBody(body)
	if !ok {
		return strings.Split(wrapANSI(body, inner), "\n")
	}
	var lines []string
	if head := strings.Join(before, "\n"); strings.TrimSpace(ansi.Strip(head)) != "" {
		lines = append(lines, strings.Split(wrapANSI(head, inner), "\n")...)
	}
	lines = append(lines, block...)
	if tail := strings.Join(after, "\n"); strings.TrimSpace(ansi.Strip(tail)) != "" {
		lines = append(lines, strings.Split(wrapANSI(tail, inner), "\n")...)
	}
	return lines
}

func (m *model) cardView(width int) []string {
	c := m.infoCard
	lines := cardBodyLines(c.body, width)
	room := max(3, m.height/2-4)
	c.offset = min(c.offset, max(0, len(lines)-room))
	end := min(len(lines), c.offset+room)
	foot := "Esc closes"
	if len(lines) > room {
		foot = fmt.Sprintf("lines %d–%d of %d · PgUp/PgDn · Esc closes", c.offset+1, end, len(lines))
	}
	head := accentBold.Render(c.title)
	if c.tabbed {
		var tabs []string
		for i, name := range infoTabs {
			if i == c.tab {
				tabs = append(tabs, accentBold.Render(name))
			} else {
				tabs = append(tabs, dimStyle.Render(name))
			}
		}
		head = strings.Join(tabs, dimStyle.Render("  ·  ")) + "\n"
		foot = "\n←/→ switch · " + foot
	}
	body := append([]string{head}, lines[c.offset:end]...)
	body = append(body, dimStyle.Render(foot))
	return strings.Split(screenBox(strings.Join(body, "\n"), width, colAccent), "\n")
}
