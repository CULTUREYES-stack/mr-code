package main

import (
	"context"
	"path/filepath"
	"strings"
)

// startSession is the first thing an owner should type. It answers one question:
// can work begin right now? If a provider is ready and a spec exists, work can
// begin. If not, it says exactly which piece is missing and the one command that
// fixes it. It never guesses and never asks twice.
func (m *model) startSession() string {
	var lines []string
	lines = append(lines, "Mr. Code · "+filepath.Base(m.root))
	// If this build has never proved itself, say so before anything else. A
	// person cannot test everything; the product can at least admit when it has
	// not been checked.
	if hint := verifyHint(m.stateDir); hint != "" {
		lines = append(lines, "  ! "+hint)
	}

	// 1. Is there a model to think with?
	connected := m.client != nil && m.modelName != "" && m.apiStatus != "Setup required"
	switch {
	case connected:
		lines = append(lines, "  ✓ model     "+m.modelName+" through "+m.baseURL)
	case m.modelName != "":
		lines = append(lines, "  ! model     "+m.modelName+" is set, but the connection failed")
		lines = append(lines, "              fix it with /connect")
	default:
		lines = append(lines, "  ✗ model     none connected")
		if firstEnv("OPENROUTER_API_KEY", "OPENAI_API_KEY", "MR_CODE_API_KEY", "ANTHROPIC_API_KEY") != "" {
			lines = append(lines, "              a key is already set here; run /connect to use it")
		} else {
			lines = append(lines, "              run /connect openrouter (Ctrl+B there opens the page to create a key)")
		}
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
			lines = append(lines, "  ✓ plan      approved · "+board.Count())
			if board.Next != "" {
				lines = append(lines, "              next: "+board.Next)
			}
		} else {
			lines = append(lines, "  ✓ plan      approved")
		}
	case waiting:
		m.specCard, m.draftReady = &card, true
		lines = append(lines, "  ! plan      "+strings.ToLower(card.waits())+" is waiting for your approval")
		lines = append(lines, "              /plan review opens it; Y approves it")
	default:
		lines = append(lines, "  ✗ plan      none yet")
		lines = append(lines, "              describe what you want in your own words; Mr. Code studies it with you, then plans it")
	}

	// 3. What happens next, in one line.
	switch {
	case connected && locked:
		lines = append(lines, "", "  Ready. /work (or just ask) continues the plan; describe anything new and Mr. Code plans it.")
	case connected && waiting:
		lines = append(lines, "", "  One step left: your answer (/plan review, then Y).")
	case connected:
		lines = append(lines, "", "  Ready. Describe what you want in your own words.")
	default:
		lines = append(lines, "", "  One step left: connect a model with /connect.")
	}
	return strings.Join(lines, "\n")
}
