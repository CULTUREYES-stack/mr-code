package main

import (
	"context"
	"fmt"
	"os"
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
			lines = append(lines, "              run /connect openrouter (a key, or sign in through the browser)")
		}
	}

	// 2. Is there a spec to work from?
	_, lockErr := os.Stat(filepath.Join(m.stateDir, "blueprint.md"))
	_, draftErr := os.Stat(filepath.Join(m.stateDir, "blueprint-draft.md"))
	switch {
	case lockErr == nil:
		m.blueprintLocked = true
		if board, err := m.evaluateSpec(context.Background(), m.readSpec()); err == nil {
			m.board = board
			lines = append(lines, fmt.Sprintf("  ✓ spec      locked · %d of %d proven", board.Proven, board.Total))
			if board.Next != "" {
				lines = append(lines, "              next: "+board.Next)
			}
		} else {
			lines = append(lines, "  ✓ spec      locked")
		}
	case draftErr == nil:
		lines = append(lines, "  ! spec      a draft is waiting for your approval")
		lines = append(lines, "              press [Y] on the card, or type /lock draft")
	default:
		lines = append(lines, "  ✗ spec      none yet")
		lines = append(lines, "              run /plan followed by what you want to build")
	}

	// 3. What happens next, in one line.
	switch {
	case connected && lockErr == nil:
		lines = append(lines, "", "  Ready. Type what you want changed, or /work to continue the spec.")
	case connected && draftErr == nil:
		lines = append(lines, "", "  One step left: approve the spec card.")
	case connected:
		lines = append(lines, "", "  Ready to plan. Type /plan and describe what you want.")
	default:
		lines = append(lines, "", "  One step left: connect a model with /connect.")
	}
	return strings.Join(lines, "\n")
}
