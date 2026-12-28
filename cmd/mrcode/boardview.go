package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// boardView draws the locked task board: done struck through, active open with
// its scope note and how long it has run, next dimmed with what it waits for.
// Nothing here decides anything; every value comes from the one evaluator.
func (m *model) boardView(b taskBoard, width int) []string {
	if b.Total == 0 {
		return nil
	}
	inner := max(10, width-4)
	var body []string
	for _, row := range b.Rows {
		body = append(body, m.cardRow(row, inner)...)
	}
	// Title shows proven count with a clear status.
	var status string
	switch {
	case b.Proven > 0 && !b.Pending:
		status = successStyle.Render(b.Count())
	case b.Built > 0:
		status = accentStyle.Render(b.Count())
	default:
		status = dimStyle.Render(b.Count())
	}
	title := "  " + accentBold.Render("tasks") + dimStyle.Render("  "+status)
	if b.Next != "" && b.Pending {
		title += dimStyle.Render("  · next: " + b.Next)
	}
	hint := dimStyle.Render("  /proof shows the commands")
	// One plain paragraph says where the job stands, above its tasks.
	var stands []string
	if words, err := os.ReadFile(m.progressPath(b.SpecID)); err == nil && b.SpecID != "" {
		for _, line := range wrapText(string(words), inner) {
			stands = append(stands, "  "+line)
		}
		stands = append(stands, "")
	}
	return append(append(append(stands, title, ""), body...), "", hint)
}

// cardRow is one task card. Each state owns its symbol and colour, so the owner
// reads the job at a glance without typing anything.
func (m *model) cardRow(row taskRow, width int) []string {
	symbol, style := m.rowMark(row)
	name := row.Name
	if row.State == "proven" {
		// Done is struck through, so the eye skips it.
		name = strike(name)
	}
	line := " " + style.Render(symbol) + " " + dimStyle.Render("["+row.ID+"]") + " " + style.Render(name)
	lines := []string{ansi.Truncate(line, width, "…")}
	return m.cardDetails(row, width, lines)
}

// rowMark is each state's symbol and colour, shared by the card and the list:
// green is done, amber comes back to someone, red was left open.
func (m *model) rowMark(row taskRow) (string, lipgloss.Style) {
	var symbol string
	var style lipgloss.Style
	switch row.State {
	case "proven":
		symbol, style = "✓", successStyle
	case "built":
		symbol, style = "✓", successStyle
	case "aside":
		symbol, style = "!", errorStyle
	case "reopened":
		symbol, style = "!", warningStyle
	case "open":
		// The active task moves, so the owner sees the work is alive without
		// reading a word.
		symbol, style = m.pulse(), accentStyle
	case "waiting":
		symbol, style = "○", dimStyle
	case "judged":
		symbol, style = "?", warningStyle
	default:
		symbol, style = "·", dimStyle
	}
	if row.State == "reopened" {
		symbol = m.pulse()
	}
	return symbol, style
}

// taskLines is the plan's task list above the composer, the way coding agents
// show their to-do list: one line a task, ticked when it is built, the one in
// hand moving. Built tasks at the top fold into one line when space is short.
func (m *model) taskLines(b taskBoard, width, limit int) []string {
	if b.Total == 0 {
		return nil
	}
	head := "  " + accentBold.Render("tasks") + dimStyle.Render(" · "+b.Count())
	if b.FinalDue {
		head += dimStyle.Render(" · final check next")
	}
	rows := b.Rows
	var lines []string
	folded := 0
	for len(rows) > limit && folded < len(rows) && (rows[folded].State == "built" || rows[folded].State == "proven") {
		folded++
	}
	if folded > 0 {
		lines = append(lines, dimStyle.Render(fmt.Sprintf("   ✓ %d built", folded)))
	}
	for i, row := range rows[folded:] {
		if len(lines) >= limit {
			lines = append(lines, dimStyle.Render(fmt.Sprintf("   … %d more · /todo shows all", len(rows)-folded-i)))
			break
		}
		symbol, style := m.rowMark(row)
		name := row.Name
		if row.State == "built" || row.State == "proven" {
			name = strike(name)
		}
		words := style
		if row.State == "built" || row.State == "proven" {
			words = dimStyle
		}
		line := "   " + style.Render(symbol) + " " + words.Render(row.ID+". "+name)
		switch row.State {
		case "aside":
			line += dimStyle.Render(" · " + openAfter(row))
		case "reopened":
			line += dimStyle.Render(" · fixing")
		case "judged":
			line += dimStyle.Render(" · you judge")
		}
		if (row.State == "open" || row.State == "reopened") && row.Tries > 0 {
			line += warningStyle.Render(" · " + failedTimes(row.Tries))
		}
		if served := m.builderNow(); served != "" && m.busy && row.ID == b.NextID {
			line += dimStyle.Render(" · " + served)
		}
		lines = append(lines, ansi.Truncate(line, width, "…"))
	}
	return append([]string{head}, lines...)
}

// cardDetails adds the lines under a task card that its state calls for.
func (m *model) cardDetails(row taskRow, width int, lines []string) []string {
	switch row.State {
	case "open", "reopened":
		if row.State == "reopened" {
			lines = append(lines, warningStyle.Render("    ⚠ passed before and broke; fixing it"))
		}
		if row.Note != "" {
			lines = append(lines, dimStyle.Render("    ▸ "+wrapOne(row.Note, width-6)))
		}
		if row.Tries > 0 {
			lines = append(lines, warningStyle.Render("    "+failedTimes(row.Tries))+dimStyle.Render(whyFailed(row, width)))
		}
		if m.busy && m.pending == nil {
			lines = append(lines, dimStyle.Render("    status: running"))
		}
		if served := m.builderNow(); served != "" {
			lines = append(lines, dimStyle.Render("    "+wrapOne(served, width-6)))
		}
	case "aside":
		lines = append(lines, errorStyle.Render("    ! "+openAfter(row))+dimStyle.Render(whyFailed(row, width)))
	case "judged":
		lines = append(lines, dimStyle.Render("    ? no command: you judge this one"))
	}
	// Only the task in hand shows its command. A built task already proved it,
	// and repeating twelve commands makes the board taller than the work.
	if row.Check != "" && (row.State == "open" || row.State == "reopened") {
		lines = append(lines, dimStyle.Render("    $ "+wrapOne(row.Check, width-8)))
	}
	return lines
}

// pulse returns the marker for a task being worked on. It moves through a small
// cycle so the card shows life at a glance.
var pulseFrames = []string{"▸", "▹", "▸", "▹"}

func (m *model) pulse() string {
	return pulseFrames[m.frame%len(pulseFrames)]
}

// strike draws text with a line through it, for a task that is done.
func strike(text string) string {
	var out strings.Builder
	for _, r := range text {
		out.WriteRune(r)
		out.WriteRune('\u0336')
	}
	return out.String()
}

// wrapOne shortens a single line to width, so a card never wraps unpredictably.
func wrapOne(text string, width int) string {
	if width < 4 || lipgloss.Width(text) <= width {
		return text
	}
	return ansi.Truncate(text, width, "…")
}

// whyFailed is what the last failed check said, on one line of its own.
func whyFailed(row taskRow, width int) string {
	if row.Why == "" {
		return ""
	}
	return "\n    " + ansi.Truncate(ansi.Strip(row.Why), max(width-6, 20), "…")
}
