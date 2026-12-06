package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

func (p *Project) findFilesTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "find_files",
			Description: "Find files by glob pattern within the project",
			Parameters:  obj(map[string]any{"pattern": strSchema()}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Pattern string }
			if err := json.Unmarshal(args, &a); err != nil || a.Pattern == "" {
				return agent.ToolResult{}, errors.New("pattern is required")
			}
			root, _ := os.OpenRoot(p.Root)
			if root != nil {
				defer root.Close()
			}
			matches, _ := filepath.Glob(filepath.Join(p.Root, a.Pattern))
			if len(matches) == 0 {
				matches, _ = filepath.Glob(filepath.Join(p.Root, "**", a.Pattern))
			}
			var result []string
			for _, m := range matches {
				if len(result) >= 500 {
					break
				}
				info, err := os.Stat(m)
				if err != nil || info.IsDir() {
					continue
				}
				rel, _ := filepath.Rel(p.Root, m)
				if isSecret(rel) {
					continue
				}
				result = append(result, rel)
			}
			if len(result) == 0 {
				return agent.ToolResult{Content: "No files matched: " + a.Pattern}, nil
			}
			return agent.ToolResult{Content: strings.Join(result, "\n")}, nil
		},
	}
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

func (p *Project) webSearchTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "web_search",
			Description: "Search the web for a query",
			Parameters:  obj(map[string]any{"query": strSchema()}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Query string }
			if err := json.Unmarshal(args, &a); err != nil || a.Query == "" {
				return agent.ToolResult{}, errors.New("query is required")
			}
			if p.ApproveCommand != nil {
				ok, err := p.ApproveCommand(ctx, "web search", a.Query)
				if err != nil {
					return agent.ToolResult{}, err
				}
				if !ok {
					return agent.ToolResult{Content: "Owner declined the search", IsError: true}, nil
				}
			}
			return agent.ToolResult{Content: "Web search requires a search API key. Configure one with /connect or set a search provider."}, nil
		},
	}
}

func (p *Project) gitTool() agent.Tool {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "git",
			Description: "Run a git command: status, diff, add, commit, branch, checkout, push, pull, log",
			Parameters:  obj(map[string]any{"action": strSchema(), "args": strSchema()}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct {
				Action string `json:"action"`
				Args   string `json:"args"`
			}
			if err := json.Unmarshal(args, &a); err != nil || a.Action == "" {
				return agent.ToolResult{}, errors.New("action is required")
			}
			allowed := []string{"status", "diff", "log", "branch", "show", "tag", "remote", "stash"}
			needsApproval := []string{"add", "commit", "checkout", "push", "pull", "merge", "rebase", "reset", "clean"}
			full := a.Action
			if a.Args != "" {
				full += " " + a.Args
			}
			isAllowed := false
			for _, cmd := range allowed {
				if a.Action == cmd {
					isAllowed = true
					break
				}
			}
			if !isAllowed {
				for _, cmd := range needsApproval {
					if a.Action == cmd {
						if p.ApproveCommand != nil {
							ok, err := p.ApproveCommand(ctx, "git "+a.Action, full)
							if err != nil {
								return agent.ToolResult{}, err
							}
							if !ok {
								return agent.ToolResult{Content: "Owner denied git " + a.Action, IsError: true}, nil
							}
						}
						break
					}
				}
				if !isAllowed {
					return agent.ToolResult{}, fmt.Errorf("unknown git action: %s", a.Action)
				}
			}
			cmd := exec.CommandContext(ctx, "git", a.Action)
			if a.Args != "" {
				cmd.Args = append(cmd.Args, strings.Fields(a.Args)...)
			}
			cmd.Dir = p.Root
			out, err := cmd.CombinedOutput()
			if err != nil {
				return agent.ToolResult{Content: string(out), IsError: true}, fmt.Errorf("git %s failed: %w", a.Action, err)
			}
			return agent.ToolResult{Content: string(out)}, nil
		},
	}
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
