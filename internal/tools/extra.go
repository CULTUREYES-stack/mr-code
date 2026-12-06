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
			Description: "Show the current task list tied to the blueprint",
			Parameters:  obj(map[string]any{"items": map[string]any{"type": "array", "items": strSchema()}}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Items []string }
			if err := json.Unmarshal(args, &a); err != nil {
				return agent.ToolResult{}, err
			}
			var out []string
			for i, item := range a.Items {
				out = append(out, fmt.Sprintf("%d. %s", i+1, item))
			}
			return agent.ToolResult{Content: strings.Join(out, "\n")}, nil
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

func (p *Project) freshStartTool() agent.ToolFunc {
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{
			Name:        "fresh_start",
			Description: "Start a fresh context with a summary note and the locked blueprint",
			Parameters:  obj(map[string]any{"note": strSchema()}),
		},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ Note string }
			if err := json.Unmarshal(args, &a); err != nil {
				return agent.ToolResult{}, err
			}
			return agent.ToolResult{Content: "Fresh context requested: " + a.Note}, nil
		},
	}
}
