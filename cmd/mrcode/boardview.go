package main

import (
	"fmt"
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
	case b.Proven == b.Total:
		status = successStyle.Render("all verified")
	case b.Proven > 0:
		status = warningStyle.Render(fmt.Sprintf("%d/%d verified", b.Proven, b.Total))
	default:
		status = dimStyle.Render(fmt.Sprintf("0/%d verified", b.Total))
	}
	title := "  " + accentBold.Render("tasks") + dimStyle.Render("  " + status)
	if b.Next != "" && b.Pending {
		title += dimStyle.Render("  · next: " + b.Next)
	}
	hint := dimStyle.Render("  Esc stops · Ctrl+O opens a step · /proof shows the commands")
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colFaint).
		Width(max(12, width-2)).
		Render(strings.Join(body, "\n"))
	return append([]string{title, box, hint}, "")
}

// cardRow is one task card. Each state owns its symbol and colour, so the owner
// reads the job at a glance without typing anything.
func (m *model) cardRow(row taskRow, width int) []string {
	var symbol string
	var style lipgloss.Style
	switch row.State {
	case "proven":
		symbol, style = "✓", successStyle
	case "failed":
		symbol, style = "✗", errorStyle
	case "stale", "blocked":
		symbol, style = "!", warningStyle
	case "pending":
		// The active task moves, so the owner sees the work is alive without
		// reading a word.
		symbol, style = m.pulse(), accentStyle
	case "waiting":
		symbol, style = "○", dimStyle
	case "unproved":
		symbol, style = "?", warningStyle
	default:
		symbol, style = "·", dimStyle
	}
	name := row.Name
	if row.State == "proven" {
		// Done is struck through, so the eye skips it.
		name = strike(name)
	}
	line := " " + style.Render(symbol) + " " + dimStyle.Render("["+row.ID+"]") + " " + style.Render(name)
	lines := []string{ansi.Truncate(line, width, "…")}

	switch row.State {
	case "pending":
		if row.Note != "" {
			lines = append(lines, dimStyle.Render("    ▸ "+wrapOne(row.Note, width-6)))
		}
		if m.busy {
			lines = append(lines, dimStyle.Render("    status: running"))
		}
	case "waiting":
	case "stale", "blocked":
		lines = append(lines, warningStyle.Render("    ⚠ stale: the code changed after this passed"))
	case "unproved":
		lines = append(lines, dimStyle.Render("    ⚪ no command: the owner judges this one"))
	}
	// Only the task in hand shows its command. A proven task already proved it,
	// and repeating twelve commands makes the board taller than the work.
	if row.Check != "" && (row.State == "pending" || row.State == "failed") {
		lines = append(lines, dimStyle.Render("    $ "+wrapOne(row.Check, width-8)))
	}
	return lines
}

// pulse returns the marker for a task being worked on. It moves through a small
// cycle so the card shows life at a glance.
var pulseFrames = []string{"▸", "▹", "▸", "▹"}

func (m *model) pulse() string {
	if len(pulseFrames) == 0 {
		return "▸"
	}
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
