package term

import (
	"testing"

	"github.com/charmbracelet/lipgloss"
)

// The UI must never ask the terminal for its background colour. Bubbletea asks
// during package init, before main, and blocks for up to five seconds on
// terminals that never answer. This package answers first, so no query is sent:
// a renderer that was told keeps the answer whatever its output is.
func TestBackgroundIsAnsweredNotQueried(t *testing.T) {
	if !lipgloss.HasDarkBackground() {
		t.Fatal("background colour is not fixed: the terminal will be queried and may block")
	}
}
