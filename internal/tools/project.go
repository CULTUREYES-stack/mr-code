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
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

type Project struct {
	Root     string
	StateDir string
	sums     knownSums
	// attributesFile is the owner's own git attributes, looked up once.
	attributesFile string
	attributesOnce sync.Once
	SandboxImage   string
	// Trusted reports the owner's trusted level: commands then run outside
	// the sandbox.
	Trusted func() bool
	// KeepSandbox reports that the owner keeps commands in the sandbox at
	// trusted too.
	KeepSandbox    func() bool
	ApproveCommand func(context.Context, string, string) (bool, error)
	// Unanswered is set when a step had to ask and nobody was there: no owner
	// said no to it.
	Unanswered atomic.Bool
	BeforeHook func(context.Context, string) (bool, string)
	// Never reports a command the owner never allows, for the steps that ask
	// for no approval: reading with git, and a line typed into a shell.
	Never     func(command string) bool
	AfterHook func(context.Context, string, string)
	AskOwner  func(ctx context.Context, question string, options []string) (string, error)
	// AskSecret asks for a key with hidden typing: its name, and what it is for.
	AskSecret       func(ctx context.Context, name, why string) (string, error)
	secrets         heldSecrets
	OnCommandOutput func(string)
	// OnShellEnd is told when a command in the background ends.
	OnShellEnd func(ShellView)
	// AutoBackground moves a command still running after this long to the
	// background, unless the model set its timeout. Zero keeps it waiting.
	AutoBackground time.Duration
	// CheckEdits asks the language server for the errors in a file just
	// written, waiting up to Limits.EditCheckSeconds.
	CheckEdits bool
	// OnServerStart is told each time a language server starts here, so
	// nothing runs without the owner knowing.
	OnServerStart func(program string)
	// OnCheckStuck is told once when a check Mr. Code runs to its end has
	// printed nothing and used no processor for stuck_check_minutes, and
	// with quiet zero when it works again.
	OnCheckStuck func(command string, quiet time.Duration, cardSeen bool)
	// OnShellQuiet is told once of a background command that stopped working
	// and did not end.
	OnShellQuiet func(ShellView)
	shells       shells
	outlines     outlines
	added        atomic.Pointer[[]string]
	// KeepPicture saves a picture a step brought back and returns its file.
	KeepPicture func(data []byte, name string) (string, error)
	// Search asks the connected model provider to search the web.
	Search func(ctx context.Context, query string) (string, error)
	// SearchReady says why a search cannot be made, before the owner is asked.
	SearchReady    func() error
	CommandTimeout time.Duration
	// Launch is set when Mr. Code was started in the home folder and no project
	// is open yet. Nothing is written, fingerprinted or searched across it.
	Launch bool
	// elsewhere is set for a folder outside the open project.
	elsewhere bool
	// servers are the language servers the owner said yes or no to, where no
	// sandbox holds them.
	servers sync.Map
	// HideBrowser keeps Mr. Code's own browser without a window: no one is there.
	HideBrowser bool
	// ShowOwner opens a page in the owner's own browser.
	ShowOwner func(page string)
	// KeepsApp reports an app the owner keeps from Mr. Code on the screen.
	KeepsApp func(program string) bool
	// browsing is held while a browser step runs. browserFolder moves the
	// browser's profiles, for a test.
	browsing            sync.Mutex
	myPages, ownerPages *pages
	// ownerCanceled is the owner pressing Cancel on the browser's bar: their
	// browser is asked for again, whatever their saved rules say.
	ownerCanceled bool
	// extensionOffered is the owner asked once this session to add Mr.
	// Code's extension to their browser.
	extensionOffered bool
	browserFolder    string
	// sawScreen is the screen of the last picture, counted from 1.
	sawScreen int
}

// gitSettingsKept is git saying the sandbox kept its settings from a write.
var gitSettingsKept = regexp.MustCompile(`(?i)could not (lock|write)[^\n]*config|\.git/config[^\n]*(not permitted|permission denied|read-only)`)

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
	return &Project{Root: real, ApproveCommand: approve}, nil
}

// tool builds a project tool. props is either the properties, all required,
// or a complete object schema when some are optional.
func tool(name, description string, props map[string]any, run func(context.Context, json.RawMessage) (agent.ToolResult, error)) agent.Tool {
	schema := props
	if props["type"] != "object" {
		schema = obj(props)
	}
	return agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: name, Description: description, Parameters: schema}, Run: run}
}

// sandboxTold is what holds a command on this system, for the model.
func sandboxTold(image string) string {
	switch heldHere(image) {
	case SandboxOpenNet:
		return "- Sandbox: it writes in the project, its temp folder and build caches. Keys are unreadable; the network is open.\n"
	case SandboxNone:
		return "- No sandbox on this system: it runs with the owner's whole account.\n"
	}
	return "- Sandbox: it writes in the project, temp folders and build caches; keys are unreadable; no network.\n"
}

func (p *Project) Tools() []agent.Tool {
	result := []agent.Tool{
		tool("list_files", "List the project's own files under a folder.\n- A full path looks outside the project, with the owner's yes.", map[string]any{"path": strSchema()}, p.list),
		tool("read_file", "Read a file, or see a picture.\n- A file too long for one read says how to go on.\n- Several files, or several parts of one: ask for them all together, with batch_read.\n- A full path reads outside the project, with the owner's yes.", map[string]any{"type": "object", "properties": map[string]any{"path": strSchema(), "offset": map[string]any{"type": "integer", "minimum": 1, "description": "Start reading at this line number"}, "limit": map[string]any{"type": "integer", "minimum": 1, "description": "Read at most this many lines"}, "byte_offset": map[string]any{"type": "integer", "minimum": 0, "description": "Continue from the byte position shown when a single line is too long"}}, "required": []string{"path"}, "additionalProperties": false}, p.read),
		tool("search_files", "Search for words in the project's own files, in capitals or not.\n- pattern true: a regular expression.\n- files: only these names, such as src/**/*.ts. path: one folder or file.\n- around: also show this many lines before and after each match.", map[string]any{"type": "object", "properties": map[string]any{"query": strSchema(), "path": strSchema(), "around": map[string]any{"type": "integer", "minimum": 0, "maximum": maxAround}, "pattern": map[string]any{"type": "boolean"}, "files": strSchema()}, "required": []string{"query"}, "additionalProperties": false}, p.search),
		tool("write_file", "Make a new file. One that exists is replaced whole: to change it, edit_file.", map[string]any{"path": strSchema(), "content": strSchema()}, p.edit),
		tool("edit_file", "Replace one passage of a file, found by its exact text.\n- all true: every place it appears.", map[string]any{"type": "object", "required": []string{"path", "old", "new"}, "additionalProperties": false, "properties": map[string]any{"path": strSchema(), "old": strSchema(), "new": strSchema(), "all": map[string]any{"type": "boolean"}}}, p.edit),
		tool("project_map", "What is declared where, and who uses it.\n- filter: a name or a file; empty shows the whole map, the most used files first.", map[string]any{"filter": strSchema()}, p.projectMap),
		tool("run_command", "Run a command in the project.\n- commands: several in one step, such as every lookup, or every test and build. Each runs to its end, a failure stops none, and the report says which passed and which broke. One that needs another's result goes in the same command, with &&.\n- description: what it does, in a few words for the owner.\n"+sandboxTold(p.SandboxImage)+"- network true: installs, a dev server, tests with a server or a browser.\n- background true: servers, watchers, long builds. It goes on while you do.\n- outside_sandbox true, with reason (one plain sentence for the owner): when the sandbox refused what the work needs.\n- folders: each folder outside the project it changes, as a full path. Undo does not cover them.", map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{"command": strSchema(), "commands": map[string]any{"type": "array", "items": strSchema()}, "description": strSchema(), "folders": map[string]any{"type": "array", "items": strSchema()}, "network": map[string]any{"type": "boolean"}, "outside_sandbox": map[string]any{"type": "boolean"}, "reason": strSchema(), "timeout_seconds": map[string]any{"type": "integer", "minimum": 1, "description": "Stop it after this long. Set it to wait in the turn for a long command"}, "background": map[string]any{"type": "boolean"}}}, p.runCommand),
		tool("shell_output", "Read a command in the background.\n- Without id: list them.\n- input, with id: a line to type into it; Enter is added.\n- wait_seconds: wait up to this long, then read.", map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{"id": map[string]any{"type": "integer"}, "input": strSchema(), "wait_seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": 600}}}, p.shellOutput),
		tool("stop_shell", "Stop a command in the background, and everything it started.", map[string]any{"type": "object", "required": []string{"id"}, "additionalProperties": false, "properties": map[string]any{"id": map[string]any{"type": "integer"}}}, p.stopShell),
	}
	// Offered only when a language server is installed on this computer.
	if languages := installedLanguageServers(); len(languages) > 0 {
		integer := map[string]any{"type": "integer", "minimum": 1}
		result = append(result, tool("code_navigation", "Find a definition or references (kind: definition or references) at a one-based line and column, using the installed language server for "+strings.Join(languages, ", ")+".", map[string]any{"path": strSchema(), "kind": strSchema(), "line": integer, "column": integer}, p.lspNav))
	}
	result = append(result,
		p.findFilesTool(),
		p.webSearchTool(),
		p.webFetchTool(),
		p.libraryTool(),
		p.askOwnerTool(),
		p.batchReadTool(),
		p.gitTool(),
		agent.Tool(p.freshStartTool()),
		p.askSecretTool(),
		p.saveKeyTool(),
		p.lookTool(),
		p.browserTool(),
		p.computerTool(),
	)
	for i := range result {
		result[i] = p.guardTool(result[i])
	}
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

// obj asks for every field, always in the same order: a provider reuses what it
// already read only when each request starts the same.
func obj(props map[string]any) map[string]any {
	return map[string]any{"type": "object", "properties": props, "required": slices.Sorted(maps.Keys(props)), "additionalProperties": false}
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
		if secretPlace(resolved) {
			return "", errors.New("blocked: that place holds keys and logins. " + staysClosed)
		}
		return resolved, nil
	}
	if !allowMissing || !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if !within(p.Root, realPath(filepath.Dir(candidate))) {
		return "", errors.New("parent escapes project root")
	}
	return candidate, nil
}

// ProjectPath turns an absolute path inside the project into the project
// path, without following a link at the file itself, so edits by absolute
// path work and links are still caught. Other paths are returned unchanged.
func (p *Project) ProjectPath(name string) string {
	if !filepath.IsAbs(name) {
		return name
	}
	clean := filepath.Clean(name)
	if relative, err := filepath.Rel(p.Root, clean); err == nil && within(p.Root, clean) {
		return relative
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(clean)); err == nil {
		if full := filepath.Join(parent, filepath.Base(clean)); within(p.Root, full) {
			relative, _ := filepath.Rel(p.Root, full)
			return relative
		}
	}
	return name
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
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
	if envTemplate[base] {
		return false
	}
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
	// A credential name counts on a data file (credentials.json, secrets.yaml,
	// token.txt), never on source code (token.go, password.tsx).
	stem, ext := base, ""
	if i := strings.LastIndexByte(stem, '.'); i > 0 {
		stem, ext = stem[:i], stem[i:]
	}
	return secretStem[stem] && secretDataExt[ext]
}

// envTemplate names the files that show which settings a project needs, with
// no real value in them.
var envTemplate = map[string]bool{".env.example": true, ".env.sample": true, ".env.template": true, ".env.dist": true}

var secretDataExt = map[string]bool{
	"": true, ".json": true, ".yaml": true, ".yml": true, ".txt": true, ".toml": true,
	".ini": true, ".conf": true, ".cfg": true, ".xml": true, ".csv": true, ".properties": true,
}

// secretSamples are protected names a shell pattern (.e*, *.pem) can reach.
var secretSamples = []string{".env", ".env.local", ".netrc", ".npmrc", ".git-credentials", "id_rsa", "id_ed25519", "master.key", "credentials.json", "secrets.yaml", "server.pem", "server.key"}

// BlockedCommand reports a command that Mr. Code refuses to run because it
// names a protected file, and the word that does.
func BlockedCommand(root, command string) (string, bool) { return commandSecretRef(root, command) }

// ProtectedName reports a file no tool opens, by its name.
func ProtectedName(path string) bool { return isSecret(path) }

// A bracket-only capture in a regular-expression literal is not a path glob.
// Discard only that capture from the filename check, never a whole script,
// command, glob operand or literal name. The executed command is unchanged.
var patternLiteral = regexp.MustCompile(`\.(?:match(?:All)?|search|replace(?:All)?|split)\(\s*/(?:\\.|[^/\r\n\\])+/[dgimsuvy]*\s*[,)]`)
var classCapture = regexp.MustCompile(`\((?:\[(?:[a-zA-Z0-9_\^-]|\\[a-zA-Z\]])+\])+[*+?]\??\)`)

// What a search looks for is words, not a file: grep -rn "\.key" src opens no
// key. Only a quoted pattern right after flags that take no value counts; one
// in double quotes that runs a command or reads a variable is still looked at.
var searchedWords = regexp.MustCompile(`(?m)((?:^|[|;&(\n]\s*)(?:git grep|grep|egrep|fgrep|rg)(?:\s+(?:-[nrRiIlLoEFPwvchHsqaz]+|-[ABCm]\s*[0-9]+|-e|--(?:line-number|ignore-case|recursive|no-index|hidden|count|files-with-matches|color=never)))*)\s+(?:'[^'\n]*'|"[^"$` + "`" + `\\\n]*(?:\\[.|()\[\]*+?sdwbSDWB][^"$` + "`" + `\\\n]*)*")`)

// A file a search or a copy is told to leave out is not read.
var leftOut = regexp.MustCompile(`\s(?:--exclude(?:-dir)?=(?:'[^'\n]*'|"[^"$` + "`" + `\n]*"|[^\s'"$` + "`" + `;|&()<>]+)|(?:-g|--glob)[ =](?:'![^'\n]*'|"![^"$` + "`" + `\n]*"))`)

// Denied says that a step was not allowed, and by whom.
func (p *Project) Denied(what string) string {
	if p != nil && p.Unanswered.Load() {
		return NobodyAllowed + what
	}
	return OwnerDenied + what
}

// OwnerDenied and NobodyAllowed begin what a model reads after a no.
const (
	OwnerDenied   = "Owner denied "
	NobodyAllowed = "Not done, only the owner can allow it and nobody is here to ask: "
)

// commandSecretRef reports whether a shell command references a protected file.
// It tokenizes on whitespace/shell operators and checks each token as a path.
// Best-effort: the sandbox is the real boundary; this catches direct references.
func commandSecretRef(root, command string) (string, bool) {
	seps := " \t\n|&;()<>"
	command = searchedWords.ReplaceAllString(command, "$1 ''")
	command = leftOut.ReplaceAllString(command, " ")
	if strings.Contains(command, "[") && strings.Contains(command, "/") {
		command = patternLiteral.ReplaceAllStringFunc(command, func(literal string) string { return classCapture.ReplaceAllLiteralString(literal, "()") })
	}
	fields := strings.FieldsFunc(withoutNamesOnly(root, command), func(r rune) bool { return strings.ContainsRune(seps, r) })
	moves := slices.Contains(fields, "cd") || slices.Contains(fields, "pushd")
	for _, f := range fields {
		tok := strings.Trim(f, "\"'`")
		if tok == "" {
			continue
		}
		base := filepath.Base(tok)
		if strings.Trim(base, "*?") == "" {
			// Only wildcards (rm -rf dist/*, 2 * 3): it names a protected file
			// when one is there for the shell to put in its place. A shell's
			// star leaves dot files out, and does nothing in quotes.
			if strings.ContainsAny(f, "\"'`") {
				continue
			}
			if !filepath.IsAbs(tok) {
				tok = filepath.Join(root, tok)
			}
			there, _ := filepath.Glob(tok)
			for _, name := range there {
				if name = filepath.Base(name); !strings.HasPrefix(name, ".") && isSecret(name) {
					return strings.ToLower(name), true
				}
			}
			continue
		}
		if strings.ContainsAny(base, "*?[") {
			if name := secretMatch(root, tok, base, moves); name != "" {
				return name, true
			}
			continue
		}
		// A plain word (grep password src) or a folder (./internal/token)
		// names no protected file; a known name or a data file does.
		if filepath.Ext(base) == "" && !secretExact[strings.ToLower(base)] && !strings.HasPrefix(strings.ToLower(base), ".env") {
			continue
		}
		if secretExt[strings.ToLower(filepath.Ext(base))] && !moves && !strings.ContainsAny(tok, `/\~`) {
			// process.env.KEY, item.key and jq's .key are code: with no such
			// file here they name none.
			if _, err := os.Lstat(filepath.Join(root, tok)); err != nil {
				continue
			}
		}
		if isSecret(tok) {
			return strings.ToLower(base), true
		}
	}
	return "", false
}

// secretMatch names a protected file a pattern stands for. A pattern the shell
// or a program fills in from elsewhere counts by what it could name.
func secretMatch(root, pattern, base string, moves bool) string {
	matches := func(name string) bool { ok, _ := filepath.Match(base, name); return ok }
	if !slices.ContainsFunc(secretSamples, matches) {
		return ""
	}
	if root == "" || moves || strings.ContainsAny(pattern, "$~") || filepath.IsAbs(pattern) || strings.HasPrefix(pattern, "..") {
		return strings.ToLower(base)
	}
	found := ""
	_ = filepath.WalkDir(root, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() && isSecret(d.Name()) && matches(d.Name()) {
			found = strings.ToLower(d.Name())
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// namesOnly are programs that never print what is in a file they are given.
var namesOnly = map[string]bool{"ls": true, "test": true, "[": true, "[[": true, "stat": true, "touch": true, "echo": true}

// takesNames are programs that act on the names they are handed.
var takesNames = regexp.MustCompile(`(?m)(^|[\s/])(xargs|parallel|while|sh|bash|zsh|python3?|node|perl|ruby|tar|cpio|rsync)(\s|$)`)

var commandBreak = regexp.MustCompile(`&&|\|\||[;|&\n]`)

// withoutNamesOnly leaves out the parts of a command that name a protected
// file without reading it: [ -f .env ], ls .env, and a new .env made from the
// project's own template. A part with quotes, $ or a redirection is kept, so
// nothing hides in one.
func withoutNamesOnly(root, command string) string {
	// Copying the template over a filled .env would lose its keys, and /undo
	// keeps no key file: only a .env that is not there yet is made.
	fresh := func(words []string) bool {
		target := words[len(words)-1]
		if slices.Contains(words, "-n") && !slices.Contains(words, "-f") {
			return true
		}
		if strings.HasPrefix(target, "~") || slices.Contains(strings.Fields(command), "cd") || slices.Contains(strings.Fields(command), "pushd") {
			return false
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(root, target)
		}
		_, err := os.Lstat(target)
		return errors.Is(err, fs.ErrNotExist)
	}
	var kept []string
	parts, ends := commandBreak.Split(command, -1), commandBreak.FindAllString(command, -1)
	for i, part := range parts {
		words := strings.Fields(part)
		// ls .env | xargs cat reads what the first part only names.
		if i < len(ends) && ends[i] == "|" && takesNames.MatchString(strings.Join(parts[i+1:], "\n")) {
			kept = append(kept, part)
			continue
		}
		if len(words) > 0 && !strings.ContainsAny(part, "\"'`$<>\\(){}") {
			if namesOnly[words[0]] || len(words) > 2 && words[0] == "git" && words[1] == "check-ignore" {
				continue
			}
			if n := len(words); words[0] == "cp" && n >= 3 && envTemplate[strings.ToLower(filepath.Base(words[n-2]))] && !slices.ContainsFunc(words[1:n-2], func(w string) bool { return !strings.HasPrefix(w, "-") }) && fresh(words) {
				continue
			}
		}
		kept = append(kept, part)
	}
	return strings.Join(kept, "\n")
}

// commandPrivateRef reports a command that names a file .mrcodeignore hides.
// shortcut: a name built while it runs is not seen; the sandbox closes those, and trusted has none.
func (p *Project) commandPrivateRef(command string) (string, bool) {
	rules := ignoreRules(p.Root)
	if len(rules) == 0 {
		return "", false
	}
	for _, word := range strings.FieldsFunc(command, func(r rune) bool { return strings.ContainsRune(" \t\n|&;()<>\"'`=", r) }) {
		quoted := strings.Contains(command, `"`+word) || strings.Contains(command, "'"+word)
		if !filepath.IsAbs(word) {
			word = filepath.Join(p.Root, word)
		}
		named := []string{filepath.Clean(word)}
		if strings.ContainsAny(word, "*?[") && !quoted {
			// The shell puts the files a wildcard matches in its place.
			named, _ = filepath.Glob(word)
		}
		for _, name := range named {
			rel, err := filepath.Rel(p.Root, name)
			if err != nil || !filepath.IsLocal(rel) || rel == "." {
				continue
			}
			if _, err := os.Lstat(name); err != nil {
				continue
			}
			if ignoredBy(rules, rel) || isDir(name) && ignoredBy(rules, filepath.Join(rel, "x")) {
				return filepath.ToSlash(rel), true
			}
		}
	}
	return "", false
}

func (p *Project) read(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var a pathArgs
	if err := json.Unmarshal(b, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if name, ok := strings.CutPrefix(filepath.ToSlash(a.Path), SavedOutputs); ok && p.StateDir != "" {
		// Saved outputs live in the project's own storage, not in its folder.
		if saved, err := NewProject(filepath.Join(p.StateDir, "artifacts"), nil); err == nil && isFile(filepath.Join(saved.Root, filepath.Base(name))) {
			return saved.read(ctx, withPath(b, filepath.Base(name)))
		}
	}
	if result, there, err := p.readThere(ctx, a.Path, b, func(other *Project, raw json.RawMessage) (agent.ToolResult, error) { return other.read(ctx, raw) }); there {
		return result, err
	}
	if full, err := p.resolve(a.Path, false); err == nil {
		if info, err := os.Stat(full); err == nil && info.IsDir() {
			return p.list(ctx, b)
		}
	}
	// A file longer than the model's room for one result is read in parts.
	result, err := p.readText(ctx, a, int64(agent.ResultRoom(ctx, Limits.ReadKB)))
	if errors.Is(err, fs.ErrNotExist) {
		return agent.ToolResult{Content: p.missingPath(a.Path)}, nil
	}
	result.ReadFile = err == nil && !result.IsError
	return result, err
}

// ReadMention reads a file the owner mentions with @path, by the same rules
// as read_file. A range of lines is given by offset and limit.
func (p *Project) ReadMention(ctx context.Context, path string, offset, limit int) (string, error) {
	raw, _ := json.Marshal(pathArgs{Path: path, Offset: offset, Limit: limit})
	result, err := p.read(ctx, raw)
	if err != nil {
		return "", err
	}
	if result.IsError {
		return "", errors.New(result.Content)
	}
	if len(result.Images) > 0 {
		return "", errors.New("binary file is not supported")
	}
	return result.Content, nil
}

func (p *Project) missingPath(name string) string {
	parent, base := filepath.Dir(name), filepath.Base(name)
	if dir, err := p.resolve(parent, false); err == nil {
		if entries, err := os.ReadDir(dir); err == nil {
			relativeParent, _ := filepath.Rel(p.Root, dir)
			var close []string
			for _, entry := range entries {
				if closeName(base, entry.Name()) {
					suggestion := filepath.ToSlash(filepath.Join(relativeParent, entry.Name()))
					if entry.IsDir() {
						suggestion += "/"
					}
					close = append(close, suggestion)
				}
			}
			if len(close) > 0 {
				if len(close) > 5 {
					close = close[:5]
				}
				return fmt.Sprintf("Path %q was not found. Close matches: %s", name, strings.Join(close, ", "))
			}
		}
	}
	return fmt.Sprintf("Path %q was not found in this project. List its parent folder to see what is there.", name)
}

// closeName reports a name the owner or model probably meant: the same name in
// another case, one that starts with or contains it, one sharing a word with
// it, or one a typo or two away.
func closeName(want, have string) bool {
	w, h := strings.ToLower(want), strings.ToLower(have)
	if w == "" || h == "" || w == "." {
		return false
	}
	if strings.Contains(h, w) || (len(h) >= 3 && strings.Contains(w, h)) {
		return true
	}
	split := func(r rune) bool { return r == '-' || r == '_' || r == '.' || r == ' ' }
	for _, a := range strings.FieldsFunc(w, split) {
		for _, b := range strings.FieldsFunc(h, split) {
			if len(a) >= 3 && a == b {
				return true
			}
		}
	}
	return len(w) >= 4 && editDistance(w, h) <= 2
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

// readPicture brings a picture file back as a picture, so the model judges
// what it shows instead of guessing from its bytes.
func (p *Project) readPicture(root *os.Root, name string, size int64) (agent.ToolResult, error) {
	if size > maxFileBytes() {
		return agent.ToolResult{}, fmt.Errorf("the picture is larger than file_kb (%d KB)", Limits.FileKB)
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return agent.ToolResult{}, err
	}
	file, err := p.KeepPicture(data, filepath.Base(name))
	if err != nil {
		return agent.ToolResult{}, err
	}
	return agent.ToolResult{Content: "Picture: " + file, Images: []string{file}}, nil
}

func (p *Project) readText(ctx context.Context, a pathArgs, sizeLimit int64) (agent.ToolResult, error) {
	if a.Path == "" {
		return agent.ToolResult{}, errors.New("provide a project-relative path")
	}
	if isSecret(a.Path) {
		return agent.ToolResult{Content: "blocked: protected file. " + staysClosed, IsError: true}, nil
	}
	resolved, err := p.resolve(a.Path, false)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if isSecret(resolved) {
		return agent.ToolResult{Content: "blocked: protected file. " + staysClosed, IsError: true}, nil
	}
	relative, err := filepath.Rel(p.Root, resolved)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if p.Private(relative) {
		return agent.ToolResult{Content: "blocked: the owner keeps this file private (" + IgnoreFile + "). " + staysClosed, IsError: true}, nil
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
	if media := http.DetectContentType(probe[:n]); p.KeepPicture != nil && slices.Contains([]string{"image/png", "image/jpeg", "image/gif", "image/webp"}, media) {
		return p.readPicture(root, relative, info.Size())
	}
	if strings.ContainsRune(string(probe[:n]), '\x00') {
		return agent.ToolResult{}, errors.New("binary file is not supported")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return agent.ToolResult{}, err
	}
	if sizeLimit < 1 {
		return agent.ToolResult{}, errors.New("read limit must be positive")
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
			// Never through the middle of a letter.
			end := int(sizeLimit)
			for end > max(1, int(sizeLimit)-utf8.UTFMax) && !utf8.RuneStart(data[end]) {
				end--
			}
			data = data[:end]
		}
		content := strings.ToValidUTF8(string(data), "�")
		if more {
			content += fmt.Sprintf("\n[Showing part of the file. Continue with byte_offset=%d.]", *a.ByteOffset+int64(len(data)))
		}
		return agent.ToolResult{Content: content}, nil
	}
	lines := bufio.NewReaderSize(file, 64<<10)
	start := max(1, a.Offset)
	var position int64
	for line := 1; line < start; line++ {
		if err := ctx.Err(); err != nil {
			return agent.ToolResult{}, err
		}
		_, size, err := nextLine(lines, 0)
		if err == io.EOF {
			return agent.ToolResult{Content: fmt.Sprintf("# %s (line %d is past end of file)", a.Path, start)}, nil
		} else if err != nil {
			return agent.ToolResult{}, err
		}
		position += size
	}
	var content strings.Builder
	line, read := start, int64(0)
	for {
		text, size, err := nextLine(lines, sizeLimit)
		if err == io.EOF {
			return agent.ToolResult{Content: content.String()}, nil
		} else if errors.Is(err, bufio.ErrTooLong) {
			return agent.ToolResult{Content: fmt.Sprintf("%s\n[Line %d is too long to show in one piece. Continue with byte_offset=%d, or with offset=%d after it.]", content.String(), line, position, line+1)}, nil
		} else if err != nil {
			return agent.ToolResult{}, err
		}
		if err := ctx.Err(); err != nil {
			return agent.ToolResult{}, err
		}
		need := int64(len(text))
		if line > start {
			need++
		}
		if read+need > sizeLimit {
			return agent.ToolResult{Content: fmt.Sprintf("%s\n[Read stopped at line %d. Continue with offset=%d.]", content.String(), line-1, line)}, nil
		}
		if line > start {
			content.WriteByte('\n')
		}
		content.WriteString(text)
		read += need
		position += size
		if a.Limit > 0 && line-start+1 >= a.Limit {
			if _, err := lines.Peek(1); err == nil {
				return agent.ToolResult{Content: fmt.Sprintf("%s\n[Read lines %d–%d. Continue with offset=%d.]", content.String(), start, line, line+1)}, nil
			}
			return agent.ToolResult{Content: content.String()}, nil
		}
		line++
	}
}

// nextLine reads one line, without its end, and how many bytes it takes in the
// file. One of more than keep bytes comes back as bufio.ErrTooLong, read past; with
// keep 0 the line is only passed over.
func nextLine(r *bufio.Reader, keep int64) (string, int64, error) {
	var text []byte
	size := int64(0)
	for {
		part, err := r.ReadSlice('\n')
		size += int64(len(part))
		if size <= keep+2 {
			text = append(text, part...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil && (err != io.EOF || size == 0) {
			return "", size, err
		}
		if keep == 0 {
			return "", size, nil
		}
		text = bytes.TrimSuffix(bytes.TrimSuffix(text, []byte("\n")), []byte("\r"))
		if size > keep+2 || int64(len(text)) > keep {
			return "", size, bufio.ErrTooLong
		}
		return string(text), size, nil
	}
}

// kbText is a limit in KB as a person reads it.
func kbText(kb int) string {
	if kb >= 1024 && kb%1024 == 0 {
		return fmt.Sprintf("%d MiB", kb/1024)
	}
	return fmt.Sprintf("%d KB", kb)
}

// maxFileBytes is the file_kb setting in bytes.
func maxFileBytes() int64 { return int64(Limits.FileKB) << 10 }

// junkFile filters OS cruft that shouldn't appear in listings or search.
func junkFile(name string) bool {
	switch name {
	case ".DS_Store", ".CFUserTextEncoding", ".localized", "Thumbs.db", "desktop.ini", ".Spotlight-V100", ".fseventsd", ".TemporaryItems", ".apdisk":
		return true
	}
	return false
}

func (p *Project) runCommand(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Command        string `json:"command"`
		Commands       []string
		Network        bool `json:"network"`
		TimeoutSeconds int  `json:"timeout_seconds"`
		Folders        []string
		OutsideSandbox bool `json:"outside_sandbox"`
		Reason         string
		Background     bool
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if a.Background {
		ctx = Background(ctx)
	}
	if a.OutsideSandbox && heldHere(p.SandboxImage) != SandboxNone {
		if strings.TrimSpace(a.Reason) == "" {
			return agent.ToolResult{Content: "Not run: say in reason what the sandbox refused or would refuse, in plain words. The owner reads it on the card.", IsError: true}, nil
		}
		// The owner's rules read the card from "Command:" on; a reason never says it.
		ctx = context.WithValue(ctx, outsideKey{}, commandLabel.ReplaceAllString(strings.Join(strings.Fields(a.Reason), " "), "$1"))
	}
	if a.Network {
		ctx = context.WithValue(ctx, networkKey{}, true)
	}
	folders, err := p.commandFolders(a.Folders)
	if err != nil {
		return agent.ToolResult{Content: "Not run: " + err.Error(), IsError: true}, nil
	}
	if len(folders) > 0 {
		ctx = context.WithValue(ctx, foldersKey{}, folders)
	}
	timeout := time.Duration(a.TimeoutSeconds) * time.Second
	if len(a.Commands) == 0 {
		return p.RunCommand(ctx, p.PlainCommand(a.Command), timeout)
	}
	if strings.TrimSpace(a.Command) != "" {
		a.Commands = slices.Insert(a.Commands, 0, a.Command)
	}
	if len(a.Commands) == 1 {
		return p.RunCommand(ctx, p.PlainCommand(a.Commands[0]), timeout)
	}
	return p.runCommands(ctx, a.Commands, timeout)
}

// runCommands runs several commands in one step, one after another: each with
// its own approval, protection and undo. A failure stops none of them; the
// owner's no, or Esc, stops the rest.
func (p *Project) runCommands(ctx context.Context, commands []string, timeout time.Duration) (agent.ToolResult, error) {
	var out strings.Builder
	var broke, running []string
	group := &provider.Execution{Command: fmt.Sprintf("%d commands: %s", len(commands), strings.Join(commands, "; ")), Status: "passed"}
	code, done := 0, 0
	among, _ := ctx.Value(checkAmongKey{}).(checkAmong)
	for i, command := range commands {
		plain, before, one := p.PlainCommand(command), out.Len(), ctx
		check := among.mark != nil && strings.TrimSpace(plain) == among.command
		if check {
			one = among.mark(ctx)
		}
		result, err := p.RunCommand(one, plain, timeout)
		if err != nil {
			result.Content += "\n" + err.Error()
		}
		// The next command's guards know a key this one showed.
		result.Content = p.secrets.hide(result.Content)
		fmt.Fprintf(&out, "\n\n[%d] $ %s\n%s", i+1, command, strings.TrimSpace(result.Content))
		run := result.Execution
		if check && run != nil {
			if run.Status != "passed" {
				run.Said = result.Content
			}
			group.Check = run
		}
		if ctx.Err() != nil {
			group.Status = "interrupted"
			return agent.ToolResult{Content: strings.TrimSpace(out.String()), Execution: group}, ctx.Err()
		}
		if run != nil && run.Status == "not run" && (strings.HasPrefix(result.Content, OwnerDenied) || strings.HasPrefix(result.Content, NobodyAllowed)) {
			group.Status = "not run"
			if done > 0 {
				group.Status = "failed"
			}
			// The refusal comes first, as for one command: it ends the turn.
			said := fmt.Sprintf("%s\n\nThat was [%d] $ %s%s", result.Content, i+1, command, out.String()[:before])
			if i+1 < len(commands) {
				said += fmt.Sprintf("\n\nNot run after that: %d to %d.", i+2, len(commands))
			}
			return agent.ToolResult{Content: said, Execution: group, IsError: true}, nil
		}
		done++
		if run != nil && run.Status == "running" {
			running = append(running, strconv.Itoa(i+1))
		} else if err != nil || result.IsError || run == nil {
			broke = append(broke, strconv.Itoa(i+1))
			group.Status = "failed"
			if run != nil && run.ExitCode != nil && code == 0 {
				code = *run.ExitCode
			}
		}
	}
	head := fmt.Sprintf("All %d passed.", len(commands))
	if len(broke) > 0 {
		head = fmt.Sprintf("%d of %d broke: %s.", len(broke), len(commands), strings.Join(broke, ", "))
		code = max(code, 1)
	} else if len(running) > 0 {
		head, group.Status = fmt.Sprintf("%d of %d passed.", len(commands)-len(running), len(commands)), "running"
	}
	if len(running) > 0 {
		head += " Still running, no result yet: " + strings.Join(running, ", ") + "."
	}
	if group.Status != "running" {
		group.ExitCode = &code
	}
	return agent.ToolResult{Content: head + out.String(), Execution: group, IsError: len(broke) > 0}, nil
}

var leadingCD = regexp.MustCompile(`^\s*cd\s+("[^"]+"|'[^']+'|(?:\\.|[^\s\\;&|])+)\s*&&\s*(\S[\s\S]*)$`)

// PlainCommand drops a leading cd into the project folder, where commands
// already run, so the same command is approved, remembered and proven as one.
func (p *Project) PlainCommand(command string) string {
	parts := leadingCD.FindStringSubmatch(command)
	if parts == nil {
		return command
	}
	dir := parts[1]
	if dir[0] == '"' || dir[0] == '\'' {
		dir = dir[1 : len(dir)-1]
	} else if runtime.GOOS != "windows" {
		dir = strings.ReplaceAll(dir, `\ `, " ")
	}
	if dir != "." && (!filepath.IsAbs(dir) || p.ProjectPath(dir) != ".") {
		return command
	}
	return parts[2]
}

// SlowCommand is from how many seconds on a command's time is said.
const SlowCommand = 60

type networkKey struct{}

// NetworkClosed keeps the network shut even for a check that would have it.
func NetworkClosed(ctx context.Context) context.Context {
	return context.WithValue(ctx, networkKey{}, false)
}

// foldersKey carries the folders outside the project a command may change.
type foldersKey struct{}

var commandLabel = regexp.MustCompile(`(?i)(command)\s*:`)

// outsideKey carries why a command asks to run outside the sandbox.
type outsideKey struct{}

// OutsideSandboxAction asks to run one command with the owner's whole account.
// It is asked below trusted until the owner's own rule covers it.
const OutsideSandboxAction = "Run outside the sandbox"

// opened reports that programs run outside the sandbox, as the owner's do.
func (p *Project) opened() bool {
	return p.Trusted != nil && p.Trusted() && (p.KeepSandbox == nil || !p.KeepSandbox())
}

// OutsideSandboxLine is on the card of every step that runs with the owner's
// whole account: below trusted, its first yes is the owner's own.
const OutsideSandboxLine = "Outside the sandbox: it can read, change and send anything your account can"

type proofCommandKey struct{}

// ProofCommand applies stricter exit handling to the exact check in a blueprint.
func ProofCommand(ctx context.Context) context.Context {
	return context.WithValue(ctx, proofCommandKey{}, true)
}

type ownerCommandKey struct{}

// OwnerCommand marks a command the owner typed (with !). It is the owner's
// own action, so it is not put to the owner for approval.
func OwnerCommand(ctx context.Context) context.Context {
	return context.WithValue(ctx, ownerCommandKey{}, true)
}

type planCheckKey struct{}

// PlanCheck marks a task's exact check that Mr. Code runs itself. The owner
// approved it with the plan; their deny rules are applied before it runs.
func PlanCheck(ctx context.Context) context.Context {
	return context.WithValue(ctx, planCheckKey{}, true)
}

type checkAmongKey struct{}

type checkAmong struct {
	command string
	mark    func(context.Context) context.Context
}

// CheckAmong marks a task's exact check where it is one of several commands;
// the others run as ever.
func CheckAmong(ctx context.Context, command string, mark func(context.Context) context.Context) context.Context {
	return context.WithValue(ctx, checkAmongKey{}, checkAmong{command, mark})
}

// HasCheckAmong reports a step whose commands hold a task's exact check.
func HasCheckAmong(ctx context.Context) bool {
	return ctx.Value(checkAmongKey{}) != nil
}

// IsOwnerCommand reports a command the owner typed.
func IsOwnerCommand(ctx context.Context) bool {
	owner, _ := ctx.Value(ownerCommandKey{}).(bool)
	return owner
}

// IsProofCommand reports a context carrying the exact check mark.
func IsProofCommand(ctx context.Context) bool {
	strict, _ := ctx.Value(proofCommandKey{}).(bool)
	return strict
}

// IsPlanCheck reports a context carrying a task's exact check mark.
func IsPlanCheck(ctx context.Context) bool {
	check, _ := ctx.Value(planCheckKey{}).(bool)
	return check
}

func ignoredSaid(files []string) string {
	return fmt.Sprintf("[Mr. Code] This command changed %d file(s) that git ignores: %s. No diff shows them. If the work did not ask for it, put them back; /undo can.", len(files), strings.Join(files[:min(len(files), 5)], ", "))
}

// noContainer says why the owner's container image was not used.
func noContainer(root, image string) string {
	_, err := exec.LookPath("docker")
	switch {
	case os.Getenv("MRCODE_SANDBOX") == "off":
		return "MRCODE_SANDBOX=off turns the container of --sandbox-image off; use one or the other"
	case err != nil:
		return "--sandbox-image needs Docker, and no docker program was found"
	case runtime.GOOS != "windows" && os.Getuid() == 0:
		return "--sandbox-image does not run as root; start Mr. Code from an ordinary account"
	case strings.Contains(strings.TrimPrefix(root, filepath.VolumeName(root)), ":"):
		return "Docker cannot open a project whose path holds a colon"
	}
	return "the image " + image + " could not be used"
}

func hooksAside(hooks []string) string {
	return "Git's hooks and the project's rules files are the owner's: a command adds none. Set aside with the ending " + blockedHook + ": " + strings.Join(hooks, ", ") + ". Tell the owner, who can rename one to use it."
}

func (p *Project) RunCommand(ctx context.Context, command string, timeout time.Duration) (agent.ToolResult, error) {
	if strings.TrimSpace(command) == "" {
		return agent.ToolResult{}, errors.New("command is required")
	}
	if p.Launch {
		return agent.ToolResult{Content: ErrNoProject.Error(), IsError: true}, nil
	}
	// The owner's own command runs as in their terminal: their files and
	// their logins are theirs.
	if ref, blocked := commandSecretRef(p.Root, command); blocked && !IsOwnerCommand(ctx) {
		return agent.ToolResult{Content: "blocked: command references protected file (" + ref + "). " + staysClosed, IsError: true}, nil
	}
	if ref, private := p.historyRef(command); private && !IsOwnerCommand(ctx) {
		return agent.ToolResult{Content: "blocked: the owner keeps " + ref + " private, in the history too. " + staysClosed, IsError: true}, nil
	}
	if !IsOwnerCommand(ctx) {
		if refused := p.commitRefusal(command); refused != "" {
			return agent.ToolResult{Content: refused, IsError: true, Execution: &provider.Execution{Command: command, Status: "not run"}}, nil
		}
		p.secrets.learnEnv(p.Root)
	}
	planCheck, _ := ctx.Value(planCheckKey{}).(bool)
	background, _ := ctx.Value(backgroundKey{}).(bool)
	if strict, _ := ctx.Value(proofCommandKey{}).(bool); background && (strict || planCheck) {
		return agent.ToolResult{Content: "Not run: a check runs to its end in the turn, never in the background.", IsError: true}, nil
	}
	// A plan's check was approved with the plan, network included, since a
	// check may need to fetch what it tests.
	network, said := ctx.Value(networkKey{}).(bool)
	folders, _ := ctx.Value(foldersKey{}).([]string)
	trial, _ := ctx.Value(trialKey{}).(string)
	reason, outside := ctx.Value(outsideKey{}).(string)
	// Trusted: the owner opened everything, so commands run as their own do.
	// A container the owner named stays theirs.
	if !outside && p.SandboxImage == "" && p.opened() && trial == "" && heldHere("") != SandboxNone {
		outside, reason = true, "the owner set this project to trusted"
	}
	// The sandbox keeps private files shut by itself; outside it, and on a
	// system without one, their names do.
	if ref, private := p.commandPrivateRef(command); private && (outside || heldHere(p.SandboxImage) == SandboxNone) && !IsOwnerCommand(ctx) {
		return agent.ToolResult{Content: "blocked: the owner keeps " + ref + " private (" + IgnoreFile + "). " + staysClosed, IsError: true}, nil
	}
	// free runs as the owner's own programs do: typed by them, or taken
	// outside the sandbox with their yes.
	free := IsOwnerCommand(ctx) || outside
	if outside {
		network = true
	} else if p.SandboxImage != "" {
		// A container the owner named has no network, a plan's check included.
		if network {
			return agent.ToolResult{Content: "Not run: commands run in the Docker image " + p.SandboxImage + " (--sandbox-image), which has no network. Find a way without the network, or say that the owner would have to start Mr. Code without --sandbox-image.", IsError: true, Execution: &provider.Execution{Command: command, Status: "not run"}}, nil
		}
	} else {
		network = network || planCheck && !said
	}
	if !IsOwnerCommand(ctx) && !planCheck {
		if p.ApproveCommand == nil {
			return agent.ToolResult{}, errors.New("commands disabled: no owner approval handler configured")
		}
		action, reach := "run command", "Network: closed"
		if outside {
			action = OutsideSandboxAction
			reach = "Why: " + reason + "\n" + OutsideSandboxLine
		} else if sandboxHere(p.SandboxImage) == SandboxNone {
			reach = openReach(p.SandboxImage)
			if heldHere("") == SandboxNone && len(ignoreRules(p.Root)) > 0 {
				reach += "\nNo sandbox: this command could read the files " + IgnoreFile + " keeps private"
			}
		} else if network {
			reach = "Network: open for this command"
		}
		open := outside || network || sandboxHere(p.SandboxImage) == SandboxNone
		if uses := p.secrets.usedBy(p.Root, command, open); len(uses) > 0 {
			reach += "\n" + UsesKeyLine + strings.Join(uses, ", ")
		}
		if len(folders) > 0 {
			reach = OutsideLine + strings.Join(folders, ", ") + "\n" + reach
		}
		if trial != "" {
			reach += fmt.Sprintf("\nIn a copy of the project that is thrown away, for at most %s. Installed packages and private files are the project's own", timeout)
		}
		if background {
			reach += "\n" + BackgroundLine + "the conversation goes on, and Mr. Code is told when it ends; /undo covers its files once it ends"
		}
		detail := fmt.Sprintf("Working directory: %s\n%s\nCommand: %s", p.Root, reach, command)
		if p.SandboxImage != "" && !outside {
			detail = "Container image: " + p.SandboxImage + "\n" + detail
		}
		ok, err := p.ApproveCommand(ctx, action, detail)
		if err != nil {
			return agent.ToolResult{}, err
		}
		if !ok {
			return agent.ToolResult{Content: p.Denied("command"), IsError: true, Execution: &provider.Execution{Command: command, Status: "not run"}}, nil
		}
	}
	if p.BeforeHook != nil {
		allowed, output := p.BeforeHook(ctx, command)
		if !allowed {
			return agent.ToolResult{Content: "blocked by before hook: " + output, IsError: true, Execution: &provider.Execution{Command: command, Status: "hook blocked"}}, nil
		}
	}
	if begun, ok := ctx.Value(begunKey{}).(func()); ok {
		begun()
	}
	// The container already shows the copy in the project's place.
	if trial != "" && p.SandboxImage == "" {
		if runtime.GOOS == "windows" {
			command = "Set-Location -LiteralPath " + shellQuote(trial) + " -ErrorAction Stop\n" + command
		} else {
			command = "cd " + shellQuote(trial) + " || exit 1\n" + command
		}
	}
	strict, _ := ctx.Value(proofCommandKey{}).(bool)
	if timeout > 0 {
		ctx = context.WithValue(ctx, waitsKey{}, true)
	}
	if timeout <= 0 && !strict {
		// A plan's check always runs to its end; others use the project's
		// limit when one is set.
		timeout = p.CommandTimeout
	}
	// The command's life is its own, so the owner can move it to the
	// background; follow stops it with the turn until then.
	runCtx, endRun := context.WithCancelCause(context.WithoutCancel(ctx))
	stopRun := func() { endRun(nil) }
	kept := false
	defer func() {
		if !kept {
			stopRun()
		}
	}()
	// Where sh lacks pipefail, Bash runs it, as it runs a check.
	const withBash = `if ! (set -o pipefail) 2>/dev/null && command -v bash >/dev/null 2>&1; then exec bash -c "$1"; fi
exec /bin/sh -c "$1"`
	cmd := exec.CommandContext(runCtx, "/bin/sh", "-c", withBash, "mrcode", command)
	// A container runs Linux, so its commands are for /bin/sh on every system.
	posix := runtime.GOOS != "windows" || p.SandboxImage != "" && !free
	// A try in a copy runs in the same shell as the check it is a try for.
	strict = strict || trial != "" && posix
	if strict && posix {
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
	if !posix {
		shell := WindowsShell()
		script := command + "\nif (-not $?) { if ($LASTEXITCODE) { exit $LASTEXITCODE }; if ($Error.Count -and $Error[0].FullyQualifiedErrorId -eq 'CommandNotFoundException') { exit 127 }; exit 1 }"
		// A program that is not there ends as it does in sh: 127, not a failure.
		const notThere = "trap [System.Management.Automation.CommandNotFoundException] { [Console]::Error.WriteLine($_.Exception.Message); exit 127 }\n"
		if strict && shell == "pwsh" {
			// PowerShell 7 stops on a failing native command anywhere in the
			// check, so chains (a && b) and pipelines are judged whole.
			script = notThere + "$ErrorActionPreference = 'Stop'; $PSNativeCommandUseErrorActionPreference = $true\n" + command + "\nif (-not $?) { exit 1 }; if ($LASTEXITCODE) { exit $LASTEXITCODE }"
		} else if strict {
			// Windows PowerShell 5 cannot reliably propagate native failures
			// from intermediate pipeline stages. Require a single command.
			encodedCheck := strings.ReplaceAll(command, "'", "''")
			script = notThere + "$ErrorActionPreference = 'Stop'; $check = '" + encodedCheck + "'; $tokens = $null; $parseErrors = $null; " +
				"$ast = [System.Management.Automation.Language.Parser]::ParseInput($check,[ref]$tokens,[ref]$parseErrors); " +
				"if ($parseErrors.Count -or $ast.EndBlock.Statements.Count -ne 1 -or $ast.EndBlock.Statements[0] -isnot [System.Management.Automation.Language.PipelineAst] -or $ast.EndBlock.Statements[0].PipelineElements.Count -ne 1) { Write-Error 'Use one command or a test script that exits on failure'; exit 1 }; " +
				"& ([scriptblock]::Create($check)); if (-not $?) { exit 1 }; if ($LASTEXITCODE) { exit $LASTEXITCODE }"
		}
		cmd = exec.CommandContext(runCtx, shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-OutputFormat", "Text", "-EncodedCommand", encodedScript(script))
	}
	cmd.Dir = p.Root
	if trial != "" {
		cmd.Dir = trial
	}
	cmd.Env = p.privateAttributes(CommandEnv(os.Environ()))
	if IsOwnerCommand(ctx) {
		cmd.Env = os.Environ()
	}
	if strict {
		cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
			name, _, _ := strings.Cut(entry, "=")
			return name == "BASH_ENV" || name == "ENV"
		})
	}
	// Keys the owner typed for this session reach only what runs here.
	held := p.secrets.env(command)
	cmd.Env = append(cmd.Env, held...)
	kind := heldHere(p.SandboxImage)
	network = network || kind == SandboxOpenNet
	if !free && kind != SandboxNone {
		cmd.Env = sandboxEnv(cmd.Env, network)
	}
	// One call decides what protection this command gets, and reports which one
	// ran, so the owner is told the truth rather than a promise.
	// The owner's own command, and one they let outside, runs like in their
	// terminal.
	mode, container := SandboxNone, ""
	if !free {
		root, open := p.sandboxFolders(ctx, folders)
		hidden := ""
		if _, copy := ctx.Value(copyKey{}).(string); copy || trial != "" {
			hidden = p.Root
		}
		mode, container = sandboxHidden(cmd, root, hidden, p.SandboxImage, network, open...)
	}
	if p.SandboxImage != "" && mode != SandboxContainer && !free {
		return agent.ToolResult{}, errors.New("not run: " + noContainer(p.Root, p.SandboxImage))
	}
	if mode == SandboxNone && kind != SandboxNone && !free {
		// The card said it is held, so it never runs unheld.
		return agent.ToolResult{Content: "Not run: the sandbox could not be set on this project's folder." + askOutside, IsError: true, NotRun: true}, nil
	}
	closed := keptOut(ctx)
	if IsOwnerCommand(ctx) || (mode == SandboxNone || mode == SandboxOpenNet) && sandboxHere("") == SandboxNone || mode == SandboxWindows || mode == SandboxContainer && trial != "" {
		closed = nil
	}
	note := sandboxNote(mode, network)
	if keepOut(cmd, mode, p.Root, closed) && mode == SandboxNone {
		note += ", but for the files a Coder is working on"
	}
	if container != "" {
		// docker run takes a variable by name from its own environment.
		for _, entry := range held {
			name, _, _ := strings.Cut(entry, "=")
			cmd.Args = slices.Insert(cmd.Args, 2, "--env", name)
		}
	}
	removeContainer := func() {
		if container != "" && runCtx.Err() != nil {
			cleanupCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			_ = exec.CommandContext(cleanupCtx, "docker", "rm", "-f", container).Run()
		}
	}
	defer func() {
		if !kept {
			removeContainer()
		}
	}()
	guards := []hookGuard{guardHooks(p.Root, mode)}
	for _, folder := range folders {
		guards = append(guards, guardHooks(folder, mode))
	}
	var output limitedBuffer
	output.max = agent.ResultRoom(ctx, Limits.CommandKB)
	tail := &tailBuffer{max: output.max}
	if p.OnCommandOutput != nil {
		output.onWrite = func() { p.OnCommandOutput(p.secrets.hideOutput(tail.newest(liveOutput))) }
	}
	startedAt, lastCommit := time.Now(), p.lastCommit()
	stopWhole(cmd)
	cmd.WaitDelay = 250 * time.Millisecond
	both := io.MultiWriter(tail, &output)
	cmd.Stdout = both
	cmd.Stderr = both
	// A command started in the background keeps an input line, so a
	// question it asks can be answered; one in the turn reads nothing.
	var input io.WriteCloser
	if background {
		input, _ = cmd.StdinPipe()
	}
	shellID := 0
	label := "command: " + oneLineLabel(command)
	// The files as they were when the command began: a command that ends in
	// the background is recorded for undo when it ends.
	var start *stepStart
	if !IsOwnerCommand(ctx) && p.checkpointsOn() {
		var err error
		if start, err = p.beginStep(ctx); err != nil {
			return agent.ToolResult{}, err
		}
	}
	run := func() (err error) {
		if timeout > 0 {
			// Its limit counts the command alone, not the looks before and after.
			limit := time.AfterFunc(timeout, func() { endRun(context.DeadlineExceeded) })
			defer func() {
				if !errors.Is(err, errDetached) {
					limit.Stop()
				}
			}()
		}
		shellID, err = p.follow(ctx, cmd, stopRun, command, &output, tail, input, func(error) {
			var aside []string
			for _, guard := range guards {
				aside = append(aside, guard.check()...)
			}
			if len(aside) > 0 {
				fmt.Fprint(tail, "\n"+hooksAside(aside))
			}
			removeContainer()
			stopRun()
			if start != nil {
				_ = p.keepLateStep(context.WithoutCancel(ctx), label, start)
				if ignored := p.ignoredChanged(context.WithoutCancel(ctx), start.before); len(ignored) > 0 {
					fmt.Fprint(tail, "\n"+ignoredSaid(ignored))
				}
				// Files may have changed since by other hands, so none is put back.
				if stray := p.strayKeys(startedAt.Add(-time.Second), lastCommit); len(stray) > 0 {
					fmt.Fprintf(tail, "\n[Mr. Code] A key is where it does not belong: %s. Take it out now, and change what put it there. %s", strings.Join(stray, ", "), keepKeyAdvice)
				}
			}
		})
		return err
	}
	var lost error
	began := time.Now()
	runErr := run()
	output.quiet()
	if seen, _ := ctx.Value(watchKey{}).(*Watch); seen != nil {
		seen.Took = time.Since(began)
		output.mu.Lock()
		text, cut := output.b.String(), output.truncated
		output.mu.Unlock()
		seen.Output, seen.Cut = p.secrets.hideOutput(text), cut
	}
	var tookBack, moved, ignored []string
	if start != nil && !errors.Is(runErr, errDetached) {
		lost = p.keepLateStep(context.WithoutCancel(ctx), label, start)
		if lost == nil {
			tookBack, moved = p.takeBackKeys(context.WithoutCancel(ctx), start, startedAt.Add(-time.Second), lastCommit)
		}
		ignored = p.ignoredChanged(context.WithoutCancel(ctx), start.before)
	}
	if errors.Is(runErr, errDetached) {
		kept = true
		result := agent.ToolResult{Execution: &provider.Execution{Command: command, Status: "running"}}
		result.Content = fmt.Sprintf("%s\nShell %d goes on in the background: %s\nshell_output reads it, stop_shell stops it (a Coder tells Main). You are told when it ends; /undo can then take back the files it changed.", note, shellID, command)
		if errors.Is(runErr, errMovedLong) {
			result.Content += "\nIt ran past a minute and is still running: do not start it again. shell_output with its id and wait_seconds waits for its result."
		}
		if so := strings.TrimSpace(p.secrets.hideOutput(tail.String())); so != "" {
			result.Content += "\nIts output so far:\n" + so
		}
		if lost != nil {
			result.Content += "\n" + undoLost(lost)
		}
		return result, nil
	}
	var blockedHooks []string
	for _, guard := range guards {
		blockedHooks = append(blockedHooks, guard.check()...)
	}
	evidence := &provider.Execution{Command: command, Status: "passed", Seconds: int(time.Since(startedAt).Seconds())}
	result := agent.ToolResult{Content: p.secrets.hideOutput(keptOutput(&output, tail)), Execution: evidence}
	if len(tookBack) > 0 {
		result.Content += "\n\n[Mr. Code] This command wrote a key into a file, so each such file is back as it was before the command: " + strings.Join(tookBack, ", ") + ". Whatever else changed there meanwhile is gone too; /undo brings it back. " + keepKeyAdvice
	}
	if len(ignored) > 0 {
		result.Content += "\n\n" + ignoredSaid(ignored)
	}
	if !IsOwnerCommand(ctx) {
		stray := slices.DeleteFunc(p.strayKeys(startedAt.Add(-time.Second), lastCommit), func(one string) bool { return slices.Contains(moved, one) })
		if len(stray) > 0 {
			result.Content += "\n\n[Mr. Code] This command left a key where it does not belong: " + strings.Join(stray, ", ") + ". Take it out now, and change what put it there. " + keepKeyAdvice
		}
		if len(stray)+len(tookBack) > 0 && p.lastCommit() != lastCommit {
			result.Content += "\n[Mr. Code] The command also made a commit, and the key can be in it. Take it out of that commit before anything is pushed."
		}
	}
	// A quiet success is said, or the model takes the empty result for an error.
	if runErr == nil && strings.TrimSpace(result.Content) == "" {
		result.Content = "(no output; the command succeeded)"
	}
	if evidence.Seconds >= SlowCommand && !IsOwnerCommand(ctx) {
		result.Content += fmt.Sprintf("\nIt ran for %s.", time.Duration(evidence.Seconds)*time.Second)
	}
	if mode != SandboxNone && runErr != nil && gitSettingsKept.MatchString(result.Content) {
		result.Content += "\nThe sandbox keeps git's settings: a remote, a branch's upstream or a setting changes with the git tool, in the talk, with the owner's yes."
	}
	if len(blockedHooks) > 0 {
		result.Content += "\n" + hooksAside(blockedHooks)
	}
	blocked := ""
	if runErr != nil && runCtx.Err() == nil {
		blocked = keptOutWords(result.Content, closed)
	}
	if blocked != "" {
		result.Content = blocked + "\n" + result.Content
	} else if (runErr != nil || hidBrowser.MatchString(result.Content) || !network && hidNetwork.MatchString(result.Content)) && (mode == SandboxSeatbelt || mode == SandboxBubblewrap || mode == SandboxWindows || mode == SandboxOpenNet) && runCtx.Err() == nil {
		if blocked = sandboxBlocked(result.Content, network); blocked != "" {
			result.Content = blocked + "\n" + result.Content
		}
	}
	result.Content = note + "\n" + result.Content
	if IsOwnerCommand(ctx) {
		result.Content = strings.TrimPrefix(result.Content, note+"\n")
	}
	if blocked == "" && runErr != nil && !network && (mode == SandboxSeatbelt || mode == SandboxBubblewrap || mode == SandboxWindows) && runCtx.Err() == nil {
		result.Content += "\nThe network was closed for this command, local ports included. If that is why it failed, run it again with network true; never change the code or its tests to get around it."
	}
	if len(folders) > 0 {
		result.Content += "\nThis command could also change " + strings.Join(folders, ", ") + ", outside the open project. /undo does not cover what it did there."
	}
	if lost != nil {
		result.Content += "\n" + undoLost(lost)
	}
	if runErr != nil && runCtx.Err() != nil {
		evidence.Status = "interrupted"
		if why := context.Cause(runCtx); errors.Is(why, context.DeadlineExceeded) {
			return result, fmt.Errorf("command stopped: it ran longer than its limit of %s: %w", timeout, why)
		}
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
			result.Content += "\n" + runErr.Error()
		}
		return result, fmt.Errorf("command failed: %w", runErr)
	}
	if lost != nil {
		evidence.Status = "unverified"
		result.IsError = true
		return result, nil
	}
	evidence.Workspace = p.Workspace(runCtx)
	if p.AfterHook != nil {
		p.AfterHook(ctx, command, p.secrets.hide(output.String()))
	}
	return result, nil
}

var addressPassword = regexp.MustCompile(`://[^/\s:@]*:[^/\s@]+@`)

// CommandEnv removes credential-bearing environment variables from model-controlled child processes. Matching is on the name.
func CommandEnv(env []string) []string {
	secret := func(name string) bool {
		u := strings.ToUpper(name)
		// These carry no secret; git, ssh, the display and model tools need them.
		if strings.HasPrefix(u, "GIT_AUTHOR_") || slices.Contains([]string{"SSH_AUTH_SOCK", "XAUTHORITY", "AUTHOR", "MAX_TOKENS", "TOKENIZERS_PARALLELISM"}, u) {
			return false
		}
		for _, s := range []string{"API_KEY", "APIKEY", "TOKEN", "SECRET", "PASSWORD", "CREDENTIAL", "PRIVATE_KEY", "ACCESS_KEY", "AUTH"} {
			if strings.Contains(u, s) {
				return true
			}
		}
		return strings.HasSuffix(u, "_KEY") || strings.HasSuffix(u, "_PWD") || strings.Contains(u, "PASSWD") || strings.Contains(u, "PASSPHRASE")
	}
	out := make([]string, 0, len(env))
	for _, e := range env {
		name, value, _ := strings.Cut(e, "=")
		// An address with a password in it (DATABASE_URL) is a key too.
		if !secret(name) && !addressPassword.MatchString(value) {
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
	// onWrite shows the output so far. It runs beside the command, which never
	// waits for it, one at a time: slow to show means shown less often.
	onWrite  func()
	showing  bool
	shown    sync.WaitGroup
	nextShow time.Time
	// printed is when the command last wrote anything, kept or not.
	printed time.Time
}

func (w *limitedBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	if n > 0 {
		w.printed = time.Now()
	}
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
	if show := w.onWrite; show != nil && !w.showing && time.Now().After(w.nextShow) {
		w.showing = true
		w.shown.Go(func() {
			began := time.Now()
			show()
			w.mu.Lock()
			w.showing, w.nextShow = false, time.Now().Add(max(80*time.Millisecond, 4*time.Since(began)))
			w.mu.Unlock()
		})
	}
	return n, nil
}

// quiet ends the showing, so nothing shown comes after the result.
func (w *limitedBuffer) quiet() {
	w.mu.Lock()
	w.onWrite = nil
	w.mu.Unlock()
	w.shown.Wait()
}

// keptOutput is a command's output for the model: whole when it fits, or its
// start and its end, where a build or a test run says how it ended.
func keptOutput(output *limitedBuffer, tail *tailBuffer) string {
	output.mu.Lock()
	cut, head := output.truncated, output.b.String()
	output.mu.Unlock()
	if !cut {
		return head
	}
	tail.mu.Lock()
	end := tail.b
	if keep := output.max * 3 / 4; len(end) > keep {
		end = end[len(end)-keep:]
	}
	last := strings.ToValidUTF8(string(end), "")
	tail.mu.Unlock()
	if start := output.max / 4; len(head) > start {
		head = strings.ToValidUTF8(head[:start], "")
	}
	return head + "\n[… the middle of the output is left out …]\n" + last
}

func (w *limitedBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.truncated {
		return w.b.String() + "\n[output truncated]"
	}
	return w.b.String()
}

// WindowsShell is the PowerShell that runs commands on Windows: PowerShell 7
// (pwsh) when it is installed, since it understands && and || as models write
// them, otherwise the Windows PowerShell every Windows has.
func WindowsShell() string {
	if _, err := exec.LookPath("pwsh"); err == nil {
		return "pwsh"
	}
	return "powershell.exe"
}

// encodedScript is a script as PowerShell's -EncodedCommand takes it.
func encodedScript(script string) string {
	units := utf16.Encode([]rune(script))
	encoded := make([]byte, 2*len(units))
	for i, unit := range units {
		binary.LittleEndian.PutUint16(encoded[2*i:], unit)
	}
	return base64.StdEncoding.EncodeToString(encoded)
}
