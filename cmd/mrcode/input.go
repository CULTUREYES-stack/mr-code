package main

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// fitInput grows the message box to the text, up to its maximum. A box fixed at
// three rows hides what you wrote as soon as the message is longer than the box,
// and then you cannot check your own words before sending them.
func (m *model) fitInput() {
	// The box must be as wide as the screen it sits in, on the first frame as
	// well as after a resize; otherwise the placeholder is cut in half.
	if width := max(1, m.width-6); width != m.input.Width() {
		m.input.SetWidth(width)
	}
	width := max(1, m.width-6)
	rows := 0
	for _, line := range strings.Split(m.input.Value(), "\n") {
		// A line wider than the box wraps; count every row it occupies.
		rows += max(1, (ansi.StringWidth(line)+width)/width)
	}
	height := min(m.input.MaxHeight, max(1, rows))
	if height != m.input.Height() {
		m.input.SetHeight(height)
	}
}
