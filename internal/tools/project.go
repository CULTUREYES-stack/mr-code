package tools

import (
	"bufio"
	"bytes"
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
	"slices"
	"strconv"
	"strings"
	"sync"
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
	BeforeHook      func(context.Context, string) (bool, string)
	AfterHook       func(context.Context, string, string)
	SandboxEnabled  bool
	AskOwner        func(context.Context, string) (string, error)
	OnCommandOutput func(string)
	CommandTimeout  time.Duration
	worktree        *worktreeManager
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
	return &Project{Root: real, ApproveCommand: approve, CommandTimeout: 2 * time.Minute, worktree: newWorktreeManager(real)}, nil
}
func tool(name, description string, props map[string]any, run func(context.Context, json.RawMessage) (agent.ToolResult, error)) agent.Tool {
	return agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: name, Description: description, Parameters: obj(props)}, Run: run}
}
func (p *Project) Tools() []agent.Tool {
	result := []agent.Tool{
		tool("list_files", "List files under a project path; absolute paths are accepted only inside the open project. If unsure of a folder name, list the project root first.", map[string]any{"path": strSchema()}, p.list),
		tool("read_file", "Read a UTF-8 text file inside the open project. Large files can be read in sections with offset and limit. If a single line is too long, continue with byte_offset shown in the result.", map[string]any{"type": "object", "properties": map[string]any{"path": strSchema(), "offset": map[string]any{"type": "integer", "minimum": 1, "description": "Start reading at this line number"}, "limit": map[string]any{"type": "integer", "minimum": 1, "description": "Read at most this many lines"}, "byte_offset": map[string]any{"type": "integer", "minimum": 0, "description": "Continue from the byte position shown when a single line is too long"}}, "required": []string{"path"}, "additionalProperties": false}, p.read),
		tool("search_files", "Search literal text in project files.", map[string]any{"query": strSchema()}, p.search),
		tool("write_file", "Create or replace a project text file after displaying the exact path and obtaining owner approval.", map[string]any{"path": strSchema(), "content": strSchema()}, p.edit),
		tool("edit_file", "Replace one uniquely matching passage and show the change for approval.", map[string]any{"path": strSchema(), "old": strSchema(), "new": strSchema()}, p.edit),
		tool("project_map", "List declarations in a Git project with paths and line numbers. Use an empty filter for a general map, or a name to focus the results.", map[string]any{"filter": strSchema()}, p.projectMap),
		tool("run_command", "Run a shell command in the project after displaying it and obtaining owner approval. Set timeout_seconds for builds or test suites that need longer than 2 minutes.", map[string]any{"command": strSchema(), "timeout_seconds": map[string]any{"type": "integer", "minimum": 1, "description": "How long the command may run before it is stopped"}}, p.runCommand),
	}
	if p.GoNavigation || true {
		integer := map[string]any{"type": "integer", "minimum": 1}
		result = append(result, tool("go_navigation", "Find a definition or references (kind: definition or references) at a one-based line and column, using the language server for Go, Python, TypeScript/JavaScript, or Rust.", map[string]any{"path": strSchema(), "kind": strSchema(), "line": integer, "column": integer}, p.lspNav))
	}
	result = append(result,
		p.findFilesTool(),
		p.webFetchTool(),
		p.askOwnerTool(),
		p.todoListTool(),
		p.batchReadTool(),
		p.gitTool(),
		agent.Tool(p.freshStartTool()),
	)
	result = append(result, p.computerTools()...)
	result = append(result, p.worktree.worktreeTools()...)
	return result
}

func (p *Project) lspNav(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Path   string `json:"path"`
		Kind   string `json:"kind"`
		Line   int    `json:"line"`
		Column int    `json:"column"`
	}
	if err := json.Unmarshal(raw, &a); err != nil || a.Path == "" {
		return agent.ToolResult{}, errors.New("path, kind, line, and column are required")
	}
	if a.Kind != "definition" && a.Kind != "references" {
		return agent.ToolResult{}, errors.New("kind must be definition or references")
	}
	if a.Line < 1 || a.Column < 1 {
		return agent.ToolResult{}, errors.New("line and column must be positive")
	}
	out, err := p.lspNavigate(ctx, a.Path, a.Kind, a.Line, a.Column)
	if err != nil {
		return agent.ToolResult{Content: err.Error(), IsError: true}, nil
	}
	return agent.ToolResult{Content: out}, nil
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
		// Not a Git tree: map the files directly, so a new project can be read
		// and its evidence can still be verified.
		return p.mapFiles(ctx, pattern)
	}
	var out []string
	for _, line := range strings.Split(buf.String(), "\n") {
		if line != "" {
			out = append(out, line)
		}
		if len(out) == 150 {
			out = append(out, "[Size budget reached. Narrow the filter for more results.]")
			break
		}
	}
	return agent.ToolResult{Content: strings.Join(out, "\n")}, nil
}

// mapFiles is the project map for a folder that is not a Git tree: it walks the
// project and reports declarations, so a new project can be read from the start.
func (p *Project) mapFiles(ctx context.Context, pattern string) (agent.ToolResult, error) {
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return agent.ToolResult{}, err
	}
	var out []string
	err = filepath.WalkDir(p.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && path != p.Root && (isSkippedDir(d.Name()) || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !d.Type().IsRegular() || isSecret(path) {
			return nil
		}
		switch filepath.Ext(path) {
		case ".go", ".py", ".ts", ".tsx", ".js", ".jsx", ".rs", ".java":
		default:
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(p.Root, path)
		for n, line := range strings.Split(string(data), "\n") {
			if re.MatchString(line) {
				out = append(out, fmt.Sprintf("%s:%d:%s", rel, n+1, strings.TrimSpace(line)))
				if len(out) >= 150 {
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	if err != nil {
		return agent.ToolResult{}, err
	}
	return agent.ToolResult{Content: strings.Join(out, "\n")}, nil
}

func obj(props map[string]any) map[string]any {
	required := make([]string, 0, len(props))
	for k := range props {
		required = append(required, k)
	}
	return map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
}
func strSchema() map[string]any { return map[string]any{"type": "string"} }

type pathArgs struct {
	Path       string `json:"path"`
	Offset     int    `json:"offset"`
	Limit      int    `json:"limit"`
	ByteOffset *int64 `json:"byte_offset"`
}

func (p *Project) resolve(name string, allowMissing bool) (string, error) {
	if name == "" {
		return "", errors.New("path is required")
	}
	if filepath.IsAbs(name) {
		absolute := filepath.Clean(name)
		if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
			absolute = resolved
		} else if errors.Is(err, fs.ErrNotExist) {
			parent, parentErr := filepath.EvalSymlinks(filepath.Dir(absolute))
			if parentErr != nil {
				return "", err
			}
			absolute = filepath.Join(parent, filepath.Base(absolute))
		} else {
			return "", err
		}
		relative, err := filepath.Rel(p.Root, absolute)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return "", errors.New("path is outside the open project")
		}
		name = relative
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
		if errors.Is(err, fs.ErrNotExist) {
			return agent.ToolResult{Content: p.missingPath(dir)}, nil
		}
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
			if junkFile(d.Name()) {
				return nil
			}
			out = append(out, rel)
			if len(out) >= maxScanFiles() {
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

var secretExact = map[string]bool{
	".netrc": true, "_netrc": true, ".npmrc": true, ".git-credentials": true,
	".htpasswd": true, "master.key": true, "id_rsa": true, "id_dsa": true,
	"id_ecdsa": true, "id_ed25519": true,
}

var secretStem = map[string]bool{
	"credentials": true, "secrets": true, "tokens": true, "token": true,
	"passwords": true, "password": true, "privatekey": true, "private_key": true,
	"passwd": true,
}

var secretExt = map[string]bool{
	".pem": true, ".key": true, ".p12": true, ".pfx": true,
	".keystore": true, ".jks": true, ".gpg": true, ".asc": true,
}

// isSecret reports whether a path is a credential/secret file. Precise on
// purpose: it catches env files, private keys, and known credential names —
// not ordinary code that happens to mention "secret".
func isSecret(name string) bool {
	base := strings.ToLower(filepath.Base(name))
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	if secretExact[base] {
		return true
	}
	for ext := range secretExt {
		if strings.HasSuffix(base, ext) {
			return true
		}
	}
	stem := base
	if i := strings.LastIndexByte(stem, '.'); i > 0 {
		stem = stem[:i]
	}
	return secretStem[stem]
}

// commandSecretRef reports whether a shell command references a protected file.
// It tokenizes on whitespace/shell operators and checks each token as a path.
// Best-effort: the sandbox is the real boundary; this catches direct references.
func commandSecretRef(command string) (string, bool) {
	seps := " \t\n|&;()<>"
	fields := strings.FieldsFunc(command, func(r rune) bool { return strings.ContainsRune(seps, r) })
	for _, f := range fields {
		tok := strings.Trim(f, "\"'`")
		if tok == "" {
			continue
		}
		if isSecret(tok) {
			return strings.ToLower(filepath.Base(tok)), true
		}
	}
	return "", false
}

func (p *Project) read(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var a pathArgs
	if err := json.Unmarshal(b, &a); err != nil {
		return agent.ToolResult{}, err
	}
	result, err := p.readText(ctx, a, maxFileBytes())
	if errors.Is(err, fs.ErrNotExist) {
		return agent.ToolResult{Content: p.missingPath(a.Path)}, nil
	}
	return result, err
}

func (p *Project) missingPath(name string) string {
	parent, base := filepath.Dir(name), strings.ToLower(filepath.Base(name))
	if dir, err := p.resolve(parent, false); err == nil {
		if entries, err := os.ReadDir(dir); err == nil {
			for _, entry := range entries {
				if entry.IsDir() && strings.HasPrefix(strings.ToLower(entry.Name()), base) {
					relativeParent, _ := filepath.Rel(p.Root, dir)
					return fmt.Sprintf("Folder %q was not found. Did you mean %q? Use that project path or list the project root.", name, filepath.ToSlash(filepath.Join(relativeParent, entry.Name())))
				}
			}
		}
	}
	return fmt.Sprintf("Path %q was not found in this project. Check its name or list the project root to see available paths.", name)
}

func (p *Project) readText(ctx context.Context, a pathArgs, sizeLimit int64) (agent.ToolResult, error) {
	if a.Path == "" {
		return agent.ToolResult{}, errors.New("provide a project-relative path")
	}
	if isSecret(a.Path) {
		return agent.ToolResult{Content: "blocked: protected file", IsError: true}, nil
	}
	resolved, err := p.resolve(a.Path, false)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if isSecret(resolved) {
		return agent.ToolResult{Content: "blocked: protected file", IsError: true}, nil
	}
	relative, err := filepath.Rel(p.Root, resolved)
	if err != nil {
		return agent.ToolResult{}, err
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return agent.ToolResult{}, err
	}
	defer root.Close()
	if err := ctx.Err(); err != nil {
		return agent.ToolResult{}, err
	}
	info, err := root.Stat(relative)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !info.Mode().IsRegular() {
		return agent.ToolResult{}, errors.New("read requires a regular file")
	}
	file, err := root.Open(relative)
	if err != nil {
		return agent.ToolResult{}, err
	}
	defer file.Close()
	probe := make([]byte, 512)
	n, _ := file.Read(probe)
	if strings.ContainsRune(string(probe[:n]), '\x00') {
		return agent.ToolResult{}, errors.New("binary file is not supported")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return agent.ToolResult{}, err
	}
	if sizeLimit < 1 {
		return agent.ToolResult{}, errors.New("read limit must be positive")
	}
	newlineBytes := int64(1)
	if bytes.Contains(probe[:n], []byte("\r\n")) {
		newlineBytes = 2
	}
	if a.ByteOffset != nil {
		if _, err := file.Seek(*a.ByteOffset, io.SeekStart); err != nil {
			return agent.ToolResult{}, err
		}
		data, err := io.ReadAll(io.LimitReader(file, sizeLimit+1))
		if err != nil {
			return agent.ToolResult{}, err
		}
		more := int64(len(data)) > sizeLimit
		if more {
			data = data[:sizeLimit]
		}
		content := strings.ToValidUTF8(string(data), "�")
		if more {
			content += fmt.Sprintf("\n[Showing part of a long line. Continue with byte_offset=%d.]", *a.ByteOffset+sizeLimit)
		}
		return agent.ToolResult{Content: content}, nil
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, min(int(sizeLimit), 64<<10)), int(sizeLimit))
	start := max(1, a.Offset)
	var position int64
	for line := 1; line < start; line++ {
		if err := ctx.Err(); err != nil {
			return agent.ToolResult{}, err
		}
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return agent.ToolResult{}, err
			}
			return agent.ToolResult{Content: fmt.Sprintf("# %s (line %d is past end of file)", a.Path, start)}, nil
		}
		position += int64(len(scanner.Bytes())) + newlineBytes
	}
	var content strings.Builder
	line, read := start, int64(0)
	for {
		lineStart := position
		if !scanner.Scan() {
			if errors.Is(scanner.Err(), bufio.ErrTooLong) {
				return agent.ToolResult{Content: fmt.Sprintf("%s\n[Line %d is too long to show in one piece. Continue with byte_offset=%d.]", content.String(), line, lineStart)}, nil
			}
			break
		}
		if err := ctx.Err(); err != nil {
			return agent.ToolResult{}, err
		}
		text := scanner.Text()
		need := int64(len(text))
		if read > 0 {
			need++
		}
		if read+need > sizeLimit {
			return agent.ToolResult{Content: fmt.Sprintf("%s\n[Read stopped at line %d. Continue with offset=%d.]", content.String(), line-1, line)}, nil
		}
		if read > 0 {
			content.WriteByte('\n')
		}
		content.WriteString(text)
		read += need
		position += int64(len(scanner.Bytes())) + newlineBytes
		if a.Limit > 0 && line-start+1 >= a.Limit {
			if scanner.Scan() || scanner.Err() != nil {
				return agent.ToolResult{Content: fmt.Sprintf("%s\n[Read lines %d–%d. Continue with offset=%d.]", content.String(), start, line, line+1)}, nil
			}
			return agent.ToolResult{Content: content.String()}, nil
		}
		line++
	}
	if err := scanner.Err(); err != nil {
		return agent.ToolResult{}, fmt.Errorf("line %d exceeds the %d KiB read limit", line, sizeLimit>>10)
	}
	return agent.ToolResult{Content: content.String()}, nil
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
	filesSeen := 0
	truncated := false
	cap := maxScanFiles()
	size := maxFileBytes()
	err = filepath.WalkDir(p.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if filesSeen >= cap {
			truncated = true
			return filepath.SkipAll
		}
		if d.IsDir() && isSkippedDir(d.Name()) {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		info, e := d.Info()
		if e != nil || !info.Mode().IsRegular() || info.Size() > size || junkFile(d.Name()) {
			return nil
		}
		filesSeen++
		rel, _ := filepath.Rel(p.Root, path)
		if isSecret(rel) {
			return nil
		}
		file, e := root.Open(rel)
		if e != nil {
			return nil
		}
		data, e := io.ReadAll(io.LimitReader(file, size+1))
		file.Close()
		if e != nil || int64(len(data)) > size || strings.ContainsRune(string(data), '\x00') {
			return nil
		}
		for i, line := range strings.Split(string(data), "\n") {
			if strings.Contains(strings.ToLower(line), strings.ToLower(a.Query)) {
				out = append(out, fmt.Sprintf("%s:%d:%s", rel, i+1, line))
				if len(out) >= 200 {
					truncated = true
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
	content := strings.Join(out, "\n")
	if truncated {
		content += "\n[search truncated — narrow the query or folder]"
	}
	return agent.ToolResult{Content: content}, nil
}

// maxFileBytes is the per-file read size limit (default 4 MiB, MRCODE_FILE_KB overrides).
func maxFileBytes() int64 {
	if v := os.Getenv("MRCODE_FILE_KB"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return int64(n) << 10
		}
	}
	return 4 << 20
}

// maxScanFiles bounds how many files a search will scan (default 50000).
func maxScanFiles() int {
	if v := os.Getenv("MRCODE_MAX_SCAN_FILES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return 50000
}

func isSkippedDir(name string) bool {
	switch name {
	case ".git", ".mrcode", "node_modules", "vendor", ".Trash", "Library", "Pictures", "Movies", "Music", "Desktop", "Downloads", "Documents", ".cache", ".npm", ".cargo", ".rustup":
		return true
	}
	return false
}

// junkFile filters OS cruft that shouldn't appear in listings or search.
func junkFile(name string) bool {
	switch name {
	case ".DS_Store", ".CFUserTextEncoding", ".localized", "Thumbs.db", "desktop.ini", ".Spotlight-V100", ".fseventsd", ".TemporaryItems", ".apdisk":
		return true
	}
	return false
}

var errStop = errors.New("result limit reached")

func (p *Project) runCommand(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Command        string `json:"command"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return agent.ToolResult{}, err
	}
	return p.RunCommand(ctx, a.Command, time.Duration(a.TimeoutSeconds)*time.Second)
}

type proofCommandKey struct{}

// ProofCommand applies stricter exit handling to the exact check in a blueprint.
func ProofCommand(ctx context.Context) context.Context {
	return context.WithValue(ctx, proofCommandKey{}, true)
}

func (p *Project) RunCommand(ctx context.Context, command string, timeout time.Duration) (agent.ToolResult, error) {
	if strings.TrimSpace(command) == "" {
		return agent.ToolResult{}, errors.New("command is required")
	}
	if ref, blocked := commandSecretRef(command); blocked {
		return agent.ToolResult{Content: "blocked: command references protected file (" + ref + ")", IsError: true}, nil
	}
	if p.SandboxImage == "" || !p.TrustedEdits {
		if p.ApproveCommand == nil {
			return agent.ToolResult{}, errors.New("commands disabled: no owner approval handler configured")
		}
		detail := fmt.Sprintf("Working directory: %s\nCommand: %s", p.Root, command)
		if p.SandboxImage != "" {
			detail = "Container image: " + p.SandboxImage + "\n" + detail
		}
		ok, err := p.ApproveCommand(ctx, "run command", detail)
		if err != nil {
			return agent.ToolResult{}, err
		}
		if !ok {
			return agent.ToolResult{Content: "Owner denied command", IsError: true, Execution: &provider.Execution{Command: command, Status: "not run"}}, nil
		}
	}
	if p.BeforeHook != nil {
		allowed, output := p.BeforeHook(ctx, command)
		if !allowed {
			return agent.ToolResult{Content: "blocked by before hook: " + output, IsError: true, Execution: &provider.Execution{Command: command, Status: "hook blocked"}}, nil
		}
	}
	strict, _ := ctx.Value(proofCommandKey{}).(bool)
	runCtx := ctx
	if !strict || timeout > 0 {
		if timeout <= 0 {
			timeout = p.CommandTimeout
		}
		if timeout <= 0 {
			timeout = 2 * time.Minute
		}
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", command)
	if strict && runtime.GOOS != "windows" {
		// Dash lacks pipefail. Use Bash if present; otherwise allow simple
		// commands with errexit and fail closed when a pipeline is possible.
		script := `if (set -o pipefail) 2>/dev/null; then
  set -e -o pipefail
  eval "$1"
elif command -v bash >/dev/null 2>&1; then
  exec bash -e -o pipefail -c "$1"
else
  case "$1" in *'|'*) printf '%s\n' 'This check needs a shell with pipefail.' >&2; exit 1;; esac
  set -e
  eval "$1"
fi`
		cmd = exec.CommandContext(runCtx, "/bin/sh", "-c", script, "mrcode-check", command)
	}
	if runtime.GOOS == "windows" {
		script := command + "\nif (-not $?) { if ($LASTEXITCODE) { exit $LASTEXITCODE }; exit 1 }"
		if strict {
			// Windows PowerShell 5 cannot reliably propagate native failures
			// from intermediate pipeline stages. Require a single command.
			encodedCheck := strings.ReplaceAll(command, "'", "''")
			script = "$ErrorActionPreference = 'Stop'; $check = '" + encodedCheck + "'; $tokens = $null; $parseErrors = $null; " +
				"$ast = [System.Management.Automation.Language.Parser]::ParseInput($check,[ref]$tokens,[ref]$parseErrors); " +
				"if ($parseErrors.Count -or $ast.EndBlock.Statements.Count -ne 1 -or $ast.EndBlock.Statements[0] -isnot [System.Management.Automation.Language.PipelineAst] -or $ast.EndBlock.Statements[0].PipelineElements.Count -ne 1) { Write-Error 'Use one command or a test script that exits on failure'; exit 1 }; " +
				"& ([scriptblock]::Create($check)); if (-not $?) { exit 1 }; if ($LASTEXITCODE) { exit $LASTEXITCODE }"
		}
		units := utf16.Encode([]rune(script))
		encoded := make([]byte, 2*len(units))
		for i, unit := range units {
			binary.LittleEndian.PutUint16(encoded[2*i:], unit)
		}
		cmd = exec.CommandContext(runCtx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded))
	}
	cmd.Dir = p.Root
	cmd.Env = CommandEnv(os.Environ())
	if strict {
		cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
			name, _, _ := strings.Cut(entry, "=")
			return name == "BASH_ENV" || name == "ENV"
		})
	}
	// One call decides what protection this command gets, and reports which one
	// ran, so the owner is told the truth rather than a promise.
	mode, container := sandbox(cmd, p.Root, p.SandboxImage)
	if p.SandboxImage != "" && mode != SandboxContainer {
		return agent.ToolResult{}, errors.New("requested container is unavailable; check Docker and the sandbox configuration")
	}
	if container != "" {
		defer func() {
			if runCtx.Err() != nil {
				cleanupCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
				defer stop()
				_ = exec.CommandContext(cleanupCtx, "docker", "rm", "-f", container).Run()
			}
		}()
	}
	_ = mode
	var output limitedBuffer
	output.max = 64 << 10
	output.onWrite = p.OnCommandOutput
	cmd.WaitDelay = 250 * time.Millisecond
	cmd.Stdout = &output
	cmd.Stderr = &output
	runErr := cmd.Run()
	evidence := &provider.Execution{Command: command, Status: "passed"}
	result := agent.ToolResult{Content: output.String(), Execution: evidence}
	// A command that succeeds quietly must say so. An empty result leaves the
	// model to fill the silence, and it invents an error that never happened.
	if runErr == nil && strings.TrimSpace(result.Content) == "" {
		result.Content = "(no output; the command succeeded)"
	}
	result.Content = sandboxNote(mode) + "\n" + result.Content
	if runCtx.Err() != nil {
		evidence.Status = "interrupted"
		return result, fmt.Errorf("command stopped: %w", runCtx.Err())
	}
	if cmd.ProcessState != nil {
		code := cmd.ProcessState.ExitCode()
		evidence.ExitCode = &code
		// State the exit code with the output, so a quiet success and a quiet
		// failure cannot be confused by anyone reading the result.
		if runErr == nil {
			result.Content += fmt.Sprintf("\n(exit %d)", code)
		}
	}
	if runErr != nil {
		evidence.Status = "failed"
		if cmd.ProcessState == nil {
			evidence.Status = "not run"
		}
		return result, fmt.Errorf("command failed: %w", runErr)
	}
	evidence.Workspace = p.Workspace(runCtx)
	if p.AfterHook != nil {
		p.AfterHook(ctx, command, output.String())
	}
	return result, nil
}

// CommandEnv removes credential-bearing environment variables from model-controlled child processes. Matching is on the name.
func CommandEnv(env []string) []string {
	secret := func(name string) bool {
		u := strings.ToUpper(name)
		for _, s := range []string{"API_KEY", "APIKEY", "TOKEN", "SECRET", "PASSWORD", "CREDENTIAL", "PRIVATE_KEY", "ACCESS_KEY", "AUTH"} {
			if strings.Contains(u, s) {
				return true
			}
		}
		return u == "GITHUB_TOKEN" || u == "GH_TOKEN" || u == "AWS_SESSION_TOKEN" || u == "NPM_TOKEN" || u == "DOCKER_PASSWORD"
	}
	out := make([]string, 0, len(env))
	for _, e := range env {
		name, _, _ := strings.Cut(e, "=")
		if !secret(name) {
			out = append(out, e)
		}
	}
	return out
}

type limitedBuffer struct {
	mu        sync.Mutex
	b         strings.Builder
	max       int
	truncated bool
	onWrite   func(string)
	lastWrite time.Time
}

func (w *limitedBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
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
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.truncated {
		return w.b.String() + "\n[output truncated]"
	}
	return w.b.String()
}

// computerTools returns the computer use tools: screenshot, click, type,
// hotkey, and launch. Every computer action requires owner approval through
// ApproveCommand, so nothing happens on the owner's computer without their
// explicit yes.
func (p *Project) computerTools() []agent.Tool {
	return []agent.Tool{
		tool("computer_screenshot", "Take a screenshot of the owner's desktop and return it as a base64-encoded PNG. Requires owner approval.", map[string]any{}, p.computerScreenshot),
		tool("computer_click", "Click at screen coordinates x,y. Requires owner approval.", map[string]any{"x": map[string]any{"type": "integer", "minimum": 0, "description": "Horizontal screen coordinate"}, "y": map[string]any{"type": "integer", "minimum": 0, "description": "Vertical screen coordinate"}}, p.computerClick),
		tool("computer_type", "Type text at the current cursor position. Requires owner approval.", map[string]any{"text": strSchema()}, p.computerType),
		tool("computer_hotkey", "Press a key combination (e.g. cmd+space, ctrl+c). Requires owner approval.", map[string]any{"keys": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Keys to press together, e.g. [\"cmd\", \"space\"]"}}, p.computerHotkey),
		tool("computer_launch", "Launch an application by name. Requires owner approval.", map[string]any{"app": strSchema()}, p.computerLaunch),
	}
}

func (p *Project) computerScreenshot(ctx context.Context, _ json.RawMessage) (agent.ToolResult, error) {
	ok, err := p.approveComputer(ctx, "screenshot", "Take a screenshot of the desktop")
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !ok {
		return agent.ToolResult{Content: "Owner denied computer action", IsError: true}, nil
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin", "linux":
		cmd = exec.CommandContext(ctx, "screencapture", "-x", "-t", "png", "-")
	default:
		return agent.ToolResult{}, errors.New("computer screenshot is not supported on " + runtime.GOOS)
	}
	data, err := cmd.Output()
	if err != nil {
		return agent.ToolResult{}, fmt.Errorf("screenshot failed: %w", err)
	}
	return agent.ToolResult{Content: base64.StdEncoding.EncodeToString(data)}, nil
}

func (p *Project) computerClick(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		X int `json:"x"`
		Y int `json:"y"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	ok, err := p.approveComputer(ctx, "click", fmt.Sprintf("Click at %d,%d", a.X, a.Y))
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !ok {
		return agent.ToolResult{Content: "Owner denied computer action", IsError: true}, nil
	}
	switch runtime.GOOS {
	case "darwin":
		script := fmt.Sprintf(`tell application "System Events" to click at {%d, %d}`, a.X, a.Y)
		if out, err := exec.CommandContext(ctx, "osascript", "-e", script).CombinedOutput(); err != nil {
			return agent.ToolResult{}, fmt.Errorf("click failed: %w: %s", err, string(out))
		}
	case "linux":
		return agent.ToolResult{}, errors.New("computer click is not implemented on Linux yet")
	default:
		return agent.ToolResult{}, errors.New("computer click is not supported on " + runtime.GOOS)
	}
	return agent.ToolResult{Content: fmt.Sprintf("Clicked at %d,%d", a.X, a.Y)}, nil
}

func (p *Project) computerType(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	ok, err := p.approveComputer(ctx, "type", fmt.Sprintf("Type: %q", a.Text))
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !ok {
		return agent.ToolResult{Content: "Owner denied computer action", IsError: true}, nil
	}
	switch runtime.GOOS {
	case "darwin":
		// Escape double quotes and backslashes for AppleScript.
		escaped := strings.ReplaceAll(a.Text, "\\", "\\\\")
		escaped = strings.ReplaceAll(escaped, "\"", "\\\"")
		script := fmt.Sprintf(`tell application "System Events" to keystroke "%s"`, escaped)
		if out, err := exec.CommandContext(ctx, "osascript", "-e", script).CombinedOutput(); err != nil {
			return agent.ToolResult{}, fmt.Errorf("type failed: %w: %s", err, string(out))
		}
	default:
		return agent.ToolResult{}, errors.New("computer type is not supported on " + runtime.GOOS)
	}
	return agent.ToolResult{Content: "Typed text"}, nil
}

func (p *Project) computerHotkey(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Keys []string `json:"keys"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if len(a.Keys) == 0 {
		return agent.ToolResult{}, errors.New("at least one key is required")
	}
	ok, err := p.approveComputer(ctx, "hotkey", fmt.Sprintf("Press %s", strings.Join(a.Keys, "+")))
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !ok {
		return agent.ToolResult{Content: "Owner denied computer action", IsError: true}, nil
	}
	switch runtime.GOOS {
	case "darwin":
		// Build AppleScript: key down each key, then key up in reverse order.
		var down, up strings.Builder
		for i, k := range a.Keys {
			if i > 0 {
				down.WriteString(", ")
				up.WriteString(", ")
			}
			down.WriteString(`key down `)
			down.WriteString(appleScriptKey(k))
			up.WriteString(`key up `)
			up.WriteString(appleScriptKey(k))
		}
		script := fmt.Sprintf(`tell application "System Events" to %s\n%s`, down.String(), up.String())
		if out, err := exec.CommandContext(ctx, "osascript", "-e", script).CombinedOutput(); err != nil {
			return agent.ToolResult{}, fmt.Errorf("hotkey failed: %w: %s", err, string(out))
		}
	default:
		return agent.ToolResult{}, errors.New("computer hotkey is not supported on " + runtime.GOOS)
	}
	return agent.ToolResult{Content: "Pressed " + strings.Join(a.Keys, "+")}, nil
}

// appleScriptKey converts a key name to an AppleScript key code reference.
func appleScriptKey(key string) string {
	switch strings.ToLower(key) {
	case "cmd", "command":
		return "command"
	case "ctrl", "control":
		return "control"
	case "opt", "option", "alt":
		return "option"
	case "shift":
		return "shift"
	case "space":
		return "space"
	case "return", "enter":
		return "return"
	case "tab":
		return "tab"
	case "esc", "escape":
		return "escape"
	case "delete", "backspace":
		return "delete"
	default:
		// Single character keys are passed as a quoted string.
		return `"` + key + `"`
	}
}

func (p *Project) computerLaunch(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		App string `json:"app"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if a.App == "" {
		return agent.ToolResult{}, errors.New("app name is required")
	}
	ok, err := p.approveComputer(ctx, "launch", fmt.Sprintf("Launch application: %s", a.App))
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !ok {
		return agent.ToolResult{Content: "Owner denied computer action", IsError: true}, nil
	}
	switch runtime.GOOS {
	case "darwin", "linux":
		cmd := exec.CommandContext(ctx, "open", "-a", a.App)
		if out, err := cmd.CombinedOutput(); err != nil {
			return agent.ToolResult{}, fmt.Errorf("launch failed: %w: %s", err, string(out))
		}
	default:
		return agent.ToolResult{}, errors.New("computer launch is not supported on " + runtime.GOOS)
	}
	return agent.ToolResult{Content: "Launched " + a.App}, nil
}

func (p *Project) approveComputer(ctx context.Context, action, detail string) (bool, error) {
	if p.ApproveCommand == nil {
		return false, errors.New("computer use disabled: no owner approval handler configured")
	}
	fullDetail := fmt.Sprintf("Computer: %s\n%s\nThis controls the owner's local computer.", action, detail)
	return p.ApproveCommand(ctx, "computer "+action, fullDetail)
}
