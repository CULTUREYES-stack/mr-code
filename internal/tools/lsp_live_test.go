package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// noTypeScript passes the test over where the server has no TypeScript to read
// with; any other error is a failure.
func noTypeScript(t *testing.T, err error) {
	t.Helper()
	if strings.Contains(err.Error(), "valid TypeScript installation") {
		t.Skip("typescript is not installed")
	}
}

// With a language server installed, navigation finds a definition in a
// folder whose name has a space, twice, on one running server.
func TestCodeNavigationOnARunningServer(t *testing.T) {
	if _, err := exec.LookPath("typescript-language-server"); err != nil {
		t.Skip("typescript-language-server is not installed")
	}
	stopLanguageServers()
	t.Cleanup(stopLanguageServers)
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "my lib"), 0700)
	_ = os.WriteFile(filepath.Join(root, "my lib", "a.js"), []byte("function greet() { return 1 }\nmodule.exports = { greet }\n"), 0600)
	_ = os.WriteFile(filepath.Join(root, "b.js"), []byte("const { greet } = require('./my lib/a.js')\ngreet()\n"), 0600)
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out, err := p.lspNavigate(context.Background(), "b.js", "definition", 2, 1)
		if err != nil {
			noTypeScript(t, err)
			t.Fatalf("the language server could not answer: %v", err)
		}
		if !strings.Contains(out, "my lib/a.js:1:") {
			t.Fatalf("definition: %q", out)
		}
	}
	if len(languageServers.running) != 1 {
		t.Fatalf("%d servers running, want one kept", len(languageServers.running))
	}
}

// After an edit the model gets the errors the language server finds in the
// file, and a clean file adds nothing.
func TestAnEditBringsBackTheServersErrors(t *testing.T) {
	if _, err := exec.LookPath("typescript-language-server"); err != nil {
		t.Skip("typescript-language-server is not installed")
	}
	defer func(seconds int) { Limits.EditCheckSeconds = seconds }(Limits.EditCheckSeconds)
	Limits.EditCheckSeconds = 15
	root := t.TempDir()
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	p.CheckEdits = true
	if _, err := p.languageServer(context.Background(), []string{"typescript-language-server", "--stdio"}, true); err != nil {
		noTypeScript(t, err)
		t.Fatalf("the language server did not start: %v", err)
	}
	result, err := p.edit(context.Background(), []byte(`{"path":"a.ts","content":"const total: number = \"ten\"\nexport { total }\n"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, "finds errors") {
		t.Fatalf("the server sent no errors: %s", result.Content)
	}
	if !strings.Contains(result.Content, "a.ts:1:") {
		t.Fatalf("errors not placed: %s", result.Content)
	}
	result, _ = p.edit(context.Background(), []byte(`{"path":"a.ts","content":"const total: number = 10\nexport { total }\n"}`))
	if strings.Contains(result.Content, "finds errors") {
		t.Fatalf("a clean file brought errors: %s", result.Content)
	}
}

// A stand-in language server: it publishes an error for each line that says
// ERR, the way a real one publishes after a change.
func TestMain(m *testing.M) {
	if os.Getenv("MRCODE_STAND_IN_LSP") == "" {
		os.Exit(m.Run())
	}
	if os.Getenv("MRCODE_STAND_IN_LSP") == "slow" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	in := bufio.NewReader(os.Stdin)
	send := func(v any) {
		data, _ := json.Marshal(v)
		fmt.Printf("Content-Length: %d\r\n\r\n%s", len(data), data)
	}
	for {
		length := 0
		for {
			line, err := in.ReadString('\n')
			if err != nil {
				os.Exit(0)
			}
			if line = strings.TrimSpace(line); line == "" {
				break
			}
			fmt.Sscanf(line, "Content-Length: %d", &length)
		}
		body := make([]byte, length)
		_, _ = io.ReadFull(in, body)
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				TextDocument   struct{ URI, Text string } `json:"textDocument"`
				Position       struct{ Line, Character int }
				ContentChanges []struct{ Text string } `json:"contentChanges"`
			} `json:"params"`
		}
		_ = json.Unmarshal(body, &msg)
		switch msg.Method {
		case "initialize":
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"capabilities": map[string]any{}}})
		case "textDocument/didOpen", "textDocument/didChange":
			text := msg.Params.TextDocument.Text
			if len(msg.Params.ContentChanges) > 0 {
				text = msg.Params.ContentChanges[0].Text
			}
			problems := []any{}
			for i, line := range strings.Split(text, "\n") {
				if strings.Contains(line, "ERR") {
					problems = append(problems, map[string]any{"severity": 1, "message": "bad line\nmore", "range": map[string]any{"start": map[string]any{"line": i, "character": 2}}})
				}
			}
			send(map[string]any{"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics", "params": map[string]any{"uri": msg.Params.TextDocument.URI, "diagnostics": problems}})
		case "textDocument/documentSymbol":
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": standInSymbols(msg.Params.TextDocument.URI)})
		case "textDocument/references":
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": standInReferences(msg.Params.TextDocument.URI, msg.Params.Position.Line)})
		case "textDocument/definition":
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": []any{map[string]any{"uri": msg.Params.TextDocument.URI, "range": map[string]any{"start": map[string]any{"line": 0, "character": 4}}}}})
		default:
			if len(msg.ID) > 0 {
				send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
			}
		}
	}
}

// An edit brings back the errors the server finds in the file, and nothing
// when the file is clean; a server not yet running never makes it wait.
func TestAnEditBringsBackTheErrorsFound(t *testing.T) {
	t.Setenv("MRCODE_STAND_IN_LSP", "1")
	defer func(found func(string) ([]string, string, bool)) { lspServerFor = found }(lspServerFor)
	lspServerFor = func(string) ([]string, string, bool) { return []string{os.Args[0]}, "text", true }
	root := t.TempDir()
	// The stand-in works in the folder: it stops before the folder is removed,
	// which Windows refuses while a program works in it.
	t.Cleanup(stopLanguageServers)
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	// The stand-in is the test program in Go's temp folder, which the Linux
	// sandbox replaces with the project's own: a trusted project runs it as is.
	p.Trusted = func() bool { return true }
	// Off, an edit starts nothing.
	result, _ := p.edit(context.Background(), []byte(`{"path":"a.txt","content":"ok\n"}`))
	time.Sleep(200 * time.Millisecond)
	languageServers.Lock()
	busy := len(languageServers.running) + len(languageServers.starting)
	languageServers.Unlock()
	if busy != 0 {
		t.Fatal("an edit started a server while errors after edits was off")
	}
	var started []string
	var startedMu sync.Mutex
	p.OnServerStart = func(program string) { startedMu.Lock(); started = append(started, program); startedMu.Unlock() }
	p.CheckEdits = true
	result, _ = p.edit(context.Background(), []byte(`{"path":"a.txt","content":"ok\n  ERR\n"}`))
	if strings.Contains(result.Content, "errors") {
		t.Fatalf("waited for a cold server: %s", result.Content)
	}
	for start := time.Now(); time.Since(start) < 10*time.Second; time.Sleep(20 * time.Millisecond) {
		if client, _ := p.languageServer(context.Background(), []string{os.Args[0]}, false); client != nil {
			break
		}
	}
	result, _ = p.edit(context.Background(), []byte(`{"path":"a.txt","content":"ok\nfine\n  ERR\n"}`))
	startedMu.Lock()
	told := len(started)
	startedMu.Unlock()
	if told != 1 {
		t.Fatalf("the owner was told of %d server starts, not 1", told)
	}
	if !strings.Contains(result.Content, "a.txt:3:3: bad line") || strings.Contains(result.Content, "more") {
		t.Fatalf("errors not brought back: %s", result.Content)
	}
	result, _ = p.edit(context.Background(), []byte(`{"path":"a.txt","content":"all fine\n"}`))
	if strings.Contains(result.Content, "errors") {
		t.Fatalf("a clean file brought errors: %s", result.Content)
	}
	// Code navigation goes through the same reader.
	for range 2 {
		if found, err := p.lspNavigate(context.Background(), "a.txt", "definition", 1, 1); err != nil || found != "a.txt:1:5" {
			t.Fatalf("definition: %q %v", found, err)
		}
	}
}

// A language server runs the project's code: with no sandbox it needs the
// owner's yes, once, and a look nobody asked for never asks.
func TestAServerWithNoSandboxNeedsAYes(t *testing.T) {
	t.Setenv("MRCODE_SANDBOX", "off")
	asked, yes := 0, false
	project := func() *Project {
		p, err := NewProject(t.TempDir(), func(_ context.Context, action, detail string) (bool, error) {
			asked++
			if action != "run command" || !strings.Contains(detail, "Command: some-server --stdio") {
				t.Errorf("%s: %s", action, detail)
			}
			return yes, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	server := []string{"some-server", "--stdio"}
	p := project()
	if p.mayServe(t.Context(), server, false) == nil || asked != 0 {
		t.Fatalf("started unasked, asked %d", asked)
	}
	if p.mayServe(t.Context(), server, true) == nil || p.mayServe(t.Context(), server, true) == nil || asked != 1 {
		t.Fatalf("a no does not hold, asked %d", asked)
	}
	yes, p = true, project()
	if p.mayServe(t.Context(), server, true) != nil || p.mayServe(t.Context(), server, false) != nil || asked != 2 {
		t.Fatalf("a yes does not hold, asked %d", asked)
	}
	p = project()
	p.Trusted = func() bool { return true }
	if p.mayServe(t.Context(), server, false) != nil || asked != 2 {
		t.Fatal("trusted was asked")
	}
}

// A server that cannot start is not started again by every edit.
func TestAServerThatCannotStartIsLeftAlone(t *testing.T) {
	defer func(found func(string) ([]string, string, bool)) { lspServerFor = found }(lspServerFor)
	lspServerFor = func(string) ([]string, string, bool) { return []string{os.Args[0], "-test.run=^$"}, "text", true }
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	p.CheckEdits = true
	args := []string{os.Args[0], "-test.run=^$"}
	p.languageServer(context.Background(), args, false)
	key := args[0] + "\x00" + p.Root
	for start := time.Now(); time.Since(start) < 10*time.Second; time.Sleep(20 * time.Millisecond) {
		languageServers.Lock()
		done := languageServers.starting[key] == nil
		languageServers.Unlock()
		if done {
			break
		}
	}
	languageServers.Lock()
	failed := languageServers.failed[key]
	languageServers.Unlock()
	if !failed {
		t.Fatal("the failed start was not remembered")
	}
	p.languageServer(context.Background(), args, false)
	languageServers.Lock()
	again := languageServers.starting[key] != nil
	languageServers.Unlock()
	if again {
		t.Fatal("started again")
	}
}

// stopLanguageServers ends every server a test started.
func stopLanguageServers() {
	languageServers.Lock()
	running := languageServers.running
	languageServers.running = nil
	languageServers.Unlock()
	for _, client := range running {
		client.close()
	}
}
