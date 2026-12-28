package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	tea "github.com/charmbracelet/bubbletea"
)

func init() { alertOut = io.Discard }

func TestAlertSequence(t *testing.T) {
	t.Setenv("TMUX", "")
	t.Setenv("TERM", "xterm-256color")
	cases := []struct {
		mode    string
		focused bool
		bell    bool
		desktop bool
	}{
		{"both", false, true, true},
		{"both", true, true, false},
		{"desktop", false, false, true},
		{"desktop", true, false, false},
		{"bell", false, true, false},
		{"off", false, false, false},
	}
	for _, c := range cases {
		seq := alertSequence(c.mode, c.focused, "Mr. Code · shelf", "the plan waits\x1b]evil")
		if strings.Contains(seq, "\a") != c.bell || strings.Contains(seq, "\x1b]9;") != c.desktop {
			t.Errorf("%s focused=%t: %q", c.mode, c.focused, seq)
		}
		if strings.Contains(seq, "\x1b]evil") {
			t.Errorf("control characters reached the terminal: %q", seq)
		}
	}
	t.Setenv("TERM", "xterm-kitty")
	if seq := alertSequence("desktop", false, "a;b", "c"); !strings.HasPrefix(seq, "\x1b]777;notify;a,b;c") {
		t.Errorf("kitty: %q", seq)
	}
	t.Setenv("TMUX", "/tmp/tmux-1/default,1,0")
	if seq := alertSequence("desktop", false, "a", "b"); !strings.HasPrefix(seq, "\x1bPtmux;\x1b\x1b]777") {
		t.Errorf("tmux: %q", seq)
	}
}

// The alert names the project and the chat; focus and typing stop the
// desktop part; the choice is kept for every project.
func TestAlertWiring(t *testing.T) {
	ownSettings(t)
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TMUX", "")
	var out bytes.Buffer
	alertOut = &out
	defer func() { alertOut = io.Discard; alertMode = "both" }()
	m := testModel()
	m.root, m.launch = t.TempDir(), false
	m.sessionPath = m.root + "/chat.json"
	if err := os.WriteFile(m.root+"/chat.name", []byte("Search notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.BlurMsg{})
	m.alert("a plan waits for your approval")
	if got := out.String(); !strings.Contains(got, "Search notes") || !strings.Contains(got, "a plan waits") {
		t.Fatalf("alert %q", got)
	}
	out.Reset()
	m.Update(tea.FocusMsg{})
	m.alert("the reply is ready")
	if got := out.String(); got != "\a" {
		t.Fatalf("focused alert %q", got)
	}
	m.setAlerts("off")
	alertMode = "both"
	loadAlerts()
	if alertMode != "off" {
		t.Fatalf("alerts not kept: %s", alertMode)
	}
}

// A plan, a pause and a question alert; a plain reply in a chat does not.
func TestAlertAtTheEndOfATurn(t *testing.T) {
	var out bytes.Buffer
	alertOut = &out
	defer func(mode string) { alertOut, alertMode = io.Discard, mode }(alertMode)
	alertMode = "both"
	for _, c := range []struct {
		name string
		set  func(*model)
		msg  turnDoneMsg
		want string
	}{
		{"chat reply", func(*model) {}, turnDoneMsg{}, ""},
		{"stopped by the owner", func(m *model) { m.working = true }, turnDoneMsg{err: context.Canceled}, ""},
		{"work stopped", func(m *model) { m.working = true }, turnDoneMsg{err: errors.New("boom")}, "the work stopped"},
		{"question", func(*model) {}, turnDoneMsg{turn: agent.Turn{NeedsOwner: true}}, "your decision is needed"},
		{"proven", func(m *model) { m.working = true }, turnDoneMsg{board: taskBoard{Closed: true}}, "proven and closed"},
	} {
		out.Reset()
		m := testModel()
		m.busy = true
		c.set(&m)
		m.Update(c.msg)
		if got := out.String(); c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: alert %q", c.name, got)
		}
	}
}
