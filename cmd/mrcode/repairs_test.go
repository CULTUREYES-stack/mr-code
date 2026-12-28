package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// Ctrl+C on a question or a key card answers the one who waits; it sent to a
// channel nobody made, and the window stood still for good.
func TestCtrlCOnAQuestionCancelsTheTurn(t *testing.T) {
	m := testModel()
	stopped := false
	m.busy, m.cancelTurn = true, func() { stopped = true }
	reply := make(chan string, 1)
	m.pending = &approvalMsg{prompt: "Which one?", reply: reply, options: []string{"A", "B"}}
	done := make(chan struct{})
	go func() { m.Update(tea.KeyMsg{Type: tea.KeyCtrlC}); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the window froze")
	}
	if !stopped || m.pending != nil || len(reply) != 1 || <-reply != "" {
		t.Fatalf("stopped=%t pending=%v", stopped, m.pending)
	}
}

func TestCtrlRTriesABusyProviderAgain(t *testing.T) {
	m := testModel()
	m.busy, m.modelRetry, m.retryNow = true, "Retry 1", make(chan struct{}, 1)
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlR})
	if len(m.retryNow) != 1 || m.modelRetry != "" {
		t.Fatal("Ctrl+R did not try again")
	}
}

// Two windows of a project keep their pastes apart.
func TestPastesOfTwoWindowsStayApart(t *testing.T) {
	first, second := testModel(), testModel()
	first.stateDir = t.TempDir()
	second.stateDir = first.stateDir
	one, two := strings.Repeat("one\n", 12), strings.Repeat("two\n", 12)
	row := first.foldPaste(one)
	second.foldPaste(two)
	if got := first.expandPastes(row); got != one {
		t.Fatalf("the first window sends %q", got)
	}
}

// A rules file that cannot be read is named and left as it is.
func TestABrokenRulesFileIsNotWrittenOver(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	path := filepath.Join(m.settingsDir(), "rules.json")
	broken := `[{"tool":"run command","pattern":"rm","action":"deny"},]`
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.addRule("run command", "ls", "allow"); err == nil || !strings.Contains(err.Error(), "rules.json") {
		t.Fatalf("saved over it: %v", err)
	}
	if now, _ := os.ReadFile(path); string(now) != broken {
		t.Fatalf("the file is now %s", now)
	}
}

func TestRulesHoldForSlashesNamesAndTheirPlace(t *testing.T) {
	ownSettings(t)
	deny := func(pattern, command string) bool {
		verdict, _ := commandRule([]approvalRule{{Tool: "run command", Pattern: pattern, Action: "deny"}}, command)
		return verdict == "deny"
	}
	if !deny("rm *", "rm -rf build/x") || !deny("git push", "git --git-dir .git push") || deny("rm *", "ls a/b") {
		t.Fatal("a deny with a star or git options is missed")
	}
	if ignoresCase := runtime.GOOS == "darwin" || runtime.GOOS == "windows"; deny("rm", "RM x") != ignoresCase || deny("git push", "git.exe push") != ignoresCase {
		t.Fatal("a program's name is read wrongly here")
	}
	if verdict, _ := commandRule([]approvalRule{{Tool: "run command", Pattern: "go test *", Action: "allow"}}, "go test ./..."); verdict != "allow" {
		t.Fatal("go test * does not cover go test ./...")
	}

	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	if err := m.addRule("run command", "npm publish", "deny", true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.removeRule("run command", "npm publish") })
	if err := m.addRule("run command", "npm publish", "allow"); err != nil {
		t.Fatal(err)
	}
	m.removeRule("run command", "npm publish", false)
	if left := m.loadRules(); len(left) != 1 || !left[0].Global || left[0].Action != "deny" {
		t.Fatalf("removing the project's rule left %+v", left)
	}
}

// A hook that leaves a program running is over when the hook ends.
func TestAHookLeavesAProgramRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a shell script")
	}
	m := testModel()
	m.root, m.stateDir, m.projectTrusted = t.TempDir(), t.TempDir(), true
	hooks := filepath.Join(m.root, ".mrcode", "hooks")
	if err := os.MkdirAll(hooks, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "before"), []byte("sleep 20 &\necho hi\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.setTrust(true); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if ok, said := m.runHook("before", "run command", "ls", ""); !ok || !strings.Contains(said, "hi") || time.Since(began) > 10*time.Second {
		t.Fatalf("allowed=%t said=%q after %s", ok, said, time.Since(began))
	}
}

func TestASkillNeverReadsAPrivateFile(t *testing.T) {
	m := testModel()
	m.root, m.stateDir, m.projectTrusted = t.TempDir(), t.TempDir(), true
	for name, text := range map[string]string{"skills.md": "guide", ".env": "TOKEN=private-value", "more.md": "more"} {
		if err := os.WriteFile(filepath.Join(m.root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m.project, _ = tools.NewProject(m.root, nil)
	read := func(file string) string {
		raw, _ := json.Marshal(map[string]string{"name": "project", "file": file})
		got, err := m.skillTool().Call(t.Context(), raw)
		if err != nil {
			t.Fatal(err)
		}
		return got.Content
	}
	if got := read(".env"); strings.Contains(got, "private-value") || !strings.Contains(got, "protected") {
		t.Fatalf(".env was read: %s", got)
	}
	if got := read("more.md"); !strings.Contains(got, "more") {
		t.Fatalf("its own file is refused: %s", got)
	}
}

func TestInstallLinesKeepWindowsPaths(t *testing.T) {
	for line, want := range map[string]string{
		`fs -- C:\tools\x.exe D:\data`: `fs|--|C:\tools\x.exe|D:\data`,
		"one \\\n two":                 "one|two",
		`a My\ Folder`:                 "a|My Folder",
	} {
		if got := strings.Join(installWords(line), "|"); got != want {
			t.Errorf("%q is read as %q", line, got)
		}
	}
}

func pluginRepo(t *testing.T, files map[string]string) (string, func(map[string]string)) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	commit := func(files map[string]string) {
		for name, text := range files {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		run("add", ".")
		run("commit", "-qm", "change")
	}
	run("init", "-q")
	commit(files)
	return fileURL(dir), commit
}

// Updating a marketplace brings its new list, and a plugin that cannot be
// fetched again leaves the one that works.
func TestPluginsUpdateAndSurviveAFailedFetch(t *testing.T) {
	plugin, _ := pluginRepo(t, map[string]string{"SKILL.md": "first"})
	list := func(about string) map[string]string {
		return map[string]string{".claude-plugin/marketplace.json": `{"name":"shop","plugins":[{"name":"helper","description":"` + about + `","source":{"source":"url","url":"` + plugin + `"}}]}`}
	}
	source, commit := pluginRepo(t, list("old"))
	config := t.TempDir()
	market, listing, err := addMarketplace(t.Context(), config, source)
	if err != nil {
		t.Fatal(err)
	}
	made, err := installPlugin(t.Context(), config, market, listing.Plugins[0])
	if err != nil {
		t.Fatal(err)
	}
	commit(list("new"))
	if said, err := updateMarketplace(t.Context(), config, "shop"); err != nil || !strings.Contains(said, "1 plugin fetched again") {
		t.Fatalf("update: %s %v", said, err)
	}
	if now, _ := readMarket(market.Path, "shop"); len(now.Plugins) != 1 || now.Plugins[0].Description != "new" {
		t.Fatalf("the list is still %+v", now.Plugins)
	}
	gone := listing.Plugins[0]
	gone.Source = json.RawMessage(`{"source":"url","url":"file:///nowhere/at/all"}`)
	if _, err := installPlugin(t.Context(), config, market, gone); err == nil {
		t.Fatal("fetched from nowhere")
	}
	if _, err := os.Stat(filepath.Join(made.Path, "SKILL.md")); err != nil {
		t.Fatalf("the working plugin is gone: %v", err)
	}
	gone.Source = json.RawMessage(`{"source":"git-subdir","url":"` + plugin + `","path":"no/such"}`)
	if _, err := installPlugin(t.Context(), config, market, gone); err == nil || !strings.Contains(err.Error(), "no/such is missing") {
		t.Fatalf("a folder that is not there was installed: %v", err)
	}
	commit(map[string]string{".claude-plugin/marketplace.json": `{"name":"shop","plugins":[]}`})
	if said, err := updateMarketplace(t.Context(), config, "shop"); err != nil || !strings.Contains(said, "helper: no longer in the listing") {
		t.Fatalf("a plugin no longer listed: %s %v", said, err)
	}
	if !localSource(`.\market`) || localSource("owner/repo") {
		t.Fatal("a folder is read as an address")
	}
}

func TestSmallCommandRepairs(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	last := func() string { return m.blocks[len(m.blocks)-1].body }

	m.baseURL, m.modelName, m.judgeModels = "https://first.test/v1", "main", []string{"one"}
	m.client, _ = openai.New(openai.Config{BaseURL: m.baseURL, Model: m.modelName})
	for _, word := range []string{"remove", "swap"} {
		if m.runCommand("/advisor " + word); len(m.judgeModels) != 1 || !strings.Contains(last(), "one") {
			t.Fatalf("/advisor %s left %v and said %q", word, m.judgeModels, last())
		}
	}

	if m.runCommand("/rename my work"); !strings.Contains(last(), "not saved yet") {
		t.Fatalf("an unsaved chat was renamed: %q", last())
	}
	m.messages = []provider.Message{{Role: "user", Content: "hello"}, {Role: "assistant", Content: "hi"}}
	m.runCommand("/rename my work")
	if name, _ := readName(strings.TrimSuffix(m.sessionPath, ".json") + ".name"); m.sessionPath == "" || name != "my work" {
		t.Fatalf("the name kept is %q", name)
	}

	m.addBlock("user", "You", "hello")
	m.runCommand("/export ~/chat.md")
	if _, err := os.Stat(filepath.Join(home, "chat.md")); err != nil {
		t.Fatalf("not in the home folder: %v", err)
	}
	folder := filepath.Join(home, "chats")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"محادثة.md", "مشروعي.md", "a.md", "a.json"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("words of "+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m.importExported("~/chats")
	if kept, _ := os.ReadDir(importedDir(m.stateDir)); len(kept) != 4 {
		t.Fatalf("%d of 4 chats kept", len(kept))
	}

	m.settingMenu(findSetting("context_tokens"))
	for _, item := range m.menu.items {
		if item.label == "5" || item.label == "20" {
			t.Fatalf("a room of %s tokens is offered", item.label)
		}
	}
	m.menu = nil

	m.busy = true
	m.mcpCommand("/mcp remove files")
	if !strings.Contains(last(), "Finish or cancel") {
		t.Fatalf("a server was taken away during a turn: %q", last())
	}
	if said := friendlyError(errors.New(`provider returned HTTP 404: {"error":{"message":"No endpoints found for x/y."}}`)); !strings.Contains(said, "No endpoints found for x/y") {
		t.Fatalf("the provider's reason is hidden: %s", said)
	}
	if said := friendlyError(errors.New(`provider returned HTTP 404: {"status":404,"title":"Not Found","detail":"Function 'f1': Not found for account 'secret-1'"}`)); !strings.Contains(said, "Not found for your account") || strings.Contains(said, "secret-1") {
		t.Fatalf("NVIDIA's reason is hidden, or the account shows: %s", said)
	}
	for _, preset := range mcpPresets {
		if n := len(preset.Command); n > 0 && !regexp.MustCompile(`@\d+(\.\d+)+$`).MatchString(preset.Command[n-1]) {
			t.Errorf("%s has no fixed version: %v", preset.Name, preset.Command)
		}
	}
}

// Choosing a file puts it in the message; only the next Enter sends.
func TestChoosingAFileDoesNotSend(t *testing.T) {
	for _, key := range []tea.KeyType{tea.KeyEnter, tea.KeyTab} {
		m := testModel()
		m.root = t.TempDir()
		for _, name := range []string{"notes-a.txt", "notes-b.txt"} {
			if err := os.WriteFile(filepath.Join(m.root, name), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		m.busy = true
		m.input.SetValue("@notes")
		m.updateCommandPicker()
		m.Update(tea.KeyMsg{Type: tea.KeyDown})
		m.Update(tea.KeyMsg{Type: key})
		if m.input.Value() != "@notes-b.txt " || m.showCommands || len(m.waiting) != 0 {
			t.Fatalf("box %q, list open %t, sent %d", m.input.Value(), m.showCommands, len(m.waiting))
		}
	}
}

func TestSearchOfAChatKeepsWholeLetters(t *testing.T) {
	long := provider.Message{Role: "user", Content: strings.Repeat("مرحبا بك ", 200) + "needle " + strings.Repeat("شكرا ", 300)}
	text, found := excerpt(long, []string{"needle"}, false)
	if !found || !strings.Contains(text, "needle") || !utf8.ValidString(text) {
		t.Fatalf("found=%t %q", found, text)
	}
	long.Note = true
	if _, found := excerpt(long, []string{"needle"}, false); found {
		t.Fatal("a note is not part of what was said")
	}
}
