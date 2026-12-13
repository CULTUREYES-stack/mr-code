package main

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// tickMsg advances the animated markers: the worker pulse and a running step's
// timer. It is only scheduled while something is moving, so an idle Mr. Code
// uses no CPU at all — the opposite of the agents people complain about.
type tickMsg struct{}

// started returns a command that begins ticking, if anything is moving.
func (m *model) started() tea.Cmd {
	if !m.animating() {
		return nil
	}
	return tea.Tick(tickEvery, func(time.Time) tea.Msg { return tickMsg{} })
}

// animating reports whether the screen has anything to animate.
func (m *model) animating() bool {
	if m.workerRunning || m.busy {
		return true
	}
	for _, b := range m.blocks {
		if b.kind == "tool" && b.toolState == "Running" {
			return true
		}
	}
	return false
}

const tickEvery = 500 * time.Millisecond

// handleTick advances one frame and returns the next tick, or nil when nothing
// is moving any more.
func (m *model) handleTick() tea.Cmd {
	m.frame++
	// While the worker runs, keep the board's proven count live. This is the only
	// periodic evaluation: every 500ms, bounded, and never on a keystroke.
	if m.workerRunning || m.busy {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		m.refreshBoard(ctx)
		cancel()
	}
	if !m.animating() {
		return nil
	}
	return tea.Tick(tickEvery, func(time.Time) tea.Msg { return tickMsg{} })
}
