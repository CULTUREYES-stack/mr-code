package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"github.com/charmbracelet/x/ansi"
)

func pickRow(t *testing.T, m *model, label string) {
	t.Helper()
	for _, item := range m.menu.items {
		if strings.Contains(item.label, label) {
			m.menu = nil
			item.pick(m)
			return
		}
	}
	t.Fatalf("no row %q in %s: %+v", label, m.menu.title, m.menu.items)
}

// A chat is found from any folder: from home it opens in its project, and
// when a project moved, its chats and plan come along, never its permissions.
func TestChatsAreFoundFromAnyFolder(t *testing.T) {
	home := t.TempDir()
	useHome(t.Setenv, home)
	old, moved := filepath.Join(home, "old-shop"), filepath.Join(home, "shop")
	for _, dir := range []string{old, moved} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	box, err := sessionDir(old)
	if err != nil {
		t.Fatal(err)
	}
	markFolder(box, old)
	there := model{stateDir: box}
	if err := there.saveSession([]provider.Message{{Role: "user", Content: "make the lantern shop"}}); err != nil {
		t.Fatal(err)
	}
	for rel, text := range map[string]string{"blueprint.md": "the plan", "trusted": "yes", "rules.json": "[]", "provider.json": "{}", "jobs/a/notes": "n", "jobs/a/outside.json": "[]"} {
		if err := writeState(filepath.Join(box, filepath.FromSlash(rel)), []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}

	fromHome := testModel()
	fromHome.root, fromHome.launch = home, true
	fromHome.stateDir, _ = sessionDir(home)
	fromHome.runCommand("/sessions")
	if fromHome.menu == nil {
		t.Fatalf("no list from home: %+v", fromHome.blocks)
	}
	fromHome.menu.filter = "lantern"
	if found := fromHome.menu.shown(); len(found) != 1 || !strings.Contains(found[0].detail, "old-shop") {
		t.Fatalf("typing did not find the chat: %+v", found)
	}
	fromHome.menu.filter = ""
	pickRow(t, &fromHome, "old-shop")
	pickRow(t, &fromHome, "lantern")
	pickRow(t, &fromHome, "Open")
	if fromHome.nextProject != old || !strings.HasPrefix(fromHome.openSession, "session-") {
		t.Fatalf("opened %q %q", fromHome.nextProject, fromHome.openSession)
	}

	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	here := testModel()
	here.root = moved
	here.stateDir, _ = sessionDir(moved)
	here.runCommand("/sessions")
	pickRow(t, &here, "old-shop")
	pickRow(t, &here, "moved here")
	if here.nextProject != moved || here.openSession == "" {
		t.Fatalf("%q %q %+v", here.nextProject, here.openSession, here.blocks)
	}
	for rel, want := range map[string]bool{here.openSession + ".json": true, "blueprint.md": true, "jobs/a/notes": true, "trusted": false, "rules.json": false, "provider.json": false, "jobs/a/outside.json": false, "folder": false} {
		if _, err := os.Stat(filepath.Join(here.stateDir, filepath.FromSlash(rel))); (err == nil) != want {
			t.Errorf("%s came along: %v", rel, err == nil)
		}
	}
	if _, err := os.Stat(filepath.Join(box, "blueprint.md")); err != nil {
		t.Error("the old record was not kept")
	}

	// The model finds it too, when the owner points to that talk.
	other := t.TempDir()
	// Another project's chats are read only after the owner's yes.
	answer := false
	ask := func(_ context.Context, action, _ string) (bool, error) {
		return answer && action == otherChatsAction, nil
	}
	tool := conversationSearchTool(func() []provider.Message { return nil }, other, func() string { return "" }, ask)
	first, _ := tool.Call(t.Context(), json.RawMessage(`{"query":"lantern"}`))
	closed, _ := tool.Call(t.Context(), json.RawMessage(`{"query":"lantern","everywhere":true}`))
	answer = true
	all, _ := tool.Call(t.Context(), json.RawMessage(`{"query":"lantern","everywhere":true}`))
	if !strings.Contains(first.Content, "everywhere") || strings.Contains(closed.Content, "lantern shop") || !strings.Contains(all.Content, old) || !strings.Contains(all.Content, "lantern shop") {
		t.Fatalf("%s\n---\n%s\n---\n%s", first.Content, closed.Content, all.Content)
	}
}

// /doctor and /instructions in the home folder look at the home folder alone.
func TestTheHomeFolderIsNeverWalked(t *testing.T) {
	home := t.TempDir()
	useHome(t.Setenv, home)
	deep := filepath.Join(home, "other", "project")
	_ = os.MkdirAll(deep, 0o755)
	_ = os.WriteFile(filepath.Join(deep, "AGENTS.md"), []byte("not yours"), 0o600)
	if found := tools.RulesFiles(home); len(found) != 0 {
		t.Fatalf("walked the home folder: %v", found)
	}
	m := testModel()
	m.root, m.launch = home, true
	if report := m.instructionReport(); strings.Contains(report, "AGENTS.md") || !strings.Contains(report, "No project is open") {
		t.Fatal(report)
	}
}

// A server connected in one project starts in every project, unless the owner
// keeps it to where they connected it, and off in one stays off there.
func TestAServerConnectedOnceIsKnownEverywhere(t *testing.T) {
	useHome(t.Setenv, t.TempDir())
	project := func() *model {
		m := testModel()
		m.root, m.stateDir, m.mcpContext = t.TempDir(), t.TempDir(), t.Context()
		return &m
	}
	first, second := project(), project()
	profile := mcpProfile{Command: []string{"no-such-notes-server"}}
	first.shareMCP("notes", profile)
	first.shareMCP("theirs", mcpProfile{Command: []string{"x"}, Source: filepath.Join(first.root, ".mcp.json")})
	entries, err := second.mcpEntries()
	if err != nil {
		t.Fatal(err)
	}
	var row mcpEntry
	for _, entry := range entries {
		if entry.name == "theirs" {
			t.Fatal("a server of one project's own settings was offered to another")
		}
		if entry.name == "notes" {
			row = entry
		}
	}
	if !row.saved || row.connected || row.group != groupSaved {
		t.Fatalf("%+v", row)
	}
	if second.reconnectMCP() == nil {
		t.Fatal("a server the owner connected did not start in another project")
	}
	second.runCommand("/mcp here notes")
	if project().reconnectMCP() != nil {
		t.Fatal("kept to where it was connected, it still started elsewhere")
	}
	second.runCommand("/mcp everywhere notes")
	third := project()
	if third.reconnectMCP() == nil {
		t.Fatal("it did not start in a new project")
	}
	if err := writeState(filepath.Join(third.stateDir, "mcps", "notes.json"), []byte(`{"command":["no-such-notes-server"],"off":true}`), false); err != nil {
		t.Fatal(err)
	}
	if third.reconnectMCP() != nil {
		t.Fatal("off here did not stay off")
	}
}

// Long lists open as groups, what is on or installed shows by mark and color,
// and typing searches every row.
func TestLongListsAreGrouped(t *testing.T) {
	m := testModel()
	m.width, m.height = 100, 40
	rows := []menuItem{
		{label: "zeta", group: otherGroup, state: "available"},
		{label: "postgres", group: "Database", state: "installed"},
		{label: "mongo", group: "Database", state: "connected"},
	}
	sortGroups(rows)
	m.byGroup("Skills", []menuItem{{label: "Get more"}}, rows, "skill")
	if len(m.menu.items) != 3 || m.menu.items[1].label != "Database" || m.menu.items[1].detail != "2 skills" || m.menu.items[2].label != otherGroup {
		t.Fatalf("%+v", m.menu.items)
	}
	m.menu.filter = "zet"
	if shown := m.menu.shown(); len(shown) != 1 || shown[0].label != "zeta" {
		t.Fatalf("%+v", shown)
	}
	m.openMenu("All", rows)
	view := strings.Join(strings.Fields(ansi.Strip(m.menuView(90))), " ")
	for _, want := range []string{"Database │ │ ❯ ● mongo │ │ ◆ postgres", "Other │ │ ○ zeta"} {
		if !strings.Contains(view, want) {
			t.Errorf("missing %q in\n%s", want, view)
		}
	}
	if got := countsLine(map[string]int{"from the plugins you installed": 9, "· on this computer": 2}); got != "9 from the plugins you installed, 2 on this computer" {
		t.Error(got)
	}
}

// Starting the app for a look keeps to the plan's files like a command; a
// look alone changes nothing. One yes covers that app, not the next one.
func TestLookingAtTheAppIsWired(t *testing.T) {
	look := func(arguments string) provider.ToolCall {
		return provider.ToolCall{Name: "look_at_app", Arguments: json.RawMessage(arguments)}
	}
	if projectChange(look(`{"address":"index.html"}`)) || !projectChange(look(`{"address":"http://localhost:3000","start":"npm start"}`)) {
		t.Fatal("wrong kind")
	}
	m := testModel()
	m.stateDir = t.TempDir()
	detail := "http://localhost:3000 · /settings\nAt phone size"
	if got := m.decide(tools.LookAction, detail); got != "ask" {
		t.Fatal(got)
	}
	rules, _ := ruleScope(tools.LookAction, detail)
	if len(rules) != 1 || rules[0] != "http://localhost:3000" {
		t.Fatal(rules)
	}
	m.sessionRules = append(m.sessionRules, approvalRule{Tool: normalizeTool(tools.LookAction), Pattern: rules[0], Action: "allow"})
	if m.decide(tools.LookAction, "http://localhost:3000 · /") != "allow" || m.decide(tools.LookAction, "http://localhost:30001 · /") != "ask" {
		t.Fatal("the yes covers the wrong apps")
	}
	from, to := t.TempDir(), t.TempDir()
	picture := filepath.Join(from, "images", "app.png")
	if err := writeState(picture, []byte("png"), false); err != nil {
		t.Fatal(err)
	}
	chat, _ := json.Marshal([]provider.Message{{Role: "user", Note: true, Content: "look", Images: []string{picture}}})
	if err := writeState(filepath.Join(from, "session-a.json"), chat, false); err != nil {
		t.Fatal(err)
	}
	if err := copyChat(from, to, "session-a"); err != nil {
		t.Fatal(err)
	}
	copied, _ := os.ReadFile(filepath.Join(to, "session-a.json"))
	var messages []provider.Message
	if err := json.Unmarshal(copied, &messages); err != nil || messages[0].Images[0] != filepath.Join(to, "images", "app.png") {
		t.Fatalf("%v %s", err, copied)
	}
	if _, err := os.Stat(messages[0].Images[0]); err != nil {
		t.Fatal(err)
	}
}
