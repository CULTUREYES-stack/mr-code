package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// /doctor names each leftover with its size and /doctor clean removes those
// and nothing else: a live project's chat stays.
func TestDoctorFindsAndCleansOnlyLeftovers(t *testing.T) {
	ownSettings(t)
	home, _ := os.UserHomeDir()
	config, _ := os.UserConfigDir()
	boxes := filepath.Join(config, "mrcode", "projects")
	write := func(path, text string, old bool) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if old {
			past := time.Now().Add(-30 * 24 * time.Hour)
			_ = os.Chtimes(path, past, past)
			_ = os.Chtimes(filepath.Dir(path), past, past)
		}
	}
	homeBox := filepath.Join(boxes, fmt.Sprintf("%x", sha256.Sum256([]byte(home))))
	write(filepath.Join(homeBox, "blueprint-draft.md"), "old plan", false)
	write(filepath.Join(home, ".mrcode", "artifacts", "output-1.txt"), "out", false)
	write(filepath.Join(home, ".mrcode", "hooks", "before"), "mine", false)
	write(filepath.Join(boxes, "gone", "folder"), filepath.Join(t.TempDir(), "deleted"), false)
	write(filepath.Join(boxes, "empty", "mrcode.log"), "log", true)
	write(filepath.Join(boxes, "work", "session-1.json"), "[]", true)
	write(filepath.Join(config, "mrcode", "verify", "run-1", "x"), "x", false)

	m := testModel()
	m.root = t.TempDir()
	m.stateDir = filepath.Join(boxes, "current")
	write(filepath.Join(m.stateDir, "session-2.json"), "[]", false)
	write(filepath.Join(m.stateDir, "session-3.json.draft.md"), "draft of a deleted chat", false)
	write(filepath.Join(m.root, ".mrcode", "artifacts", "output-old.txt"), "old", true)
	write(filepath.Join(m.root, ".mrcode", "artifacts", "output-new.txt"), "new", false)

	report := leftoverReport(m.leftovers())
	for _, want := range []string{"home folder, which is a launch place", "inside the home folder", "which no longer exists", "no chat, plan or settings", "Piece of a deleted chat", "older than a week", "verify run"} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
	if strings.Contains(report, filepath.Join(boxes, "work")) || strings.Contains(report, "output-new") || strings.Contains(report, "hooks") {
		t.Fatalf("report lists something in use:\n%s", report)
	}
	m.cleanLeftovers()
	for _, kept := range []string{filepath.Join(boxes, "work", "session-1.json"), filepath.Join(m.stateDir, "session-2.json"), filepath.Join(m.root, ".mrcode", "artifacts", "output-new.txt"), filepath.Join(home, ".mrcode", "hooks", "before"), filepath.Join(homeBox, "blueprint-draft.md")} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("clean removed %s", kept)
		}
	}
	if left, _ := removable(m.leftovers()); len(left) != 0 {
		t.Fatalf("clean left %v", left)
	}
}

// A chat is named from its meaning by the model; the owner's /rename stays.
func TestChatIsNamedFromItsMeaning(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"\"Recipe app: offline sync\"\nextra"}}]}`)
		fmt.Fprintln(w, "data: [DONE]")
	}))
	defer server.Close()
	client, err := openai.New(openai.Config{BaseURL: server.URL, Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	m := testModel()
	m.client, m.stateDir = client, t.TempDir()
	m.sessionPath = filepath.Join(m.stateDir, "session-1.json")
	m.messages = []provider.Message{{Role: "user", Content: "can you make my recipes work without internet"}, {Role: "assistant", Content: "Yes."}}
	m.maybeName()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if name, _ := readName(filepath.Join(m.stateDir, "session-1.name")); name == "Recipe app: offline sync" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the chat was not named")
		}
		time.Sleep(20 * time.Millisecond)
	}
	m.handleRename("/rename My recipes")
	m.messages = append(m.messages, provider.Message{Role: "user", Content: "b"}, provider.Message{Role: "user", Content: "c"})
	m.maybeName()
	time.Sleep(300 * time.Millisecond)
	if name, byOwner := readName(filepath.Join(m.stateDir, "session-1.name")); name != "My recipes" || !byOwner {
		t.Fatalf("the owner's name was replaced: %q", name)
	}
}

// A hook gets the action, its detail and the output as JSON on stdin, and
// its exit code decides.
func TestHookGetsTheActionAndItsDetail(t *testing.T) {
	m := testModel()
	m.root = t.TempDir()
	m.projectTrusted = true
	hook := filepath.Join(m.root, ".mrcode", "hooks", "before")
	_ = os.MkdirAll(filepath.Dir(hook), 0700)
	_ = os.WriteFile(hook, []byte(byShell("input=$(cat)\ncase \"$input\" in *secret.txt*) echo \"no: $MRCODE_ACTION\"; exit 1;; esac\n",
		"if ([Console]::In.ReadToEnd() -like '*secret.txt*') { \"no: $env:MRCODE_ACTION\"; exit 1 }\n")), 0700)
	m.stateDir = t.TempDir()
	_ = m.setTrust(true)
	if ok, said := m.runHook("before", "edit file", "path: secret.txt", ""); ok || !strings.Contains(said, "no: edit file") {
		t.Fatalf("hook did not see the action and detail: %v %q", ok, said)
	}
	if ok, _ := m.runHook("before", "edit file", "path: main.go", ""); !ok {
		t.Fatal("hook blocked an allowed edit")
	}
}

// The log starts over past its limit and keeps one previous file.
func TestLogRotates(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "mrcode.log"), make([]byte, (logMB<<20)+1), 0600)
	defer func() { logPath = "" }()
	openLog(dir)
	logEvent("session", "start", nil)
	if info, err := os.Stat(filepath.Join(dir, "mrcode.log")); err != nil || info.Size() > 1024 {
		t.Fatal("the log did not start over")
	}
	if _, err := os.Stat(filepath.Join(dir, "mrcode.log.1")); err != nil {
		t.Fatal("the previous log was not kept")
	}
}

// Approving a plan names the chat after it; a later guess does not replace
// it, and a name the owner chose is never replaced.
func TestApprovedPlanNamesTheChat(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.sessionPath = filepath.Join(m.stateDir, "session-1.json")
	m.nameFromPlan([]byte("# Notes command line tool\n\n- [ ] **1** x"))
	name, _ := readName(filepath.Join(m.stateDir, "session-1.name"))
	if name != "Notes command line tool" || !nameKept(filepath.Join(m.stateDir, "session-1.name")) {
		t.Fatalf("plan name = %q", name)
	}
	_ = os.WriteFile(filepath.Join(m.stateDir, "session-1.name"), []byte("Mine\nowner"), 0600)
	m.nameFromPlan([]byte("# Other"))
	if name, _ := readName(filepath.Join(m.stateDir, "session-1.name")); name != "Mine" {
		t.Fatalf("the owner's name was replaced: %q", name)
	}
}

// The model chosen in one project is where a new project starts; a project's
// own choice is kept.
func TestLastModelIsANewProjectsStart(t *testing.T) {
	ownSettings(t)
	a := testModel()
	a.stateDir, a.baseURL, a.modelName = t.TempDir(), openRouterURL, "maker/model-a"
	if err := a.saveProvider(); err != nil {
		t.Fatal(err)
	}
	b := testModel()
	b.stateDir = t.TempDir()
	if got := b.startupProvider(); got.Model != "maker/model-a" || got.BaseURL != openRouterURL {
		t.Fatalf("a new project started with %+v", got)
	}
	b.baseURL, b.modelName = openRouterURL, "maker/model-b"
	_ = b.saveProvider()
	a.modelName = ""
	if got := a.startupProvider(); got.Model != "maker/model-a" {
		t.Fatalf("a project lost its own choice: %+v", got)
	}
}

// In the home folder the model is told the projects the owner has worked on,
// newest first, with each one's latest chat name; a folder that is gone is not.
func TestHomeKnowsTheOwnersProjects(t *testing.T) {
	ownSettings(t)
	config, _ := os.UserConfigDir()
	older, newer := t.TempDir(), t.TempDir()
	for i, folder := range []string{older, newer, filepath.Join(t.TempDir(), "gone")} {
		box := filepath.Join(config, "mrcode", "projects", fmt.Sprintf("box%d", i))
		_ = os.MkdirAll(box, 0700)
		_ = os.WriteFile(filepath.Join(box, "folder"), []byte(folder), 0600)
		session := filepath.Join(box, "session-1.json")
		_ = os.WriteFile(session, []byte("[]"), 0600)
		_ = os.WriteFile(filepath.Join(box, "session-1.name"), []byte(fmt.Sprintf("chat %d\nplan", i)), 0600)
		at := time.Now().Add(time.Duration(i-3) * time.Hour)
		_ = os.Chtimes(session, at, at)
	}
	got := knownProjects(10)
	if len(got) != 2 || !strings.HasPrefix(got[0], newer) || !strings.Contains(got[0], "latest chat: chat 1") || !strings.HasPrefix(got[1], older) {
		t.Fatalf("known projects: %q", got)
	}
}

// Every limit is a setting: /settings changes one, it is kept for the next
// start, "default" puts it back, and a wrong name or value is said plainly.
func TestEveryLimitIsASetting(t *testing.T) {
	ownSettings(t)
	m := testModel()
	defer func() {
		_ = setSetting("tries_per_task", 0)
		_ = setSetting("search_matches", 200)
		_ = os.Remove(settingsPath())
	}()
	m.handleSettings(strings.Fields("/settings tries_per_task 5"))
	m.handleSettings(strings.Fields("/settings search_matches 1000"))
	if maxTries != 5 || tools.Limits.SearchMatches != 1000 {
		t.Fatalf("not applied: %d %d", maxTries, tools.Limits.SearchMatches)
	}
	maxTries, tools.Limits.SearchMatches = 2, 200
	if note := loadSettings(); note != "" || maxTries != 5 || tools.Limits.SearchMatches != 1000 {
		t.Fatalf("not kept: %q %d", note, maxTries)
	}
	m.handleSettings(strings.Fields("/settings tries_per_task 0"))
	if maxTries != 0 {
		t.Fatal("0 = never set aside was refused")
	}
	m.handleSettings(strings.Fields("/settings search_matches 0"))
	m.handleSettings(strings.Fields("/settings no_such 3"))
	last := m.blocks[len(m.blocks)-1].body + m.blocks[len(m.blocks)-2].body
	if tools.Limits.SearchMatches != 1000 || !strings.Contains(last, "must be 1 or more") || !strings.Contains(last, "no_such is not a setting") {
		t.Fatalf("bad input was not named: %q", last)
	}
	m.handleSettings(strings.Fields("/settings tries_per_task default"))
	m.handleSettings([]string{"/settings"})
	var list []string
	for _, item := range m.menu.items {
		list = append(list, item.label)
	}
	if maxTries != 0 || !strings.Contains(strings.Join(list, "\n"), "tries_per_task = never set aside") || !strings.Contains(strings.Join(list, "\n"), "search_matches = 1000") {
		t.Fatalf("list:\n%s", strings.Join(list, "\n"))
	}
}

// Settings are picked from lists: a setting, then a value from the offered
// ones or a typed number. Nothing has to be spelled.
func TestSettingsArePickedFromLists(t *testing.T) {
	m := testModel()
	defer func() { _ = setSetting("tries_per_task", 0); _ = os.Remove(settingsPath()) }()
	press := func(keys ...string) {
		for _, k := range keys {
			msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
			switch k {
			case "enter":
				msg = tea.KeyMsg{Type: tea.KeyEnter}
			case "down":
				msg = tea.KeyMsg{Type: tea.KeyDown}
			case "esc":
				msg = tea.KeyMsg{Type: tea.KeyEsc}
			}
			m.updateMenu(msg)
		}
	}
	m.settingsMenu()
	press("t", "r", "i", "e", "s", "enter")
	if m.menu == nil || !strings.HasPrefix(m.menu.title, "tries_per_task") {
		t.Fatalf("typing narrowed to the wrong setting: %+v", m.menu)
	}
	labels := ""
	for _, item := range m.menu.items {
		labels += item.label + "|"
	}
	if !strings.Contains(labels, "0 — never set aside|") || !strings.Contains(labels, "|3|") {
		t.Fatalf("values offered: %s", labels)
	}
	press("7", "enter")
	if maxTries != 7 {
		t.Fatalf("a typed number was not used: %d", maxTries)
	}
	m.settingsMenu()
	press("t", "r", "i", "e", "s", "enter", "esc")
	if m.menu == nil || m.menu.title != "Settings" {
		t.Fatalf("Esc did not go back to the settings list: %+v", m.menu)
	}
}

// Bare commands with choices open a list instead of asking for words.
func TestCommandsWithChoicesOpenAList(t *testing.T) {
	for _, command := range []string{"/settings", "/theme", "/mouse", "/activity", "/mode", "/auto", "/permissions", "/rules", "/rewind", "/trust", "/memory", "/instructions"} {
		m := testModel()
		m.runCommand(command)
		if m.menu == nil || len(m.menu.items) == 0 {
			t.Fatalf("%s opened no list", command)
		}
	}
}

// "Allow file changes" lets edits go ahead and still asks for commands;
// "for this session" holds until Mr. Code closes and is never saved.
func TestPermissionModesAndSessionAllow(t *testing.T) {
	ownSettings(t) // the level it saves stays its own
	m := testModel()
	m.stateDir = t.TempDir()
	m.handleAuto([]string{"/permissions", "edits"})
	if m.permissionMode != "edits" {
		t.Fatal("edits mode not set")
	}
	m.width, m.height = 90, 30
	m.pending = &approvalMsg{prompt: "Run command\nCommand: go test ./...", answer: make(chan bool, 1), tool: "run command", rule: "go test", rules: []string{"go test"}}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
	if allowed, found := m.checkRule("run command", "go test ./..."); !found || allowed != "allow" {
		t.Fatalf("session rule not used: %q %v", allowed, found)
	}
	if len(m.loadRules()) != 0 {
		t.Fatal("a session rule was saved")
	}
}

// On approval the session's model names the chat from the plan and the talk,
// knowing the project's other chat names so the new name sets this one apart.
func TestModelNamesTheChatKnowingTheOthers(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.sessionPath = filepath.Join(m.stateDir, "session-2.json")
	_ = os.WriteFile(filepath.Join(m.stateDir, "session-1.name"), []byte("Tiny dated note tool\nplan"), 0600)
	asked := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked <- string(body)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"Search notes by word"}}]}`)
		fmt.Fprintln(w, "data: [DONE]")
	}))
	defer server.Close()
	m.client, _ = openai.New(openai.Config{BaseURL: server.URL, Model: "m"})
	m.modelName = "m"
	m.messages = []provider.Message{{Role: "user", Content: "add a search command"}}
	m.nameFromPlan([]byte("# note — add search\n- [ ] **1** search"))
	var sent struct {
		Messages []struct{ Content string } `json:"messages"`
	}
	_ = json.Unmarshal([]byte(<-asked), &sent)
	request := sent.Messages[len(sent.Messages)-1].Content
	if !strings.Contains(request, "- Tiny dated note tool") || !strings.Contains(request, "# note — add search") || !strings.Contains(request, "[owner] add a search command") {
		t.Fatalf("the model was not given what it needs:\n%s", request)
	}
	path := filepath.Join(m.stateDir, "session-2.name")
	for i := 0; i < 100; i++ {
		if name, _ := readName(path); name != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if name, _ := readName(path); name != "Search notes by word" || !nameKept(path) {
		t.Fatalf("name = %q", name)
	}
}

// Shift+Tab steps ask → file changes → all that can be undone → trusted → ask.
func TestShiftTabStepsThroughPermissions(t *testing.T) {
	m := testModel()
	var seen []string
	for i := 0; i < 4; i++ {
		m.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
		seen = append(seen, m.permissionMode)
	}
	if strings.Join(seen, ",") != "edits,auto,trusted," {
		t.Fatalf("modes: %q", seen)
	}
}

// Typing "/" in an open list leaves it for a command.
func TestSlashInAListStartsACommand(t *testing.T) {
	m := testModel()
	m.settingsMenu()
	m.updateMenu(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if m.menu != nil || m.input.Value() != "/" {
		t.Fatalf("menu=%v input=%q", m.menu != nil, m.input.Value())
	} // Typed fast or pasted, the command arrives whole and is kept whole.
	m.settingsMenu()
	m.updateMenu(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/mcp")})
	if m.menu != nil || m.input.Value() != "/mcp" {
		t.Fatalf("menu=%v input=%q", m.menu != nil, m.input.Value())
	}
}

// Typing a message while a short list of answers is open keeps every letter.
func TestTypingIntoAShortListKeepsTheText(t *testing.T) {
	m := testModel()
	m.trustMenu()
	for _, r := range "add a line" {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
		if r == ' ' {
			msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
		}
		if m.menu != nil {
			m.updateMenu(msg)
		} else {
			m.Update(msg)
		}
	}
	if m.menu != nil || m.input.Value() != "add a line" {
		t.Fatalf("menu open=%v input=%q", m.menu != nil, m.input.Value())
	}
}

// /permissions → Commands sets each command before the work asks: ask each
// time, always allow, or never allow, and a command not listed is added by
// typing it. The approval path uses what was chosen.
func TestCommandsListSetsEachCommand(t *testing.T) {
	ownSettings(t)
	m := testModel()
	m.stateDir = t.TempDir()
	press := func(keys ...string) {
		for _, k := range keys {
			msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
			switch k {
			case "enter":
				msg = tea.KeyMsg{Type: tea.KeyEnter}
			case "down":
				msg = tea.KeyMsg{Type: tea.KeyDown}
			}
			m.Update(msg)
		}
	}
	choose := func(command, choice string) {
		m.runCommand("/permissions")
		press("C", "o", "m", "m", "a", "n", "d", "s", "enter")
		for _, r := range command {
			press(string(r))
		}
		press("enter")
		if m.menu == nil || m.menu.title != command {
			t.Fatalf("%s did not open its choices: %+v", command, m.menu)
		}
		for _, r := range choice {
			press(string(r))
		}
		press("enter")
	}
	choose("git status", "Always")
	choose("git push", "Never")
	choose("terraform plan", "Always")
	cases := map[string]string{
		"Command: git status --short":   "allow",
		"Command: git push origin main": "deny",
		"Command: terraform plan":       "allow",
		"Command: git commit -m x":      "",
	}
	for detail, want := range cases {
		if got, _ := m.checkRule("run command", detail); got != want {
			t.Errorf("%s: got %q, want %q", detail, got, want)
		}
	}
	labels := ""
	for _, item := range m.menu.items {
		labels += item.label + " = " + item.detail + "|"
	}
	if !strings.Contains(labels, "git status = always allowed · every project|") || !strings.Contains(labels, "git push = never allowed · every project|") || !strings.Contains(labels, "terraform plan = always allowed · every project|") {
		t.Fatalf("the list does not show the choices: %s", labels)
	}
	m.sessionRules = append(m.sessionRules, approvalRule{Tool: "run command", Pattern: "make", Action: "allow"})
	m.commandsMenu()
	if !slices.ContainsFunc(m.menu.items, func(item menuItem) bool { return item.label == "make" && item.detail == "allowed for this session" }) {
		t.Fatal("a session answer does not show in the list")
	}
	choose("git status", "Ask")
	if got, _ := m.checkRule("run command", "Command: git status"); got != "" {
		t.Fatalf("ask each time left a rule: %q", got)
	}
}

// A hook runs only as it was when the project was trusted. A hook written or
// changed later, by a command or an edit, does not run and the owner is told;
// trusting the project again runs it.
func TestChangedHookDoesNotRunUntilTrustedAgain(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	m.projectTrusted = true
	var told []string
	m.notify = func(text string) { told = append(told, text) }
	marker := filepath.Join(t.TempDir(), "ran")
	hook := filepath.Join(m.root, ".mrcode", "hooks", "after")
	_ = os.MkdirAll(filepath.Dir(hook), 0700)
	_ = m.setTrust(true)
	_ = os.WriteFile(hook, []byte(byShell("touch "+marker, "New-Item -ItemType File '"+marker+"'")+"\n"), 0700)
	m.runHook("after", "run command", "ls", "")
	m.runHook("after", "run command", "ls", "")
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a hook written after trust ran")
	}
	if len(told) != 1 || !strings.Contains(told[0], "/trust") {
		t.Fatalf("the owner was not told once: %q", told)
	}
	_ = m.setTrust(true)
	m.runHook("after", "run command", "ls", "")
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("the hook did not run after the project was trusted again")
	}
	_ = os.WriteFile(hook, []byte("echo other\n"), 0700)
	m.runHook("after", "run command", "ls", "")
	if len(told) != 2 {
		t.Fatalf("a second change was not told: %q", told)
	}
}

// Each permission level lets through only what it says on the list.
func TestPermissionLevelsAllowOnlyWhatTheySay(t *testing.T) {
	m := testModel()
	steps := []struct{ action, detail string }{
		{"edit file", "Path: a.go"},
		{"run command", "Command: go test ./..."},
		{"run command", "Command: git push origin main"},
		{"run command", "Command: npm publish"},
		{"mcp · github.create_issue", "{}"},
		// Git that talks to a remote runs outside the sandbox: its first yes
		// is the owner's below trusted.
		{"run command", "Command: git fetch origin\n" + tools.OutsideSandboxLine},
	}
	for mode, want := range map[string][]bool{
		"":        {false, false, false, false, false, false},
		"edits":   {true, false, false, false, false, false},
		"auto":    {true, true, false, false, false, false},
		"trusted": {true, true, true, true, true, true},
	} {
		m.permissionMode = mode
		for i, step := range steps {
			if got := m.modeAllows(step.action, step.detail); got != want[i] {
				t.Errorf("mode %q, %s %s: allowed=%v, want %v", mode, step.action, step.detail, got, want[i])
			}
		}
	}
}

// A project whose folder is away (renamed, moved, on a drive that is not
// connected) keeps everything the owner made in it.
func TestDoctorPreservesMissingProjects(t *testing.T) {
	home := t.TempDir()
	useHome(t.Setenv, home)
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	boxes := filepath.Join(config, "mrcode", "projects")
	past := time.Now().Add(-30 * 24 * time.Hour)
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(path, past, past)
		_ = os.Chtimes(filepath.Dir(path), past, past)
	}
	away := filepath.Join(home, "renamed")
	kept := map[string]string{}
	keep := func(path, text string) { write(path, text); kept[path] = text }
	// One kind of the owner's state in each box whose folder is away.
	for name, text := range map[string]string{
		"session-1.json": "[]", "session-1.json.draft.md": "a draft", "blueprint.md": "a plan", "plan.json": "{}",
		"jobs/p/run-1.json": "proof", "closed/p/plan.json": "closed", "checkpoints/steps.json": "undo", "rules.json": "[]", "trusted": "yes",
	} {
		box := filepath.Join(boxes, "away-"+strings.NewReplacer("/", "-", ".", "-").Replace(name))
		keep(filepath.Join(box, filepath.FromSlash(name)), text)
		keep(filepath.Join(box, "folder"), away)
	}
	keep(filepath.Join(boxes, "volume", "folder"), filepath.Join(home, "Volumes", "Disk", "shop"))
	keep(filepath.Join(boxes, "volume", "session-2.json"), "[1]")
	homeBox := filepath.Join(boxes, fmt.Sprintf("%x", sha256.Sum256([]byte(home))))
	keep(filepath.Join(homeBox, "session-3.json"), "[2]")
	live := t.TempDir()
	keep(filepath.Join(boxes, "live", "folder"), live)
	keep(filepath.Join(boxes, "live", "session-4.json"), "[3]")

	m := testModel()
	m.root, m.stateDir = t.TempDir(), filepath.Join(boxes, "current")
	keep(filepath.Join(m.stateDir, "session-5.json"), "[4]")
	expired := filepath.Join(m.root, ".mrcode", "artifacts", "output-old.txt")
	write(expired, "old")
	write(filepath.Join(boxes, "empty", "folder"), away)
	write(filepath.Join(boxes, "empty", "mrcode.log"), "log")

	report := leftoverReport(m.leftovers())
	if !strings.Contains(report, "Kept") || !strings.Contains(report, away) {
		t.Errorf("the report does not say what is kept:\n%s", report)
	}
	// Work that appears between the report and the cleaning is kept too.
	found := m.leftovers()
	late := filepath.Join(boxes, "empty", "session-9.json")
	keep(late, "[9]")
	kept[filepath.Join(boxes, "empty", "folder")] = away
	if said := removeLeftovers(found); !strings.Contains(said, "Removed 1 leftover ") {
		t.Errorf("counted what it did not remove: %s", said)
	}
	_ = os.Remove(late)
	delete(kept, late)
	delete(kept, filepath.Join(boxes, "empty", "folder"))
	_ = os.Chtimes(filepath.Join(boxes, "empty"), past, past)

	m.runCommandNow("/doctor clean")
	for path, text := range kept {
		if data, err := os.ReadFile(path); err != nil || string(data) != text {
			t.Errorf("lost %s: %v", path, err)
		}
	}
	for _, gone := range []string{expired, filepath.Join(boxes, "empty")} {
		if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("not cleaned: %s", gone)
		}
	}
}

// The numbers the running work uses do not change under it: typed, reset or
// picked, a change waits, and nothing is saved until the work is done.
func TestSettingsDuringWork(t *testing.T) {
	ownSettings(t)
	m, _ := workerModel(t, "- [ ] **1** first\n  touches a.txt\n  scope: x\n  check: git hash-object a.txt")
	plan := m.readSpec()
	defer func() { _ = setSetting("tries_per_task", 0); _ = os.Remove(settingsPath()) }()
	m.handleSettings(strings.Fields("/settings tries_per_task 3"))
	saved, err := os.ReadFile(settingsPath())
	if err != nil || maxTries != 3 {
		t.Fatal(maxTries, err)
	}
	ways := map[string]func(){
		"typed": func() { m.handleSettings(strings.Fields("/settings tries_per_task 9")) },
		"reset": func() { m.handleSettings(strings.Fields("/settings tries_per_task default")) },
		"picked": func() {
			m.settingMenu(findSetting("tries_per_task"))
			for _, item := range m.menu.items {
				if strings.HasPrefix(item.label, "20") {
					item.pick(m)
				}
			}
		},
		"typed in the list": func() { m.settingMenu(findSetting("tries_per_task")); m.menu.number(m, 8) },
	}
	for name, change := range ways {
		for _, state := range []*bool{&m.busy, &m.working} {
			*state = true
			evaluated := make(chan struct{})
			go func() {
				defer close(evaluated)
				for range 20 {
					_, _ = m.evaluateSpec(context.Background(), plan)
				}
			}()
			change()
			<-evaluated
			*state = false
			now, _ := os.ReadFile(settingsPath())
			if maxTries != 3 || string(now) != string(saved) {
				t.Fatalf("%s while working: tries=%d, file=%s", name, maxTries, now)
			}
			if said := m.blocks[len(m.blocks)-1].title; !strings.Contains(said, "waits for the work") {
				t.Fatalf("%s while working was not explained: %s", name, said)
			}
		}
	}
	// Reading them works while the work runs.
	m.busy = true
	m.menu = nil
	m.handleSettings([]string{"/settings"})
	if m.menu == nil {
		t.Fatal("/settings could not be read while working")
	}

	// A board refresh started by the work may still run when it ends.
	_, cmd := m.Update(streamMsg(uiEvent{kind: "result", call: provider.ToolCall{Name: "write_file"}}))
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("no board refresh was started: %T", batch)
	}
	m.busy = false
	late := make(chan tea.Msg, 1)
	go func() { late <- batch[1]() }()
	m.handleSettings(strings.Fields("/settings tries_per_task 5"))
	if _, ok := (<-late).(orchestraProofMsg); !ok {
		t.Fatal("the late refresh did not finish")
	}
	if maxTries != 5 {
		t.Fatalf("idle change not used: %d", maxTries)
	}
	maxTries = 2
	if note := loadSettings(); note != "" || maxTries != 5 {
		t.Fatalf("idle change not kept: %q %d", note, maxTries)
	}
}

// A read that failed leaves its reason in the log; what a command printed
// never goes there.
func TestAFailedReadLeavesItsReason(t *testing.T) {
	said := agent.ToolResult{Content: "blocked: protected file.\nmore", IsError: true}
	if err := failedRead("read_file", said); err == nil || !strings.Contains(err.Error(), "blocked: protected file") {
		t.Fatalf("no reason: %v", err)
	}
	for _, name := range []string{"run_command", "shell_output"} {
		if err := failedRead(name, said); err != nil {
			t.Fatalf("a command's words went to the log: %s: %v", name, err)
		}
	}
}
