// Package term prepares the colour layer before any UI package starts.
package term

import (
	"github.com/charmbracelet/lipgloss"
)

// init runs before bubbletea's, which asks the terminal for its background and
// waits up to five seconds where nothing answers (a pipe, tmux, CI). The theme
// decides the background, so it is set here and never asked.
func init() {
	lipgloss.SetHasDarkBackground(true)
}

// BackgroundIsAnswered reports that the background is dark, as init sets it,
// so no terminal query can leave a launch waiting.
func BackgroundIsAnswered() bool { return lipgloss.HasDarkBackground() }
