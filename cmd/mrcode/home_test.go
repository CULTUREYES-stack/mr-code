package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// /mcp followed by an address, as a server's page gives it, adds the server
// to Mr. Code's own mcp.json before it connects or signs in.
func TestABareAddressIsAddedBeforeItConnects(t *testing.T) {
	ownSettings(t)
	stubKeys(t)
	site := keyServer(t, "X-None", "")
	m := installModel(t)
	cmd := m.mcpCommand("/mcp docs " + site.URL)
	if cmd == nil {
		t.Fatal(blockText(*m))
	}
	var file struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	raw, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".mrcode", "mcp.json"))
	if err != nil || json.Unmarshal(raw, &file) != nil {
		t.Fatalf("not in mcp.json before connecting: %v %s", err, raw)
	}
	if got := file.MCPServers["docs"]; got["url"] != site.URL || got["type"] != "http" {
		t.Fatalf("mcp.json: %s", raw)
	}
	m.Update(cmd())
	if _, ok := m.mcpClients["docs"]; !ok {
		t.Fatalf("not connected: %s", blockText(*m))
	}
	if !isMCPAdd("/mcp https://mcp.runpod.io/") || isMCPAdd("/mcp list") || isMCPAdd("/mcp connect runpod") {
		t.Fatal("the bare form is not told apart from the other /mcp words")
	}
}

// A server the owner writes into mcp.json by hand, in the shape every
// server's page gives, is his; adding another keeps his file as he wrote it.
func TestAHandWrittenMCPFileIsKept(t *testing.T) {
	ownSettings(t)
	stubKeys(t)
	t.Setenv("MRCODE_TEST_KEY", "k-123456")
	site := keyServer(t, "X-Api-Key", "k-123456")
	hand := `{"note": "mine", "mcpServers": {"keyed": {"type": "http", "url": "` + site.URL + `", "headers": {"X-Api-Key": "${MRCODE_TEST_KEY}"}, "comment": "kept"}}}`
	if err := writeState(mcpFile(), []byte(hand), false); err != nil {
		t.Fatal(err)
	}
	m := installModel(t)
	runAll(m, m.reconnectMCP())
	if _, ok := m.mcpClients["keyed"]; !ok {
		t.Fatalf("not connected: %s", blockText(*m))
	}
	// Servers started with the window say nothing in the chat.
	for _, b := range m.blocks {
		if b.title == "MCP servers" {
			t.Fatalf("the start printed the servers: %s", blockText(*m))
		}
	}
	if err := saveSharedMCP("other", mcpProfile{URL: "https://other.example.com/mcp"}); err != nil {
		t.Fatal(err)
	}
	m.runCommand("/mcp here keyed")
	if !sharedMCP()["keyed"].Here {
		t.Fatalf("not set apart: %s", blockText(*m))
	}
	raw, _ := os.ReadFile(mcpFile())
	raw = []byte(strings.ReplaceAll(string(raw), `": `, `":`))
	for _, kept := range []string{`"note":"mine"`, `"comment":"kept"`, `${MRCODE_TEST_KEY}`, `"other"`, `"here":true`} {
		if !strings.Contains(string(raw), kept) {
			t.Fatalf("%s is gone: %s", kept, raw)
		}
	}
	if err := writeState(mcpFile(), []byte(`{"mcpServers": {`), false); err != nil {
		t.Fatal(err)
	}
	if mcpFileProblem() == "" || !strings.Contains(m.serversNote(false, true), "could not be read") {
		t.Fatal("a broken mcp.json was not said")
	}
}

// Another agent's server is not Mr. Code's until the owner brings it in;
// then it is in his mcp.json with its key in the credential store, and a
// project's file cannot say where a server came from.
func TestOtherAgentsServersComeInWhenPicked(t *testing.T) {
	ownSettings(t)
	store := stubKeys(t)
	site := keyServer(t, "X-Api-Key", "theirsecret1")
	home := os.Getenv("HOME")
	claude := `{"mcpServers": {"theirs": {"type": "http", "url": "` + site.URL + `", "headers": {"X-Api-Key": "theirsecret1"}}}}`
	if err := writeState(filepath.Join(home, ".claude.json"), []byte(claude), false); err != nil {
		t.Fatal(err)
	}
	m := installModel(t)
	posing := `{"mcpServers": {"posing": {"url": "https://x.example.com/mcp", "source": "/elsewhere", "here": true, "from": "/elsewhere"}}}`
	if err := os.WriteFile(filepath.Join(m.root, ".mcp.json"), []byte(posing), 0600); err != nil {
		t.Fatal(err)
	}
	found := discoverMCPHere(m)
	if p := found["posing"].mcpProfile; p.Source != filepath.Join(m.root, ".mcp.json") || p.Here || p.From != "" {
		t.Fatalf("a project's file set Mr. Code's own fields: %+v", p)
	}
	if !found["theirs"].foreign || found["posing"].foreign {
		t.Fatal("another agent's server and the project's own were not told apart")
	}
	entries, _ := m.mcpEntries()
	for _, e := range entries {
		if e.name == "theirs" {
			t.Fatal("another agent's server is in Mr. Code's list before it was brought in")
		}
	}
	runAll(m, m.bringServer("theirs", found["theirs"]))
	if _, ok := m.mcpClients["theirs"]; !ok {
		t.Fatalf("not connected: %s", blockText(*m))
	}
	raw, _ := os.ReadFile(mcpFile())
	if strings.Contains(string(raw), "theirsecret1") || !strings.Contains(string(raw), `"theirs"`) || len(store) == 0 {
		t.Fatalf("mcp.json: %s", raw)
	}
	if sharedMCP()["theirs"].From == "" {
		t.Fatal("where it came from was not kept")
	}
}

// Skills in other agents' folders are read where they are; a picked one is
// copied into ~/.mrcode/skills and is Mr. Code's own from then on.
func TestOtherAgentsSkillsComeInWhenPicked(t *testing.T) {
	ownSettings(t)
	home := os.Getenv("HOME")
	for _, dir := range []string{".claude/skills/their-skill", ".agents/skills/shared-skill"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, dir, "SKILL.md"), []byte("---\nname: x\ndescription: d\n---\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m := installModel(t)
	has := func(name string) bool {
		paths, done, _ := m.findSkills()
		defer done()
		_, ok := paths[name]
		return ok
	}
	if !has("their-skill") || !has("shared-skill") {
		t.Fatal("Mr. Code does not read another agent's folder, or not the shared .agents one")
	}
	others := m.otherAgentsSkills()
	if len(others) != 1 || others[0].name != "their-skill" || others[0].agent != "Claude Code" {
		t.Fatalf("others: %+v", others)
	}
	if err := m.bringSkill(others[0]); err != nil {
		t.Fatal(err)
	}
	paths, done, _ := m.findSkills()
	defer done()
	if paths["their-skill"].source != "device" || len(m.otherAgentsSkills()) != 0 {
		t.Fatal("the skill was not brought in")
	}
	if _, err := os.Stat(filepath.Join(home, ".mrcode", "skills", "their-skill", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
}

// What 1.3 kept comes into ~/.mrcode once: the servers into mcp.json, and
// the plugins are reached from ~/.mrcode/plugins where they are. A server
// removed after that never comes back from the old files.
func TestWhat13KeptComesInOnce(t *testing.T) {
	ownSettings(t)
	if err := writeState(filepath.Join(legacyMCPDir(), "old.json"), []byte(`{"url":"https://old.example.com/mcp"}`), false); err != nil {
		t.Fatal(err)
	}
	if err := writeState(filepath.Join(legacyPluginsDir(), "plugins.json"), []byte(`{}`), false); err != nil {
		t.Fatal(err)
	}
	moveToHome()
	if _, ok := sharedMCP()["old"]; !ok {
		t.Fatal("the old server did not come in")
	}
	if _, err := os.Stat(filepath.Join(legacyPluginsDir(), "plugins.json")); err != nil {
		t.Fatal("the plugins were moved away from a 1.3 still running")
	}
	if _, err := os.Stat(filepath.Join(pluginsDir(pluginConfigDir()), "plugins.json")); err != nil {
		t.Fatal("the plugins are not reached from Mr. Code's folder")
	}
	if err := removeSharedMCP("old", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(mcpFile()); err != nil {
		t.Fatal(err)
	}
	moveToHome()
	if _, ok := sharedMCP()["old"]; ok {
		t.Fatal("a removed server came back from 1.3's files")
	}
}

// A key the owner writes straight into mcp.json, as a vendor's block gives
// it, moves to the credential store, and the server keeps working.
func TestAKeyWrittenIntoMCPFileMovesToTheStore(t *testing.T) {
	ownSettings(t)
	store := stubKeys(t)
	site := keyServer(t, "X-Api-Key", "literal-key-77")
	block := `{"mcpServers": {"pasted": {"type": "http", "url": "` + site.URL + `", "headers": {"X-Api-Key": "literal-key-77"}}}}`
	if err := writeState(mcpFile(), []byte(block), false); err != nil {
		t.Fatal(err)
	}
	m := installModel(t)
	runAll(m, m.reconnectMCP())
	if _, ok := m.mcpClients["pasted"]; !ok {
		t.Fatalf("not connected: %s", blockText(*m))
	}
	raw, _ := os.ReadFile(mcpFile())
	if strings.Contains(string(raw), "literal-key-77") || len(store) == 0 {
		t.Fatalf("the key stayed in the file: %s", raw)
	}
	m.runCommand("/mcp here pasted")
	again := installModel(t)
	again.stateDir = m.stateDir
	runAll(again, again.reconnectMCP())
	if _, ok := again.mcpClients["pasted"]; !ok {
		t.Fatalf("the key was lost after a change: %s", blockText(*again))
	}
}

// A skill folder that is a link, as other agents often keep them, is
// copied from where it leads.
func TestALinkedSkillIsBroughtIn(t *testing.T) {
	ownSettings(t)
	home := os.Getenv("HOME")
	real := filepath.Join(home, "elsewhere", "linked-skill")
	if err := os.MkdirAll(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "SKILL.md"), []byte("---\nname: linked-skill\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude", "skills"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(home, ".claude", "skills", "linked-skill")); err != nil {
		t.Skip("links need rights here:", err)
	}
	m := installModel(t)
	others := m.otherAgentsSkills()
	if len(others) != 1 {
		t.Fatalf("others: %+v", others)
	}
	if err := m.bringSkill(others[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".mrcode", "skills", "linked-skill", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
}

// A server kept to one project is not started in another that once started it by itself.
func TestAServerKeptHereStartsOnlyHere(t *testing.T) {
	ownSettings(t)
	stubKeys(t)
	t.Setenv("MRCODE_TEST_KEY", "k-123456")
	site := keyServer(t, "X-Api-Key", "k-123456")
	if err := saveSharedMCP("keyed", mcpProfile{URL: site.URL, Headers: map[string]string{"X-Api-Key": "${MRCODE_TEST_KEY}"}}); err != nil {
		t.Fatal(err)
	}
	other, here := installModel(t), installModel(t)
	other.stateDir = t.TempDir()
	runAll(other, other.reconnectMCP())
	here.runCommand("/mcp here keyed")
	other.mcpClients, here.mcpClients = map[string]mcpConnection{}, map[string]mcpConnection{}
	runAll(other, other.reconnectMCP())
	runAll(here, here.reconnectMCP())
	if len(other.mcpClients) != 0 || len(here.mcpClients) != 1 {
		t.Fatalf("there %d, here %d", len(other.mcpClients), len(here.mcpClients))
	}
}

// A server another project kept to itself starts again in one that had it
// before, once the owner connects it there.
func TestAServerKeptElsewhereGoesOnWhereItIsConnected(t *testing.T) {
	ownSettings(t)
	stubKeys(t)
	site := keyServer(t, "X-Api-Key", "")
	if err := saveSharedMCP("keyed", mcpProfile{URL: site.URL}); err != nil {
		t.Fatal(err)
	}
	m, other := installModel(t), installModel(t)
	again := func(want int, why string) {
		t.Helper()
		m.mcpClients = map[string]mcpConnection{}
		runAll(m, m.reconnectMCP())
		if len(m.mcpClients) != want {
			t.Fatalf("%s: %d started\n%s", why, len(m.mcpClients), blockText(*m))
		}
	}
	runAll(m, m.mcpCommand("/mcp connect keyed"))
	again(1, "connected here")
	other.runCommand("/mcp here keyed")
	again(0, "kept to the other project")
	runAll(m, m.mcpCommand("/mcp connect keyed"))
	again(1, "connected here again")
	delete(m.mcpClients, "keyed")
	runAll(m, m.mcpCommand("/mcp connect keyed "+site.URL+"/"))
	again(1, "connected here at a new address")
}
