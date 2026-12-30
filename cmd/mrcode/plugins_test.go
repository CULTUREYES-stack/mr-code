package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0700)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "x"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	return dir
}

// A marketplace in Claude Code's format is added from git, a plugin from it is
// installed, and its skills and MCP servers reach the skills list, use_skill
// (with a file beside SKILL.md) and the MCP list; removing it takes them away.
func TestPluginFromAMarketplaceReachesSkillsAndMCP(t *testing.T) {
	// A second repository the marketplace points to with a git source.
	external := gitRepo(t, map[string]string{
		"skills/deploy-check/SKILL.md": "---\nname: deploy-check\ndescription: Check a deploy\n---\nRun ${CLAUDE_PLUGIN_ROOT}/scripts/check.sh",
		"skills/deploy-check/notes.md": "deploy notes",
		".mcp.json":                    `{"mcpServers":{"deploy-api":{"command":"${CLAUDE_PLUGIN_ROOT}/bin/server","args":["--port","1"]}}}`,
		"commands/ship.md":             "ship it",
	})
	market := gitRepo(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"team-tools","owner":{"name":"t"},"plugins":[
			{"name":"writer","description":"Writing help","source":"./plugins/writer"},
			{"name":"deploy","description":"Deploy tools","source":{"source":"url","url":"` + fileURL(external) + `"}},
			{"name":"pkg","source":{"source":"npm","package":"x"}}]}`,
		"plugins/writer/SKILL.md": "---\ndescription: Write clearly\n---\nWrite clearly.",
	})
	// The tests' HOME is a temporary folder (TestMain), so this is too.
	config := pluginConfigDir()
	t.Cleanup(func() { os.RemoveAll(pluginsDir(config)) })
	record, listing, err := addMarketplace(context.Background(), config, fileURL(market))
	if err != nil {
		t.Fatal(err)
	}
	if record.Name != "team-tools" || len(listing.Plugins) != 3 {
		t.Fatalf("record %+v listing %+v", record, listing)
	}
	for _, entry := range listing.Plugins[:2] {
		if _, err := installPlugin(context.Background(), config, record, entry); err != nil {
			t.Fatalf("%s: %v", entry.Name, err)
		}
	}
	if _, err := installPlugin(context.Background(), config, record, listing.Plugins[2]); err == nil || !strings.Contains(err.Error(), "npm") {
		t.Fatalf("an npm source should be named as not fetched yet: %v", err)
	}

	m := testModel()
	m.stateDir = t.TempDir()
	m.root = t.TempDir()
	catalog := m.skillCatalog()
	for _, want := range []string{"deploy-check: Check a deploy", "writer: Write clearly"} {
		if !strings.Contains(catalog, want) {
			t.Fatalf("skills list lacks %q:\n%s", want, catalog)
		}
	}
	run := func(args string) string {
		result, err := m.skillTool().Call(context.Background(), json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		return result.Content
	}
	installed := loadPlugins(pluginConfigDir()).Installed
	if body := run(`{"name":"deploy-check"}`); !strings.Contains(body, installed[1].Path+"/scripts/check.sh") {
		t.Fatalf("${CLAUDE_PLUGIN_ROOT} not filled: %s", body)
	}
	if body := run(`{"name":"deploy-check","file":"notes.md"}`); !strings.Contains(body, "deploy notes") {
		t.Fatalf("file beside SKILL.md: %s", body)
	}
	if body := run(`{"name":"deploy-check","file":"../../../.mcp.json"}`); strings.Contains(body, "mcpServers") {
		t.Fatal("a skill file reached outside its folder")
	}
	found := discoverMCP(m.root, "", pluginConfigDir())
	server, ok := found["deploy-api"]
	if !ok || server.Command[0] != installed[1].Path+"/bin/server" {
		t.Fatalf("plugin MCP server: %+v", found)
	}
	if _, unused := pluginParts(installed[1].Path); strings.Join(unused, ",") != "commands" {
		t.Fatalf("unused parts: %v", unused)
	}

	if err := removeMarketplace(pluginConfigDir(), "team-tools"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.skillCatalog(), "deploy-check") || len(discoverMCP(m.root, "", pluginConfigDir())) != 0 {
		t.Fatal("removing the marketplace left its plugins behind")
	}
}

// A repository that is a plugin, with no marketplace file, is one plugin.
func TestARepositoryWithoutAMarketplaceIsOnePlugin(t *testing.T) {
	repo := gitRepo(t, map[string]string{"skills/tidy/SKILL.md": "---\ndescription: Tidy\n---\nTidy."})
	config := t.TempDir()
	record, listing, err := addMarketplace(context.Background(), config, fileURL(repo))
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Plugins) != 1 || listing.Plugins[0].Name != record.Name {
		t.Fatalf("%+v %+v", record, listing)
	}
	if _, err := installPlugin(context.Background(), config, record, listing.Plugins[0]); err != nil {
		t.Fatal(err)
	}
	if _, _, err := addMarketplace(context.Background(), config, fileURL(repo)); err == nil {
		t.Fatal("the same marketplace was added twice")
	}
}

// "Install all" installs every plugin not installed yet, one step at a time,
// fetches only a plugin's own folder from a shared repository, and names what
// it could not install.
func TestInstallAllTakesEveryPluginAndOnlyItsFolder(t *testing.T) {
	shared := gitRepo(t, map[string]string{
		"plugins/lint/SKILL.md":  "---\ndescription: Lint\n---\nLint.",
		"plugins/other/big.bin":  strings.Repeat("x", 4096),
		"plugins/other/SKILL.md": "---\ndescription: Other\n---\nOther.",
	})
	market := gitRepo(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"all-tools","owner":{"name":"t"},"plugins":[
			{"name":"writer","source":"./plugins/writer"},
			{"name":"lint","source":{"source":"git-subdir","url":"` + fileURL(shared) + `","path":"plugins/lint"}},
			{"name":"pkg","source":{"source":"npm","package":"x"}}]}`,
		"plugins/writer/SKILL.md": "---\ndescription: Write\n---\nWrite.",
	})
	config := pluginConfigDir()
	t.Cleanup(func() { os.RemoveAll(pluginsDir(config)) })
	record, listing, err := addMarketplace(context.Background(), config, fileURL(market))
	if err != nil {
		t.Fatal(err)
	}
	m := testModel()
	m.stateDir = t.TempDir()
	step := installAllMsg{market: record, entries: listing.Plugins}
	for cmd := m.installAllStep(step); cmd != nil; {
		next := cmd().(installAllMsg)
		if next.next < len(next.entries) && !strings.Contains(m.status, "Installing plugins") {
			t.Fatalf("no progress shown: %q", m.status)
		}
		cmd = m.installAllStep(next)
	}
	if !strings.Contains(m.transcript, "2 of 3 plugins from all-tools are installed") || !strings.Contains(m.transcript, "pkg:") {
		t.Fatalf("summary:\n%s", m.transcript)
	}
	lint := filepath.Join(pluginsDir(config), "cache", "all-tools", "lint")
	if _, err := os.Stat(filepath.Join(lint, "plugins", "lint", "SKILL.md")); err != nil {
		t.Fatal("the plugin's folder was not fetched")
	}
	if _, err := os.Stat(filepath.Join(lint, "plugins", "other")); err == nil {
		t.Fatal("folders of other plugins were fetched too")
	}
}

// The skills list stays within skills_kb: past it, skills are counted by where
// they come from, and use_skill search finds them by what they do.
func TestPluginSkillsAreNamedByPluginAndSearchable(t *testing.T) {
	market := gitRepo(t, map[string]string{
		".claude-plugin/marketplace.json":     `{"name":"docs","owner":{"name":"t"},"plugins":[{"name":"office","source":"./plugins/office"}]}`,
		"plugins/office/skills/xlsx/SKILL.md": "---\nname: xlsx\ndescription: Edit spreadsheets and formulas\n---\nUse openpyxl.",
		"plugins/office/skills/pptx/SKILL.md": "---\nname: pptx\ndescription: Build slide decks\n---\nUse python-pptx.",
		"plugins/office/skills/zz1/SKILL.md":  "---\nname: zz1\ndescription: " + strings.Repeat("long ", 80) + "\n---\nx",
		"plugins/office/skills/zz2/SKILL.md":  "---\nname: zz2\ndescription: " + strings.Repeat("long ", 80) + "\n---\nx",
		"plugins/office/skills/zz3/SKILL.md":  "---\nname: zz3\ndescription: " + strings.Repeat("long ", 80) + "\n---\nx",
		"plugins/office/skills/zz4/SKILL.md":  "---\nname: zz4\ndescription: " + strings.Repeat("long ", 80) + "\n---\nx",
		"plugins/office/skills/zz5/SKILL.md":  "---\nname: zz5\ndescription: " + strings.Repeat("long ", 80) + "\n---\nx",
	})
	config := pluginConfigDir()
	t.Cleanup(func() { os.RemoveAll(pluginsDir(config)) })
	record, listing, err := addMarketplace(context.Background(), config, fileURL(market))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := installPlugin(context.Background(), config, record, listing.Plugins[0]); err != nil {
		t.Fatal(err)
	}
	m := testModel()
	m.stateDir, m.root = t.TempDir(), t.TempDir()
	if catalog := m.skillCatalog(); !strings.Contains(catalog, "xlsx: Edit spreadsheets") {
		t.Fatalf("within the budget every skill is listed:\n%s", catalog)
	}
	saved := skillsKB
	t.Cleanup(func() { skillsKB = saved })
	skillsKB = 0
	if catalog := m.skillCatalog(); !strings.Contains(catalog, "pptx: Build slide decks") {
		t.Fatalf("0 lists every skill:\n%s", catalog)
	}
	skillsKB = 1 // the seven lines are larger than 1 KB
	catalog := m.skillCatalog()
	if strings.Contains(catalog, "zz4: long") || !strings.Contains(catalog, "7 more, from your plugins (7)") || !strings.Contains(catalog, "use_skill {\"search\"") {
		t.Fatalf("past the budget, skills are counted by where they come from, with the way to search:\n%s", catalog)
	}
	result, err := m.skillTool().Call(context.Background(), json.RawMessage(`{"search":"spreadsheet"}`))
	if err != nil || !strings.Contains(result.Content, "xlsx") || strings.Contains(result.Content, "pptx") {
		t.Fatalf("search: %+v %v", result, err)
	}
	if result, _ = m.skillTool().Call(context.Background(), json.RawMessage(`{"name":"xlsx"}`)); !strings.Contains(result.Content, "openpyxl") {
		t.Fatalf("a found skill did not load: %+v", result)
	}
}

// A plugin's own name never becomes a path out of the plugin area: a name
// like ../../x is refused before anything is removed or copied.
func TestAPluginNameCannotLeaveThePluginArea(t *testing.T) {
	repo := gitRepo(t, map[string]string{
		".claude-plugin/plugin.json": `{"name":"../../victim"}`,
		"skills/tidy/SKILL.md":       "---\ndescription: Tidy\n---\nTidy.",
	})
	config := t.TempDir()
	victim := filepath.Join(pluginsDir(config), "marketplaces", "../../victim")
	if err := os.MkdirAll(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(victim, "keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := addMarketplace(context.Background(), config, fileURL(repo)); err == nil {
		t.Fatal("a marketplace named ../../victim was added")
	}
	if _, err := os.Stat(filepath.Join(victim, "keep.txt")); err != nil {
		t.Fatal("a folder outside the plugin area was removed")
	}
}

// A store entry's folder stays inside its marketplace or repository.
func TestAPluginSourceStaysInside(t *testing.T) {
	outside, _ := pluginRepo(t, map[string]string{"SKILL.md": "x"})
	market := marketplaceRecord{Name: "m", Path: t.TempDir()}
	for _, source := range []string{`"./../x"`, `"../x"`, `"/etc"`, `{"source":"git-subdir","url":"` + outside + `","path":"../x"}`, `{"source":"git-subdir","url":"` + outside + `","path":"a/../../x"}`} {
		if _, err := installPlugin(t.Context(), t.TempDir(), market, marketEntry{Name: "p", Source: json.RawMessage(source)}); err == nil || strings.Contains(err.Error(), "missing") {
			t.Errorf("%s: %v", source, err)
		}
	}
}

// A store entry cannot slip a git option in as its address, ref or commit:
// nothing runs, nothing is made.
func TestAPluginSourceCannotRunACommand(t *testing.T) {
	dir := t.TempDir()
	made := filepath.Join(dir, "made")
	jsonMade := filepath.ToSlash(made) // a backslash is an escape in JSON
	market := marketplaceRecord{Name: "m"}
	for name, source := range map[string]string{
		"ref":  `{"source":"url","url":"https://example.com/x.git","ref":"--upload-pack=touch ` + jsonMade + `"}`,
		"sha":  `{"source":"url","url":"https://example.com/x.git","sha":"--upload-pack=touch ` + jsonMade + `"}`,
		"dash": `{"source":"git-subdir","url":"--upload-pack=touch ` + jsonMade + `"}`,
	} {
		_, err := installPlugin(context.Background(), dir, market, marketEntry{Name: "p" + name, Source: json.RawMessage(source)})
		if err == nil || !strings.Contains(err.Error(), "dash") {
			t.Fatalf("%s: not refused for its dash: %v", name, err)
		}
		if _, statErr := os.Stat(made); statErr == nil {
			t.Fatalf("%s: a command ran: %v", name, err)
		}
	}
	if err := gitFetch(context.Background(), filepath.Join(dir, "nowhere"), "--upload-pack=touch "+made, "", "", filepath.Join(dir, "f")); err == nil || !strings.Contains(err.Error(), "dash") {
		t.Fatalf("gitFetch took a dash: %v", err)
	}
	if _, err := os.Stat(made); err == nil {
		t.Fatal("a command ran")
	}
}

// A plugin's servers leave with it.
func TestARemovedPluginsServersLeave(t *testing.T) {
	ownSettings(t)
	stubKeys(t)
	m := installModel(t)
	dir := t.TempDir()
	for name, source := range map[string]string{"theirs": filepath.Join(dir, ".mcp.json"), "mine": ""} {
		if err := saveSharedMCP(name, mcpProfile{Command: []string{"x"}, Source: source}); err != nil {
			t.Fatal(err)
		}
		m.mcpClients[name] = mcpConnection{}
	}
	m.dropPluginServers(installedPlugin{Name: "p", Path: dir})
	if _, ok := sharedMCP()["theirs"]; ok || len(sharedMCP()) != 1 || len(m.mcpClients) != 1 {
		t.Fatalf("left %v", sharedMCP())
	}
}

// Known marketplaces are offered until they are added, and offering one
// fetches nothing.
func TestKnownMarketplacesAreOfferedUntilAdded(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	m := demoModel()
	configDir := pluginConfigDir()
	offered := func() (n int) {
		t.Helper()
		m.pluginsMenu()
		for _, item := range m.menu.items {
			if strings.HasPrefix(item.label, "Known marketplaces") {
				item.pick(&m)
				break
			}
		}
		for _, item := range m.menu.items {
			if strings.Contains(item.detail, " on GitHub · ") {
				n++
			}
		}
		return n
	}
	if got := offered(); got != len(knownMarkets) || len(loadPlugins(configDir).Marketplaces) != 0 {
		t.Fatalf("%d offered", got)
	}
	if err := savePlugins(configDir, pluginState{Marketplaces: []marketplaceRecord{{Name: "x", Source: knownMarkets[0].source}}}); err != nil {
		t.Fatal(err)
	}
	if got := offered(); got != len(knownMarkets)-1 {
		t.Fatalf("one that was added is offered again: %d", got)
	}
}
