package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

// Without a reachable clipboard (SSH, no clipboard tool) the copy goes
// through the terminal and says so.
func TestCopyThroughTheTerminal(t *testing.T) {
	t.Setenv("TMUX", "")
	var out bytes.Buffer
	alertOut = &out
	defer func() { alertOut = io.Discard }()
	m := testModel()
	m.clipboardWrite = func(string) error { return errors.New("no clipboard") }
	m.copyText("hello")
	if m.status != "Copied through the terminal" || out.String() != "\x1b]52;c;"+base64.StdEncoding.EncodeToString([]byte("hello"))+"\x1b\\" {
		t.Fatalf("status %q sent %q", m.status, out.String())
	}
	t.Setenv("TMUX", "/tmp/tmux-1/default,1,0")
	if seq := osc52("x"); !strings.HasPrefix(seq, "\x1bPtmux;\x1b\x1b]52;c;") {
		t.Fatalf("tmux %q", seq)
	}
	out.Reset()
	m.clipboardWrite = func(string) error { return nil }
	m.copyText("hello")
	if m.status != "Copied to clipboard" || out.Len() != 0 {
		t.Fatalf("clipboard path %q %q", m.status, out.String())
	}
}

// NO_COLOR draws no color; the board's marks and words still say each
// state.
func TestNoColor(t *testing.T) {
	before := lipgloss.ColorProfile()
	defer lipgloss.SetColorProfile(before)
	t.Setenv("NO_COLOR", "1")
	defer func() { noColor = false }()
	applyNoColor()
	drawn := dropColors("\x1b[1;38;5;141mbold\x1b[0m \x1b[7mcursor\x1b[0m \x1b[38;2;1;2;3;4mline\x1b[0m \x1b[31;42mred\x1b[m \x1b[95mx")
	if drawn != "\x1b[1mbold\x1b[0m \x1b[7mcursor\x1b[0m \x1b[4mline\x1b[0m red\x1b[m x" {
		t.Fatalf("dropped %q", drawn)
	}
	m := testModel()
	m.input.Focus()
	m.addBlock("notice", "Work", "ok\n@@ -1 +1 @@\n-old\n+new")
	frame := m.View()
	for _, code := range sgr.FindAllString(frame, -1) {
		if dropColors(code) != code {
			t.Fatalf("color drawn: %q", code)
		}
	}
	if os.Getenv("TERM") == "dumb" {
		if strings.Contains(frame, "\x1b") {
			t.Fatal("a terminal without codes was sent some")
		}
	} else if !strings.Contains(frame, "\x1b[7m") {
		t.Fatal("the cursor is not drawn")
	}
	for state, said := range map[string][2]string{"proven": {"✓", "proven"}, "built": {"✓", "built"}, "aside": {"!", "open"}, "open": {"▸", "open"}} {
		line := rowLine(taskRow{ID: "1", State: state})
		if !strings.Contains(line, said[0]) || !strings.Contains(line, said[1]) || strings.Contains(line, "0 times") {
			t.Errorf("%s reads %q", state, line)
		}
	}
}
