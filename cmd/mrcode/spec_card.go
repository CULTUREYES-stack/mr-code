package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/charmbracelet/lipgloss"
)

// specCard is what the owner approves: the objective, the decisions, what is out
// of scope, and every task next to the command that proves it. One card, one
// decision.
type specCard struct {
	Objective  string
	Decisions  []string
	OutOfScope []string
	Tasks      []spec.Task
}

// buildSpecCard reads the draft the planner wrote and turns it into the card.
func (m *model) buildSpecCard() (specCard, error) {
	data, err := os.ReadFile(filepath.Join(m.stateDir, "blueprint-draft.md"))
	if err != nil {
		return specCard{}, fmt.Errorf("use /plan first: %w", err)
	}
	text := string(data)
	parsed := spec.Parse(text)
	card := specCard{Tasks: parsed.Tasks}
	card.Objective, card.Decisions, card.OutOfScope = readSpecSections(text)
	return card, nil
}

// readSpecSections pulls the parts that are not tasks out of the draft, so the
// card shows them rather than making the owner scroll a transcript.
func readSpecSections(text string) (objective string, decisions, outOfScope []string) {
	var section string
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		lower := strings.ToLower(strings.TrimRight(line, ":"))
		// A heading may carry its value on the same line: "Objective: ...".
		if at := strings.Index(line, ":"); at > 0 {
			head := strings.ToLower(strings.TrimSpace(line[:at]))
			value := strings.TrimSpace(line[at+1:])
			if value != "" {
				switch head {
				case "objective":
					if objective == "" {
						objective = value
					} else {
						objective += " " + value
					}
					section = "objective"
					continue
				case "decision", "decisions":
					decisions = append(decisions, value)
					section = "decisions"
					continue
				}
			}
		}
		switch {
		case strings.HasPrefix(lower, "objective"):
			section = "objective"
			continue
		case strings.HasPrefix(lower, "decision"):
			section = "decisions"
			continue
		case strings.Contains(lower, "out of scope"), strings.Contains(lower, "not in scope"):
			section = "out"
			continue
		case strings.HasPrefix(lower, "task"):
			section = "tasks"
			continue
		}
		if strings.HasPrefix(line, "- [ ]") || strings.HasPrefix(lower, "needs") ||
			strings.HasPrefix(lower, "touches") || strings.HasPrefix(lower, "scope:") ||
			strings.HasPrefix(lower, "check:") || strings.HasPrefix(line, "#") {
			continue
		}
		item := strings.TrimPrefix(strings.TrimPrefix(line, "- "), "* ")
		item = strings.TrimPrefix(item, "• ")
		switch section {
		case "objective":
			if objective == "" {
				objective = item
			} else {
				objective += " " + item
			}
		case "decisions":
			decisions = append(decisions, item)
		case "out":
			outOfScope = append(outOfScope, item)
		}
	}
	return objective, decisions, outOfScope
}

// specCardView draws the card, so the owner sees exactly what they approve.
func (m *model) specCardView(card specCard, width int) []string {
	inner := max(20, width-6)
	var lines []string
	head := " " + accentBold.Render("Spec ready") + dimStyle.Render(fmt.Sprintf("  %d tasks · %d with a command", len(card.Tasks), countChecks(card.Tasks)))
	lines = append(lines, head, "")

	if card.Objective != "" {
		lines = append(lines, dimStyle.Render("  Objective"))
		for _, line := range wrapText(card.Objective, inner) {
			lines = append(lines, "  "+line)
		}
		lines = append(lines, "")
	}
	if len(card.Decisions) > 0 {
		lines = append(lines, dimStyle.Render("  Decisions"))
		for _, d := range card.Decisions {
			for i, line := range wrapText(d, inner-2) {
				if i == 0 {
					lines = append(lines, "  "+accentStyle.Render("· ")+line)
				} else {
					lines = append(lines, "    "+line)
				}
			}
		}
		lines = append(lines, "")
	}
	if len(card.OutOfScope) > 0 {
		lines = append(lines, dimStyle.Render("  Out of scope"))
		for _, o := range card.OutOfScope {
			lines = append(lines, "  "+dimStyle.Render("– "+o))
		}
		lines = append(lines, "")
	}
	lines = append(lines, dimStyle.Render("  Tasks"))
	shown := 0
	for _, t := range card.Tasks {
		if shown >= 12 {
			lines = append(lines, dimStyle.Render(fmt.Sprintf("  … and %d more", len(card.Tasks)-shown)))
			break
		}
		shown++
		mark := successStyle.Render("✓")
		if t.Unproved {
			mark = warningStyle.Render("?")
		}
		lines = append(lines, "  "+mark+" "+accentStyle.Render(t.ID)+" "+t.Name)
		if t.Check != "" {
			lines = append(lines, dimStyle.Render("      $ "+t.Check))
		} else {
			lines = append(lines, dimStyle.Render("      no command: you judge this one"))
		}
	}
	lines = append(lines, "")
	lines = append(lines, "  "+accentStyle.Render("[Y]")+" approve and save    "+
		accentStyle.Render("[N]")+" no    "+dimStyle.Render("approving saves it; starting is separate"))
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colAccent).
		Width(max(24, width-2)).
		Render(strings.Join(lines, "\n"))
	return []string{box}
}

// approveSpec saves the reviewed draft as the locked blueprint. It does not
// start the work: approving is what will be done, starting is when.
func (m *model) approveSpec() error {
	draft, err := os.ReadFile(filepath.Join(m.stateDir, "blueprint-draft.md"))
	if err != nil {
		return err
	}
	if err := writeState(filepath.Join(m.stateDir, "blueprint.md"), draft, false); err != nil {
		return err
	}
	m.blueprintLocked = true
	m.draftReady = false
	m.reviewing = false
	return nil
}

func countChecks(tasks []spec.Task) int {
	n := 0
	for _, t := range tasks {
		if t.Check != "" {
			n++
		}
	}
	return n
}

// wrapText breaks a sentence into lines that fit, without a word processor.
func wrapText(text string, width int) []string {
	if width < 8 {
		return []string{text}
	}
	var out []string
	line := ""
	for _, word := range strings.Fields(text) {
		if line == "" {
			line = word
			continue
		}
		if len(line)+1+len(word) > width {
			out = append(out, line)
			line = word
			continue
		}
		line += " " + word
	}
	if line != "" {
		out = append(out, line)
	}
	return out
}
