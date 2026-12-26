package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/net/html"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/charmbracelet/x/ansi"
)

// lookupRaw returns the raw JSON value for a key from a JSON object.
func lookupRaw(raw json.RawMessage, key string) (json.RawMessage, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil, false
	}
	v, ok := m[key]
	return v, ok
}

func (p *Project) findFilesTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "find_files",
			Description: "Find files by name: *.go, src/**/*.ts, or part of a path. path: one folder.",
			Parameters:  map[string]any{"type": "object", "required": []string{"pattern"}, "additionalProperties": false, "properties": map[string]any{"pattern": strSchema(), "path": strSchema()}},
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Pattern, Path string }
			if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Pattern) == "" {
				return agent.ToolResult{}, errors.New("pattern is missing: the name to find, such as *.go")
			}
			pattern := strings.TrimSpace(a.Pattern)
			for _, seg := range strings.Split(pattern, "/") {
				if seg == ".." {
					return agent.ToolResult{Content: "blocked: pattern cannot traverse outside the project", IsError: true}, nil
				}
			}
			under := ""
			if a.Path != "" && a.Path != "." {
				target, err := p.resolve(a.Path, false)
				if errors.Is(err, fs.ErrNotExist) {
					return agent.ToolResult{Content: p.missingPath(a.Path)}, nil
				}
				if err != nil {
					return agent.ToolResult{}, err
				}
				under, _ = filepath.Rel(p.Root, target)
				under = filepath.ToSlash(under)
			}
			files, err := p.projectFiles(ctx, under)
			if errors.Is(err, ErrNoProject) {
				return agent.ToolResult{Content: err.Error(), IsError: true}, nil
			}
			if err != nil {
				return agent.ToolResult{}, err
			}
			var result []string
			matched := 0
			like := p.filesLike(pattern)
			if !strings.ContainsAny(pattern, "*?[{,") {
				// Plain words are any part of the path.
				whole, part := like, strings.ToLower(filepath.ToSlash(pattern))
				like = func(name string) bool { return whole(name) || strings.Contains(strings.ToLower(name), part) }
			}
			for _, rel := range files {
				if !like(rel) && (under == "" || !like(strings.TrimPrefix(rel, under+"/"))) {
					continue
				}
				matched++
				if len(result) < 500 {
					result = append(result, rel)
				}
			}
			if len(result) == 0 {
				return agent.ToolResult{Content: "No files matched: " + pattern}, nil
			}
			out := strings.Join(result, "\n")
			if matched > len(result) {
				out += fmt.Sprintf("\n[%d files match; the first %d are shown. Narrow the pattern.]", matched, len(result))
			}
			return agent.ToolResult{Content: out}, nil
		},
	}
}

// filesLike reads a file filter the way models write one: *.ts anywhere,
// {ts,go}, a list with commas, ./src, a folder, a full path, or a plain name.
func (p *Project) filesLike(filter string) func(string) bool {
	var patterns []string
	for _, one := range expandBraces(filter) {
		one = strings.TrimSpace(filepath.ToSlash(one))
		if rest, inside := strings.CutPrefix(one, filepath.ToSlash(p.Root)+"/"); inside {
			one = rest
		}
		for strings.HasPrefix(one, "./") {
			one = one[2:]
		}
		if one != "" {
			patterns = append(patterns, one)
		}
	}
	return func(name string) bool {
		return slices.ContainsFunc(patterns, func(one string) bool {
			folder := strings.TrimSuffix(one, "/")
			return name == one || one == "." || strings.HasPrefix(name, folder+"/") || globMatch(one, name) || globMatch(folder+"/**", name) && folder != one ||
				!strings.Contains(one, "/") && globMatch(one, path.Base(name))
		})
	}
}

// expandBraces turns src/*.{ts,go},*.md into its three patterns.
func expandBraces(text string) []string {
	depth, open := 0, -1
	for i, r := range text {
		switch {
		case r == '{':
			if depth++; depth == 1 && open < 0 {
				open = i
			}
		case r == '}' && depth > 0:
			depth--
		case r == ',' && depth == 0:
			return append(expandBraces(text[:i]), expandBraces(text[i+1:])...)
		}
	}
	if open < 0 || depth != 0 {
		return []string{text}
	}
	end, start, level := open, open+1, 0
	var parts []string
	for i := open; i < len(text); i++ {
		switch {
		case text[i] == '{':
			level++
		case text[i] == ',' && level == 1:
			parts, start = append(parts, text[start:i]), i+1
		case text[i] == '}':
			if level--; level == 0 {
				parts, end = append(parts, text[start:i]), i
				i = len(text)
			}
		}
	}
	var out []string
	for _, part := range parts {
		out = append(out, expandBraces(text[:open]+part+text[end+1:])...)
	}
	return out
}

// globMatch matches a relative path against a pattern supporting * , ? and **
// (** matches any number of path segments).
func globMatch(pattern, name string) bool {
	p := strings.Split(pattern, "/")
	n := strings.Split(name, "/")
	return matchParts(p, n)
}

func matchParts(p, n []string) bool {
	if len(p) == 0 {
		return len(n) == 0
	}
	if p[0] == "**" {
		for i := 0; i <= len(n); i++ {
			if matchParts(p[1:], n[i:]) {
				return true
			}
		}
		return false
	}
	if len(n) == 0 {
		return false
	}
	if ok, _ := filepath.Match(p[0], n[0]); !ok {
		return false
	}
	return matchParts(p[1:], n[1:])
}

func (p *Project) webSearchTool() agent.Tool {
	return tool("web_search", "Search the web: pages that answer the question, with their addresses. Read one with web_fetch.", map[string]any{"query": strSchema()}, func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
		var a struct{ Query string }
		if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Query) == "" {
			return agent.ToolResult{}, errors.New("query is required")
		}
		if p.Search == nil || p.ApproveCommand == nil {
			return agent.ToolResult{Content: "Web search needs a connected model provider.", IsError: true}, nil
		}
		// Said before the owner is asked: a yes to this would do nothing.
		if p.SearchReady != nil {
			if err := p.SearchReady(); err != nil {
				return agent.ToolResult{Content: err.Error(), IsError: true}, nil
			}
		}
		ok, err := p.ApproveCommand(ctx, "search the web", "Search: "+strings.TrimSpace(a.Query))
		if err != nil {
			return agent.ToolResult{}, err
		}
		if !ok {
			return agent.ToolResult{Content: "Owner declined the web search", IsError: true}, nil
		}
		found, err := p.Search(ctx, strings.TrimSpace(a.Query))
		if err != nil {
			return agent.ToolResult{Content: err.Error(), IsError: true}, nil
		}
		return agent.ToolResult{Content: found}, nil
	})
}

// webTransport never reaches the address where a cloud machine hands out its
// own keys, whatever name leads there.
var webTransport = func() http.RoundTripper {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, _ := net.SplitHostPort(address)
		if ip, err := netip.ParseAddr(host); err == nil && cloudKeys(ip) {
			return errors.New("this address hands out a cloud machine's keys; it is never read")
		}
		return nil
	}}).DialContext
	return transport
}()

func cloudKeys(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	return ip.IsLinkLocalUnicast() || ip == netip.MustParseAddr("fd00:ec2::254") || ip == netip.MustParseAddr("100.100.100.200")
}

func (p *Project) webFetchTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "web_fetch",
			Description: "Read a web page as text. A move to another site comes back as its address.",
			Parameters:  obj(map[string]any{"url": strSchema()}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ URL string }
			if err := json.Unmarshal(args, &a); err != nil || a.URL == "" {
				return agent.ToolResult{}, errors.New("url is required")
			}
			if p.ApproveCommand == nil {
				return agent.ToolResult{}, errors.New("web requests require owner approval")
			}
			a.URL = strings.TrimSpace(a.URL)
			if !strings.Contains(a.URL, "://") {
				a.URL = "https://" + a.URL
			}
			target, err := url.Parse(a.URL)
			if err != nil || (target.Scheme != "https" && target.Scheme != "http") || target.Hostname() == "" || target.User != nil {
				return agent.ToolResult{}, errors.New("provide an HTTP or HTTPS URL without credentials")
			}
			// Redirects within the approved site are followed; a move to
			// another site needs its own approval.
			client := &http.Client{
				Transport: webTransport,
				Timeout:   time.Duration(Limits.WebSeconds) * time.Second,
				CheckRedirect: func(next *http.Request, via []*http.Request) error {
					if len(via) >= 5 || !sameSite(target, next.URL) || next.URL.Scheme != "https" && next.URL.Scheme != "http" {
						return http.ErrUseLastResponse
					}
					return nil
				},
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
			if err != nil {
				return agent.ToolResult{}, err
			}
			allowed, err := p.ApproveCommand(ctx, "fetch web page", target.Redacted())
			if err != nil {
				return agent.ToolResult{}, err
			}
			if !allowed {
				return agent.ToolResult{Content: "Owner declined the web request", IsError: true}, nil
			}
			resp, err := client.Do(req)
			if err != nil {
				return agent.ToolResult{}, fmt.Errorf("fetch failed: %w", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode >= 300 && resp.StatusCode < 400 {
				if moved, err := resp.Location(); err == nil {
					return agent.ToolResult{Content: "The page moved to another site: " + moved.Redacted() + "\nFetch that address to continue; the owner approves it first."}, nil
				}
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return agent.ToolResult{Content: "The web request returned " + resp.Status, IsError: true}, nil
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, int64(Limits.WebKB<<10)+1))
			if err != nil {
				return agent.ToolResult{}, err
			}
			text := string(body)
			if len(body) > Limits.WebKB<<10 {
				text = string(body[:Limits.WebKB<<10])
			}
			if strings.Contains(resp.Header.Get("Content-Type"), "html") {
				text = htmlText(text)
			}
			if len(body) > Limits.WebKB<<10 {
				text += "\n[The page is longer than " + kbText(Limits.WebKB) + "; the rest was not read.]"
			}
			return agent.ToolResult{Content: "Fetched " + resp.Request.URL.Redacted() + "\n\n" + text}, nil
		},
	}
}

func (p *Project) askOwnerTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "ask_owner",
			Description: "Ask the owner a question the work waits for.\n- options: 2 to 4 short answers, the one you advise first.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"question":{"type":"string"},"options":{"type":"array","items":{"type":"string"}}},"required":["question"]}`),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct {
				Question string
				Options  []string
			}
			if err := json.Unmarshal(args, &a); err != nil || a.Question == "" {
				return agent.ToolResult{}, errors.New("question is required")
			}
			if p.AskOwner == nil {
				return agent.ToolResult{Content: "Owner unavailable in this mode."}, nil
			}
			answer, err := p.AskOwner(ctx, a.Question, a.Options)
			if err != nil {
				return agent.ToolResult{}, err
			}
			if answer == "" {
				return agent.ToolResult{Content: "The owner closed the question without answering. Everything waits for them: end your reply now and say in one or two plain sentences what you need, what it is for, and what they can choose.", AwaitOwner: true}, nil
			}
			return agent.ToolResult{Content: "Owner answer: " + answer, Owner: true}, nil
		},
	}
}

// TodoText is a task list as the tool answers and /todo shows it.
func TodoText(items []string) string {
	var out strings.Builder
	for i, item := range items {
		fmt.Fprintf(&out, "- [ ] %d. %s\n", i+1, item)
	}
	return out.String()
}

func (p *Project) todoListTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "todo_list",
			Description: "Save a task list for the current session",
			Parameters:  obj(map[string]any{"items": map[string]any{"type": "array", "items": strSchema()}}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Items []string }
			if err := json.Unmarshal(args, &a); err != nil {
				return agent.ToolResult{}, err
			}
			return agent.ToolResult{Content: TodoText(a.Items)}, nil
		},
	}
}

func (p *Project) batchReadTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "batch_read",
			Description: "Read up to 10 files at once, each as read_file reads it.",
			Parameters:  obj(map[string]any{"paths": map[string]any{"type": "array", "maxItems": float64(10), "items": strSchema()}}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Paths []string }
			if err := json.Unmarshal(args, &a); err != nil || len(a.Paths) == 0 {
				return agent.ToolResult{}, errors.New("paths are required")
			}
			if len(a.Paths) > 10 {
				a.Paths = a.Paths[:10]
			}
			var result strings.Builder
			var pictures []string
			read := false
			for _, path := range a.Paths {
				if err := ctx.Err(); err != nil {
					return agent.ToolResult{}, err
				}
				// The same reader as read_file: secrets, links, size and the
				// help for a missing path are handled the same way.
				raw, _ := json.Marshal(pathArgs{Path: path})
				file, err := p.read(ctx, raw)
				if err != nil {
					fmt.Fprintf(&result, "--- %s ---\nTool error: %v\n", path, err)
					continue
				}
				fmt.Fprintf(&result, "--- %s ---\n%s\n", path, file.Content)
				read = read || file.ReadFile
				pictures = append(pictures, file.Images...)
			}
			return agent.ToolResult{Content: result.String(), Images: pictures, ReadFile: read}, nil
		},
	}
}

// splitWords splits a line as a shell does, with quotes kept together.
func splitWords(line string) []string {
	var words []string
	var word strings.Builder
	quote, open := rune(0), false
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, open = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if open {
				words, open = append(words, word.String()), false
				word.Reset()
			}
		default:
			open = true
			word.WriteRune(r)
		}
	}
	if open {
		words = append(words, word.String())
	}
	return words
}

// asWords reads a list whose items are text or numbers.
func asWords(raw json.RawMessage) ([]string, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	var words []string
	for _, item := range items {
		var text string
		var number json.Number
		if json.Unmarshal(item, &text) != nil {
			if err := json.Unmarshal(item, &number); err != nil {
				return nil, err
			}
			text = number.String()
		}
		words = append(words, text)
	}
	return words, nil
}

// gitReadOnly lists subcommands that never change state, so they run free.
// Every other subcommand — including branch/tag/remote/stash/config, which can
// mutate — requires owner approval. Safety over convenience.
var gitReadOnly = map[string]bool{
	"status": true, "diff": true, "log": true, "show": true, "rev-parse": true,
	"describe": true, "shortlog": true, "whatchanged": true, "blame": true,
	"ls-files": true, "ls-tree": true, "cat-file": true, "diff-tree": true,
	"name-rev": true, "rev-list": true, "grep": true,
}

func (p *Project) gitTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "git",
			Description: "Run a git command. args is a list, such as [\"-m\", \"message\"]. What changes something asks first.",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"action": strSchema(), "args": map[string]any{"type": "array", "items": strSchema()}},
				"required":   []string{"action"}, "additionalProperties": false,
			},
		},
		Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
			var a struct {
				Action string `json:"action"`
			}
			if err := json.Unmarshal(raw, &a); err != nil || strings.TrimSpace(a.Action) == "" {
				return agent.ToolResult{}, errors.New("action is required")
			}
			// args: prefer an array; tolerate a string from the model
			var args []string
			if rawArgs, ok := lookupRaw(raw, "args"); ok {
				if err := json.Unmarshal(rawArgs, &args); err != nil {
					var s string
					if json.Unmarshal(rawArgs, &s) == nil {
						args = splitWords(s)
					} else if args, err = asWords(rawArgs); err != nil {
						return agent.ToolResult{}, errors.New("args is a list of words, such as [\"-n\", \"5\"]")
					}
				}
			}
			action := strings.TrimPrefix(strings.TrimSpace(a.Action), "git ")
			if words := splitWords(action); len(words) > 1 {
				action, args = words[0], append(words[1:], args...)
			}
			if !validGitAction(action) {
				return agent.ToolResult{}, fmt.Errorf("git %s does not go through this tool; run_command runs it", action)
			}
			if p.Launch {
				return agent.ToolResult{Content: ErrNoProject.Error(), IsError: true}, nil
			}
			if refusal := gitRefusal(p.Root, action, args); refusal != "" {
				return agent.ToolResult{Content: refusal, IsError: true}, nil
			}
			if action == "show" || action == "cat-file" || action == "diff" {
				if refusal := p.blobRefusal(ctx, args); refusal != "" {
					return agent.ToolResult{Content: refusal, IsError: true}, nil
				}
			}
			display := "git " + action
			for _, arg := range args {
				display += " " + shellQuote(arg)
			}
			if p.Never != nil && p.Never(display) {
				return agent.ToolResult{Content: OwnerDenied + display, IsError: true}, nil
			}
			if refused := p.commitRefusal(display); refused != "" {
				return agent.ToolResult{Content: refused, IsError: true}, nil
			}
			readOnly := gitReadOnly[action]
			if !readOnly {
				// The same approval and rules as every other command, so a saved
				// rule (allow or deny) means the same here.
				if p.ApproveCommand == nil {
					return agent.ToolResult{Content: display + " requires approval but no approval handler is configured", IsError: true}, nil
				}
				detail := "Working directory: " + p.Root + "\nCommand: " + display
				if gitNetwork[action] {
					// Git that talks to a remote runs outside the sandbox: the card
					// says so, and below trusted the first yes is the owner's.
					detail += "\n" + OutsideSandboxLine
				}
				ok, err := p.ApproveCommand(ctx, "run command", detail)
				if err != nil {
					return agent.ToolResult{}, err
				}
				if !ok {
					return agent.ToolResult{Content: p.Denied(display), IsError: true}, nil
				}
			}
			if p.BeforeHook != nil {
				if allowed, output := p.BeforeHook(ctx, display); !allowed {
					return agent.ToolResult{Content: "blocked by before hook: " + output, IsError: true}, nil
				}
			}
			// Settings in the repository can make even "git status" start a
			// program (an fsmonitor hook, an external diff); a read never uses
			// them.
			full := []string{"-c", "core.fsmonitor=false", "-c", "diff.external=", "-c", "core.pager=cat", "-c", "stash.showPatch=false", action}
			if readOnly && gitDiffs[action] {
				full = append(full, "--no-ext-diff", "--no-textconv")
			}
			cmd := exec.CommandContext(ctx, "git", append(full, p.withIgnoredExcluded(withSecretsExcluded(action, args))...)...)
			cmd.Dir = p.Root
			cmd.Env = append(CommandEnv(os.Environ()), "GIT_PAGER=cat", "GIT_TERMINAL_PROMPT=0")
			// The same protection as every other command. The repository's own
			// folder may sit outside the project (a sub-folder of a repository,
			// a worktree), so it is writable too. Git that talks to a remote
			// needs the network the sandbox closes; the owner approved it and
			// the result says it ran unprotected.
			mode := SandboxNone
			if !gitNetwork[action] {
				mode = sandboxGit(cmd, p.Root, !readOnly, p.gitDirs(ctx)...)
			}
			const limit = 64 << 10
			var buf limitedBuffer
			buf.max = limit
			cmd.Stdout = &buf
			cmd.Stderr = &buf
			var err, lost error
			if readOnly {
				err = cmd.Run()
			} else {
				err, lost = p.recordStep(ctx, display, cmd.Run)
			}
			out := ansi.Truncate(buf.String(), limit, "\n[output truncated]")
			if !readOnly {
				out += "\n[" + sandboxNote(mode, gitNetwork[action]) + "]"
			}
			if lost != nil {
				out += "\n" + undoLost(lost)
			}
			if err != nil {
				return agent.ToolResult{Content: out, IsError: true}, fmt.Errorf("git %s failed: %w", action, err)
			}
			if p.AfterHook != nil {
				p.AfterHook(ctx, display, p.secrets.hide(out))
			}
			return agent.ToolResult{Content: out, IsError: lost != nil}, nil
		},
	}
}

// gitNetwork lists the subcommands that reach a remote. They always need the
// owner's approval first.
var gitNetwork = map[string]bool{"push": true, "pull": true, "fetch": true, "clone": true, "submodule": true, "remote": true}

// gitDiffs are the read-only subcommands that print file changes.
var gitDiffs = map[string]bool{"diff": true, "log": true, "show": true, "whatchanged": true, "diff-tree": true}

// gitRunsOrWrites are the flags that make a read-only subcommand write a file,
// start a program or read outside the project. Git accepts any unambiguous
// start of a long flag, so a shortened form is refused too.
var gitRunsOrWrites = []string{"--output", "--open-files-in-pager", "--ext-diff", "--textconv", "--exec", "--no-index", "--upload-pack", "--receive-pack"}

// outsidePath reports an argument naming an existing file outside the
// project. A search pattern such as "/api/users" names no file, so it passes.
func outsidePath(root, path string) bool {
	if path == "" || strings.HasPrefix(path, "-") {
		return false
	}
	if strings.HasPrefix(path, "~") {
		home, _ := os.UserHomeDir()
		path = home + path[1:]
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	if _, err := os.Stat(path); err != nil {
		return false
	}
	rel, err := filepath.Rel(resolvedPath(root), resolvedPath(path))
	return err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

var patternOptions = map[string]bool{"-e": true, "--grep": true, "--author": true, "--committer": true, "-S": true, "-G": true, "--format": true, "--pretty": true}

// gitRefusal says why a git call is refused, or "" when it may run.
func gitRefusal(root, action string, args []string) string {
	for _, arg := range args {
		target := arg
		if at := strings.LastIndex(arg, ":"); at >= 0 {
			target = arg[at+1:]
		}
		if _, after, ok := strings.Cut(target, "="); ok && strings.HasPrefix(arg, "-") {
			target = after
		}
		if isSecret(target) || isSecret(arg) {
			return "blocked: git " + action + " names a protected file (" + strings.ToLower(filepath.Base(target)) + ")"
		}
		if rules := ignoreRules(root); len(rules) > 0 && target != "" && !strings.HasPrefix(target, "-") && (ignoredBy(rules, target) || ignoredBy(rules, filepath.Join(target, "x"))) {
			return "blocked: git " + action + " names a file the owner keeps private (" + IgnoreFile + ")"
		}
	}
	if action == "stash" && len(args) > 0 && args[0] == "show" && slices.ContainsFunc(args[1:], printsContents) {
		return "git stash show cannot leave protected files out of its patch; use git diff stash@{0}^1 stash@{0} instead"
	}
	if action == "submodule" && len(args) > 0 && args[0] == "foreach" {
		return "git submodule foreach runs a command in every submodule; use run_command for it, which asks the owner and runs in the sandbox"
	}
	if !gitReadOnly[action] {
		return ""
	}
	patternNext := action == "grep"
	for i, arg := range args {
		name, value, hasValue := strings.Cut(arg, "=")
		// A search pattern names no file: git grep's first word, -e's
		// value, --grep= and the like.
		if patternOptions[name] && hasValue || i > 0 && patternOptions[args[i-1]] {
			continue
		}
		if patternNext && !strings.HasPrefix(arg, "-") {
			patternNext = false
			continue
		}
		for _, path := range []string{arg, value} {
			if (path == arg || hasValue) && outsidePath(root, path) {
				return "git " + action + " " + arg + " names a file outside the project. Use run_command for it, which asks the owner."
			}
		}
	}
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if name, _, _ := strings.Cut(arg, "="); strings.HasPrefix(name, "--") && len(name) > 3 {
			for _, flag := range gitRunsOrWrites {
				if strings.HasPrefix(flag, name) {
					return "git " + action + " " + arg + " writes a file, runs a program or reads outside the project, so it is not a read-only git command. Use run_command for it, which asks the owner."
				}
			}
		} else if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && strings.ContainsRune(arg, 'O') {
			return "git " + action + " " + arg + " can start another program, so it is not a read-only git command. Use run_command for it, which asks the owner."
		}
	}
	return ""
}

// blobRefusal stops "git show" and "git cat-file" from printing a file's
// contents by object id, from any commit, or a protected file by path: a
// file's contents are shown only when named by an unprotected path.
func (p *Project) blobRefusal(ctx context.Context, args []string) string {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if strings.HasPrefix(arg, "--batch") {
			return "git cat-file " + arg + " reads every object at once, protected files included; name one object instead"
		}
		if strings.HasPrefix(arg, "-") || strings.Contains(arg, ":") {
			continue
		}
		cmd := exec.CommandContext(ctx, "git", "cat-file", "-t", arg)
		cmd.Dir = p.Root
		if out, err := cmd.Output(); err == nil && strings.TrimSpace(string(out)) == "blob" {
			return "blocked: " + arg + " is a file's contents by id; name it by path instead, as <commit>:<path>"
		}
	}
	return ""
}

// withIgnoredExcluded adds the owner's private paths to git's exclusions,
// once withSecretsExcluded has opened the pathspec list.
func (p *Project) withIgnoredExcluded(args []string) []string {
	if !slices.Contains(args, "--") {
		return args
	}
	return append(args, IgnorePathspecs(p.Root)...)
}

// withSecretsExcluded tells git to leave protected files out wherever it
// prints file contents: grep, and diffs from diff, show, log -p and the like.
func withSecretsExcluded(action string, args []string) []string {
	switch action {
	case "grep", "diff", "show", "diff-tree":
	case "log", "whatchanged":
		// Their own listing stays as it is; when they print file contents
		// (patches, word diffs, content searches) the protected files go.
		if !slices.ContainsFunc(args, printsContents) {
			return args
		}
	default:
		return args
	}
	out := append([]string(nil), args...)
	if !slices.Contains(out, "--") {
		out = append(out, "--")
		// Only exclusions after "--" would select nothing in old Git; "." keeps
		// everything else.
		out = append(out, ".")
	}
	return append(out, secretPathspecs()...)
}

// SecretPathspecs are git exclusions for every kind of protected file.
func SecretPathspecs() []string { return secretPathspecs() }

// IsSecret reports a protected file: env files, keys and credentials.
func IsSecret(name string) bool { return isSecret(name) }

// printsContents reports a log option that prints or searches file contents,
// in any spelling git accepts: -p, -U3, -G, -S, --cc, and long options
// shortened to any prefix (--pat for --patch).
func printsContents(arg string) bool {
	if name, ok := strings.CutPrefix(arg, "--"); ok {
		name, _, _ = strings.Cut(name, "=")
		if name == "" {
			return false
		}
		for _, option := range []string{"patch", "patch-with-stat", "patch-with-raw", "unified", "cc", "dd", "remerge-diff", "word-diff", "word-diff-regex", "color-words", "function-context", "diff-merges", "pickaxe-all", "pickaxe-regex", "full-diff"} {
			if strings.HasPrefix(option, name) {
				return true
			}
		}
		return false
	}
	if len(arg) < 2 || arg[0] != '-' {
		return false
	}
	return strings.ContainsAny(arg[1:2], "puUcmGSW")
}

// secretPathspecs are git exclusions for every kind of protected file.
func secretPathspecs() []string {
	specs := []string{":(exclude,glob,icase)**/.env", ":(exclude,glob,icase)**/.env.*"}
	for name := range secretExact {
		specs = append(specs, ":(exclude,glob,icase)**/"+name)
	}
	for ext := range secretExt {
		specs = append(specs, ":(exclude,glob,icase)**/*"+ext)
	}
	for stem := range secretStem {
		specs = append(specs, ":(exclude,glob,icase)**/"+stem, ":(exclude,glob,icase)**/"+stem+".*")
	}
	sort.Strings(specs)
	return specs
}

// shellQuote writes an argument the way a shell would read it back as one.
func shellQuote(arg string) string {
	if arg != "" && strings.Trim(arg, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./=:@,+%^") == "" {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// ProtectGit runs one of Mr. Code's own git calls the way commands run: a
// program the repository's settings name (a filter, a diff driver, a hook)
// runs in the sandbox, unless the owner set the project to trusted. Git's
// own folder stays writable, its settings and hooks do not.
func ProtectGit(ctx context.Context, p *Project, root string, cmd *exec.Cmd) {
	if p == nil {
		sandboxGit(cmd, root, false)
		return
	}
	if p.opened() {
		return
	}
	sandboxGit(cmd, root, false, p.gitDirs(ctx)...)
}

// gitDirs is the repository's own folders, when they are outside the project.
func (p *Project) gitDirs(ctx context.Context) []string {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
	cmd.Dir = p.Root
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var dirs []string
	for _, dir := range strings.Fields(string(out)) {
		if rel, err := filepath.Rel(p.Root, dir); err != nil || !filepath.IsLocal(rel) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

func validGitAction(action string) bool {
	if gitReadOnly[action] {
		return true
	}
	mutating := map[string]bool{
		"add": true, "commit": true, "checkout": true, "switch": true, "push": true,
		"pull": true, "fetch": true, "merge": true, "rebase": true, "reset": true,
		"clean": true, "branch": true, "tag": true, "remote": true, "stash": true,
		"config": true, "cherry-pick": true, "revert": true, "rm": true, "mv": true,
		"apply": true, "am": true, "bisect": true, "restore": true, "clone": true,
		"init": true, "worktree": true, "submodule": true, "notes": true, "gc": true,
	}
	return mutating[action]
}

func (p *Project) freshStartTool() agent.ToolFunc {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "fresh_start",
			Description: "Request a fresh context. The owner will be asked to confirm. Current session is preserved.",
			Parameters:  obj(map[string]any{"note": strSchema()}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Note string }
			if err := json.Unmarshal(args, &a); err != nil {
				return agent.ToolResult{}, err
			}
			return agent.ToolResult{Content: "FRESH_START:" + a.Note}, nil
		},
	}
}

// sameSite reports whether a redirect stays on the approved site: the same
// host, or the same host with or without "www.".
func sameSite(approved, next *url.URL) bool {
	trim := func(h string) string { return strings.TrimPrefix(strings.ToLower(h), "www.") }
	return trim(approved.Hostname()) == trim(next.Hostname()) && OwnPort(approved) == OwnPort(next)
}

// OwnPort is ":8080" for an address with a port of its own, and nothing for
// the web's usual ones. Another port is another program.
func OwnPort(u *url.URL) string {
	if port := u.Port(); port != "" && port != "80" && port != "443" {
		return ":" + port
	}
	return ""
}

// htmlText turns a web page into readable text: scripts, styles and markup
// are dropped, blocks become lines, and links keep their address.
func htmlText(page string) string {
	var out strings.Builder
	skip := 0
	tokens := html.NewTokenizer(strings.NewReader(page))
	var href string
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			lines := strings.Split(out.String(), "\n")
			var kept []string
			for _, line := range lines {
				line = strings.Join(strings.Fields(line), " ")
				if line != "" || len(kept) > 0 && kept[len(kept)-1] != "" {
					kept = append(kept, line)
				}
			}
			return strings.TrimSpace(strings.Join(kept, "\n"))
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := tokens.TagName()
			switch string(name) {
			case "script", "style", "noscript", "svg", "template":
				skip++
			case "br", "p", "div", "li", "tr", "h1", "h2", "h3", "h4", "h5", "h6", "pre", "section", "article", "header", "footer", "table", "ul", "ol":
				out.WriteString("\n")
				if string(name) == "li" {
					out.WriteString("- ")
				}
			case "a":
				href = ""
				for hasAttr {
					var key, value []byte
					key, value, hasAttr = tokens.TagAttr()
					if string(key) == "href" && strings.HasPrefix(string(value), "http") {
						href = string(value)
					}
				}
			}
		case html.EndTagToken:
			name, _ := tokens.TagName()
			switch string(name) {
			case "script", "style", "noscript", "svg", "template":
				if skip > 0 {
					skip--
				}
			case "a":
				if href != "" && skip == 0 {
					out.WriteString(" (" + href + ")")
				}
				href = ""
			case "p", "div", "li", "tr", "h1", "h2", "h3", "h4", "h5", "h6", "pre", "section", "article", "table":
				out.WriteString("\n")
			}
		case html.TextToken:
			if skip == 0 {
				out.Write(tokens.Text())
			}
		}
	}
}
