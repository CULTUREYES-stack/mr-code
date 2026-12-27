package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fmt"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/charmbracelet/x/ansi"
	"unicode/utf8"
)

// TestShowRenderedBlocks holds what each block type shows, in order and within the window.
func TestShowRenderedBlocks(t *testing.T) {
	m := testModel()
	m.width = 76
	m.blocks = []transcriptBlock{
		{kind: "user", title: "You", body: "make the test pass", at: time.Now()},
		{kind: "assistant", title: "Mr. Code", body: "I'll run the suite first.\n\nRunning it now.", at: time.Now()},
		{kind: "tool", title: "run_command  command=go test ./...", toolState: "Done", body: "ok  \tpkg 0.2s", at: time.Now(), started: time.Now(), ended: time.Now()},
		{kind: "tool", title: "edit_file  path=main.go", toolState: "Failed", body: "ERROR: no match", at: time.Now(), started: time.Now(), ended: time.Now()},
		{kind: "notice", title: "Approval saved", body: "cmd — further steps here will not ask.", at: time.Now()},
		{kind: "notice", title: "Project diff", body: "diff --git a/x b/x\n@@ -1,2 +1,3 @@\n keep\n-old line\n+new line\n+another", at: time.Now()},
	}
	m.refreshTranscript()
	seen, last := ansi.Strip(m.transcript), -1
	for _, want := range []string{"make the test pass", "I'll run the suite first.", "Running it now.", "go test ./...", "main.go", "no match", "further steps here will not ask", "-old line", "+new line", "+another"} {
		at := strings.Index(seen, want)
		if at < 0 || at < last {
			t.Errorf("%q is missing or out of order:\n%s", want, seen)
		}
		last = max(last, at)
	}
	for _, line := range strings.Split(m.transcript, "\n") {
		if ansi.StringWidth(line) > m.width {
			t.Errorf("wider than the window: %q", ansi.Strip(line))
		}
	}
}

// Each message of the owner and of Mr. Code shows when it was written, the
// time is saved once with it, and it comes back when the chat is resumed.
// A chat saved before messages had times gets none made up.
func TestMessagesShowTheirTime(t *testing.T) {
	m := testModel()
	m.width = 76
	m.stateDir = t.TempDir()
	now := time.Now()
	m.blocks = []transcriptBlock{{kind: "assistant", title: "Mr. Code", body: "Done.", at: now}}
	m.refreshTranscript()
	if !strings.Contains(ansi.Strip(m.transcript), "Mr. Code · "+now.Format("15:04")) {
		t.Fatalf("no time beside the name:\n%s", ansi.Strip(m.transcript))
	}
	if got := messageClock(transcriptBlock{kind: "assistant", at: time.Date(2025, 3, 4, 9, 5, 0, 0, time.Local)}); got != "Mar 4 2025 09:05" {
		t.Fatalf("an older message: %q", got)
	}

	old := time.Date(2025, 3, 4, 9, 5, 0, 0, time.Local)
	m.messages = []provider.Message{{Role: "user", Content: "fix it", At: old}, {Role: "assistant", Content: "Fixed."}}
	if err := m.saveSession(m.messages); err != nil {
		t.Fatal(err)
	}
	stamped := m.messages[1].At
	if !m.messages[0].At.Equal(old) || stamped.IsZero() {
		t.Fatalf("times: %v %v", m.messages[0].At, stamped)
	}
	m.messages = append(m.messages, provider.Message{Role: "user", Content: "thanks"})
	if err := m.saveSession(m.messages); err != nil {
		t.Fatal(err)
	}
	if !m.messages[1].At.Equal(stamped) || m.messages[2].At.IsZero() {
		t.Fatal("a saved message's time changed, or a new one has none")
	}
	m.sessionPath, m.sessionDigest, m.messages = "", sessionMark{}, nil
	if err := m.resume(); err != nil {
		t.Fatal(err)
	}
	if len(m.blocks) < 2 || !m.blocks[0].at.Equal(old) || m.blocks[1].at.IsZero() {
		t.Fatalf("times not back on resume: %+v", m.blocks)
	}

	// A chat from before: its file has no times, and none are invented.
	plain := filepath.Join(m.stateDir, "session-20250101T000000.000000000-1.json")
	if err := os.WriteFile(plain, []byte(`[{"role":"user","content":"hi"},{"role":"assistant","content":"hello"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	m.sessionPath, m.sessionDigest, m.messages = "", sessionMark{}, nil
	if err := m.resume("session-20250101T000000.000000000-1"); err != nil {
		t.Fatal(err)
	}
	m.messages = append(m.messages, provider.Message{Role: "user", Content: "again"})
	if err := m.saveSession(m.messages); err != nil {
		t.Fatal(err)
	}
	if !m.messages[0].At.IsZero() || !m.messages[1].At.IsZero() || m.messages[2].At.IsZero() {
		t.Fatalf("old messages got times: %+v", m.messages)
	}
}

// A notice shows when it came, and a finished step says how and when it
// ended, in the terminal and on the phone.
func TestNoticesAndFinishedStepsShowTheirTime(t *testing.T) {
	m := testModel()
	m.width = 90
	at := time.Now()
	end := at.Add(90 * time.Second)
	m.blocks = []transcriptBlock{
		{kind: "notice", title: "Saved", body: "The plan is saved.", at: at},
		{kind: "tool", title: "Run go test", toolName: "run_command", toolState: "Done", at: at, started: at, ended: end},
		{kind: "tool", title: "Run go vet", toolName: "run_command", toolState: "Failed", at: at, started: at, ended: end},
		{kind: "notice", title: "Tip", body: "Try /help.", at: at},
	}
	m.refreshTranscript()
	screen := ansi.Strip(m.transcript)
	for _, want := range []string{"Saved · " + at.Format("15:04"), "done at " + end.Format("15:04"), "failed at " + end.Format("15:04")} {
		if !strings.Contains(screen, want) {
			t.Fatalf("missing %q:\n%s", want, screen)
		}
	}
	if strings.Contains(screen, "Tip · ") {
		t.Fatalf("a tip got a time:\n%s", screen)
	}
	got := m.remoteBlocksPayload().Blocks
	if got[0].Clock != at.Format("15:04") || got[1].Clock != "done at "+end.Format("15:04") || got[3].Clock != "" {
		t.Fatalf("phone clocks: %q %q %q", got[0].Clock, got[1].Clock, got[3].Clock)
	}
}

// With many small groups, the marked row is still on screen; Arabic is never
// cut in the middle of a letter, and a list that names one thing says one.
func TestListsAndCutsAreDrawnWhole(t *testing.T) {
	m := demoModel()
	m.height, m.width = 24, 80
	var items []menuItem
	for i := range 30 {
		items = append(items, menuItem{label: fmt.Sprint("row ", i), group: fmt.Sprint("group ", i)})
	}
	m.openMenu("Many", items)
	for at := range items {
		m.menu.index = at
		if view := ansi.Strip(m.menuView(80)); !strings.Contains(view, fmt.Sprint("❯ row ", at)) {
			t.Fatalf("row %d is marked and not shown:\n%s", at, view)
		}
	}
	arabic := strings.Repeat("مرحبا ", 40)
	for name, got := range map[string]string{"command": short(arabic), "end": tail("a"+arabic, 100), "name": cleanName(`Name: "دفتر"`)} {
		if !utf8.ValidString(got) || strings.Contains(got, `"`) {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := renderMarkdown("~~~\n```\na  b\n~~~\nafter", 60); !strings.Contains(ansi.Strip(got), "a  b") || !strings.Contains(ansi.Strip(got), "after") {
		t.Errorf("a ~~~ block: %q", got)
	}
}
