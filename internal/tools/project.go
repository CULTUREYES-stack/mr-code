package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mohamedhajeri/mr-code/internal/agent"
	"github.com/mohamedhajeri/mr-code/internal/provider"
)

type Project struct {
	Root           string
	ApproveCommand func(context.Context, string, string) (bool, error)
	CommandTimeout time.Duration
}

func NewProject(root string, approve func(context.Context, string, string) (bool, error)) (*Project, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(real)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("project root is not a directory")
	}
	return &Project{Root: real, ApproveCommand: approve, CommandTimeout: 2 * time.Minute}, nil
}
func (p *Project) Tools() []agent.Tool {
	return []agent.Tool{agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "list_files", Description: "List project files below a relative directory (default .); ignores .git and common build directories.", Parameters: obj(map[string]any{"path": strSchema()})}, Run: p.list}, agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "read_file", Description: "Read a UTF-8 text file within the project.", Parameters: obj(map[string]any{"path": strSchema()})}, Run: p.read}, agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "search_files", Description: "Search case-insensitively for literal text in project text files.", Parameters: obj(map[string]any{"query": strSchema()})}, Run: p.search}, agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "write_file", Description: "Create or replace a project text file; requires owner approval.", Parameters: obj(map[string]any{"path": strSchema(), "content": strSchema()})}, Run: p.write}, agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "run_command", Description: "Run a shell command in the project after displaying it and receiving owner approval.", Parameters: obj(map[string]any{"command": strSchema()})}, Run: p.runCommand}}
}
func obj(props map[string]any) map[string]any {
	return map[string]any{"type": "object", "properties": props, "required": keys(props), "additionalProperties": false}
}
func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
func strSchema() map[string]any { return map[string]any{"type": "string"} }

type pathArgs struct {
	Path string `json:"path"`
}

func (p *Project) resolve(name string, allowMissing bool) (string, error) {
	if name == "" {
		return "", errors.New("path is required")
	}
	if filepath.IsAbs(name) {
		return "", errors.New("absolute paths are not allowed")
	}
	clean := filepath.Clean(name)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes project root")
	}
	candidate := filepath.Join(p.Root, clean)
	resolved, err := filepath.EvalSymlinks(candidate)
	if err == nil {
		if !within(p.Root, resolved) {
			return "", errors.New("symlink escapes project root")
		}
		return resolved, nil
	}
	if !allowMissing || !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	parent := filepath.Dir(candidate)
	realParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", err
	}
	if !within(p.Root, realParent) {
		return "", errors.New("parent escapes project root")
	}
	return candidate, nil
}
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
func (p *Project) list(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var a pathArgs
	if err := json.Unmarshal(b, &a); err != nil {
		return agent.ToolResult{}, err
	}
	dir := a.Path
	if dir == "" {
		dir = "."
	}
	target, err := p.resolve(dir, false)
	if err != nil {
		return agent.ToolResult{}, err
	}
	var out []string
	err = filepath.WalkDir(target, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, _ := filepath.Rel(p.Root, path)
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == "vendor" || d.Name() == ".idea") {
			if path != target {
				return filepath.SkipDir
			}
		}
		if !d.IsDir() {
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		return agent.ToolResult{}, err
	}
	return agent.ToolResult{Content: strings.Join(out, "\n")}, nil
}
func (p *Project) read(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var a pathArgs
	if err := json.Unmarshal(b, &a); err != nil {
		return agent.ToolResult{}, err
	}
	path, err := p.resolve(a.Path, false)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return agent.ToolResult{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if len(data) > 1<<20 {
		return agent.ToolResult{}, errors.New("file exceeds 1 MiB read limit")
	}
	if strings.ContainsRune(string(data), '\x00') {
		return agent.ToolResult{}, errors.New("binary file is not supported")
	}
	return agent.ToolResult{Content: string(data)}, nil
}
func (p *Project) search(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if a.Query == "" {
		return agent.ToolResult{}, errors.New("query is required")
	}
	var out []string
	err := filepath.WalkDir(p.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == "vendor") {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		info, e := d.Info()
		if e != nil || info.Size() > 1<<20 {
			return nil
		}
		data, e := os.ReadFile(path)
		if e != nil || strings.ContainsRune(string(data), '\x00') {
			return nil
		}
		for i, line := range strings.Split(string(data), "\n") {
			if strings.Contains(strings.ToLower(line), strings.ToLower(a.Query)) {
				rel, _ := filepath.Rel(p.Root, path)
				out = append(out, fmt.Sprintf("%s:%d:%s", rel, i+1, line))
				if len(out) >= 200 {
					return errStop
				}
			}
		}
		return nil
	})
	if errors.Is(err, errStop) {
		err = nil
	}
	if err != nil {
		return agent.ToolResult{}, err
	}
	return agent.ToolResult{Content: strings.Join(out, "\n")}, nil
}

var errStop = errors.New("search result limit reached")

func (p *Project) write(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if len(a.Content) > 2<<20 {
		return agent.ToolResult{}, errors.New("file exceeds 2 MiB write limit")
	}
	path, err := p.resolve(a.Path, true)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if p.ApproveCommand == nil {
		return agent.ToolResult{}, errors.New("writes disabled: no owner approval handler configured")
	}
	ok, err := p.ApproveCommand(ctx, "write file", fmt.Sprintf("Path: %s\nBytes: %d", a.Path, len(a.Content)))
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !ok {
		return agent.ToolResult{Content: "Owner denied file write", IsError: true}, nil
	}
	if err := ctx.Err(); err != nil {
		return agent.ToolResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return agent.ToolResult{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mrcode-*")
	if err != nil {
		return agent.ToolResult{}, err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.WriteString(a.Content); err != nil {
		tmp.Close()
		return agent.ToolResult{}, err
	}
	if err = tmp.Chmod(0644); err != nil {
		tmp.Close()
		return agent.ToolResult{}, err
	}
	if err = tmp.Close(); err != nil {
		return agent.ToolResult{}, err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return agent.ToolResult{}, err
	}
	return agent.ToolResult{Content: fmt.Sprintf("Wrote %s (%d bytes)", a.Path, len(a.Content))}, nil
}
func (p *Project) runCommand(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if strings.TrimSpace(a.Command) == "" {
		return agent.ToolResult{}, errors.New("command is required")
	}
	if p.ApproveCommand == nil {
		return agent.ToolResult{}, errors.New("commands disabled: no owner approval handler configured")
	}
	ok, err := p.ApproveCommand(ctx, "run command", fmt.Sprintf("Working directory: %s\nCommand: %s", p.Root, a.Command))
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !ok {
		return agent.ToolResult{Content: "Owner denied command", IsError: true}, nil
	}
	timeout := p.CommandTimeout
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", a.Command)
	cmd.Dir = p.Root
	var output limitedBuffer
	output.max = 64 << 10
	cmd.Stdout = &output
	cmd.Stderr = &output
	runErr := cmd.Run()
	content := output.String()
	if runCtx.Err() != nil {
		return agent.ToolResult{Content: content}, fmt.Errorf("command stopped: %w", runCtx.Err())
	}
	if runErr != nil {
		return agent.ToolResult{Content: content}, fmt.Errorf("command failed: %w", runErr)
	}
	return agent.ToolResult{Content: content}, nil
}

type limitedBuffer struct {
	b         strings.Builder
	max       int
	truncated bool
}

func (w *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	remaining := w.max - w.b.Len()
	if remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
			w.truncated = true
		}
		_, _ = w.b.Write(p)
	} else {
		w.truncated = true
	}
	return n, nil
}
func (w *limitedBuffer) String() string {
	if w.truncated {
		return w.b.String() + "\n[output truncated]"
	}
	return w.b.String()
}
