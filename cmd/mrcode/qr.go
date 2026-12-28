package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"rsc.io/qr"
)

// qrBlock draws the QR code for url as terminal lines: square modules made
// of the half-block characters █ ▀ ▄ and a space, with a 4-module quiet zone
// on all four sides. Each line carries two module rows (a module is one
// column wide and half a line tall). It is reverse video with the theme's
// colours: the modules take the ground colour (colBack) and the card takes
// the text colour (colText), so a dark theme draws dark modules on a light
// card. The QR carries the address only, never the pairing code.
//
// ok is false when err is non-nil (text too long to encode) or the terminal
// is too narrow for the block plus its 4-column indent (width < n+4, where n
// is the code's side plus the 8-module quiet zone).
func qrBlock(url string, width int) (lines []string, ok bool) {
	if width <= 0 {
		width = 80
	}
	code, err := qr.Encode(url, qr.M)
	if err != nil {
		return nil, false
	}
	const quiet = 4
	n := code.Size + 2*quiet
	if width < n+4 {
		return nil, false
	}
	dark := func(y, x int) bool {
		yy, xx := y-quiet, x-quiet
		return yy >= 0 && yy < code.Size && xx >= 0 && xx < code.Size && code.Black(xx, yy)
	}
	on := lipgloss.NewStyle()
	off := lipgloss.NewStyle()
	// Dark on light in every theme: some cameras read nothing else.
	const colored = true
	module, card := colBack, colText
	if module == "" || card == "" {
		module, card = "#000000", "#FFFFFF"
	} else if lighter(module, card) {
		module, card = card, module
	}
	on = on.Foreground(module).Background(card)
	off = off.Background(card)
	rows := (n + 1) / 2
	lines = make([]string, 0, rows)
	for r := 0; r < rows; r++ {
		top, bottom := 2*r, 2*r+1
		var b strings.Builder
		// One render per run of the same cell keeps a line small and the
		// colours exact: the run is repeated inside one style.
		for x := 0; x < n; {
			cell := cellChar(dark(top, x), dark(bottom, x))
			end := x + 1
			for end < n && cellChar(dark(top, end), dark(bottom, end)) == cell {
				end++
			}
			if colored {
				if cell == " " {
					b.WriteString(off.Render(strings.Repeat(cell, end-x)))
				} else {
					b.WriteString(on.Render(strings.Repeat(cell, end-x)))
				}
			} else {
				b.WriteString(strings.Repeat(cell, end-x))
			}
			x = end
		}
		lines = append(lines, b.String())
	}
	return lines, true
}

// lighter compares two #RRGGBB colours by how bright the eye sees them.
func lighter(a, b lipgloss.Color) bool {
	bright := func(c lipgloss.Color) int {
		var r, g, b int
		_, _ = fmt.Sscanf(string(c), "#%02x%02x%02x", &r, &g, &b)
		return 299*r + 587*g + 114*b
	}
	return bright(a) > bright(b)
}

// cellChar is the half-block character for one cell of the QR block: the
// top and bottom module rows at one column. true is a module (dark in the
// code), false is the card.
func cellChar(top, bottom bool) string {
	switch {
	case top && bottom:
		return "█"
	case top:
		return "▀"
	case bottom:
		return "▄"
	}
	return " "
}
