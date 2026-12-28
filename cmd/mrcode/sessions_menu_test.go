package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

func putChats(t *testing.T, box, folder string, ids ...string) {
	t.Helper()
	if err := os.MkdirAll(box, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"folder": folder, "blueprint.md": "the plan", "provider.json": "{}"}
	for _, id := range ids {
		files[id+".json"] = `[{"role":"user","content":"` + id + `"}]`
		files[id+".name"] = "Name of " + id
		files[id+".costs"] = "1"
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(box, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func pickChatRow(t *testing.T, m *model, label string) {
	t.Helper()
	if m.menu == nil {
		t.Fatalf("no list is open to pick %q", label)
	}
	for i, item := range m.menu.shown() {
		if strings.HasPrefix(item.label, label) {
			m.menu.index = i
			m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			return
		}
	}
	t.Fatalf("%q is not in the list %q", label, m.menu.title)
}

// From the home folder, where no project is open, the owner removes one chat
// and then all chats of another project: its files, plan and settings stay,
// other projects are untouched, and the emptied project leaves the list.
func TestChatsOfAnyProjectAreRemovedFromHome(t *testing.T) {
	ownSettings(t)
	projects := filepath.Join(filepath.Dir(settingsPath()), "projects")
	trial, real := filepath.Join(t.TempDir(), "trial"), filepath.Join(t.TempDir(), "real")
	for _, dir := range []string{trial, real} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(trial, "app.go"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	boxT, boxR := filepath.Join(projects, "t"), filepath.Join(projects, "r")
	putChats(t, boxT, trial, "session-1", "session-2", "session-3")
	putChats(t, boxR, real, "session-1", "session-9")
	made := testModel()
	m := &made
	m.launch, m.stateDir = true, t.TempDir()
	left := func(box string) int {
		found, _ := filepath.Glob(filepath.Join(box, "session-*"))
		return len(found)
	}

	m.runCommand("/sessions")
	pickChatRow(t, m, "trial")
	pickChatRow(t, m, "Name of session-2")
	if m.menu.items[m.menu.index].label != "Open" {
		t.Fatal("Enter does not open the chat")
	}
	pickChatRow(t, m, "Remove")
	pickChatRow(t, m, "Keep it")
	if left(boxT) != 9 {
		t.Fatal("a kept chat was removed")
	}
	m.runCommand("/resume") // the older name
	pickChatRow(t, m, "trial")
	pickChatRow(t, m, "Name of session-2")
	pickChatRow(t, m, "Remove")
	pickChatRow(t, m, "Remove the chat")
	if left(boxT) != 6 {
		t.Fatalf("one chat should be gone with its pieces: %d files left", left(boxT))
	}
	pickChatRow(t, m, "Remove all 2 chats of trial")
	pickChatRow(t, m, "Remove them")
	if found, _ := filepath.Glob(filepath.Join(boxT, "session-*.json")); len(found) != 0 || left(boxR) != 6 {
		t.Fatalf("left in trial %v, files in real %d", found, left(boxR))
	}
	for path, want := range map[string]string{filepath.Join(trial, "app.go"): "mine", filepath.Join(boxT, "blueprint.md"): "the plan"} {
		if data, _ := os.ReadFile(path); string(data) != want {
			t.Errorf("%s changed", path)
		}
	}
	for _, item := range m.menu.items {
		if item.label == "trial" {
			t.Error("the emptied project is still in the list")
		}
	}
	if m.Update(tea.KeyMsg{Type: tea.KeyEsc}); m.menu != nil {
		t.Error("Esc does not close the list")
	}
}

// Removing all keeps the chat open here and a chat open in another window. An
// older window does not say which chats it has open, so every chat of its
// project stays while it runs.
func TestAnOpenChatIsNotRemoved(t *testing.T) {
	ownSettings(t)
	projects, folder, olderFolder := filepath.Join(filepath.Dir(settingsPath()), "projects"), t.TempDir(), t.TempDir()
	box, olderBox := filepath.Join(projects, "p"), filepath.Join(projects, "o")
	putChats(t, box, folder, "session-here", "session-there", "session-free")
	putChats(t, olderBox, olderFolder, "session-a", "session-b")
	made := testModel()
	m := &made
	m.root, m.stateDir, m.sessionPath = folder, box, filepath.Join(box, "session-here.json")
	m.openWindow()
	defer m.closeWindow()
	if len(m.windowSaid.Chats) != 1 {
		t.Fatalf("this window does not say which chat is open: %+v", m.windowSaid)
	}
	other := func(pid string, said map[string]any) {
		base := filepath.Join(windowsDir(), pid)
		lock, err := os.OpenFile(base+".lock", os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { lock.Close() })
		if err := tools.LockFile(lock.Fd()); err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(said)
		if err := os.WriteFile(base+".json", data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	other("999991", map[string]any{"root": folder, "chats": []string{filepath.Join(box, "session-there.json")}})
	other("999992", map[string]any{"root": olderFolder, "chat": ""})
	other("999993", map[string]any{"root": folder, "chats": []string{}})
	exists := func(box, id string) bool {
		_, err := os.Stat(filepath.Join(box, id+".json"))
		return err == nil
	}

	m.runCommand("/sessions")
	pickChatRow(t, m, "Remove all 2 chats of this project")
	// The phone shows the same question, with Keep marked.
	if _, ask := m.remoteScreen(); ask == nil || len(ask.Rows) != 2 || ask.Rows[0].Label != "Remove them" || ask.Index != 1 {
		t.Fatalf("the phone does not ask: %+v", ask)
	}
	pickChatRow(t, m, "Remove them")
	if !exists(box, "session-here") || !exists(box, "session-there") || exists(box, "session-free") {
		t.Error("an open chat was removed, or a closed one stayed")
	}
	if told := m.blocks[len(m.blocks)-1].body; !strings.Contains(told, "Name of session-there: ") || !strings.Contains(told, "another Mr. Code window") {
		t.Errorf("the owner is not told what stayed and why: %s", told)
	}
	pickChatRow(t, m, filepath.Base(olderFolder))
	if !strings.HasPrefix(m.menu.items[m.menu.index].label, "Name of session-") {
		t.Errorf("Enter in another project's list picks %q, not a chat", m.menu.items[m.menu.index].label)
	}
	pickChatRow(t, m, "Remove all 2 chats")
	pickChatRow(t, m, "Remove them")
	if !exists(olderBox, "session-a") || !exists(olderBox, "session-b") {
		t.Error("a chat an older window may have open was removed")
	}
}
