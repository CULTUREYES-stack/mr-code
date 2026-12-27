package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// startSession is the first thing an owner should type. It answers one question:
// can work begin right now? If a provider is ready and a spec exists, work can
// begin. If not, it says exactly which piece is missing and the one command that
// fixes it. It never guesses and never asks twice.
func (m *model) startSession() string {
	// One row per question, in the cards' look: a coloured mark, a quiet
	// label, the answer, and the one fix in grey on the same line.
	row := func(mark, label, value, fix string) string {
		style := map[string]lipgloss.Style{"✓": successStyle, "!": warningStyle, "✗": errorStyle}[mark]
		line := "  " + style.Render(mark) + " " + dimStyle.Render(fmt.Sprintf("%-7s", label)) + " " + value
		if fix != "" {
			line += dimStyle.Render(" · " + fix)
		}
		return line
	}
	lines := []string{accentBold.Render("Mr. Code") + dimStyle.Render(" · "+filepath.Base(m.root)), ""}
	// If this build has never proved itself, say so before anything else. A
	// person cannot test everything; the product can at least admit when it has
	// not been checked.
	if hint := verifyHint(); hint != "" {
		check, fix, _ := strings.Cut(hint, " · ")
		lines = append(lines, row("!", "Build", check, fix))
	}

	// 1. Is there a model to think with?
	connected := m.client != nil && m.modelName != "" && m.apiStatus != "Setup required"
	switch {
	case connected:
		lines = append(lines, row("✓", "Model", accentStyle.Render(m.modelName), "through "+m.baseURL))
	case m.modelName != "":
		lines = append(lines, row("!", "Model", m.modelName+" · not connected", "fix it with /connect"))
	default:
		fix := "run /connect openrouter (Ctrl+B there opens the page to create a key)"
		if firstEnv("OPENROUTER_API_KEY", "OPENAI_API_KEY", "MR_CODE_API_KEY", "ANTHROPIC_API_KEY") != "" {
			fix = "a key is already set here; run /connect to use it"
		}
		lines = append(lines, row("✗", "Model", "none connected", fix))
	}

	// 2. Is there a spec to work from?
	// The same question resume and the card ask: one check, one answer.
	card, waiting := m.waitingDraft()
	locked := m.blueprintLocked && m.readSpec().ID != ""
	switch {
	case locked:
		m.blueprintLocked = true
		if board, err := m.evaluateSpec(context.Background(), m.readSpec()); err == nil {
			m.board = board
			next := ""
			if board.Next != "" {
				next = "next: " + board.Next
			}
			lines = append(lines, row("✓", "Plan", "approved · "+board.Count(), next))
		} else {
			lines = append(lines, row("✓", "Plan", "approved", ""))
		}
	case waiting:
		m.specCard, m.draftReady = &card, true
		lines = append(lines, row("!", "Plan", strings.ToLower(card.waits())+" is waiting for your approval", "/plan review opens it; its number answers"))
	default:
		lines = append(lines, row("✗", "Plan", "none yet", "describe what you want; Mr. Code plans it with you"))
	}

	// 3. What happens next, in one line.
	next := "One step left: connect a model with /connect."
	switch {
	case connected && locked && m.board.SpecID != "" && !m.board.Pending:
		next = "Ready. Every check of the plan passed: /work finishes it; describe anything new and Mr. Code plans it."
	case connected && locked:
		next = "Ready. /work (or just ask) continues the plan; describe anything new and Mr. Code plans it."
	case connected && waiting:
		next = "One step left: your answer on the plan (/plan review)."
	case connected:
		next = "Ready. Describe what you want in your own words."
	}
	lines = append(lines, "", "  "+accentBold.Render(next))
	return strings.Join(lines, "\n")
}
