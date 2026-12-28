package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// Every window says what it is doing; another window sees it, hears when it
// waits for the owner, and drops a window that ended without a word.
func TestWindowsSeeEachOther(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	m := testModel()
	m.root = t.TempDir()
	m.openWindow()
	defer m.closeWindow()
	if m.windowLock == nil {
		t.Fatal("this window did not say it is open")
	}
	dir := windowsDir()
	other := func(state string) {
		data, _ := json.Marshal(window{PID: 4242, Root: "/work/shop", Chat: "checkout", State: state, Since: time.Now()})
		_ = os.WriteFile(filepath.Join(dir, "4242.json"), data, 0o600)
	}
	other("working")
	held, err := os.OpenFile(filepath.Join(dir, "4242.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil || tools.LockFile(held.Fd()) != nil {
		t.Fatal("could not stand in for another window")
	}
	if m.lookAtWindows() == nil {
		t.Fatal("no second look while another window is open")
	}
	other("waits for you")
	m.windowsLooking = false
	m.lookAtWindows()
	if !strings.Contains(m.status, "shop · checkout waits for you") {
		t.Fatalf("not told: %q", m.status)
	}
	m.showWindows()
	if body := m.blocks[len(m.blocks)-1].body; !strings.Contains(body, "shop · checkout · waits for you") || !strings.Contains(body, "This window") {
		t.Fatalf("windows: %s", body)
	}
	held.Close()
	if left := m.otherWindows(); len(left) != 0 {
		t.Fatalf("an ended window still shows: %v", left)
	}
	if _, err := os.Stat(filepath.Join(dir, "4242.json")); err == nil {
		t.Fatal("an ended window was not taken off")
	}
	m.closeWindow()
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("this window left %d files", len(entries))
	}
}

// A model that never said it is open reads no other window's files.
func TestATestModelLooksAtNoWindows(t *testing.T) {
	m := testModel()
	if m.lookAtWindows() != nil || m.otherWindows() != nil {
		t.Fatal("looked without saying it is open")
	}
}
