package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
			Description: "Find files by glob pattern within the project. Supports * and ** (e.g. *.go, src/**/*.ts).",
			Parameters:  obj(map[string]any{"pattern": strSchema()}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Pattern string }
			if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Pattern) == "" {
				return agent.ToolResult{}, errors.New("pattern is required")
			}
			pattern := strings.TrimSpace(a.Pattern)
			for _, seg := range strings.Split(pattern, "/") {
				if seg == ".." {
					return agent.ToolResult{Content: "blocked: pattern cannot traverse outside the project", IsError: true}, nil
				}
			}
			var result []string
			truncated := false
			err := filepath.WalkDir(p.Root, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if d.IsDir() {
					if d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == "vendor" {
						return filepath.SkipDir
					}
					return nil
				}
				if len(result) >= 500 {
					truncated = true
					return filepath.SkipAll
				}
				rel, relErr := filepath.Rel(p.Root, path)
				if relErr != nil {
					return nil
				}
				if junkFile(d.Name()) || !globMatch(pattern, rel) || isSecret(rel) {
					return nil
				}
				result = append(result, rel)
				return nil
			})
			if err != nil {
				return agent.ToolResult{}, err
			}
			if len(result) == 0 {
				return agent.ToolResult{Content: "No files matched: " + pattern}, nil
			}
			out := strings.Join(result, "\n")
			if truncated {
				out += "\n[result capped at 500 — narrow the pattern]"
			}
			return agent.ToolResult{Content: out}, nil
		},
	}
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

func (p *Project) webFetchTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "web_fetch",
			Description: "Fetch a web page and return its text content",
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
			target, err := url.Parse(a.URL)
			if err != nil || (target.Scheme != "https" && target.Scheme != "http") || target.Hostname() == "" || target.User != nil {
				return agent.ToolResult{}, errors.New("provide an HTTP or HTTPS URL without credentials")
			}
			client := &http.Client{
				Timeout: 10 * time.Second,
				CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
					return http.ErrUseLastResponse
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
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return agent.ToolResult{}, fmt.Errorf("web request returned %s", resp.Status)
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
			if err != nil {
				return agent.ToolResult{}, err
			}
			if len(body) > 1<<20 {
				return agent.ToolResult{}, errors.New("web response exceeds 1 MiB")
			}
			return agent.ToolResult{Content: string(body)}, nil
		},
	}
}

func (p *Project) askOwnerTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "ask_owner",
			Description: "Ask the owner a question and wait for their answer",
			Parameters:  obj(map[string]any{"question": strSchema()}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Question string }
			if err := json.Unmarshal(args, &a); err != nil || a.Question == "" {
				return agent.ToolResult{}, errors.New("question is required")
			}
			if p.AskOwner == nil {
				return agent.ToolResult{Content: "Owner unavailable in this mode."}, nil
			}
			answer, err := p.AskOwner(ctx, a.Question)
			if err != nil {
				return agent.ToolResult{}, err
			}
			if answer == "" {
				return agent.ToolResult{Content: "Owner declined to answer"}, nil
			}
			return agent.ToolResult{Content: "Owner answer: " + answer}, nil
		},
	}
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
			var out strings.Builder
			for i, item := range a.Items {
				fmt.Fprintf(&out, "- [ ] %d. %s\n", i+1, item)
			}
			if p.StateDir != "" {
				os.WriteFile(filepath.Join(p.StateDir, "todo.md"), []byte(out.String()), 0600)
			}
			return agent.ToolResult{Content: out.String()}, nil
		},
	}
}

func (p *Project) batchReadTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "batch_read",
			Description: "Read multiple files at once",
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
			for _, path := range a.Paths {
				if err := ctx.Err(); err != nil {
					return agent.ToolResult{}, err
				}
				file, err := p.readText(ctx, pathArgs{Path: path}, 100<<10)
				if err != nil {
					fmt.Fprintf(&result, "--- %s ---\nERROR: %v\n", path, err)
					continue
				}
				fmt.Fprintf(&result, "--- %s ---\n%s\n", path, file.Content)
			}
			return agent.ToolResult{Content: result.String()}, nil
		},
	}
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
			Description: "Run a git command. Read-only (status, diff, log, show) run free; anything that changes state (add, commit, push, branch, checkout, reset, clean, etc.) requires owner approval. Pass args as an array, e.g. [\"-m\", \"message\"].",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"action": strSchema(), "args": map[string]any{"type": "array", "items": strSchema()}},
				"required":   []string{"action"},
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
					if json.Unmarshal(rawArgs, &s) == nil && s != "" {
						args = strings.Fields(s)
					}
				}
			}
			action := strings.TrimSpace(a.Action)
			if !validGitAction(action) {
				return agent.ToolResult{}, fmt.Errorf("unknown or unsafe git action: %s", action)
			}
			display := "git " + action
			if len(args) > 0 {
				display += " " + strings.Join(args, " ")
			}
			if !gitReadOnly[action] {
				if p.ApproveCommand == nil {
					return agent.ToolResult{Content: "git " + action + " requires approval but no approval handler is configured", IsError: true}, nil
				}
				ok, err := p.ApproveCommand(ctx, "git "+action, display)
				if err != nil {
					return agent.ToolResult{}, err
				}
				if !ok {
					return agent.ToolResult{Content: "Owner denied git " + action, IsError: true}, nil
				}
			}
			cmd := exec.CommandContext(ctx, "git", append([]string{action}, args...)...)
			cmd.Dir = p.Root
			cmd.Env = CommandEnv(os.Environ())
			const limit = 64 << 10
			var buf limitedBuffer
			buf.max = limit
			cmd.Stdout = &buf
			cmd.Stderr = &buf
			err := cmd.Run()
			out := ansi.Truncate(buf.String(), limit, "\n[output truncated]")
			if err != nil {
				return agent.ToolResult{Content: out, IsError: true}, fmt.Errorf("git %s failed: %w", action, err)
			}
			return agent.ToolResult{Content: out}, nil
		},
	}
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
