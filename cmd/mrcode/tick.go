package main

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// tickMsg advances the animated markers: the worker pulse and a running step's
// timer. It is only scheduled while something is moving, so an idle Mr. Code
// uses no CPU at all.
type tickMsg struct{}

// started returns a command that begins ticking, if anything is moving.
func (m *model) started() tea.Cmd {
	// One clock at a time, or everything moves faster.
	if m.ticking || !m.animating() {
		return nil
	}
	m.ticking = true
	return tea.Tick(tickEvery, func(time.Time) tea.Msg { return tickMsg{} })
}

// animating reports whether the screen has anything to animate.
func (m *model) animating() bool {
	if m.working || m.busy {
		return true
	}
	for _, b := range m.blocks {
		if b.kind == "tool" && b.toolState == "Running" {
			return true
		}
	}
	return false
}

// pace keeps a repeated drawing to a small part of the time, however long the
// chat is. A quick one is never held back.
type pace struct {
	at   time.Time
	cost time.Duration
}

func (p *pace) due() bool { return p.cost < 5*time.Millisecond || time.Since(p.at) >= 9*p.cost }

func (p *pace) took(began time.Time) { p.at, p.cost = time.Now(), time.Since(began) }

const tickEvery = 500 * time.Millisecond

// handleTick advances one frame and returns the next tick, or nil when nothing
// is moving any more.
func (m *model) handleTick() tea.Cmd {
	m.ticking = false
	m.frame++
	if m.stale {
		m.streaming = true
		m.refreshTranscript()
		m.streaming = false
	}
	next := m.started()
	if next == nil || m.inline || m.width == 0 || m.frame%repaintEvery != 0 {
		return next
	}
	// Only changed rows are drawn, so a row the terminal moved by itself would
	// stay wrong. While work runs the whole screen is drawn again regularly:
	// the size it already has makes the renderer do that, without a flash.
	width, height := m.width, m.height
	return tea.Batch(next, func() tea.Msg { return tea.WindowSizeMsg{Width: width, Height: height} })
}

// repaintEvery is how many frames pass between two whole drawings: 30 seconds.
// Drawing everything more often than that is seen as a flicker.
const repaintEvery = 60
