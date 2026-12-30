package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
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
	asking chan struct{}
	opened map[string]int
	// One reader takes every message: answers go to the request waiting for
	// them, and the errors the server publishes for each file are kept.
	waiting  map[int]chan map[string]json.RawMessage
	readErr  error
	problems map[string][]lspProblem
	// published counts each file's publishes, so a wait sees a new one.
	published map[string]int
	changed   *sync.Cond
	// pulls: the server answers a request for a file's errors, so nothing
	// waits for it to publish them.
	pulls bool
	// started and onDisk tell what changed since the server last heard.
	started time.Time
	onDisk  map[string]time.Time
}

type lspProblem struct {
	Severity int    `json:"severity"`
	Message  string `json:"message"`
	Range    struct {
		Start struct {
			Line      int `json:"line"`
			Character int `json:"character"`
		} `json:"start"`
	} `json:"range"`
}

// languageServers keeps each started server running for the session, so a
// call does not wait for a cold start every time.
var languageServers struct {
	sync.Mutex
	running map[string]*lspClient
	// starting is closed when the start ends, well or not.
	starting map[string]chan struct{}
	// failed: a server that could not start is not started again by edits
	// in this session.
	failed map[string]bool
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

func newLSPClient(ctx context.Context, args []string, rootPath string, outside bool) (*lspClient, error) {
	// The server lives past this call; it ends with the session.
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = CommandEnv(os.Environ())
	cmd.Dir = rootPath
	// A language server runs the project's own code (build scripts, the
	// project's plugins), so it runs in the sandbox as commands do, unless the
	// owner set the project to trusted.
	if !outside {
		sandbox(cmd, rootPath, "", false)
	}
	ownSession(cmd)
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
	c := &lspClient{cmd: cmd, stdin: stdin, reader: bufio.NewReaderSize(stdout, 1<<20), asking: make(chan struct{}, 1), opened: map[string]int{}, started: time.Now(),
		waiting: map[int]chan map[string]json.RawMessage{}, problems: map[string][]lspProblem{}, published: map[string]int{}}
	c.changed = sync.NewCond(&c.mu)
	go c.readAll()
	rootURI := fileURI(rootPath)
	initParams := map[string]any{
		"processId": os.Getpid(),
		"rootUri":   rootURI,
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"definition":         map[string]any{"linkSupport": true},
				"references":         map[string]any{},
				"documentSymbol":     map[string]any{"hierarchicalDocumentSymbolSupport": true},
				"publishDiagnostics": map[string]any{},
			},
		},
	}
	raw, err := c.ask(ctx, "initialize", initParams)
	if err != nil {
		c.close()
		return nil, err
	}
	var started struct {
		Capabilities struct {
			DiagnosticProvider json.RawMessage `json:"diagnosticProvider"`
		} `json:"capabilities"`
	}
	if json.Unmarshal(raw, &started) == nil {
		c.pulls = len(started.Capabilities.DiagnosticProvider) > 0 && string(started.Capabilities.DiagnosticProvider) != "null"
	}
	_ = c.notify("initialized", map[string]any{})
	return c, nil
}

// hold takes the server for one request, or gives up when ctx ends.
func (c *lspClient) hold(ctx context.Context) error {
	select {
	case c.asking <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *lspClient) letGo() { <-c.asking }

// ended reports a server that no longer answers.
func (c *lspClient) ended() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readErr != nil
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
	answer := make(chan map[string]json.RawMessage, 1)
	c.mu.Lock()
	if c.readErr != nil {
		c.mu.Unlock()
		return nil, c.readErr
	}
	c.nextID++
	id := c.nextID
	c.waiting[id] = answer
	c.mu.Unlock()
	if err := c.writeMsg(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	msg, ok := <-answer
	if !ok {
		return nil, c.readErr
	}
	if e, ok := msg["error"]; ok && len(e) > 0 && string(e) != "null" {
		return nil, fmt.Errorf("lsp error: %s", string(e))
	}
	return msg["result"], nil
}

// readAll reads the server until it ends: answers go to their request,
// published errors are kept, and a request from the server is answered so
// it does not hang.
func (c *lspClient) readAll() {
	for {
		msg, err := c.readMsg()
		c.mu.Lock()
		if err != nil {
			c.readErr = err
			for id, answer := range c.waiting {
				close(answer)
				delete(c.waiting, id)
			}
			c.changed.Broadcast()
			c.mu.Unlock()
			return
		}
		method := ""
		_ = json.Unmarshal(msg["method"], &method)
		var id int
		hasID := json.Unmarshal(msg["id"], &id) == nil
		switch {
		case method == "textDocument/publishDiagnostics":
			var params struct {
				URI         string       `json:"uri"`
				Diagnostics []lspProblem `json:"diagnostics"`
			}
			if json.Unmarshal(msg["params"], &params) == nil {
				c.problems[params.URI] = params.Diagnostics
				c.published[params.URI]++
				c.changed.Broadcast()
			}
		case method == "" && hasID:
			if answer := c.waiting[id]; answer != nil {
				answer <- msg
				delete(c.waiting, id)
			}
		}
		c.mu.Unlock()
		if method != "" && len(msg["id"]) > 0 {
			_ = c.writeMsg(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(msg["id"]), "result": nil})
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
		// One that does not end when asked is ended.
		late := time.AfterFunc(3*time.Second, func() { _ = c.cmd.Process.Kill() })
		defer late.Stop()
		_ = c.cmd.Wait()
	}
}

// lspServerFor picks the language server and language id for a file extension.
var lspServerFor = func(ext string) (args []string, languageID string, ok bool) {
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
	if err := p.mayServe(ctx, args, true); err != nil {
		return "", err
	}
	ctx, cancel := lspTime(ctx)
	defer cancel()
	client, err := p.languageServer(ctx, args, true)
	if err != nil {
		return "", err
	}
	if err := client.hold(ctx); err != nil {
		return "", err
	}
	defer client.letGo()
	if files, err := p.projectFiles(ctx, ""); err == nil {
		p.refresh(client, args[0], files)
	}
	drop := func() { p.dropServer(args, client) }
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
		return args[0] + " named none. That is not proof: it can still be reading the project, and it does not see a use made by name while the program runs. search_files finds the name in the text.", nil
	}
	var out []string
	for _, loc := range locs {
		if len(out) >= 50 {
			break
		}
		out = append(out, fmt.Sprintf("%s:%d:%d", p.locationFile(loc), loc.Range.Start.Line+1, loc.Range.Start.Character+1))
	}
	return strings.Join(out, "\n"), nil
}

// mayServe reports whether a language server may start. It runs the project's
// own code, so where no sandbox holds it, it needs the yes a command needs.
// ask is false for a look nobody asked for: that one goes on without it.
func (p *Project) mayServe(ctx context.Context, args []string, ask bool) error {
	if p.opened() || sandboxHere("") != SandboxNone {
		return nil
	}
	program := filepath.Base(args[0])
	yes, asked := p.servers.Load(args[0])
	if !asked {
		if !ask || p.ApproveCommand == nil {
			return errors.New(program + " runs the project's code, no sandbox is here to hold it, and the owner was not asked yet")
		}
		ok, err := p.ApproveCommand(ctx, "run command", fmt.Sprintf("Working directory: %s\nNetwork: open (no sandbox on this system)\nCommand: %s", p.Root, strings.Join(append([]string{program}, args[1:]...), " ")))
		if err != nil {
			return err
		}
		p.servers.Store(args[0], ok)
		yes = ok
	}
	if yes != true {
		return errors.New("the owner said no to " + program)
	}
	return nil
}

// languageServer is the running server for this project, started when wait
// is true. Without wait a server not yet running starts in the background,
// and nil comes back now: an edit never waits for a cold start.
func (p *Project) languageServer(ctx context.Context, args []string, wait bool) (*lspClient, error) {
	key := args[0] + "\x00" + p.Root
	for {
		languageServers.Lock()
		if languageServers.running == nil {
			languageServers.running = map[string]*lspClient{}
			languageServers.starting = map[string]chan struct{}{}
			languageServers.failed = map[string]bool{}
		}
		if client := languageServers.running[key]; client != nil {
			if !client.ended() {
				languageServers.Unlock()
				return client, nil
			}
			// It ended by itself. One that does so at once is not started
			// again by every edit.
			delete(languageServers.running, key)
			languageServers.failed[key] = time.Since(client.started) < time.Minute
			go client.close()
		}
		if under := languageServers.starting[key]; under != nil {
			languageServers.Unlock()
			if !wait {
				return nil, nil
			}
			select {
			case <-under:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if !wait && languageServers.failed[key] {
			languageServers.Unlock()
			return nil, nil
		}
		under := make(chan struct{})
		languageServers.starting[key] = under
		languageServers.Unlock()
		// The start is slow, so nobody else is held up by it.
		start := func(ctx context.Context) (*lspClient, error) {
			client, err := newLSPClient(ctx, args, p.Root, p.opened())
			languageServers.Lock()
			delete(languageServers.starting, key)
			languageServers.failed[key] = err != nil
			if err == nil {
				languageServers.running[key] = client
			}
			languageServers.Unlock()
			close(under)
			if err == nil {
				p.serverStarted(args[0])
			}
			return client, err
		}
		if wait {
			return start(ctx)
		}
		go func() {
			ctx, cancel := lspTime(context.Background())
			defer cancel()
			_, _ = start(ctx)
		}()
		return nil, nil
	}
}

// serverStarted tells the owner a language server now runs for the project.
func (p *Project) serverStarted(program string) {
	if p.OnServerStart != nil {
		p.OnServerStart(filepath.Base(program))
	}
}

// dropServer closes a server that stopped answering; the next call starts it
// fresh.
func (p *Project) dropServer(args []string, client *lspClient) {
	key := args[0] + "\x00" + p.Root
	languageServers.Lock()
	if languageServers.running[key] == client {
		delete(languageServers.running, key)
	}
	languageServers.Unlock()
	go client.close()
}

// editErrors are the errors the project's language server finds in a file
// just written, so the model fixes them in the next step. It waits at most
// Limits.EditCheckSeconds, and says nothing when no server for the file runs here.
func (p *Project) editErrors(ctx context.Context, path string) string {
	if !p.CheckEdits || Limits.EditCheckSeconds <= 0 {
		return ""
	}
	args, languageID, ok := lspServerFor(strings.ToLower(filepath.Ext(path)))
	if !ok {
		return ""
	}
	if _, err := exec.LookPath(args[0]); err != nil {
		return ""
	}
	resolved, err := p.resolve(path, false)
	if err != nil {
		return ""
	}
	content, err := os.ReadFile(resolved)
	if err != nil {
		return ""
	}
	client, err := p.languageServer(ctx, args, false)
	if client == nil || err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(Limits.EditCheckSeconds)*time.Second)
	defer cancel()
	if client.hold(ctx) != nil {
		return ""
	}
	defer client.letGo()
	uri := fileURI(resolved)
	client.mu.Lock()
	seen := client.published[uri]
	client.mu.Unlock()
	client.show(resolved, languageID, content)
	var problems []lspProblem
	if client.pulls {
		raw, err := client.ask(ctx, "textDocument/diagnostic", map[string]any{"textDocument": map[string]any{"uri": uri}})
		if err != nil {
			return ""
		}
		var report struct {
			Items []lspProblem `json:"items"`
		}
		_ = json.Unmarshal(raw, &report)
		problems = report.Items
	} else {
		stop := context.AfterFunc(ctx, func() {
			client.mu.Lock()
			client.changed.Broadcast()
			client.mu.Unlock()
		})
		defer stop()
		client.mu.Lock()
		for client.published[uri] == seen && ctx.Err() == nil && client.readErr == nil {
			client.changed.Wait()
		}
		fresh := client.published[uri] != seen
		problems = client.problems[uri]
		client.mu.Unlock()
		if !fresh {
			// shortcut: a server that publishes only when the errors change says nothing here; such a file kept the errors it had.
			return ""
		}
	}
	var lines []string
	for _, problem := range problems {
		if problem.Severity != 1 {
			continue
		}
		if len(lines) == 20 {
			lines = append(lines, "…and more")
			break
		}
		message, _, _ := strings.Cut(problem.Message, "\n")
		lines = append(lines, fmt.Sprintf("%s:%d:%d: %s", filepath.ToSlash(path), problem.Range.Start.Line+1, problem.Range.Start.Character+1, message))
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n" + args[0] + " finds errors in it now:\n" + strings.Join(lines, "\n")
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
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path // C:/…, on Windows
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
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

// lspTime is how long a language server may take; 0 is no limit.
func lspTime(ctx context.Context) (context.Context, context.CancelFunc) {
	if Limits.LSPSeconds <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, time.Duration(Limits.LSPSeconds)*time.Second)
}
