package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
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
	// Chats are the files of the chats open in it, every tab's: another
	// window does not remove them. An older window says nothing.
	Chats []string `json:"chats"`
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
	if tools.LockFile(lock.Fd()) != nil {
		tools.UnlockFile(lock)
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
	tools.UnlockFile(m.windowLock)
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
	chats := []string{}
	if m.sessionPath != "" {
		chats = append(chats, m.sessionPath)
	}
	for _, tab := range m.tabs {
		if tab.sessionPath != "" && !slices.Contains(chats, tab.sessionPath) {
			chats = append(chats, tab.sessionPath)
		}
	}
	state, since := m.windowState(), time.Now()
	if state == m.windowSaid.State && chat == m.windowSaid.Chat && m.root == m.windowSaid.Root {
		if slices.Equal(chats, m.windowSaid.Chats) {
			return
		}
		since = m.windowSaid.Since
	}
	m.windowSaid = window{PID: os.Getpid(), Root: m.root, Chat: chat, State: state, Since: since, Chats: chats}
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
			if tools.LockFile(lock.Fd()) == nil {
				_ = os.Remove(base + ".json")
				tools.UnlockFile(lock)
				_ = os.Remove(base + ".lock")
				continue
			}
			tools.UnlockFile(lock)
		}
		var w window
		if data, err := os.ReadFile(base + ".json"); err == nil && json.Unmarshal(data, &w) == nil {
			found = append(found, w)
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].Since.After(found[j].Since) })
	return found
}

// openElsewhere reports whether another window has this chat open. A window
// that does not say which chats it has may have any chat of its project.
func (m *model) openElsewhere(path string) bool {
	folder := m.root
	if data, err := os.ReadFile(filepath.Join(filepath.Dir(path), "folder")); err == nil {
		folder = strings.TrimSpace(string(data))
	}
	return slices.ContainsFunc(m.otherWindows(), func(w window) bool {
		if w.Chats == nil {
			return samePath(w.Root, folder)
		}
		return slices.ContainsFunc(w.Chats, func(open string) bool { return samePath(open, path) })
	})
}

// saidOf is what the status line says of another window, for as long as it is
// true.
type saidOf struct{ state, text string }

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
				m.status = "Another window is in this folder · /worktree"
				break
			}
		}
	}
	seen := map[int]string{}
	for _, w := range others {
		seen[w.PID] = w.State
		if before := m.windowsSeen[w.PID]; m.windowsSeen != nil && before != w.State && (w.State == "waits for you" || w.State == "stopped") {
			// The window itself rings; here it only shows, so one card is
			// one bell, however many windows are open.
			m.status = windowName(w) + " " + w.State + " · /windows"
			if m.othersSaid == nil {
				m.othersSaid = map[int]saidOf{}
			}
			m.othersSaid[w.PID] = saidOf{w.State, m.status}
		}
	}
	for pid, line := range m.othersSaid {
		if line.state != seen[pid] {
			if m.status == line.text {
				m.status = "Ready"
			}
			delete(m.othersSaid, pid)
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
