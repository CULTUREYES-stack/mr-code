package tools

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// IgnoreFile names the project's private files, in gitignore syntax. They
// cannot be read, listed, searched or reached by commands.
const IgnoreFile = ".mrcodeignore"

type ignoreRule struct {
	pattern  string
	negate   bool
	dirOnly  bool
	anchored bool
}

// ignoreRules reads the project's .mrcodeignore.
func ignoreRules(root string) []ignoreRule { return rulesIn(filepath.Join(root, IgnoreFile)) }

func rulesIn(file string) []ignoreRule {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var rules []ignoreRule
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, " \r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var r ignoreRule
		if strings.HasPrefix(line, "!") {
			r.negate, line = true, line[1:]
		}
		line = strings.TrimPrefix(line, `\`)
		if strings.HasSuffix(line, "/") {
			r.dirOnly, line = true, strings.TrimRight(line, "/")
		}
		// A slash anywhere but the end ties the pattern to the project root.
		if strings.Contains(line, "/") {
			r.anchored, line = true, strings.TrimPrefix(line, "/")
		}
		if line != "" {
			// Letter case does not count, as on macOS and Windows.
			r.pattern = strings.ToLower(line)
			rules = append(rules, r)
		}
	}
	return rules
}

// ignoredBy reports a project-relative path the rules hide: the path itself
// or any folder above it matches, and the last matching rule decides.
func ignoredBy(rules []ignoreRule, rel string) bool {
	rel = strings.ToLower(strings.Trim(filepath.ToSlash(rel), "/"))
	if len(rules) == 0 || rel == "" || rel == "." {
		return false
	}
	parts := strings.Split(rel, "/")
	for i := range parts {
		sub := strings.Join(parts[:i+1], "/")
		isDir := i < len(parts)-1
		hidden := false
		for _, r := range rules {
			// dir/ hides what is inside the folder; callers ask about files.
			if r.dirOnly && !isDir {
				continue
			}
			if r.matches(sub, parts[i]) {
				hidden = !r.negate
			}
		}
		if hidden {
			return true
		}
	}
	return false
}

func (r ignoreRule) matches(sub, base string) bool {
	if !r.anchored {
		ok, _ := path.Match(r.pattern, base)
		return ok
	}
	return globPath(r.pattern, sub)
}

// globPath matches a slash path against a pattern where ** spans folders.
func globPath(pattern, name string) bool {
	if !strings.Contains(pattern, "**") {
		ok, _ := path.Match(pattern, name)
		return ok
	}
	pp, np := strings.Split(pattern, "/"), strings.Split(name, "/")
	var match func(i, j int) bool
	match = func(i, j int) bool {
		for i < len(pp) {
			if pp[i] == "**" {
				for k := j; k <= len(np); k++ {
					if match(i+1, k) {
						return true
					}
				}
				return false
			}
			if j >= len(np) {
				return false
			}
			if ok, _ := path.Match(pp[i], np[j]); !ok {
				return false
			}
			i, j = i+1, j+1
		}
		return j == len(np)
	}
	return match(0, 0)
}

// FitsPath reports whether a project path fits one of the patterns: *.css in
// any folder, src/** below one, {a,b} either.
func FitsPath(patterns []string, rel string) bool {
	for _, pattern := range patterns {
		if from, to := strings.Index(pattern, "{"), strings.Index(pattern, "}"); from >= 0 && to > from {
			for _, one := range strings.Split(pattern[from+1:to], ",") {
				if FitsPath([]string{pattern[:from] + strings.TrimSpace(one) + pattern[to+1:]}, rel) {
					return true
				}
			}
			continue
		}
		pattern = strings.TrimPrefix(strings.TrimPrefix(pattern, "./"), "/")
		if strings.HasSuffix(pattern, "/") {
			pattern += "**"
		}
		name := rel
		if !strings.Contains(pattern, "/") {
			name = path.Base(rel)
		}
		if globPath(pattern, name) {
			return true
		}
	}
	return false
}

// Private reports a file the model never sees: a secret by its name, or one
// the owner hid in .mrcodeignore. rel is relative to the project root.
func (p *Project) Private(rel string) bool {
	return isSecret(rel) || ignoredBy(ignoreRules(p.Root), rel)
}

// privateAt is Private for a full path, however it was written.
func (p *Project) privateAt(full string) bool {
	rel, err := filepath.Rel(p.Root, full)
	return isSecret(full) || err == nil && p.Private(filepath.ToSlash(rel))
}

// linksToPrivate reports a link in the project that leads to a private file.
func (p *Project) linksToPrivate(rel string) bool {
	full := filepath.Join(p.Root, rel)
	if info, err := os.Lstat(full); err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	target, err := filepath.EvalSymlinks(full)
	if err != nil {
		return false
	}
	inside, err := filepath.Rel(p.Root, target)
	return isSecret(target) || err == nil && p.Private(filepath.ToSlash(inside))
}

// IgnorePathspecs are git exclusions for every path .mrcodeignore hides.
func IgnorePathspecs(root string) []string {
	var specs []string
	// By pattern too: a private file deleted since is still in the history.
	for _, r := range ignoreRules(root) {
		if r.negate {
			continue
		}
		at := ":(exclude,icase,glob)"
		if !r.anchored {
			at += "**/"
		}
		specs = append(specs, at+r.pattern+"/**")
		if !r.dirOnly {
			specs = append(specs, at+r.pattern)
		}
	}
	for _, rel := range IgnoredPaths(root) {
		specs = append(specs, ":(exclude,literal)"+rel)
	}
	return specs
}

// IgnoredPaths are the existing files and folders .mrcodeignore hides, as
// the sandbox and /permissions name them. Build and dependency folders are
// searched too: a private file may be in one, and a command could read it.
func IgnoredPaths(root string) []string {
	rules := ignoreRules(root)
	if len(rules) == 0 {
		return nil
	}
	var out []string
	_ = filepath.WalkDir(root, func(full string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, full)
		if rel == "." {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		probe := rel
		if d.IsDir() {
			probe = filepath.Join(rel, "x")
		}
		if ignoredBy(rules, probe) {
			out = append(out, filepath.ToSlash(rel))
			if d.IsDir() {
				return filepath.SkipDir
			}
		}
		return nil
	})
	return out
}

// historyShown are git commands that print what a file held.
var historyShown = regexp.MustCompile(`\bgit\b[^|;&\n]*\s(?:show|cat-file|diff|log|archive|blame|annotate|checkout|restore)\b`)

// historyRef reports a git command that names a private file in the history,
// such as HEAD:private/plan.txt. It need not exist any more.
func (p *Project) historyRef(command string) (string, bool) {
	if !historyShown.MatchString(command) {
		return "", false
	}
	rules := ignoreRules(p.Root)
	for _, word := range strings.FieldsFunc(command, func(r rune) bool { return strings.ContainsRune(" \t\n|&;()<>\"'`", r) }) {
		_, name, ok := strings.Cut(word, ":")
		if !ok || strings.HasPrefix(name, "//") {
			continue
		}
		// :0:name is the file as staged.
		if len(name) > 2 && name[1] == ':' && name[0] >= '0' && name[0] <= '3' {
			name = name[2:]
		}
		if name = path.Clean(name); name == "." {
			continue
		}
		if isSecret(name) {
			return path.Base(name), true
		}
		// The project can be a folder of the repository, whose names start above it.
		for rest := name; rest != ""; {
			if ignoredBy(rules, rest) || ignoredBy(rules, rest+"/x") {
				return name, true
			}
			_, rest, _ = strings.Cut(rest, "/")
		}
	}
	return "", false
}

// privateAttributes tells git, through its own settings, not to print what a
// private file held: show, log, diff and grep then name it and no more, in a
// script too.
// shortcut: --text, the project's own .gitattributes and a copy of the whole
// repository (archive, clone, worktree) still hold it; closing those needs a
// repository without the file.
func (p *Project) privateAttributes(env []string) []string {
	dir := toolCache()
	if dir == "" {
		return env
	}
	var b strings.Builder
	// The owner's own attributes stay: git reads one such file.
	p.attributesOnce.Do(func() {
		cmd := exec.Command("git", "config", "--path", "--get", "core.attributesFile")
		cmd.Dir = p.Root
		out, _ := cmd.Output()
		p.attributesFile = strings.TrimSpace(string(out))
		if home, err := os.UserHomeDir(); p.attributesFile == "" && err == nil {
			p.attributesFile = filepath.Join(home, ".config", "git", "attributes")
			if config := os.Getenv("XDG_CONFIG_HOME"); config != "" {
				p.attributesFile = filepath.Join(config, "git", "attributes")
			}
		}
	})
	if own, err := os.ReadFile(p.attributesFile); err == nil {
		b.Write(own)
		b.WriteString("\n")
	}
	line := func(pattern, says string) {
		if !strings.Contains(pattern, "[") {
			pattern = anyLetterCase(pattern)
		}
		if strings.ContainsAny(pattern, " \t\"\\") {
			pattern = strconv.Quote(pattern)
		}
		fmt.Fprintf(&b, "%s %s\n", pattern, says)
	}
	for _, spec := range secretPathspecs() {
		_, pattern, _ := strings.Cut(spec, ")")
		line(pattern, "-diff")
	}
	for name := range envTemplate {
		line("**/"+name, "!diff")
	}
	for _, r := range ignoreRules(p.Root) {
		says := "-diff"
		if r.negate {
			says = "!diff"
		}
		line("**/"+r.pattern+"/**", says)
		if !r.dirOnly {
			line("**/"+r.pattern, says)
		}
	}
	text := b.String()
	file := filepath.Join(dir, fmt.Sprintf("private-%x", sha256.Sum256([]byte(p.Root)))[:24])
	if have, err := os.ReadFile(file); err != nil || string(have) != text {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			return env
		}
	}
	n, out := 0, make([]string, 0, len(env)+3)
	for _, entry := range env {
		if count, ok := strings.CutPrefix(entry, "GIT_CONFIG_COUNT="); ok {
			n, _ = strconv.Atoi(count)
			continue
		}
		out = append(out, entry)
	}
	return append(out, fmt.Sprintf("GIT_CONFIG_COUNT=%d", n+1), fmt.Sprintf("GIT_CONFIG_KEY_%d=core.attributesFile", n), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, filepath.ToSlash(file)))
}

// anyLetterCase is a pattern that matches its letters in either case.
func anyLetterCase(pattern string) string {
	var b strings.Builder
	for _, r := range pattern {
		if lower, upper := strings.ToLower(string(r)), strings.ToUpper(string(r)); lower != upper {
			b.WriteString("[" + lower + upper + "]")
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
