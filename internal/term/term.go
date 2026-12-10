// Package term prepares the colour layer before any UI package starts.
package term

import (
	"github.com/charmbracelet/lipgloss"
)

// init must run before bubbletea's own init. Bubbletea asks the terminal for
// its background colour before main() and blocks for up to five seconds on
// terminals that never answer — a pipe, tmux, CI, some SSH sessions. Setting
// the answer explicitly means no question is ever sent, so nothing can block.
// The theme decides the background, not the terminal.
func init() {
	lipgloss.SetHasDarkBackground(true)
}

// BackgroundIsAnswered reports whether the background colour was decided here
// rather than queried from the terminal, so a launch cannot block waiting for a
// reply that may never come.
func BackgroundIsAnswered() bool { return lipgloss.HasDarkBackground() }
