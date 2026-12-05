package tools

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

type Project struct {
	Root            string
	StateDir        string
	TrustedEdits    bool
	SandboxImage    string
	GoNavigation    bool
	ApproveCommand  func(context.Context, string, string) (bool, error)
	OnCommandOutput func(string)
	CommandTimeout  time.Duration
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
func tool(name, description string, props map[string]any, run func(context.Context, json.RawMessage) (agent.ToolResult, error)) agent.Tool {
	return agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: name, Description: description, Parameters: obj(props)}, Run: run}
}
func (p *Project) Tools() []agent.Tool {
	result := []agent.Tool{
		tool("list_files", "List files under a project-relative path; ignores common generated directories.", map[string]any{"path": strSchema()}, p.list),
		tool("read_file", "Read a UTF-8 text file inside the project.", map[string]any{"path": strSchema()}, p.read),
		tool("search_files", "Search literal text in project files.", map[string]any{"query": strSchema()}, p.search),
		tool("write_file", "Create or replace a project text file after displaying the exact path and obtaining owner approval.", map[string]any{"path": strSchema(), "content": strSchema()}, p.edit),
		tool("edit_file", "Replace one uniquely matching passage and show the change for approval.", map[string]any{"path": strSchema(), "old": strSchema(), "new": strSchema()}, p.edit),
		tool("project_map", "List declarations in a Git project with paths and line numbers. Use an empty filter for a general map, or a name to focus the results.", map[string]any{"filter": strSchema()}, p.projectMap),
		tool("run_command", "Run a shell command in the project after displaying it and obtaining owner approval.", map[string]any{"command": strSchema()}, p.runCommand),
	}
	if p.GoNavigation {
		integer := map[string]any{"type": "integer", "minimum": 1}
		result = append(result, tool("go_navigation", "Find a Go definition or references (kind: definition or references) at a one-based line and byte column.", map[string]any{"path": strSchema(), "kind": strSchema(), "line": integer, "column": integer}, p.goNavigation))
	}
	return result
}

func (p *Project) goNavigation(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
	var args struct {
		Path, Kind   string
		Line, Column int
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return agent.ToolResult{}, err
	}
	if (args.Kind != "definition" && args.Kind != "references") || args.Line < 1 || args.Column < 1 || filepath.Ext(args.Path) != ".go" {
		return agent.ToolResult{}, errors.New("provide a Go file, a positive line and column, and definition or references")
	}
	path, err := p.resolve(args.Path, false)
	if err != nil {
		return agent.ToolResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gopls", args.Kind, fmt.Sprintf("%s:%d:%d", path, args.Line, args.Column))
	cmd.Dir = p.Root
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOFLAGS=-mod=readonly")
	var buf limitedBuffer
	buf.max = 32 << 10
	cmd.Stdout, cmd.Stderr = &buf, &buf
	outputErr := cmd.Run()
	return agent.ToolResult{Content: buf.String()}, outputErr
}

func (p *Project) projectMap(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var args struct{ Filter string }
	if err := json.Unmarshal(b, &args); err != nil {
		return agent.ToolResult{}, err
	}
	pattern := `^[[:space:]]*(export[[:space:]]+|pub[[:space:]]+|async[[:space:]]+|public[[:space:]]+)*(func|fn|function|def|class|struct|interface|type|trait|enum)[[:space:]]+`
	if filter := strings.TrimSpace(args.Filter); filter != "" {
		pattern += ".*" + regexp.QuoteMeta(filter)
	}
	cmd := exec.CommandContext(ctx, "git", "--no-optional-locks", "grep", "-n", "-I", "-i", "-E", "-e", pattern, "--", "*.go", "*.py", "*.ts", "*.tsx", "*.js", "*.jsx", "*.rs", "*.java")
	cmd.Dir = p.Root
	var buf limitedBuffer
	buf.max = 128 << 10
	cmd.Stdout = &buf
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return agent.ToolResult{}, fmt.Errorf("project map requires a Git working tree: %w", err)
	}
	var out []string
	for _, line := range strings.Split(buf.String(), "\n") {
		if line != "" {
			out = append(out, line)
		}
		if len(out) == 150 {
			out = append(out, "[Narrow the filter for more results.]")
			break
		}
	}
	return agent.ToolResult{Content: strings.Join(out, "\n")}, nil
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
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, _ := filepath.Rel(p.Root, path)
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == "vendor" || d.Name() == ".idea") {
			if path != target {
				return filepath.SkipDir
			}
		}
		if !d.IsDir() {
			out = append(out, rel)
			if len(out) >= 5000 {
				return errStop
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
func (p *Project) read(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var a pathArgs
	if err := json.Unmarshal(b, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if a.Path == "" || filepath.IsAbs(a.Path) {
		return agent.ToolResult{}, errors.New("provide a project-relative path")
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return agent.ToolResult{}, err
	}
	defer root.Close()
	if err := ctx.Err(); err != nil {
		return agent.ToolResult{}, err
	}
	info, err := root.Stat(a.Path)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !info.Mode().IsRegular() {
		return agent.ToolResult{}, errors.New("read requires a regular file")
	}
	file, err := root.Open(a.Path)
	if err != nil {
		return agent.ToolResult{}, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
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
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return agent.ToolResult{}, err
	}
	defer root.Close()
	var out []string
	err = filepath.WalkDir(p.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == "vendor") {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		info, e := d.Info()
		if e != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return nil
		}
		rel, _ := filepath.Rel(p.Root, path)
		file, e := root.Open(rel)
		if e != nil {
			return nil
		}
		data, e := io.ReadAll(io.LimitReader(file, (1<<20)+1))
		file.Close()
		if e != nil || len(data) > 1<<20 || strings.ContainsRune(string(data), '\x00') {
			return nil
		}
		for i, line := range strings.Split(string(data), "\n") {
			if strings.Contains(strings.ToLower(line), strings.ToLower(a.Query)) {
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

var errStop = errors.New("result limit reached")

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
	if p.SandboxImage == "" || !p.TrustedEdits {
		if p.ApproveCommand == nil {
			return agent.ToolResult{}, errors.New("commands disabled: no owner approval handler configured")
		}
		detail := fmt.Sprintf("Working directory: %s\nCommand: %s", p.Root, a.Command)
		if p.SandboxImage != "" {
			detail = "Container image: " + p.SandboxImage + "\n" + detail
		}
		ok, err := p.ApproveCommand(ctx, "run command", detail)
		if err != nil {
			return agent.ToolResult{}, err
		}
		if !ok {
			return agent.ToolResult{Content: "Owner denied command", IsError: true, Execution: &provider.Execution{Command: a.Command, Status: "not run"}}, nil
		}
	}
	timeout := p.CommandTimeout
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	before := p.Workspace(runCtx)
	cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", a.Command)
	if runtime.GOOS == "windows" {
		script := a.Command + "\nif (-not $?) { if ($LASTEXITCODE) { exit $LASTEXITCODE }; exit 1 }"
		units := utf16.Encode([]rune(script))
		encoded := make([]byte, 2*len(units))
		for i, unit := range units {
			binary.LittleEndian.PutUint16(encoded[2*i:], unit)
		}
		cmd = exec.CommandContext(runCtx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded))
	}
	cmd.Dir = p.Root
	if p.SandboxImage != "" {
		if os.Getuid() <= 0 || strings.Contains(p.Root, ":") || strings.HasPrefix(p.SandboxImage, "-") {
			return agent.ToolResult{}, errors.New("container mode requires a non-root macOS or Linux user, a project path without colons, and an image name")
		}
		name := fmt.Sprintf("mrcode-%d-%d", os.Getpid(), time.Now().UnixNano())
		cmd = exec.CommandContext(runCtx, "docker", "run", "--rm", "--name", name, "--pull=never", "--network=none", "--read-only",
			"--cap-drop=ALL", "--security-opt=no-new-privileges", "--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
			"--tmpfs", "/tmp:rw,nosuid,nodev", "--env", "HOME=/tmp", "--volume", p.Root+":/workspace:rw", "--workdir", "/workspace",
			p.SandboxImage, "/bin/sh", "-c", a.Command)
		defer func() {
			if runCtx.Err() != nil {
				cleanupCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
				defer stop()
				_ = exec.CommandContext(cleanupCtx, "docker", "rm", "-f", name).Run()
			}
		}()
	}
	var output limitedBuffer
	output.max = 64 << 10
	output.onWrite = p.OnCommandOutput
	cmd.WaitDelay = 250 * time.Millisecond
	cmd.Stdout = &output
	cmd.Stderr = &output
	runErr := cmd.Run()
	evidence := &provider.Execution{Command: a.Command, Status: "passed"}
	result := agent.ToolResult{Content: output.String(), Execution: evidence}
	if runCtx.Err() != nil {
		evidence.Status = "interrupted"
		return result, fmt.Errorf("command stopped: %w", runCtx.Err())
	}
	if cmd.ProcessState != nil {
		code := cmd.ProcessState.ExitCode()
		evidence.ExitCode = &code
	}
	if runErr != nil {
		evidence.Status = "failed"
		if cmd.ProcessState == nil {
			evidence.Status = "not run"
		}
		return result, fmt.Errorf("command failed: %w", runErr)
	}
	if before != "" && before == p.Workspace(runCtx) {
		evidence.Workspace = before
	}
	return result, nil
}

type limitedBuffer struct {
	b         strings.Builder
	max       int
	truncated bool
	onWrite   func(string)
	lastWrite time.Time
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
		if w.onWrite != nil && time.Since(w.lastWrite) >= 80*time.Millisecond {
			w.lastWrite = time.Now()
			w.onWrite(w.b.String())
		}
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
