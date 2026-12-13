package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/charmbracelet/lipgloss"
)

// specCard is what the owner approves: the objective, the decisions, what is out
// of scope, and every task next to the command that proves it. One card, one
// decision.
type specCard struct {
	blueprint  []byte
	Objective  string
	Decisions  []string
	OutOfScope []string
	Tasks      []spec.Task
}

// buildSpecCard reads the draft the planner wrote and turns it into the card.
func (m *model) buildSpecCard() (specCard, error) {
	if m.sessionPath == "" {
		return specCard{}, fmt.Errorf("no draft in this conversation")
	}
	data, err := os.ReadFile(m.sessionPath + ".draft.md")
	if err != nil {
		return specCard{}, fmt.Errorf("use /plan first: %w", err)
	}
	text := string(data)
	parsed := spec.Parse(text)
	card := specCard{blueprint: data, Tasks: parsed.Tasks}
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
		heading := strings.Trim(line, "#* ")
		if number, remainder, found := strings.Cut(heading, ". "); found {
			if _, err := strconv.Atoi(number); err == nil {
				heading = strings.Trim(remainder, "* ")
			}
		}
		lower := strings.ToLower(strings.TrimRight(heading, ":"))
		lower = strings.TrimSpace(strings.TrimPrefix(lower, "the "))
		// A heading may carry its value on the same line: "Objective: ...".
		if at := strings.Index(heading, ":"); at > 0 {
			head := strings.TrimPrefix(strings.ToLower(strings.Trim(heading[:at], "* ")), "the ")
			value := strings.TrimSpace(strings.TrimPrefix(heading[at+1:], "**"))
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
				case "decision", "decisions", "decisions taken":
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

func (m *model) planReviewReady() bool {
	return m.specCard != nil && m.draftReady
}

func (m *model) planReviewOpen() bool {
	return m.specReview && m.planReviewReady() && m.pending == nil
}

func (m *model) specPageSize() int {
	return max(1, (m.height-m.headerRows()-1)/2-4)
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
	for _, t := range card.Tasks {
		mark := dimStyle.Render("○")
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
	body := strings.Split(wrapANSI(strings.Join(lines[2:], "\n"), inner), "\n")
	lines = append(lines[:2:2], body...)
	page := m.specPageSize()
	if m.height > 0 && len(lines)-2 > page {
		body := lines[2:]
		m.approvalOffset = min(m.approvalOffset, len(body)-page)
		end := m.approvalOffset + page
		lines = append(lines[:2:2], body[m.approvalOffset:end]...)
		lines = append(lines, dimStyle.Render(fmt.Sprintf("  %d–%d of %d · PgUp/PgDn", m.approvalOffset+1, end, len(body))))
	}
	lines = append(lines, "  "+accentStyle.Render("[Y]")+" Approve and start   "+
		accentStyle.Render("[Esc]")+" Back to chat")
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colAccent).
		Width(max(24, width-2)).
		Render(strings.Join(lines, "\n"))
	return []string{box}
}

// approveSpec locks the reviewed bytes through the same path for the card and /lock.
func (m *model) approveSpec(blueprint []byte) error {
	plan := spec.Parse(string(blueprint))
	if err := plan.Validate(); err != nil {
		return err
	}
	guard, err := m.lockWork()
	if err != nil {
		return err
	}
	defer guard.Close()
	path := filepath.Join(m.stateDir, "blueprint.md")
	if current, err := os.ReadFile(path); err != nil && !os.IsNotExist(err) {
		return err
	} else if err == nil && blueprintHash(string(current)) != plan.ID {
		return fmt.Errorf("This project already has an approved plan. Your draft is saved separately. Resume the approved plan or use /unlock before replacing it.")
	}
	if m.sessionPath == "" {
		if err := m.saveSession(m.messages); err != nil {
			return err
		}
	}
	if err := writeState(path, blueprint, false); err != nil {
		return err
	}
	if err := writeState(m.sessionPath+".plan", []byte(plan.ID), false); err != nil {
		return err
	}
	m.sessionPlan = plan.ID
	m.blueprintLocked = true
	m.specCard, m.draftReady = nil, false
	m.specReview = false
	m.reviewing = false
	m.board = taskBoard{}
	if m.root != "" {
		if err := saveHarness(m.root, string(blueprint)); err != nil {
			m.addBlock("notice", "Plan locked locally", "Project copy could not be saved: "+err.Error())
		}
	}
	if j, _ := m.loadJob(); j != nil {
		m.jobStep = j.roadLabel()
	}
	// Evaluate once now so the board appears immediately. It is not re-evaluated
	// on every frame; refreshBoard is called only when proof can change.
	ctx, cancel := context.WithTimeout(context.Background(), 750*time.Millisecond)
	m.refreshBoard(ctx)
	cancel()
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
