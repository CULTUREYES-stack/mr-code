package main

import (
	"sync/atomic"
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

const tickEvery = 500 * time.Millisecond

// handleTick advances one frame and returns the next tick, or nil when nothing
// is moving any more.
func (m *model) handleTick() tea.Cmd {
	m.frame++
	m.tellSlow()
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

// slowAfter is how long a command runs before the owner is told.
const slowAfter = 5 * time.Minute

// tellSlow tells the owner once about a command or a check that is still
// running: it may be busy or stuck, and only they can judge.
func (m *model) tellSlow() {
	var since time.Time
	what := "Mr. Code's check"
	if at := atomic.LoadInt64(&m.ownCheckAt); atomic.LoadInt32(&m.ownChecks) > 0 {
		since = time.Unix(0, at)
	} else {
		for i := len(m.blocks) - 1; i >= 0; i-- {
			if b := m.blocks[i]; b.toolName == "run_command" && b.toolState == "Running" {
				since, what = b.started, b.title
				break
			}
		}
	}
	if since.IsZero() || m.pending != nil || time.Since(since) < slowAfter || since.Equal(m.slowTold) {
		return
	}
	m.slowTold = since
	move := "Ctrl+B moves it to the background and the conversation goes on; "
	if atomic.LoadInt32(&m.ownChecks) > 0 {
		move = ""
	}
	m.addBlock("notice", "Still running after 5 minutes", what+"\nIt may be busy, or stuck. "+move+"Esc stops the work: nothing already built is lost, and /work goes on.")
	m.alert("a command is still running after 5 minutes")
}

// repaintEvery is how many frames pass between two whole drawings: 30 seconds.
// Drawing everything more often than that is seen as a flicker.
const repaintEvery = 60
