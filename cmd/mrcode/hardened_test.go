package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// A word of many thousand letters, such as a pasted picture, is drawn whole
// and does not hold up the chat.
func TestAVeryLongWordIsDrawnWholeAndFast(t *testing.T) {
	word := strings.Repeat("abcdefghij", 6000)
	start := time.Now()
	out := ansi.Strip(renderMarkdown("Before\n\n"+word+"\n\nafter `"+word+"` end", 100))
	if took := time.Since(start); took > 30*time.Second {
		t.Fatalf("drawing took %s", took)
	}
	if got := strings.Count(strings.Join(strings.Fields(out), ""), "abcdefghij"); got != 12000 {
		t.Fatalf("%d of 12000 pieces are there", got)
	}
}

// What Mr. Code kept of the owner's other projects asks before it is read, at
// every level but trusted, like their chats with other agents. This
// project's own record does not.
func TestAnotherProjectsChatAsks(t *testing.T) {
	m, _ := workerModel(t, "")
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(config, "mrcode")
	box := filepath.Join(state, "projects", "deadbeef")
	other := filepath.Join(box, "session-1.json")
	for _, file := range []string{other, filepath.Join(box, "provider.json"), filepath.Join(state, "mcps", "deadbeef.json")} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("their words"), 0600); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(file) })
	}
	asked := 0
	m.project.Trusted = func() bool { return m.permissionMode == "trusted" }
	m.project.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
		if m.decide(action, detail) == "allow" {
			return true, nil
		}
		if action == tools.ReadChatsAction {
			asked++
		}
		return action == tools.ReadFolderAction, nil
	}
	call := func(name string, args map[string]any) string {
		raw, _ := json.Marshal(args)
		for _, tool := range m.project.Tools() {
			if tool.Spec().Name == name {
				result, err := tool.Call(context.Background(), raw)
				return fmt.Sprint(result.Content, err)
			}
		}
		t.Fatal("no tool " + name)
		return ""
	}
	// Trusted goes ahead with no card, and what it opened closes with it.
	for _, step := range []struct {
		level string
		want  int
	}{{"", 1}, {"auto", 1}, {"trusted", 0}, {"auto", 1}, {"", 1}} {
		m.permissionMode, asked = step.level, 0
		out := call("read_file", map[string]any{"path": other})
		if shown := strings.Contains(out, "their words"); asked != step.want || shown != (step.level == "trusted") {
			t.Errorf("%q: asked %d, shown %t: %s", step.level, asked, shown, out)
		}
	}
	// A search or a list above them does not bring them in.
	m.permissionMode = "auto"
	for _, above := range []string{state, config} {
		if out := call("search_files", map[string]any{"query": "their words", "path": above}); strings.Contains(out, "session-1") || strings.Contains(out, "deadbeef") {
			t.Errorf("a search in %s: %s", above, out)
		}
		if out := call("list_files", map[string]any{"path": above}); strings.Contains(out, "session-1") {
			t.Errorf("a list of %s: %s", above, out)
		}
	}
	// A saved key is no chat: no level reads one.
	m.permissionMode = "trusted"
	for _, file := range []string{filepath.Join(box, "provider.json"), filepath.Join(state, "mcps", "deadbeef.json")} {
		if out := call("read_file", map[string]any{"path": file}); strings.Contains(out, "their words") {
			t.Errorf("%s was read: %s", file, out)
		}
	}
}

// Every kind of work on a plan carries the tool that tries to break it, a
// rule against everything included, and the owner's own command never closes
// a plan.
func TestNoWayToCloseAPlanSkipsTheTries(t *testing.T) {
	m, _, _ := noteDone(t)
	m.project.Never = func(string) bool { return true }
	if !slices.ContainsFunc(m.workToolset(), func(tool agent.Tool) bool { return tool.Spec().Name == tryTool }) {
		t.Fatal("work has no way to try to break it")
	}
	was := m.readSpec().ID
	m.runShell("!git hash-object a.txt")()
	<-m.streamQueue
	if done := (<-m.streamQueue).(turnDoneMsg); done.board.Closed || m.readSpec().ID != was {
		t.Fatalf("the owner's command closed the plan: %+v", done.board)
	}
}

// A try that would pass with no work at all is no try.
func TestATryLooksAtTheWork(t *testing.T) {
	for command, looks := range map[string]bool{
		"git --version":                          false,
		"echo fine":                              false,
		"git grep --no-index -q corrected a.txt": true,
		"echo https://example.com":               true, // what it reaches is not in the folder
	} {
		m, _, _ := noteDone(t)
		closed, why, _ := workToTheEnd(t, m, tryCall("Wrong word.", command), says("Done."), says("Done."), says("Done."))
		if closed != looks {
			t.Errorf("%s: closed %t, %s", command, closed, why)
		}
	}
}
