package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// window is what one open Mr. Code window says about itself, so the others
// see every window at a glance.
type window struct {
	PID   int       `json:"pid"`
	Root  string    `json:"root"`
	Chat  string    `json:"chat"`
	State string    `json:"state"`
	Since time.Time `json:"since"`
}

// windowsLook is how often a window looks at the others while there are
// any; alone, it never wakes for them.
const windowsLook = 5 * time.Second

type windowsMsg struct{}

func windowsDir() string { return filepath.Join(filepath.Dir(settingsPath()), "windows") }

// openWindow says this window is open: its state file, and a lock it holds
// while it runs, so a window that ended without a word is known.
func (m *model) openWindow() {
	dir := windowsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	base := filepath.Join(dir, strconv.Itoa(os.Getpid()))
	lock, err := os.OpenFile(base+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return
	}
	if lockWorkFile(lock.Fd()) != nil {
		lock.Close()
		return
	}
	m.windowLock = lock
	m.sayWindow()
}

// closeWindow takes this window off the list.
func (m *model) closeWindow() {
	if m.windowLock == nil {
		return
	}
	base := strings.TrimSuffix(m.windowLock.Name(), ".lock")
	_ = os.Remove(base + ".json")
	m.windowLock.Close()
	_ = os.Remove(base + ".lock")
	m.windowLock = nil
}

func (m *model) windowState() string {
	switch {
	case m.pending != nil || m.planReviewOpen():
		return "waits for you"
	case m.busy || m.working:
		return "working"
	case m.turnStopped:
		return "stopped"
	}
	return "ready"
}

// sayWindow writes this window's state when it changed.
func (m *model) sayWindow() {
	if m.windowLock == nil {
		return
	}
	chat := ""
	if m.sessionPath != "" {
		chat, _ = readName(strings.TrimSuffix(m.sessionPath, ".json") + ".name")
	}
	state := m.windowState()
	if state == m.windowSaid.State && chat == m.windowSaid.Chat && m.root == m.windowSaid.Root {
		return
	}
	m.windowSaid = window{PID: os.Getpid(), Root: m.root, Chat: chat, State: state, Since: time.Now()}
	data, _ := json.Marshal(m.windowSaid)
	_ = writeState(strings.TrimSuffix(m.windowLock.Name(), ".lock")+".json", data, false)
}

// otherWindows reads the other open windows. A window whose lock is free has
// ended, however it ended, and is taken off the list. Only a window that
// said it is open looks.
func (m *model) otherWindows() []window {
	if m.windowLock == nil {
		return nil
	}
	dir := filepath.Dir(m.windowLock.Name())
	entries, _ := os.ReadDir(dir)
	var found []window
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".lock")
		if !ok || name == strconv.Itoa(os.Getpid()) {
			continue
		}
		base := filepath.Join(dir, name)
		if lock, err := os.OpenFile(base+".lock", os.O_RDWR, 0o600); err == nil {
			if lockWorkFile(lock.Fd()) == nil {
				_ = os.Remove(base + ".json")
				lock.Close()
				_ = os.Remove(base + ".lock")
				continue
			}
			lock.Close()
		}
		var w window
		if data, err := os.ReadFile(base + ".json"); err == nil && json.Unmarshal(data, &w) == nil {
			found = append(found, w)
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].Since.After(found[j].Since) })
	return found
}

// lookAtWindows tells the owner when another window starts waiting for them
// or stops, and looks again while there are others.
func (m *model) lookAtWindows() tea.Cmd {
	if m.windowLock == nil {
		return nil
	}
	others := m.otherWindows()
	if m.windowsSeen == nil && !m.launch {
		for _, w := range others {
			if samePath(w.Root, m.root) {
				m.addBlock("notice", "Another window", "Another window works in this folder too. /worktree gives this window a separate copy, so the two never change the same files.")
				break
			}
		}
	}
	seen := map[int]string{}
	for _, w := range others {
		seen[w.PID] = w.State
		if before, known := m.windowsSeen[w.PID]; (known || m.windowsSeen != nil) && before != w.State && (w.State == "waits for you" || w.State == "stopped") {
			// The window itself rings; here it only shows, so one card is
			// one bell, however many windows are open.
			m.status = windowName(w) + " " + w.State + " · /windows"
		}
	}
	m.windowsSeen = seen
	if len(others) == 0 || m.windowsLooking {
		return nil
	}
	m.windowsLooking = true
	return tea.Tick(windowsLook, func(time.Time) tea.Msg { return windowsMsg{} })
}

func windowName(w window) string {
	name := filepath.Base(w.Root)
	if _, parent, copy := copyParent(w.Root); copy {
		name = filepath.Base(parent) + " (copy " + name + ")"
	}
	if w.Chat != "" {
		name += " · " + w.Chat
	}
	return name
}

// showWindows lists every open window and what each is doing.
func (m *model) showWindows() {
	lines := []string{fmt.Sprintf("This window: %s · %s", windowName(window{Root: m.root, Chat: m.windowSaid.Chat}), m.windowState())}
	for _, w := range m.otherWindows() {
		lines = append(lines, fmt.Sprintf("%s · %s for %s", windowName(w), w.State, time.Since(w.Since).Round(time.Second)))
	}
	if len(lines) == 1 {
		lines = append(lines, "No other Mr. Code window is open.")
	}
	m.addBlock("notice", "Windows", strings.Join(lines, "\n"))
}
