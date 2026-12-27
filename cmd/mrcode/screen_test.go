package main

import (
	"bytes"
	"context"
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// TestStreamingReadsWell covers 7.1: a running command shows its newest lines,
// not its whole log, so the board stays on screen.
func TestStreamingReadsWell(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 30
	var log strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&log, "building step %d\n", i)
	}
	m.blocks = []transcriptBlock{{
		kind: "tool", title: "run_command  make", toolState: "Running",
		body: log.String(), started: time.Now(),
	}}
	m.refreshTranscript()
	view := m.transcript
	shown := strings.Count(view, "building step")
	if shown > m.liveRows() {
		t.Fatalf("a running command shows %d lines; it must show only its newest %d", shown, m.liveRows())
	}
	if !strings.Contains(view, "building step 39") || strings.Contains(view, "building step 0\n") {
		t.Fatalf("the newest lines are not the ones shown:\n%s", view)
	}
	if !strings.Contains(view, "Running") {
		t.Fatalf("a running command does not say it is running:\n%s", view)
	}
}

// TestAFailedStepSaysSoAndOpens: a failed step is marked and folded like the
// others, and Enter opens its whole output.
func TestAFailedStepSaysSoAndOpens(t *testing.T) {
	m := testModel()
	m.width = 80
	var log strings.Builder
	for i := 0; i < 20; i++ {
		log.WriteString("error detail\n")
	}
	call := provider.ToolCall{ID: "c1", Name: "run_command", Arguments: []byte(`{"command":"make"}`)}
	m.handleEvent(uiEvent{kind: "tool", call: call})
	m.handleEvent(uiEvent{kind: "result", call: call, text: log.String(), failed: true})
	m.refreshTranscript()
	if got := strings.Count(m.transcript, "error detail"); m.blocks[0].toolState != "Failed" || got > 5 {
		t.Fatalf("state %q, %d lines shown", m.blocks[0].toolState, got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := strings.Count(m.transcript, "error detail"); got < 20 {
		t.Fatalf("opened, a failed step shows only %d lines", got)
	}
}

// TestCardsMove covers 7.3: the active task's marker moves while work is going,
// and the screen stops animating when nothing is running.
func TestCardsMove(t *testing.T) {
	m := testModel()
	m.width = 80

	m.frame = 0
	first := m.pulse()
	m.frame = 1
	second := m.pulse()
	if first == second {
		t.Fatalf("the active marker does not move: %q every frame", first)
	}

	// Nothing running, nothing to animate.
	m.busy, m.working, m.blocks = false, false, nil
	if m.animating() {
		t.Fatal("an idle screen keeps animating: that costs CPU for nothing")
	}
	m.busy = true
	if !m.animating() {
		t.Fatal("a working screen does not animate")
	}
}

// TestTickStopsWhenIdle covers the same rule from the other side: the tick loop
// returns nil so it cannot spin forever.
func TestTickStopsWhenIdle(t *testing.T) {
	m := testModel()
	m.busy = false
	if cmd := m.handleTick(); cmd != nil {
		t.Fatal("the tick kept rescheduling while nothing was running")
	}
	m.busy = true
	if cmd := m.handleTick(); cmd == nil {
		t.Fatal("the tick stopped while work was running")
	}
}

// TestFitsEveryWidth covers 7.5: nothing overflows at any terminal size, and
// the composer and the board stay usable at the smallest one.
func TestFitsEveryWidth(t *testing.T) {
	for _, size := range []struct{ w, h int }{
		{40, 12}, {60, 20}, {80, 24}, {120, 40}, {200, 50},
	} {
		m := testModel()
		m.width, m.height = size.w, size.h
		m.apiStatus = "Connected"
		m.blueprintLocked = true
		m.board = taskBoard{Total: 3, Proven: 1, Pending: true, Rows: []taskRow{
			{ID: "1", Name: "A rather long task name that will not fit on a narrow screen at all", State: "proven", Passed: true, Check: "go test ./... -run TestSomethingVeryLongIndeed"},
			{ID: "2", Name: "Second", State: "pending", Note: "keep the totals exact", Check: "go run . --discount 10"},
			{ID: "3", Name: "Third", State: "waiting"},
		}}
		m.input.Placeholder = "Composer stays visible"
		for i := 0; i < 30; i++ {
			m.queued = append(m.queued, "queued prompt")
		}
		m.blocks = []transcriptBlock{
			{kind: "user", title: "You", body: "a long message that must wrap cleanly at every width without overflowing the screen edge"},
			{kind: "tool", title: "run_command  make build", toolState: "Running", body: "compiling\nlinking\n", started: time.Now()},
		}
		view := m.View()
		if !strings.Contains(view, "Composer stays visible") {
			t.Fatalf("at %dx%d the composer is hidden:\n%s", size.w, size.h, view)
		}
		for _, line := range strings.Split(view, "\n") {
			if w := widthOf(line); w > size.w {
				t.Fatalf("at %dx%d a line is %d wide: %q", size.w, size.h, w, line)
			}
		}
		if !strings.Contains(view, "tasks") && size.h > 16 {
			t.Fatalf("at %dx%d the board is missing:\n%s", size.w, size.h, view)
		}
	}
}

// widthOf is the visible width of a line, ignoring escape codes.
func widthOf(line string) int {
	return ansi.StringWidth(ansi.Strip(line))
}

// TestNarrowHeaderKeepsTheWorker covers 7.6: on a narrow screen the header still
// shows that work is going, and stays inside the window.
func TestNarrowHeaderKeepsTheWorker(t *testing.T) {
	m := testModel()
	m.width, m.height = 40, 20
	m.apiStatus = "Connected"
	m.modelName = "a-model-with-a-fairly-long-name"
	m.blueprintLocked = true
	m.working = true
	m.workTask = "1"
	m.workStarted = time.Now()
	m.board = taskBoard{Total: 2, Proven: 1, Pending: true}

	view := m.View()
	header := strings.Split(view, "\n")[1]
	// At 40 columns the long form cannot fit; the short form must survive.
	// The line may be truncated mid-glyph, so check the visible text.
	plain := ansi.Strip(header)
	if !strings.Contains(plain, "▶") {
		t.Fatalf("at 40 columns the worker marker was dropped from the header:\n%s", plain)
	}
	if widthOf(header) > 40 {
		t.Fatalf("the header is %d wide at 40 columns", widthOf(header))
	}
}

// TestStepOpensInFull covers 7.7: opening a step shows the exact command and how
// it ended, so a result can be checked rather than trusted.
func TestStepOpensInFull(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 30
	call := provider.ToolCall{ID: "c1", Name: "run_command", Arguments: []byte(`{"command":"go test ./..."}`)}
	m.handleEvent(uiEvent{kind: "tool", call: call})
	m.handleEvent(uiEvent{kind: "result", call: call, text: "ok  pkg 0.2s\n(exit 0)"})
	m.blocks[len(m.blocks)-1].open = true
	m.refreshTranscript()

	view := m.transcript
	if !strings.Contains(view, "go test ./...") {
		t.Fatalf("the opened step does not show its command:\n%s", view)
	}
	if !strings.Contains(view, "exit 0") {
		t.Fatalf("the opened step does not show how it ended:\n%s", view)
	}
}

// TestScrollbackBehaves covers 7.8: scrolling up stops the auto-follow so the
// owner can read, and one key returns to the newest line.
func TestScrollbackBehaves(t *testing.T) {
	m := testModel()
	m.width, m.height = 80, 20
	for i := 0; i < 100; i++ {
		m.blocks = append(m.blocks, transcriptBlock{kind: "assistant", title: "Mr. Code", body: "line", at: time.Now()})
	}
	m.refreshTranscript()

	// A new line normally follows the bottom.
	if m.transcriptScrolled {
		t.Fatal("a fresh screen is marked as scrolled")
	}

	// Scrolling up marks it, so the view stops jumping.
	m.View()
	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	if !m.transcriptScrolled || m.viewport.AtBottom() {
		t.Fatal("scrolling up did not stop the auto-follow")
	}

	// Returning to the bottom clears it.
	m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	if m.transcriptScrolled || !m.viewport.AtBottom() {
		t.Fatal("returning to the bottom left the screen marked as scrolled")
	}
}

// TestStepTitleIsReadable covers 7.9: a step reads like a line in a terminal.
func TestStepTitleIsReadable(t *testing.T) {
	for _, c := range []struct {
		name string
		args string
		want string
	}{
		{"run_command", `{"command":"go test ./...","description":"Run every test"}`, "$ Run every test"},
		{"run_command", `{"command":"go test ./..."}`, "$ Run go test"},
		{"run_command", `{"command":"cd web && npm run build | tail -5"}`, "$ Run npm run, tail"},
		{"run_command", `{"command":"A=1 python3 -c 'print(1)'"}`, "$ Run python3"},
		{"read_file", `{"path":"cmd/mrcode/render.go"}`, "▤ Read render.go"},
		{"read_file", `{"path":".mrcode/artifacts/output-abc123.txt"}`, "▤ Saved command output"},
		{"edit_file", `{"path":"main.go"}`, "✎ Edit main.go"},
		{"search_files", `{"query":"TODO"}`, "⌕ Search TODO"},
		{"find_files", `{"pattern":"*.go"}`, "⌕ Find *.go"},
	} {
		got := stepTitle(c.name, []byte(c.args))
		if got != c.want {
			t.Fatalf("%s rendered %q, want %q", c.name, got, c.want)
		}
		// The raw argument dump must never reach the screen.
		if strings.Contains(got, "=") {
			t.Fatalf("%s leaked raw arguments: %q", c.name, got)
		}
	}
	for name, want := range map[string]string{"unknown_tool": "• unknown tool", "propose_plan": "☰ Plan drafted", "mcp_github_create_issue": "⇄ github · create issue"} {
		if got := stepTitle(name, []byte(`{}`)); got != want {
			t.Fatalf("%s rendered %q, want %q", name, got, want)
		}
	}
}

// TestCopyTakesTheLastAnswer covers 7.11: /copy, for when selecting is awkward.
func TestCopyTakesTheLastAnswer(t *testing.T) {
	m := testModel()
	copied := ""
	m.clipboardWrite = func(text string) error { copied = text; return nil }
	m.blocks = []transcriptBlock{{kind: "assistant", title: "Mr. Code", body: "an answer worth copying"}}
	m.copyLastResponse()
	if copied != "an answer worth copying" || !strings.Contains(m.status, "Copied") {
		t.Fatalf("/copy took %q and said %q", copied, m.status)
	}
}

// The plan card keeps every line inside its border, however long the text,
// and a wrapped line keeps its indent.
func TestPlanCardStaysInsideItsBorder(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 200
	long := strings.Repeat("a decision written in many words ", 9)
	card := specCard{Objective: long, Decisions: []string{long}, OutOfScope: []string{long},
		Tasks: []spec.Task{{ID: "1", Name: "build", Check: "tmp=$(mktemp -d) && " + strings.Repeat("./note add word && ", 12) + "true"}}}
	for _, line := range strings.Split(m.specCardView(card, 90)[0], "\n") {
		plain := ansi.Strip(line)
		if ansi.StringWidth(plain) > 90 {
			t.Fatalf("a line left the box: %q", plain)
		}
		if strings.HasPrefix(plain, "│") && !strings.HasSuffix(plain, "│") {
			t.Fatalf("a line broke the border: %q", plain)
		}
		if body := strings.TrimPrefix(plain, "│"); strings.HasPrefix(plain, "│") && strings.TrimSpace(body) != "" && !strings.HasPrefix(body, "  ") && !strings.Contains(body, "☰") {
			t.Fatalf("a wrapped line lost its indent: %q", plain)
		}
	}
}

// Inline code with spaces moves to the next line whole; it is never split
// with its first word left alone on a line.
func TestInlineCodeWrapsWhole(t *testing.T) {
	body := "Two calls worth flagging: matching is case-insensitive substring on the text, so `search milk` finds both and `search buy milk` works."
	out := ansi.Strip(renderMarkdown(body, 86))
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "search" {
			t.Fatalf("inline code was split:\n%s", out)
		}
	}
	if strings.Contains(out, codeSpace) || !strings.Contains(out, "search milk") {
		t.Fatalf("the code's spaces were not restored:\n%s", out)
	}
}

// A hyphenated word never pushes the next word onto a line of its own, with
// colors on as in a real terminal.
func TestHyphenDoesNotBreakWrapping(t *testing.T) {
	defer lipgloss.SetColorProfile(lipgloss.ColorProfile())
	lipgloss.SetColorProfile(termenv.TrueColor)
	mdRend = nil
	defer func() { mdRend = nil }()
	body := "The `list` example now shows three notes, so the file-format sample further down needs to match. Run `python3 -m unittest -q test_note` after."
	for _, w := range []int{60, 80, 86, 100} {
		out := ansi.Strip(renderMarkdown(body, w))
		lines := strings.Split(out, "\n")
		for i, line := range lines[:len(lines)-1] {
			if len(strings.Fields(line)) == 1 && i > 0 {
				t.Fatalf("width %d: a word was left alone on a line:\n%s", w, out)
			}
		}
		if strings.Contains(out, wordDash) || !strings.Contains(out, "file-format") {
			t.Fatalf("hyphens were not restored:\n%s", out)
		}
	}
}

// How Mr. Code starts in a terminal is one decision: --inline, then what
// /tui saved, then full screen; and the mouse follows what /mouse saved.
func TestTerminalStartupPreferences(t *testing.T) {
	ownSettings(t)
	_, noTerminal := exec.LookPath("script")
	exe, err := builtProgram()
	if err != nil {
		t.Fatal(err)
	}
	const altOn, altOff, mouseOn = "\x1b[?1049h", "\x1b[?1049l", "\x1b[?1002h"
	for _, c := range []struct {
		name, tui, mouse string
		flags            []string
		full, captures   bool
	}{
		{"a first start", "", "", nil, true, true},
		{"saved scrollback", "Scrollback", "", nil, false, true},
		{"saved full screen", "Fullscreen", "on", nil, true, true},
		{"--inline over saved full screen", "Fullscreen", "off", []string{"--inline"}, false, false},
		{"--inline alone", "", "", []string{"--inline"}, false, true},
		{"the mouse off", "", "off", nil, true, false},
	} {
		m, root := projectWithPlan(t, "")
		if err := m.setTrust(false); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(filepath.Dir(everywherePath("mouse")))
		for file, value := range map[string]string{"tui-mode": c.tui, "mouse": c.mouse} {
			if value != "" {
				if err := writeSetting(file, []byte(value)); err != nil {
					t.Fatal(err)
				}
			}
		}
		if got := startsInline(len(c.flags) > 0, m.stateDir); got == c.full {
			t.Errorf("%s: drawn for scrollback=%t, want %t", c.name, got, !c.full)
		}
		if got := initialMouseOn(m.stateDir); got != c.captures {
			t.Errorf("%s: mouse on=%t, want %t", c.name, got, c.captures)
		}
		if noTerminal != nil || runtime.GOOS == "windows" {
			continue
		}
		screen := inTerminal(t, root, exe, c.flags...)
		if strings.Contains(screen, altOn) != c.full || strings.Contains(screen, altOff) != c.full {
			t.Errorf("%s: full screen entered=%t left=%t, want %t", c.name, strings.Contains(screen, altOn), strings.Contains(screen, altOff), c.full)
		}
		if strings.Contains(screen, mouseOn) != c.captures {
			t.Errorf("%s: mouse taken=%t, want %t", c.name, !c.captures, c.captures)
		}
	}

	// /tui is for the next start: this screen stays, each use turns the saved
	// choice, also when this start was --inline.
	m, _ := projectWithPlan(t, "")
	m.inline = true
	for _, want := range []string{"Scrollback", "Fullscreen", "Scrollback"} {
		m.handleTUI()
		saved, _ := os.ReadFile(everywherePath("tui-mode"))
		if said := m.blocks[len(m.blocks)-1].body; !m.inline || string(saved) != want || !strings.HasPrefix(said, want) {
			t.Fatalf("/tui: inline=%t saved=%q want %q, said %q", m.inline, saved, want, said)
		}
	}
}

// inTerminal starts the program in a real terminal, quits it once it has drawn
// its screen, and returns everything it sent to the terminal.
func inTerminal(t *testing.T, root, exe string, flags ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := "stty rows 40 cols 100; exec '" + exe + "' " + strings.Join(flags, " ")
	args := []string{"-q", "/dev/null", "/bin/sh", "-c", start}
	if runtime.GOOS == "linux" {
		args = []string{"-qec", start, "/dev/null"}
	}
	cmd := exec.CommandContext(ctx, "script", args...)
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), "TERM=xterm-256color", "MR_CODE_BASE_URL=http://127.0.0.1:1/v1", "MR_CODE_MODEL=local", "MR_CODE_API_KEY=test")
	keys, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var screen bytes.Buffer
	cmd.Stdout = writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return screen.Write(p)
	})
	seen := func() string {
		mu.Lock()
		defer mu.Unlock()
		return screen.String()
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for !strings.Contains(seen(), "╰") && ctx.Err() == nil {
		time.Sleep(20 * time.Millisecond)
	}
	for _, key := range []string{"/quit", "\r"} {
		time.Sleep(200 * time.Millisecond)
		_, _ = io.WriteString(keys, key)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("it did not start and quit: %v\n%q", err, seen())
	}
	return seen()
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
