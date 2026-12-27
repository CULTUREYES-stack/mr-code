package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/charmbracelet/x/ansi"
)

// projectFiles is the one list of the project's own files that every tool
// reads: listing, search, the project map and the fingerprint. In a Git work
// tree it is Git's own view (tracked files plus new files Git does not ignore),
// so the owner's .gitignore decides. Without Git it is a walk that skips the
// folders every toolchain generates. Protected files are listed by name; each
// caller decides whether it may open them. Paths are relative to the project root,
// use forward slashes and are sorted. under limits the list to one folder.
func (p *Project) projectFiles(ctx context.Context, under string) ([]string, error) {
	under = filepath.ToSlash(filepath.Clean(under))
	if under == "." || under == "/" {
		under = ""
	}
	// Outside a project, nothing reads the whole folder: it is the owner's
	// home, not a project.
	if p.Launch && under == "" {
		return nil, ErrNoProject
	}
	files, ok := p.gitFiles(ctx, under)
	if !ok {
		var err error
		if files, err = p.walkFiles(ctx, under); err != nil {
			return nil, err
		}
	}
	return p.withoutChats(p.withoutIgnored(p.withoutOwnState(files))), nil
}

// Files are the project's files, as every tool sees them.
func (p *Project) Files(ctx context.Context) ([]string, error) { return p.projectFiles(ctx, "") }

// withoutIgnored drops what the owner hid in .mrcodeignore.
func (p *Project) withoutIgnored(files []string) []string {
	rules := ignoreRules(p.Root)
	if len(rules) == 0 {
		return files
	}
	kept := files[:0]
	for _, name := range files {
		if !ignoredBy(rules, name) {
			kept = append(kept, name)
		}
	}
	return kept
}

// ErrNoProject is returned when a whole-folder read is asked for before a
// project is open.
var ErrNoProject = errors.New("no project is open: this is the home folder, the place Mr. Code starts. Call open_project with the project's folder first, or name a folder inside it")

// walkFiles lists the files under a folder, skipping the folders every
// toolchain generates.
func (p *Project) walkFiles(ctx context.Context, under string) ([]string, error) {
	start := p.Root
	if under != "" {
		start = filepath.Join(p.Root, filepath.FromSlash(under))
	}
	var files []string
	err := filepath.WalkDir(start, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == start {
				return err
			}
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			if path != start && skippedDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if junkFile(d.Name()) {
			return nil
		}
		rel, err := filepath.Rel(p.Root, path)
		if err != nil {
			return nil
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

// withoutOwnState drops Mr. Code's own storage when it happens to sit inside
// the project, so saving state never looks like a change to the project.
func (p *Project) withoutOwnState(files []string) []string {
	if p.StateDir == "" {
		return files
	}
	state := p.StateDir
	if resolved, err := filepath.EvalSymlinks(state); err == nil {
		state = resolved
	} else if parent, err := filepath.EvalSymlinks(filepath.Dir(state)); err == nil {
		state = filepath.Join(parent, filepath.Base(state))
	}
	rel, err := filepath.Rel(p.Root, state)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return files
	}
	rel = filepath.ToSlash(rel)
	kept := files[:0]
	for _, name := range files {
		if !underDir(name, rel) {
			kept = append(kept, name)
		}
	}
	return kept
}

// gitFiles asks Git for the project's files: every tracked file, and the new
// files Git does not ignore, minus generated folders when the project has no
// rule of its own for them. A nested repository or submodule is listed by its
// files, not as one entry. ok is false when the folder is not a Git work tree,
// Git is missing, or Git sees no file here at all (a folder a parent
// repository ignores): the walk then lists it.
func (p *Project) gitFiles(ctx context.Context, under string) ([]string, bool) {
	run := func(which string) ([]string, bool) {
		args := []string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.quotepath=false",
			"ls-files", which, "-z"}
		if which == "--others" {
			args = append(args, "--exclude-standard")
		}
		if under != "" {
			args = append(args, "--", under)
		}
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = p.Root
		cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
		out, err := cmd.Output()
		if err != nil {
			return nil, false
		}
		return strings.Split(string(out), "\x00"), true
	}
	tracked, ok := run("--cached")
	if !ok {
		return nil, false
	}
	untracked, ok := run("--others")
	if !ok {
		return nil, false
	}
	// Git keeps a deleted file in its list until the deletion is committed.
	gone, ok := run("--deleted")
	if !ok {
		return nil, false
	}
	seen := map[string]bool{}
	for _, name := range gone {
		seen[name] = true
	}
	var files []string
	add := func(name string, fresh bool) {
		if name == "" || seen[name] || harnessPath(name) || junkFile(filepath.Base(name)) {
			return
		}
		if fresh && generatedPath(name) {
			return
		}
		seen[name] = true
		files = append(files, name)
	}
	for i, list := range [][]string{tracked, untracked} {
		fresh := i == 1
		for _, name := range list {
			if name == "" {
				continue
			}
			// A nested repository or a submodule: Git names the folder only.
			if dir := strings.TrimSuffix(name, "/"); strings.HasSuffix(name, "/") || isDir(filepath.Join(p.Root, dir)) {
				if inner, err := p.walkFiles(ctx, dir); err == nil {
					for _, f := range inner {
						add(f, true)
					}
				}
				continue
			}
			add(name, fresh)
		}
	}
	if len(files) == 0 {
		return nil, false
	}
	sort.Strings(files)
	return files, true
}

func isDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

// generatedPath reports a path inside a generated folder.
func generatedPath(name string) bool {
	parts := strings.Split(name, "/")
	for _, part := range parts[:len(parts)-1] {
		if skippedDir(part) {
			return true
		}
	}
	return false
}

// GeneratedPath reports a file inside a folder that toolchains generate.
func GeneratedPath(name string) bool { return generatedPath(filepath.ToSlash(name)) }

// skippedDir names the folders no project owns as source: version control,
// Mr. Code's own folder, dependencies, virtual environments, caches and build
// output. One list, used by every walk.
func skippedDir(name string) bool { return slices.Contains(skippedDirs, name) }

var skippedDirs = []string{".git", ".hg", ".svn", ".mrcode",
	"node_modules", "bower_components", "vendor", ".pnpm-store", ".yarn",
	".venv", "venv", "env", "__pycache__", ".tox", ".nox", ".mypy_cache", ".pytest_cache", ".ruff_cache", ".ipynb_checkpoints",
	"dist", "build", "target", "out", ".next", ".nuxt", ".svelte-kit", ".turbo", ".parcel-cache", ".expo", ".gradle", "Pods", "DerivedData",
	".cache", ".idea", ".vscode-test", "coverage", ".terraform", ".Trash"}

// harnessPath reports Mr. Code's own folder inside a project.
func harnessPath(name string) bool {
	return name == ".mrcode" || strings.HasPrefix(name, ".mrcode/")
}

// underDir reports whether a project-relative path sits in folder dir ("" is
// the whole project).
func underDir(path, dir string) bool {
	return dir == "" || path == dir || strings.HasPrefix(path, dir+"/")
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
	if result, there, err := p.readThere(ctx, dir, b, func(other *Project, raw json.RawMessage) (agent.ToolResult, error) { return other.list(ctx, raw) }); there {
		if !p.Launch {
			result.Content = strings.TrimSuffix(result.Content, noProjectYet)
		}
		return result, err
	}
	target, err := p.resolve(dir, false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return agent.ToolResult{Content: p.missingPath(dir)}, nil
		}
		return agent.ToolResult{}, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return agent.ToolResult{}, err
	}
	rel, _ := filepath.Rel(p.Root, target)
	rel = filepath.ToSlash(rel)
	if !info.IsDir() {
		return agent.ToolResult{Content: rel}, nil
	}
	if p.Launch {
		return agent.ToolResult{Content: launchListing(target, rel)}, nil
	}
	if rel == "." {
		rel = ""
	}
	files, err := p.projectFiles(ctx, rel)
	if err != nil {
		return agent.ToolResult{}, err
	}
	return agent.ToolResult{Content: listing(rel, files)}, nil
}

// listing shows every file when there are few, and otherwise one line per
// folder with its file count, so a big project is still readable and nothing
// is cut without saying so.
func listing(dir string, files []string) string {
	if len(files) == 0 {
		return "(no project files here; ignored and generated folders are not listed)"
	}
	if len(files) <= Limits.ListShown {
		return strings.Join(files, "\n")
	}
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
	}
	counts := map[string]int{}
	var loose []string
	for _, name := range files {
		rest := strings.TrimPrefix(name, prefix)
		if head, _, nested := strings.Cut(rest, "/"); nested {
			counts[prefix+head+"/"]++
		} else {
			loose = append(loose, name)
		}
	}
	folders := make([]string, 0, len(counts))
	for folder := range counts {
		folders = append(folders, folder)
	}
	sort.Strings(folders)
	var out []string
	for _, folder := range folders {
		out = append(out, fmt.Sprintf("%s  (%d files)", folder, counts[folder]))
	}
	if len(loose) > Limits.ListShown {
		out = append(out, loose[:Limits.ListShown]...)
		out = append(out, fmt.Sprintf("… and %d more files directly here", len(loose)-Limits.ListShown))
	} else {
		out = append(out, loose...)
	}
	out = append(out, fmt.Sprintf("[%d files in total, too many to list one by one. List a folder above to see its files.]", len(files)))
	return strings.Join(out, "\n")
}

// launchListing lists one level of a folder outside any project, marking the
// folders that are projects, so the right one can be opened.
func launchListing(target, rel string) string {
	entries, err := os.ReadDir(target)
	if err != nil {
		return err.Error()
	}
	prefix := ""
	if rel != "." && rel != "" {
		prefix = rel + "/"
	}
	var out []string
	for _, entry := range entries {
		name := entry.Name()
		if junkFile(name) || (entry.IsDir() && skippedDir(name)) {
			continue
		}
		if entry.IsDir() {
			line := prefix + name + "/"
			if looksLikeProject(filepath.Join(target, name)) {
				line += "  (project)"
			}
			out = append(out, line)
			continue
		}
		out = append(out, prefix+name)
	}
	if len(out) == 0 {
		return "(empty folder)"
	}
	return strings.Join(out, "\n") + noProjectYet
}

const noProjectYet = "\n[No project is open. This lists one level. Call open_project with the project's folder to work in it.]"

// looksLikeProject reports a folder that carries a project's own marker.
func looksLikeProject(dir string) bool {
	for _, marker := range []string{".git", "go.mod", "package.json", "pyproject.toml", "setup.py", "requirements.txt", "Cargo.toml", "pom.xml", "build.gradle", "Gemfile", "composer.json", "pubspec.yaml", "Package.swift", "CMakeLists.txt", "Makefile", "AGENTS.md", "CLAUDE.md", "README.md"} {
		if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
			return true
		}
	}
	return false
}

const (
	searchLineBytes = 300
)

func (p *Project) search(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Query   string `json:"query"`
		Path    string `json:"path"`
		Pattern any    `json:"pattern"`
		Files   string `json:"files"`
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return agent.ToolResult{}, err
	}
	// Other agents' search takes the expression itself in pattern, so models
	// send it there too.
	expression, _ := a.Pattern.(bool)
	if words, sent := a.Pattern.(string); sent {
		if on, err := strconv.ParseBool(words); err == nil {
			expression = on
		} else if a.Query == "" {
			a.Query, expression = words, true
		}
	}
	if a.Query == "" {
		return p.searchNothing(ctx, a.Path)
	}
	matches, note := func(line string) bool { return strings.Contains(strings.ToLower(line), strings.ToLower(a.Query)) }, ""
	if expression {
		if re, err := readExpression(a.Query); err == nil {
			matches = re.MatchString
		} else {
			note = "\n[Searched as plain words: it cannot be read as an expression (" + strings.TrimPrefix(err.Error(), "error parsing regexp: ") + "). Look-ahead, look-behind and back-references are not taken.]"
		}
	}
	under := ""
	if a.Path != "" && a.Path != "." {
		if result, there, err := p.readThere(ctx, a.Path, b, func(other *Project, raw json.RawMessage) (agent.ToolResult, error) { return other.search(ctx, raw) }); there {
			return result, err
		}
		target, err := p.resolve(a.Path, false)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return agent.ToolResult{Content: p.missingPath(a.Path)}, nil
			}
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
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return agent.ToolResult{}, err
	}
	defer root.Close()
	limit := maxFileBytes()
	wanted := func(string) bool { return true }
	if a.Files != "" {
		wanted = p.filesLike(a.Files)
	}
	looked, closed, unread := 0, 0, 0
	var out []string
	size, found, filesWith := 0, 0, 0
	more := false
	for _, name := range files {
		if err := ctx.Err(); err != nil {
			return agent.ToolResult{}, err
		}
		// Counting every match of a common word would read the whole
		// project; past this many the count says "more than".
		if found >= Limits.SearchMatches*5 {
			more = true
			break
		}
		if !wanted(name) {
			continue
		}
		if isSecret(name) || p.linksToPrivate(name) {
			closed++
			continue
		}
		info, err := root.Stat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
			unread++
			continue
		}
		data, err := root.ReadFile(name)
		if err != nil || bytes.IndexByte(data, 0) >= 0 {
			unread++
			continue
		}
		looked++
		hit := false
		for i, line := range strings.Split(string(data), "\n") {
			if !matches(line) {
				continue
			}
			found++
			hit = true
			if len(out) >= Limits.SearchMatches || size >= Limits.SearchKB<<10 {
				continue
			}
			if len(line) > searchLineBytes {
				line = ansi.Truncate(line, searchLineBytes, " …")
			}
			entry := fmt.Sprintf("%s:%d:%s", name, i+1, strings.TrimRight(line, "\r"))
			out = append(out, entry)
			size += len(entry) + 1
		}
		if hit {
			filesWith++
		}
	}
	if other := otherStyle(a.Query); found == 0 && (other != a.Query || !expression && clearlyExpression.MatchString(a.Query) && !strings.Contains(a.Query, "||")) {
		// An expression sent as plain words, or in another tool's style, finds
		// nothing, which reads as if the words were not there.
		// One that matches an empty line would answer with every line.
		if re, err := readExpression(other); err == nil && !re.MatchString("") {
			again, _ := json.Marshal(map[string]any{"query": other, "path": under, "pattern": true, "files": a.Files})
			if result, err := p.search(ctx, again); err == nil && !strings.HasPrefix(result.Content, "No matches for ") {
				result.Content = "[The exact words are nowhere. These lines match them read as the expression " + other + "]\n" + result.Content
				return result, nil
			}
		}
	}
	if found == 0 {
		said := fmt.Sprintf("No matches for %q in %d files.", a.Query, looked)
		if closed > 0 {
			said += fmt.Sprintf(" Closed and not searched: %d (keys or private).", closed)
		}
		if unread > 0 {
			said += fmt.Sprintf(" Not searched: %d (too large, or not text).", unread)
		}
		if !expression && len(files) > largeProject {
			said += p.closest(ctx, root, slices.DeleteFunc(files, func(name string) bool { return !wanted(name) }), a.Query)
		}
		return agent.ToolResult{Content: said + note}, nil
	}
	content := strings.Join(out, "\n")
	if more {
		content += fmt.Sprintf("\n[More than %d matches; %d shown. Narrow the query, or give a folder in path.]", found, len(out))
	} else if found > len(out) {
		content += fmt.Sprintf("\n[%d matches in %d files; %d shown. Narrow the query, or give a folder in path.]", found, filesWith, len(out))
	}
	return agent.ToolResult{Content: content + note}, nil
}

var codePoint = regexp.MustCompile(`\\u(?:\{([0-9A-Fa-f]{1,6})\}|([0-9A-Fa-f]{4}))`)

// codePair is one sign written as two halves, as JavaScript does.
var codePair = regexp.MustCompile(`\\u[dD][89abAB][0-9A-Fa-f]{2}\\u[dD][c-fC-F][0-9A-Fa-f]{2}`)

// readExpression reads an expression as models write it for any language:
// \u0600 is \x{0600} here.
func readExpression(text string) (*regexp.Regexp, error) {
	re, err := regexp.Compile("(?i)" + text)
	if err != nil {
		text = codePair.ReplaceAllStringFunc(text, func(pair string) string {
			high, _ := strconv.ParseUint(pair[2:6], 16, 32)
			low, _ := strconv.ParseUint(pair[8:], 16, 32)
			return fmt.Sprintf(`\x{%X}`, utf16.DecodeRune(rune(high), rune(low)))
		})
		if other, again := regexp.Compile("(?i)" + codePoint.ReplaceAllString(text, `\x{$1$2}`)); again == nil {
			return other, nil
		}
	}
	return re, err
}

// otherStyle writes an expression of grep, sed or JavaScript as one here.
func otherStyle(text string) string {
	if parts := slashed.FindStringSubmatch(text); parts != nil {
		text = parts[1]
	}
	return strings.NewReplacer(`\\`, `\\`, `\|`, `|`, `\<`, `\b`, `\>`, `\b`).Replace(text)
}

// clearlyExpression is what code hardly ever holds as it is: main() and i += 1
// are words to look for, a|b and get.*Name are not.
var clearlyExpression = regexp.MustCompile(`\||\\[a-zA-Z.(\[]|\.[*+]|\[[^\]]-[^\]]`)

var slashed = regexp.MustCompile(`^/(.+)/[gimsuy]*$`)

// searchNothing answers a search that names a place and no words with the place.
func (p *Project) searchNothing(ctx context.Context, place string) (agent.ToolResult, error) {
	if place == "" {
		return agent.ToolResult{}, errors.New("query is missing: the words to look for")
	}
	if home, err := os.UserHomeDir(); err == nil && (place == "~" || strings.HasPrefix(place, "~/")) {
		place = filepath.Join(home, place[1:])
	}
	full := place
	if !filepath.IsAbs(full) {
		full = filepath.Join(p.Root, filepath.FromSlash(place))
	}
	show := p.read
	if info, err := os.Stat(full); err == nil && info.IsDir() {
		show = p.list
	}
	raw, _ := json.Marshal(map[string]string{"path": place})
	result, err := show(ctx, raw)
	if err == nil && !result.IsError {
		result.Content = "[No words were given to look for. This is " + place + ".]\n" + result.Content
	}
	return result, err
}

// mapFiles is the project map: it reads
// the project's own source files and reports declarations.
func (p *Project) mapFiles(ctx context.Context, pattern string) (agent.ToolResult, error) {
	re, err := readExpression(pattern)
	if err != nil {
		re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(pattern))
	}
	files, err := p.projectFiles(ctx, "")
	if err != nil {
		return agent.ToolResult{}, err
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return agent.ToolResult{}, err
	}
	defer root.Close()
	var out []string
	for _, name := range files {
		if err := ctx.Err(); err != nil {
			return agent.ToolResult{}, err
		}
		switch filepath.Ext(name) {
		case ".go", ".py", ".ts", ".tsx", ".js", ".jsx", ".rs", ".java":
		default:
			continue
		}
		if isSecret(name) || p.linksToPrivate(name) {
			continue
		}
		data, err := root.ReadFile(name)
		if err != nil {
			continue
		}
		for n, line := range strings.Split(string(data), "\n") {
			if re.MatchString(line) {
				out = append(out, fmt.Sprintf("%s:%d:%s", name, n+1, strings.TrimSpace(line)))
				if len(out) >= Limits.SearchMatches {
					out = append(out, "[Size budget reached. Narrow the filter for more results.]")
					return agent.ToolResult{Content: strings.Join(out, "\n")}, nil
				}
			}
		}
	}
	return agent.ToolResult{Content: strings.Join(out, "\n")}, nil
}
