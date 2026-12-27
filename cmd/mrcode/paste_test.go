package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// TestPasteFoldsAndReopens covers that a long paste folds to one row, and the
// text can be opened again, so nothing the owner pasted is lost.
func TestPasteFoldsAndReopens(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	long := strings.Repeat("line of pasted text\n", 20)

	folded := m.foldPaste(long)
	if strings.Contains(folded, "line of pasted text") {
		t.Fatalf("a long paste was not folded: %q", folded)
	}
	if !strings.Contains(folded, "20 lines") || !strings.Contains(folded, "/open 1") {
		t.Fatalf("folded row does not name its size and how to open it: %q", folded)
	}
	opened := m.openPaste(0)
	if opened != long {
		t.Fatal("the folded paste could not be opened again")
	}
	if _, err := os.Stat(filepath.Join(m.stateDir, "pastes")); err != nil {
		t.Fatal("the paste was not kept on disk")
	}
}

// A paste folds whatever line end the terminal sends, and so does a paragraph
// that would fill the box; the model gets the text whole.
func TestAPasteFoldsHoweverTheTerminalSendsIt(t *testing.T) {
	lines := strings.TrimSuffix(strings.Repeat("a line of the log\n", 13), "\n")
	paragraph := strings.TrimSpace(strings.Repeat("word ", 400))
	for _, c := range []struct{ pasted, row, whole string }{
		{lines, "[pasted 13 lines · /open 1 to see it]", lines},
		{strings.ReplaceAll(lines, "\n", "\r"), "[pasted 13 lines · /open 1 to see it]", lines},
		{strings.ReplaceAll(lines, "\n", "\r\n"), "[pasted 13 lines · /open 1 to see it]", lines},
		{paragraph, "[pasted 1999 characters · /open 1 to see it]", paragraph},
		{"two\rlines", "two\nlines", "two\nlines"},
	} {
		m := testModel()
		m.stateDir = t.TempDir()
		m.input.SetWidth(76)
		m.input.Focus()
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(c.pasted), Paste: true})
		if got := m.input.Value(); got != c.row {
			t.Errorf("the box shows %q, want %q", got, c.row)
		}
		if got := m.expandPastes(m.input.Value()); got != c.whole {
			t.Errorf("the model gets %q", got)
		}
	}
}

// TestShortPasteIsUntouched covers the other side: a short paste is not folded.
func TestShortPasteIsUntouched(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	short := "one line\nsecond line"
	if got := m.foldPaste(short); got != short {
		t.Fatalf("a short paste was folded: %q", got)
	}
}

// TestEditorRoundTrip covers Ctrl+G: the draft goes to the editor and comes back
// as the owner left it.
func TestEditorRoundTrip(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.input.SetValue("start of a long instruction")
	// A stand-in editor that appends a line, so the round trip is real.
	t.Setenv("EDITOR", "sh -c 'printf \"\\nadded in the editor\" >> \"$0\"'")
	if runtime.GOOS == "windows" {
		t.Setenv("EDITOR", "echo added in the editor>>")
	}
	real := runInTerminal
	defer func() { runInTerminal = real }()
	runInTerminal = func(cmd *exec.Cmd, done tea.ExecCallback) tea.Cmd {
		return func() tea.Msg { return done(cmd.Run()) }
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlG})
	back := cmd().(editorDoneMsg)
	if back.err != nil {
		t.Fatal(back.err)
	}
	text := back.text
	if !strings.Contains(text, "start of a long instruction") || !strings.Contains(text, "added in the editor") {
		t.Fatalf("editor round trip lost the draft: %q", text)
	}
	m.Update(back)
	if got := m.input.Value(); !strings.Contains(got, "start of a long instruction") || !strings.Contains(got, "added in the editor") {
		t.Fatalf("the box holds %q", got)
	}
}

// A long paste into the box shows as one row, the screen keeps that row, and
// the model gets the whole text: when sent, and when typed during a turn.
func TestLongPasteFoldsInTheBoxAndReachesTheModelWhole(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.root = t.TempDir()
	long := strings.Repeat("a line of the log\n", 12)
	m.input.SetValue("explain this: ")
	m.input.CursorEnd()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(long), Paste: true})
	if value := m.input.Value(); strings.Contains(value, "a line of the log") || !strings.Contains(value, "[pasted 12 lines · /open 1 to see it]") {
		t.Fatalf("the paste was not folded in the box: %q", value)
	}
	got := make(chan []provider.Message, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Messages []provider.Message }
		json.NewDecoder(r.Body).Decode(&request)
		select {
		case got <- request.Messages:
		default:
		}
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"It is a log."}}]}`)
		fmt.Fprintln(w, "data: [DONE]")
	}))
	defer server.Close()
	var err error
	m.baseURL = server.URL
	if m.client, err = openai.New(openai.Config{BaseURL: server.URL}); err != nil {
		t.Fatal(err)
	}
	m.agent = &agent.Agent{Provider: m.client, Model: m.modelName}
	if m.agent.Tools, err = agent.NewToolRegistry(); err != nil {
		t.Fatal(err)
	}
	m.sendMessage(m.input.Value())()
	if result := (<-m.streamQueue).(turnDoneMsg); result.err != nil {
		t.Fatal(result.err)
	}
	messages := <-got
	if last := messages[len(messages)-1].Content; !strings.Contains(last, "explain this:") || strings.Count(last, "a line of the log") != 12 {
		t.Fatalf("the model did not get the paste whole: %q", last)
	}
	if screen := m.View(); !strings.Contains(screen, "[pasted 12 lines") {
		t.Fatal("the screen did not keep the one-row paste")
	}
	m.busy, m.steer = true, make(chan string, 1)
	m.queueEnter("and this one: [pasted 12 lines · /open 1 to see it]")
	if steered := <-m.steer; strings.Count(steered, "a line of the log") != 12 {
		t.Fatalf("a paste typed during a turn did not reach the model whole: %q", steered)
	}
}
