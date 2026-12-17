package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"golang.org/x/term"
)

var partialMouseReport = regexp.MustCompile("^\x1b\\[<[0-9;]*$")

type terminalInput struct {
	*os.File
	pending []byte
}

// Bubble Tea can interpret a split mouse report as keys. Keep incomplete
// reports at the read boundary until the terminal sends the remaining bytes.
func (input *terminalInput) Read(p []byte) (int, error) {
	for {
		prefix := copy(p, input.pending)
		input.pending = input.pending[:0]
		read, err := input.File.Read(p[prefix:])
		n := prefix + read
		if err != nil {
			return n, err
		}
		if i := bytes.LastIndexByte(p[:n], 0x1b); i >= 0 && n-i < 32 {
			tail := p[i:n]
			if partialMouseReport.Match(tail) || bytes.Equal(tail, []byte("\x1b[")) ||
				(n == len(p) && bytes.Equal(tail, []byte("\x1b"))) {
				input.pending = append(input.pending, tail...)
				if i == 0 {
					continue
				}
				return i, nil
			}
		}
		return n, nil
	}
}

func withTerminalInput() tea.ProgramOption {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		return tea.WithInput(&terminalInput{File: os.Stdin})
	}
	return func(*tea.Program) {}
}

func (m *model) copyText(text string) {
	write := m.clipboardWrite
	if write == nil && os.Getenv("SSH_CONNECTION") == "" && !clipboard.Unsupported {
		write = clipboard.WriteAll
	}
	if write != nil && write(text) == nil {
		m.status = "Copied to clipboard"
		return
	}
	if _, err := io.WriteString(alertOut, osc52(text)); err != nil {
		m.status = "Clipboard unavailable"
	} else {
		m.status = "Copied through the terminal"
	}
}

// osc52 asks the terminal to put text on the clipboard, which works over
// SSH; inside tmux it is passed through to the outer terminal.
func osc52(text string) string {
	seq := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x1b\\"
	if os.Getenv("TMUX") != "" {
		seq = "\x1bPtmux;" + strings.ReplaceAll(seq, "\x1b", "\x1b\x1b") + "\x1b\\"
	}
	return seq
}

// noColor is set by NO_COLOR: the screen keeps the cursor, the marked row and
// bold, which are not colors, and every color is dropped.
var noColor = false

func applyNoColor() {
	noColor = os.Getenv("NO_COLOR") != ""
	if noColor && os.Getenv("TERM") != "dumb" {
		lipgloss.SetColorProfile(termenv.ANSI)
	}
}

var sgr = regexp.MustCompile("\x1b\\[([0-9;:]*)m")

// dropColors takes the color codes out of a drawn screen.
func dropColors(s string) string {
	return sgr.ReplaceAllStringFunc(s, func(code string) string {
		params := strings.Split(strings.ReplaceAll(code[2:len(code)-1], ":", ";"), ";")
		var kept []string
		for i := 0; i < len(params); i++ {
			n, _ := strconv.Atoi(params[i])
			switch {
			case n == 38 || n == 48 || n == 58:
				// The color that follows: 5;N or 2;R;G;B.
				if i+1 < len(params) && params[i+1] == "5" {
					i += 2
				} else {
					i += 4
				}
			case n >= 30 && n <= 49, n >= 90:
			default:
				kept = append(kept, params[i])
			}
		}
		if len(kept) == 0 {
			return ""
		}
		return "\x1b[" + strings.Join(kept, ";") + "m"
	})
}

// controls are the characters that move the cursor or scroll the terminal.
// None of them may reach the screen: they shift rows and leave old ones behind.
var controls = strings.NewReplacer("\r", "", "\b", "", "\v", "", "\f", "", "\a", "", "\x00", "", "\x7f", "", "\u0085", "")

// plainText makes live text safe to show: no colors or cursor moves, and a
// line that a program redraws in place (a progress bar) shows its last state.
func plainText(s string) string {
	s = strings.ReplaceAll(ansi.Strip(s), "\r\n", "\n")
	if strings.Contains(s, "\r") {
		lines := strings.Split(s, "\n")
		for i, line := range lines {
			line = strings.TrimRight(line, "\r")
			lines[i] = line[strings.LastIndex(line, "\r")+1:]
		}
		s = strings.Join(lines, "\n")
	}
	return controls.Replace(s)
}

// steadyOutput is the terminal, written to so that the header holds still.
type steadyOutput struct {
	*os.File
	header string
}

func (o *steadyOutput) Write(b []byte) (int, error) {
	if _, err := o.File.Write(steady(&o.header, b)); err != nil {
		return 0, err
	}
	return len(b), nil
}

// steady rewrites one drawing of the screen. The renderer draws a whole row
// when anything in it changes, so a clock or a new state drew the name and the
// folder again too: only the part of the header that changed is kept. A whole
// drawing, which repairs the screen, stays whole. Terminals that can are told
// to show each drawing at once.
func steady(header *string, b []byte) []byte {
	frame, drawn := strings.CutPrefix(string(b), ansi.CursorHomePosition)
	if !drawn {
		return b
	}
	start := ansi.CursorHomePosition
	if row, rest, ok := strings.Cut(frame, "\r\n"); ok && !strings.HasPrefix(frame, "\n") {
		if old := *header; old != "" && strings.HasPrefix(rest, "\n") {
			n := 0
			for n < len(old) && n < len(row) && old[n] == row[n] {
				n++
			}
			// A space is never inside a color code or a character.
			same := row[:strings.LastIndexByte(row[:n], ' ')+1]
			start = fmt.Sprintf("\x1b[1;%dH", ansi.StringWidth(same)+1) + strings.Join(sgr.FindAllString(same, -1), "")
			frame = row[len(same):] + "\r\n" + rest
		}
		*header = row
	}
	return []byte("\x1b[?2026h" + start + frame + "\x1b[?2026l")
}
