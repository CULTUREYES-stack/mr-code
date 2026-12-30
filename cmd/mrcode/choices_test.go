package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The undo preview names each file and keeps its changed lines as lines.
func TestUndoPreviewReadsAsAChange(t *testing.T) {
	m := testModel()
	m.width, m.viewport.Width = 120, 120
	m.addBlock("notice", "File history", "edit: a.py · Dec 15 07:40\nFiles it puts back: a.py\n\n✎ a.py\n@@ -1,2 +1,3 @@\n def a():\n+    return 1\n-    return 2\n")
	shown := ansi.Strip(m.transcript)
	for _, line := range []string{"✎ a.py", "+    return 1", "-    return 2"} {
		if !strings.Contains(shown, line) {
			t.Errorf("missing %q in:\n%s", line, shown)
		}
	}
}

// Words that are also names of keys stay words when they arrive at once, in
// the prompt and while a list is open.
func TestWordsThatNameKeysStayWords(t *testing.T) {
	m := testModel()
	m.input.Focus()
	for _, word := range []string{"left", "right", "up", "down", "enter", "tab", "esc", "home", "end", "backspace", "pgup"} {
		m.input.SetValue("")
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("go")})
		m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(word)})
		if got := m.input.Value(); got != "go "+word {
			t.Errorf("typed %q, got %q", "go "+word, got)
		}
	}
	m.input.SetValue("")
	picked := false
	m.openMenu("List", []menuItem{{label: "enter the room", pick: func(*model) tea.Cmd { picked = true; return nil }}})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("enter")})
	if picked {
		t.Error("the word enter picked the row")
	}
}

// A finished answer no longer says it is being written.
func TestAFinishedAnswerIsNotResponding(t *testing.T) {
	m := testModel()
	m.busy = true
	m.blocks = append(m.blocks, transcriptBlock{kind: "assistant", title: "Mr. Code", body: "Hello.", open: true})
	m.streamBlock = len(m.blocks)
	m.refreshTranscript()
	if !strings.Contains(m.transcript, "responding") {
		t.Fatal("a running answer should say responding")
	}
	m.Update(turnDoneMsg{})
	if strings.Contains(m.transcript, "responding") {
		t.Fatal("a finished answer still says responding")
	}
}

// Another terminal working on this project keeps its files and its history:
// undo, redo and clearing wait until it is done.
func TestHistoryRespectsProjectLock(t *testing.T) {
	if dir := os.Getenv("MR_CODE_TEST_HOLD_LOCK"); dir != "" {
		other := testModel()
		other.stateDir = dir
		guard, err := other.lockWork()
		if err != nil {
			t.Fatal(err)
		}
		defer guard.Close()
		fmt.Println("held")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}

	m, root := projectWithPlan(t, "")
	m.project.StateDir = m.stateDir
	m.project.ApproveCommand = func(context.Context, string, string) (bool, error) { return true, nil }
	file := filepath.Join(root, "a.txt")
	write := func(text string) {
		t.Helper()
		args, _ := json.Marshal(map[string]string{"path": "a.txt", "content": text})
		for _, tool := range m.project.Tools() {
			if tool.Spec().Name == "write_file" {
				if result, err := tool.Call(context.Background(), args); err != nil || result.IsError {
					t.Fatalf("write: %+v %v", result, err)
				}
			}
		}
	}
	has := func(want string) {
		t.Helper()
		data, _ := os.ReadFile(file)
		if string(data) != want {
			t.Fatalf("the file holds %q, want %q; said: %s", data, want, m.blocks[len(m.blocks)-1].body)
		}
	}
	hold := func() func() {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestHistoryRespectsProjectLock$")
		cmd.Env = append(os.Environ(), "MR_CODE_TEST_HOLD_LOCK="+m.stateDir)
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || strings.TrimSpace(line) != "held" {
			t.Fatalf("the other terminal did not take the lock: %q %v", line, err)
		}
		return func() { in.Close(); _ = cmd.Wait() }
	}
	// confirm picks yes in the open list.
	confirm := func() { t.Helper(); m.menu.items[0].pick(m) }
	refused := func(act string, steps int) {
		t.Helper()
		if said := m.blocks[len(m.blocks)-1].body; !strings.Contains(said, "another Mr. Code window is working") {
			t.Fatalf("%s did not refuse: %s", act, said)
		}
		if now, _ := m.project.CheckpointUsage(); now != steps {
			t.Fatalf("%s changed the history: %d steps", act, now)
		}
	}
	clearMenu := func() { t.Helper(); m.rewindChoices(); m.menu.items[3].pick(m) }

	write("one")
	write("two")
	m.rewindMenu(false)
	_, stale, _ := m.project.RewindPreview(false)
	release := hold()
	confirm()
	refused("undo from the list", 2)
	m.runCommandNow("/undo " + stale)
	refused("typed undo", 2)
	has("two")
	release()
	m.runCommandNow("/undo " + stale)
	has("one")

	_, again, _ := m.project.RewindPreview(true)
	m.rewindMenu(true)
	release = hold()
	confirm()
	refused("redo from the list", 2)
	m.runCommandNow("/redo " + again)
	refused("typed redo", 2)
	has("one")
	release()
	m.rewindMenu(true)
	confirm()
	has("two")

	clearMenu()
	release = hold()
	confirm()
	refused("clearing", 2)
	release()

	// A step made after the preview is not the one that was confirmed.
	m.rewindMenu(false)
	write("three")
	confirm()
	has("three")
	if said := m.blocks[len(m.blocks)-1].body; !strings.Contains(said, "open a fresh preview") {
		t.Fatalf("a stale confirmation: %s", said)
	}

	clearMenu()
	confirm()
	if now, _ := m.project.CheckpointUsage(); now != 0 {
		t.Fatalf("not cleared: %d steps", now)
	}
	has("three")
}

func TestUndoCommandSelection(t *testing.T) {
	m, root := projectWithPlan(t, "")
	m.project.StateDir = m.stateDir
	m.project.ApproveCommand = func(context.Context, string, string) (bool, error) { return true, nil }
	if r, err := m.project.RunCommand(t.Context(), "echo one > a.txt && echo two > b.txt", 0); err != nil || r.IsError {
		t.Fatal(r, err)
	}
	m.runCommandNow("/rewind code")
	if m.menu == nil || len(m.menu.items) != 5 || m.menu.index != 0 || !strings.Contains(m.menu.items[0].label, "Keep") {
		t.Fatal("undo should offer to keep both files first")
	}
	m.menu.items[1].pick(m)
	if _, err := os.Stat(filepath.Join(root, "a.txt")); !os.IsNotExist(err) {
		t.Fatal("first file still present", err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "b.txt")); err != nil || strings.TrimSpace(string(data)) != "two" {
		t.Fatal("unselected file changed", err)
	}
}
