package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// lspClient is a minimal Language Server Protocol client over stdio. It speaks
// the real LSP wire protocol (JSON-RPC 2.0 with Content-Length framing) so the
// same code drives gopls, pyright-langserver, typescript-language-server and
// rust-analyzer — one implementation for every language.
type lspClient struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	reader *bufio.Reader
	mu     sync.Mutex
	nextID int
	// asking holds one request at a time; opened is each file's version.
	asking sync.Mutex
	opened map[string]int
}

// languageServers keeps each started server running for the session, so a
// call does not wait for a cold start every time.
var languageServers struct {
	sync.Mutex
	running map[string]*lspClient
}

type lspLocation struct {
	URI   string `json:"uri"`
	Range struct {
		Start struct {
			Line      int `json:"line"`
			Character int `json:"character"`
		} `json:"start"`
	} `json:"range"`
}

func newLSPClient(ctx context.Context, args []string, rootPath string) (*lspClient, error) {
	// The server lives past this call; it ends with the session.
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = CommandEnv(os.Environ())
	cmd.Dir = rootPath
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &lspClient{cmd: cmd, stdin: stdin, reader: bufio.NewReaderSize(stdout, 1<<20), opened: map[string]int{}}
	rootURI := fileURI(rootPath)
	initParams := map[string]any{
		"processId": os.Getpid(),
		"rootUri":   rootURI,
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"definition": map[string]any{"linkSupport": true},
				"references": map[string]any{},
			},
		},
	}
	if _, err := c.ask(ctx, "initialize", initParams); err != nil {
		c.close()
		return nil, err
	}
	_ = c.notify("initialized", map[string]any{})
	return c, nil
}

// show gives the server the file's current text.
func (c *lspClient) show(path, languageID string, content []byte) {
	version := c.opened[path] + 1
	c.opened[path] = version
	if version == 1 {
		_ = c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{
			"uri": fileURI(path), "languageId": languageID, "version": version, "text": string(content)}})
		return
	}
	_ = c.notify("textDocument/didChange", map[string]any{
		"textDocument":   map[string]any{"uri": fileURI(path), "version": version},
		"contentChanges": []any{map[string]any{"text": string(content)}}})
}

// ask sends one request and waits for its answer until ctx ends.
func (c *lspClient) ask(ctx context.Context, method string, params any) (json.RawMessage, error) {
	type answer struct {
		raw json.RawMessage
		err error
	}
	done := make(chan answer, 1)
	go func() {
		raw, err := c.request(method, params)
		done <- answer{raw, err}
	}()
	select {
	case a := <-done:
		return a.raw, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *lspClient) writeMsg(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err = fmt.Fprintf(c.stdin, "Content-Length: %d\r\n\r\n%s", len(data), data)
	return err
}

func (c *lspClient) notify(method string, params any) error {
	return c.writeMsg(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *lspClient) request(method string, params any) (json.RawMessage, error) {
	c.nextID++
	id := c.nextID
	if err := c.writeMsg(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	for {
		msg, err := c.readMsg()
		if err != nil {
			return nil, err
		}
		// Skip server notifications/requests; wait for our response by id.
		var respID int
		if json.Unmarshal(msg["id"], &respID) == nil && respID == id {
			if e, ok := msg["error"]; ok && len(e) > 0 && string(e) != "null" {
				return nil, fmt.Errorf("lsp error: %s", string(e))
			}
			return msg["result"], nil
		}
		// Respond to server->client requests so the server doesn't hang.
		if _, hasMethod := msg["method"]; hasMethod {
			if _, hasID := msg["id"]; hasID {
				_ = c.writeMsg(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(msg["id"]), "result": nil})
			}
		}
	}
}

func (c *lspClient) readMsg() (map[string]json.RawMessage, error) {
	length := 0
	for {
		line, err := c.reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if name, val, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			length, _ = strconv.Atoi(strings.TrimSpace(val))
		}
	}
	if length <= 0 || length > 8<<20 {
		return nil, fmt.Errorf("invalid LSP message length %d", length)
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(c.reader, body); err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func (c *lspClient) close() {
	_ = c.notify("shutdown", nil)
	_ = c.notify("exit", nil)
	_ = c.stdin.Close()
	if c.cmd != nil {
		_ = c.cmd.Wait()
	}
}

// lspServerFor picks the language server and language id for a file extension.
func lspServerFor(ext string) (args []string, languageID string, ok bool) {
	switch ext {
	case ".go":
		return []string{"gopls"}, "go", true
	case ".py", ".pyi":
		return []string{"pyright-langserver", "--stdio"}, "python", true
	case ".ts":
		return []string{"typescript-language-server", "--stdio"}, "typescript", true
	case ".tsx":
		return []string{"typescript-language-server", "--stdio"}, "typescriptreact", true
	case ".js":
		return []string{"typescript-language-server", "--stdio"}, "javascript", true
	case ".jsx":
		return []string{"typescript-language-server", "--stdio"}, "javascriptreact", true
	case ".rs":
		return []string{"rust-analyzer"}, "rust", true
	default:
		return nil, "", false
	}
}

// lspNavigate runs a real definition or references request through a language
// server and returns the results as readable file:line:col lines.
func (p *Project) lspNavigate(ctx context.Context, path, kind string, line, column int) (string, error) {
	ext := strings.ToLower(filepath.Ext(path))
	args, languageID, ok := lspServerFor(ext)
	if !ok {
		return "", fmt.Errorf("no language server configured for %s files", ext)
	}
	if _, err := exec.LookPath(args[0]); err != nil {
		return "", fmt.Errorf("%s is not installed", args[0])
	}
	resolved, err := p.resolve(path, false)
	if err != nil {
		return "", err
	}
	content, err := os.ReadFile(resolved)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(Limits.LSPSeconds)*time.Second)
	defer cancel()
	key := args[0] + "\x00" + p.Root
	languageServers.Lock()
	client := languageServers.running[key]
	if client == nil {
		client, err = newLSPClient(ctx, args, p.Root)
		if err != nil {
			languageServers.Unlock()
			return "", err
		}
		if languageServers.running == nil {
			languageServers.running = map[string]*lspClient{}
		}
		languageServers.running[key] = client
	}
	languageServers.Unlock()
	client.asking.Lock()
	defer client.asking.Unlock()
	// A server that stops answering is closed and started fresh next time.
	drop := func() {
		languageServers.Lock()
		if languageServers.running[key] == client {
			delete(languageServers.running, key)
		}
		languageServers.Unlock()
		go client.close()
	}
	client.show(resolved, languageID, content)
	method := "textDocument/definition"
	if kind == "references" {
		method = "textDocument/references"
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": fileURI(resolved)},
		"position":     map[string]any{"line": line - 1, "character": column - 1},
	}
	if kind == "references" {
		params["context"] = map[string]any{"includeDeclaration": true}
	}
	raw, err := client.ask(ctx, method, params)
	if err != nil {
		drop()
		return "", err
	}
	locs := parseLocations(raw)
	if len(locs) == 0 {
		return "No results.", nil
	}
	var out []string
	for _, loc := range locs {
		if len(out) >= 50 {
			break
		}
		file := strings.TrimPrefix(loc.URI, "file://")
		if u, err := url.PathUnescape(file); err == nil {
			file = u
		}
		if resolved, err := filepath.EvalSymlinks(file); err == nil {
			file = resolved
		}
		if rel, err := filepath.Rel(p.Root, file); err == nil && filepath.IsLocal(rel) {
			file = rel
		}
		out = append(out, fmt.Sprintf("%s:%d:%d", file, loc.Range.Start.Line+1, loc.Range.Start.Character+1))
	}
	return strings.Join(out, "\n"), nil
}

func parseLocations(raw json.RawMessage) []lspLocation {
	if len(raw) == 0 {
		return nil
	}
	// A single Location.
	var one lspLocation
	if json.Unmarshal(raw, &one) == nil && one.URI != "" {
		return []lspLocation{one}
	}
	// An array of Location or LocationLink.
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	var out []lspLocation
	for _, item := range list {
		var loc lspLocation
		if json.Unmarshal(item, &loc) == nil && loc.URI != "" {
			out = append(out, loc)
			continue
		}
		// LocationLink uses targetUri + targetRange.
		var link struct {
			TargetURI   string `json:"targetUri"`
			TargetRange struct {
				Start struct {
					Line      int `json:"line"`
					Character int `json:"character"`
				} `json:"start"`
			} `json:"targetRange"`
		}
		if json.Unmarshal(item, &link) == nil && link.TargetURI != "" {
			var loc lspLocation
			loc.URI = link.TargetURI
			loc.Range.Start.Line = link.TargetRange.Start.Line
			loc.Range.Start.Character = link.TargetRange.Start.Character
			out = append(out, loc)
		}
	}
	return out
}

// fileURI is the file URL of a path, escaped, so a path with spaces or other
// marks reaches the language server intact.
func fileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
}

// installedLanguageServers names the languages whose server is installed.
func installedLanguageServers() []string {
	var found []string
	for _, server := range []struct{ name, language string }{
		{"gopls", "Go"}, {"pyright-langserver", "Python"}, {"typescript-language-server", "TypeScript and JavaScript"}, {"rust-analyzer", "Rust"},
	} {
		if _, err := exec.LookPath(server.name); err == nil {
			found = append(found, server.language)
		}
	}
	return found
}
