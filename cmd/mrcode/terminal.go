package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"regexp"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"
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
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	if _, err := os.Stdout.WriteString("\x1b]52;c;" + encoded + "\x1b\\"); err != nil {
		m.status = "Clipboard unavailable"
	} else {
		m.status = "Sent to terminal clipboard"
	}
}
