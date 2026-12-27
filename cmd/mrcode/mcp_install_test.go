package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// stubKeys keeps kept keys in memory for the test, never in the real store.
func stubKeys(t *testing.T) map[string][]byte {
	store, lock := map[string][]byte{}, sync.Mutex{}
	real := secretStore
	t.Cleanup(func() { secretStore = real })
	secretStore = func(dir, _ string, value []byte) ([]byte, error) {
		lock.Lock()
		defer lock.Unlock()
		if value != nil {
			store[dir] = value
		}
		if store[dir] == nil {
			return nil, os.ErrNotExist
		}
		return store[dir], nil
	}
	return store
}

// What a server's page gives, for any agent, reads as one server.
func TestInstallLinesFromAnyAgentRead(t *testing.T) {
	cases := []struct {
		name, text, want string
		check            func(mcpProfile) bool
	}{
		{"", `claude mcp add --transport http stitch https://stitch.googleapis.com/mcp --header "X-Goog-Api-Key: abc123secret"`, "stitch",
			func(p mcpProfile) bool {
				return p.URL == "https://stitch.googleapis.com/mcp" && p.Headers["X-Goog-Api-Key"] == "abc123secret"
			}},
		{"", `codex mcp add runpod --url https://mcp.runpod.io/ --bearer-token-env-var RUNPOD_API_KEY`, "runpod",
			func(p mcpProfile) bool { return p.URL == "https://mcp.runpod.io/" && p.TokenEnv == "RUNPOD_API_KEY" }},
		{"", `claude mcp add notes -e NOTES_KEY=k1 -- npx -y notes-server --port 3`, "notes",
			func(p mcpProfile) bool {
				return slices.Equal(p.Command, []string{"npx", "-y", "notes-server", "--port", "3"}) && p.Env["NOTES_KEY"] == "k1"
			}},
		{"", `https://mcp.notion.com/mcp`, "notion", func(p mcpProfile) bool { return p.URL == "https://mcp.notion.com/mcp" }},
		{"docs", `https://example.com/mcp`, "docs", func(p mcpProfile) bool { return p.URL == "https://example.com/mcp" }},
		{"", `{"mcpServers":{"eleven":{"command":"uvx","args":["elevenlabs-mcp"],"env":{"ELEVENLABS_API_KEY":"el-key"}}}}`, "eleven",
			func(p mcpProfile) bool {
				return slices.Equal(p.Command, []string{"uvx", "elevenlabs-mcp"}) && p.Env["ELEVENLABS_API_KEY"] == "el-key"
			}},
		{"stitch", `{"serverUrl":"https://stitch.googleapis.com/mcp","headers":{"X-Goog-Api-Key":"k"}}`, "stitch",
			func(p mcpProfile) bool { return p.URL != "" && p.Headers["X-Goog-Api-Key"] == "k" }},
	}
	for _, c := range cases {
		name, profile, err := parseInstall(c.name, c.text)
		if err != nil || name != c.want || !c.check(profile) {
			t.Errorf("%s → %q %+v %v", c.text, name, profile, err)
		}
	}
	if _, _, err := parseInstall("", "-x"); err == nil {
		t.Error("nothing to add was accepted")
	}
}

// A key in a server's line or address is one too; a flag's plain value is not.
func TestKeysInALineOrAnAddress(t *testing.T) {
	made := "abc123" + "def456ghi789"
	for _, c := range []struct {
		profile mcpProfile
		want    string
	}{
		{mcpProfile{Command: []string{"npx", "x", "--api-key", made}}, "npx x --api-key ${API_KEY}"},
		{mcpProfile{Command: []string{"npx", "x", "--token=" + made}}, "npx x --token=${TOKEN}"},
		{mcpProfile{URL: "https://a.example/mcp?v=1&api_key=" + made}, "https://a.example/mcp?v=1&api_key=${API_KEY}"},
		{mcpProfile{Command: []string{"npx", "x", "--key", "/etc/certs/server.key", "--api-key", "${API_KEY}", "--auth", "oauth"}}, ""},
	} {
		own, keys := splitKeys(c.profile)
		if writtenKey(c.profile) != (c.want != "") || (len(keys) == 1) != (c.want != "") {
			t.Errorf("%+v: keys %d", c.profile, len(keys))
		}
		if got := strings.Join(own.Command, " ") + own.URL; c.want != "" && got != c.want {
			t.Errorf("saved as %q, want %q", got, c.want)
		}
	}
}

// Keys never reach a file, the history or the screen: they go to the
// credential store, and the saved server names them.
func TestKeysStayOutOfFiles(t *testing.T) {
	ownSettings(t)
	store := stubKeys(t)
	line := `/mcp add claude mcp add --transport http stitch https://stitch.googleapis.com/mcp --header "X-Goog-Api-Key: abc123secret"`
	if hidden := hideInstallSecrets(line); strings.Contains(hidden, "abc123secret") || !strings.Contains(hidden, "X-Goog-Api-Key") {
		t.Fatal(hidden)
	}
	_, profile, _ := parseInstall("", `--transport http stitch https://stitch.googleapis.com/mcp --header "X-Goog-Api-Key: abc123secret"`)
	own, keys := splitKeys(profile)
	if keys["X_GOOG_API_KEY"] != "abc123secret" || own.Headers["X-Goog-Api-Key"] != "${X_GOOG_API_KEY}" {
		t.Fatalf("%+v %v", own, keys)
	}
	if err := keepMCPKeys("stitch", keys); err != nil {
		t.Fatal(err)
	}
	if err := saveSharedMCP("stitch", own); err != nil {
		t.Fatal(err)
	}
	saved, _ := os.ReadFile(mcpFile())
	if strings.Contains(string(saved), "abc123secret") || !strings.Contains(string(saved), "${X_GOOG_API_KEY}") {
		t.Fatalf("saved: %s", saved)
	}
	if keptMCPKeys("stitch")["X_GOOG_API_KEY"] != "abc123secret" || len(store) != 1 {
		t.Fatal("the key was not kept in the credential store")
	}
	if len(missingKeys("stitch", own)) != 0 {
		t.Fatal("a kept key was asked for again")
	}
}

// keyServer is an MCP server on this computer that answers only with the key.
func keyServer(t *testing.T, header, want string) *httptest.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "keyed"}, nil)
	server.AddTool(&mcp.Tool{Name: "lookup", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(header) != want {
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(site.Close)
	return site
}

func installModel(t *testing.T) *model {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m.mcpContext = ctx
	m.mcpClients = make(map[string]mcpConnection)
	m.mcpFailed = make(map[string]string)
	var err error
	m.project, err = tools.NewProject(m.root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	return &m
}

// A server added with its key header connects with it, in this project and
// a new one, and the model hears that it has it.
func TestAKeyHeaderServerConnectsEverywhere(t *testing.T) {
	ownSettings(t)
	stubKeys(t)
	site := keyServer(t, "X-Api-Key", "abc123secret")
	m := installModel(t)
	cmd := m.mcpCommand(`/mcp add keyed {"url":"` + site.URL + `","headers":{"X-Api-Key":"abc123secret"}}`)
	if cmd == nil {
		t.Fatal(blockText(*m))
	}
	m.Update(cmd())
	if _, ok := m.mcpClients["keyed"]; !ok {
		t.Fatalf("not connected: %s", blockText(*m))
	}
	note := m.serversNote(false, true)
	if !strings.Contains(note, "keyed: connected, 1 tool") {
		t.Fatalf("note: %q", note)
	}
	if m.serversNote(false, true) != "" {
		t.Fatal("the same note was given twice")
	}
	other := installModel(t)
	runAll(other, other.reconnectMCP())
	if _, ok := other.mcpClients["keyed"]; !ok {
		t.Fatalf("it did not connect in another project: %s", blockText(*other))
	}
	// Off in one project stays off there, and the model hears it is gone.
	other.serversNote(false, true)
	other.mcpCommand("/mcp disconnect keyed")
	if !strings.Contains(other.serversNote(false, true), "No MCP server is connected now") {
		t.Fatal("the model was not told the server left")
	}
	again := installModel(t)
	again.stateDir = other.stateDir
	if again.reconnectMCP() != nil {
		t.Fatal("a server disconnected in this project started again here")
	}
}

// runAll runs a command and what it batches, giving each result to the model.
func runAll(m *model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, each := range msg {
			runAll(m, each)
		}
	case nil:
	default:
		next, _ := m.Update(msg)
		*m = *next.(*model)
	}
}

// The key goes with requests to the server's own address only: a redirect
// elsewhere does not carry it.
func TestAKeyGoesOnlyToItsOwnServer(t *testing.T) {
	var leaked string
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("X-Api-Key") + r.Header.Get("Authorization")
	}))
	defer elsewhere.Close()
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
	}))
	defer own.Close()
	ownSettings(t)
	stubKeys(t)
	m := installModel(t)
	result := m.connectMCP("keyed", mcpProfile{URL: own.URL, Headers: map[string]string{"X-Api-Key": "abc123secret"}})
	if result.err == nil {
		t.Fatal("it connected through a redirect")
	}
	if leaked != "" || strings.Contains(result.err.Error(), "abc123secret") {
		t.Fatalf("the key left its server: %q %v", leaked, result.err)
	}
}

// The same server in Codex's and Claude's settings, saved by 1.3 as Codex's,
// starts again: it becomes Mr. Code's own, with the key Codex sends.
func TestAServerFromAnotherAgentBecomesHisOwn(t *testing.T) {
	ownSettings(t)
	stubKeys(t)
	site := keyServer(t, "X-Goog-Api-Key", "goog-secret-1")
	home, _ := os.UserHomeDir()
	t.Setenv("STITCH_KEY", "goog-secret-1")
	files := map[string]string{
		filepath.Join(home, ".claude.json"):          `{"mcpServers":{"stitch":{"type":"http","url":"` + site.URL + `"}}}`,
		filepath.Join(home, ".codex", "config.toml"): "[mcp_servers.stitch]\nurl = \"" + site.URL + "\"\nenv_http_headers = { \"X-Goog-Api-Key\" = \"STITCH_KEY\" }\n",
	}
	for file, data := range files {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// As 1.3 saved it: tied to Codex's file, which another agent's comes before.
	codexFile, _ := json.Marshal(filepath.Join(home, ".codex", "config.toml"))
	old := `{"url":"` + site.URL + `","source":` + string(codexFile) + `}`
	if err := writeState(filepath.Join(legacyMCPDir(), "stitch.json"), []byte(old), false); err != nil {
		t.Fatal(err)
	}
	m := installModel(t)
	runAll(m, m.reconnectMCP())
	if _, ok := m.mcpClients["stitch"]; !ok {
		t.Fatalf("not connected: %s", blockText(*m))
	}
	saved := sharedMCP()["stitch"]
	if saved.Source != "" || saved.URL != site.URL {
		t.Fatalf("not his own: %+v", saved)
	}
	raw, _ := os.ReadFile(mcpFile())
	if strings.Contains(string(raw), "goog-secret-1") {
		t.Fatalf("a key was written: %s", raw)
	}
}

// A tool turned off stays off after a restart, also on a server whose name
// has a hyphen.
func TestATurnedOffToolStaysOff(t *testing.T) {
	ownSettings(t)
	m := installModel(t)
	full := "mcp_aws-mcp_call_aws_0123456789ab"
	m.mcpLabels = map[string]string{full: "aws-mcp · call_aws"}
	m.mcpToggle([]string{"disable", "aws-mcp", "call_aws"}, false)
	if !m.mcpDisabled[full] || !loadDisabledTools()[full] {
		t.Fatalf("off was not kept: %v", m.mcpDisabled)
	}
	next := installModel(t) // the next start
	next.mcpDisabled, next.mcpLabels = loadDisabledTools(), m.mcpLabels
	next.mcpClients["aws-mcp"] = mcpConnection{tools: []agent.Tool{agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: full}}, agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "mcp_aws-mcp_other"}}}}
	next.shareConnected()
	if has := next.connectedTools(); len(has) != 1 || has[0].Spec().Name == full {
		t.Fatalf("after a restart the models have %d tools", len(has))
	}
	m.mcpToggle([]string{"enable", "aws-mcp", "call_aws"}, true)
	if loadDisabledTools()[full] {
		t.Fatal("on again was not kept")
	}
}

// mrcode mcp add, list and remove keep the same list as /mcp.
func TestTheMCPCommandLineKeepsTheList(t *testing.T) {
	ownSettings(t)
	stubKeys(t)
	asked := ""
	ask := func(prompt string) (string, error) { asked = prompt; return "rp-secret", nil }
	out, err := mcpCLI([]string{"add", "runpod", "--url", "https://mcp.runpod.io/", "--bearer-token-env-var", "MRCODE_TEST_NO_SUCH_KEY"}, ask)
	if err != nil || !strings.Contains(out, "runpod added") || !strings.Contains(asked, "MRCODE_TEST_NO_SUCH_KEY") {
		t.Fatalf("%q %v asked %q", out, err, asked)
	}
	if keptMCPKeys("runpod")["MRCODE_TEST_NO_SUCH_KEY"] != "rp-secret" {
		t.Fatal("the key was not kept")
	}
	if out, _ := mcpCLI([]string{"list"}, nil); !strings.Contains(out, "runpod  https://mcp.runpod.io/") {
		t.Fatal(out)
	}
	if _, err := mcpCLI([]string{"remove", "runpod"}, nil); err != nil || len(sharedMCP()) != 0 || len(keptMCPKeys("runpod")) != 0 {
		t.Fatalf("not removed: %v", err)
	}
}

// Saved from the config without the key, a server is read from the one with
// it, when both start the same server.
func TestTheCopyWithTheKeyIsUsed(t *testing.T) {
	keyed := discoveredMCP{mcpProfile: mcpProfile{URL: "https://s.example/mcp", Headers: map[string]string{"K": "${K}"}}, source: "codex"}
	plain := discoveredMCP{mcpProfile: mcpProfile{URL: "https://s.example/mcp/"}, source: "claude", also: []discoveredMCP{keyed}}
	if got, _ := plain.from("claude"); got.source != "codex" {
		t.Fatalf("picked %s", got.source)
	}
	other := discoveredMCP{mcpProfile: mcpProfile{URL: "https://other.example/mcp", Headers: map[string]string{"K": "v"}}, source: "codex"}
	plain.also = []discoveredMCP{other}
	if got, _ := plain.from("claude"); got.source != "claude" {
		t.Fatal("a different server's key was taken")
	}
	// The open project's own config never gives its settings to a server
	// saved from elsewhere, nor stands in for one gone from there.
	mine := discoveredMCP{mcpProfile: mcpProfile{URL: "https://s.example/mcp", Headers: map[string]string{"X": "${SOME_ENV_KEY}"}}, source: "/p/.mcp.json", inProject: true}
	plain.also = []discoveredMCP{mine}
	if got, _ := plain.from("claude"); got.source != "claude" {
		t.Fatal("the project's settings were given to a saved server")
	}
	if _, ok := mine.from("codex"); ok {
		t.Fatal("the project's entry stood in for a server saved elsewhere")
	}
}

// A key a server needs is asked for in the window, in a box that shows only
// dots: typed, it is kept and the server connects with it; left empty, the
// server says what it needs, and nothing waits forever.
func TestAMissingKeyIsAskedForInTheWindow(t *testing.T) {
	ownSettings(t)
	stubKeys(t)
	site := keyServer(t, "X-Api-Key", "typed-secret-1")
	m := installModel(t)
	answer := func(cmd tea.Cmd, keys ...tea.KeyMsg) tea.Msg {
		done := make(chan tea.Msg, 1)
		go func() { done <- cmd() }()
		select {
		case ask := <-m.approvalQueue:
			m.Update(ask)
			// The owner reads the card before answering it.
			m.pending.opened = time.Now().Add(-time.Minute)
		case <-time.After(5 * time.Second):
			t.Fatal("the key was not asked for")
		}
		if !strings.Contains(m.View(), "A key is needed") {
			t.Fatalf("no key box: %s", m.View())
		}
		for _, key := range keys {
			m.Update(key)
		}
		select {
		case msg := <-done:
			return msg
		case <-time.After(10 * time.Second):
			t.Fatal("it waited forever")
		}
		return nil
	}
	cmd := m.mcpCommand(`/mcp add keyed {"url":"` + site.URL + `","headers":{"X-Api-Key":"${MRCODE_TEST_TYPED_KEY}"}}`)
	if cmd == nil {
		t.Fatal(blockText(*m))
	}
	msg := answer(cmd, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("typed-secret-1")}, tea.KeyMsg{Type: tea.KeyEnter})
	if strings.Contains(m.View(), "typed-secret-1") {
		t.Fatal("the key was shown")
	}
	m.Update(msg)
	if _, ok := m.mcpClients["keyed"]; !ok || keptMCPKeys("keyed")["MRCODE_TEST_TYPED_KEY"] != "typed-secret-1" {
		t.Fatalf("not connected with the typed key: %s", blockText(*m))
	}
	cmd = m.mcpCommand(`/mcp add other {"url":"` + site.URL + `","headers":{"X-Api-Key":"${MRCODE_TEST_UNGIVEN_KEY}"}}`)
	result, _ := answer(cmd, tea.KeyMsg{Type: tea.KeyEsc}).(mcpResult)
	if result.err == nil || !strings.Contains(result.err.Error(), "needs MRCODE_TEST_UNGIVEN_KEY") {
		t.Fatalf("%+v", result)
	}
}

// Every way of typing /mcp add keeps its keys out of the history and of a
// folded paste's file; an address with its key inside is not added.
func TestNoFormOfAddKeepsAKey(t *testing.T) {
	ownSettings(t)
	stubKeys(t)
	for _, line := range []string{
		`/mcp add stitch {"url":"https://stitch.googleapis.com/mcp","headers":{"X-Goog-Api-Key":"abc123secret"}}`,
		`/mcps add claude mcp add --transport http stitch https://stitch.googleapis.com/mcp -H "X-Goog-Api-Key: abc123secret"`,
		`/mcp  add Stitch -e TOKEN=abc123secret -- npx stitch`,
		`/mcp add {"mcpServers":{"eleven":{"command":"uvx","env":{"ELEVENLABS_API_KEY":"abc123secret"}}}}`,
		`/mcp add docs https://docs.example.com/mcp?api_key=abc123secret`,
		`/mcp add docs -H "Authorization: Bearer abc123secret" https://docs.example.com/mcp`,
	} {
		if !isMCPAdd(line) {
			t.Errorf("not read as /mcp add: %s", line)
		}
		if hidden := hideInstallSecrets(line); strings.Contains(hidden, "abc123secret") {
			t.Errorf("kept: %s", hidden)
		}
	}
	m := installModel(t)
	folded := m.foldPaste(strings.Repeat("x\n", 9) + `{"url":"https://docs.example.com/mcp","headers":{"X-Key":"abc123secret"}}`)
	m.runCommand("/mcp add docs " + folded)
	for _, path := range m.foldedPastes {
		if data, _ := os.ReadFile(path); strings.Contains(string(data), "abc123secret") {
			t.Fatalf("a folded paste kept the key: %s", data)
		}
	}
	m.mcpPending = 0
	m.runCommand("/mcp add docs https://docs.example.com/mcp?api_key=abc123secret")
	if _, err := os.Stat(mcpFile()); err == nil {
		raw, _ := os.ReadFile(mcpFile())
		if strings.Contains(string(raw), "abc123secret") {
			t.Fatalf("saved with the key: %s", raw)
		}
	}
	if !strings.Contains(blockText(*m), "settings after ?") {
		t.Fatal(blockText(*m))
	}
}

// Flags another agent's line has that take a value never become the name,
// and a program's own flags stay the program's.
func TestOtherAgentsFlagsKeepTheirValues(t *testing.T) {
	name, profile, err := parseInstall("", `claude mcp add --timeout 5000 --description "my docs" --callback-port 8080 docs https://docs.example.com/mcp`)
	if err != nil || name != "docs" || profile.URL != "https://docs.example.com/mcp" {
		t.Fatalf("%q %+v %v", name, profile, err)
	}
	name, profile, err = parseInstall("", `claude mcp add notes npx -y notes-server -e LEVEL=1`)
	if err != nil || name != "notes" || !slices.Equal(profile.Command, []string{"npx", "-y", "notes-server", "-e", "LEVEL=1"}) {
		t.Fatalf("%q %+v %v", name, profile, err)
	}
}

// Removed, a server starts in no project, also one it was connected in; a
// server defined in a project's own config stays that project's.
func TestARemovedServerStartsNowhere(t *testing.T) {
	ownSettings(t)
	stubKeys(t)
	config, _ := os.UserConfigDir()
	box := func(id, root string) *model {
		m := installModel(t)
		m.root = root
		m.stateDir = filepath.Join(config, "mrcode", "projects", id)
		markFolder(m.stateDir, root)
		return m
	}
	a, b := box("a", t.TempDir()), box("b", t.TempDir())
	profile := mcpProfile{Command: []string{"no-such-notes-server"}}
	for _, m := range []*model{a, b} {
		data, _ := json.Marshal(profile)
		if err := writeState(filepath.Join(m.stateDir, "mcps", "notes.json"), data, false); err != nil {
			t.Fatal(err)
		}
	}
	a.shareMCP("notes", profile)
	own := mcpProfile{Command: []string{"x"}, Source: filepath.Join(b.root, ".mcp.json")}
	data, _ := json.Marshal(own)
	if err := writeState(filepath.Join(b.stateDir, "mcps", "local.json"), data, false); err != nil {
		t.Fatal(err)
	}
	a.mcpCommand("/mcp remove notes")
	runAll(b, b.reconnectMCP())
	if _, tried := b.mcpFailed["notes"]; tried || strings.Contains(blockText(*b), "notes") {
		t.Fatalf("a removed server started in another project: %s", blockText(*b))
	}
	if _, err := os.Stat(filepath.Join(b.stateDir, "mcps", "local.json")); err != nil {
		t.Fatal("a project's own server was taken away")
	}
	// The same from the terminal.
	b.shareMCP("notes", profile)
	if _, err := mcpCLI([]string{"remove", "notes"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(b.stateDir, "mcps", "notes.json")); err == nil {
		t.Fatal("the terminal's remove left a project's copy")
	}
	if _, err := mcpCLI([]string{"add", "docs", "https://docs.example.com/mcp?api_key=abc123secret"}, nil); err == nil || len(sharedMCP()) != 0 {
		t.Fatal("an address with its key inside was added from the terminal")
	}
}

// A setting a server needs is asked for, kept and given to it; a key given
// for a server that was not added is not kept.
func TestWhatAServerNeedsIsAskedFor(t *testing.T) {
	ownSettings(t)
	stubKeys(t)
	needs := mcpProfile{Command: []string{"x"}, Needs: []string{"MRCODE_NO_SUCH", "MRCODE_MAYBE?"}}
	if missing := missingKeys("s", needs); len(missing) != 1 || missing[0] != "MRCODE_NO_SUCH" {
		t.Fatalf("asked for %v", missing)
	}
	m := installModel(t)
	if got := m.connectMCP("s", needs); got.err == nil || !strings.Contains(got.err.Error(), "needs MRCODE_NO_SUCH") {
		t.Fatalf("got %v", got.err)
	}
	if err := keepMCPKeys("s", map[string]string{"MRCODE_NO_SUCH": "v"}); err != nil {
		t.Fatal(err)
	}
	needs.Command = []string{"no-such-program-here"}
	if got := m.connectMCP("s", needs); got.err == nil || strings.Contains(got.err.Error(), "MRCODE_NO_SUCH") {
		t.Fatalf("the kept one was not used: %v", got.err)
	}
	line := []string{"add", "keyed", "--url", "https://x.example/mcp", "--bearer-token-env-var", "MRCODE_NO_SUCH_2", "--header", "X-Api-Key: fakesecretvalue1"}
	if _, err := mcpCLI(line, func(string) (string, error) { return "", nil }); err == nil || len(keptMCPKeys("keyed")) != 0 {
		t.Fatalf("nothing was added, yet a key is kept: %v", err)
	}
}

// A header and a setting whose names make one key keep both values.
func TestTwoKeysOfOneNameStayTwo(t *testing.T) {
	own, keys := splitKeys(mcpProfile{Env: map[string]string{"API_KEY": "fakesecretone11"}, Headers: map[string]string{"api-key": "fakesecrettwo22"}})
	if len(keys) != 2 || own.Env["API_KEY"] == own.Headers["api-key"] {
		t.Fatalf("%v %v", own, keys)
	}
}

// What failed, and a list of the project's that cannot be read, reach the
// model also when nothing is connected; a tool nobody has is not "disabled".
func TestServersThatFailedAreSaid(t *testing.T) {
	ownSettings(t)
	m := installModel(t)
	m.mcpFailed["notes"] = "no such program"
	if note := m.serversNote(false, true); !strings.Contains(note, "notes: did not connect: no such program") {
		t.Errorf("note %q", note)
	}
	delete(m.mcpFailed, "notes")
	if err := os.MkdirAll(filepath.Join(m.root, ".mrcode"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.root, ".mrcode", "mcp.json"), []byte(`{"mcpServers": {`), 0o600); err != nil {
		t.Fatal(err)
	}
	if note := m.serversNote(false, true); !strings.Contains(note, ".mrcode/mcp.json could not be read") {
		t.Errorf("note %q", note)
	}
	if said := m.mcpToggle([]string{"disable", "notes", "nothing"}, false); !strings.Contains(said, "No connected server") || len(m.mcpDisabled) != 0 {
		t.Errorf("said %q", said)
	}
}
