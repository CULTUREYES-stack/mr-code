package tools

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// OwnRules is the file Mr. Code follows: the project's rules, in the owner's
// words. It changes only with the owner's yes.
const OwnRules = "MRCODE.md"

// RulesNames are that file and the ones other agents keep their rules in.
var RulesNames = []string{OwnRules, "AGENTS.md", "CLAUDE.md", "GEMINI.md"}

// IsOwnRules reports Mr. Code's own rules file, in any folder.
func IsOwnRules(path string) bool {
	return strings.EqualFold(filepath.Base(filepath.FromSlash(path)), OwnRules)
}

// OtherRules are the rules files other agents left in a project: notes, never
// orders.
func OtherRules(root string) []string {
	return slices.DeleteFunc(RulesFiles(root), IsOwnRules)
}

// IsRulesFile reports whether a path names one of those files, in any folder.
func IsRulesFile(path string) bool {
	base := filepath.Base(filepath.FromSlash(path))
	for _, name := range RulesNames {
		// Letter case does not count: macOS and Windows treat agents.md as AGENTS.md.
		if strings.EqualFold(base, name) {
			return true
		}
	}
	return false
}

// RulesFiles lists the project's rules files, root first, as project-relative
// paths. Folders no project owns (dependencies, caches, build output) are
// skipped, as in every walk.
func RulesFiles(root string) []string {
	var found []string
	if root == "" {
		return nil
	}
	if LaunchFolder(root) {
		// The home folder is no project: only its own files, never a walk
		// through everything the owner has.
		for _, name := range RulesNames {
			if info, err := os.Lstat(filepath.Join(root, name)); err == nil && info.Mode().IsRegular() {
				found = append(found, name)
			}
		}
		return found
	}
	// In a repository git already knows the files: no walk of the tree.
	if info, err := os.Stat(filepath.Join(root, ".git")); err == nil && info.IsDir() {
		cmd := exec.Command("git", "--no-optional-locks", "-c", "core.fsmonitor=false", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--")
		for _, name := range RulesNames {
			cmd.Args = append(cmd.Args, ":(glob,icase)**/"+name)
		}
		cmd.Dir = root
		if out, err := cmd.Output(); err == nil {
			for _, rel := range strings.Split(string(out), "\x00") {
				if rel != "" && !inSkippedDir(rel) {
					if info, err := os.Lstat(filepath.Join(root, rel)); err == nil && info.Mode().IsRegular() {
						found = append(found, rel)
					}
				}
			}
			// The owner may keep their rules out of git: they hold all the same.
			for _, name := range RulesNames {
				if info, err := os.Lstat(filepath.Join(root, name)); err == nil && info.Mode().IsRegular() && !slices.ContainsFunc(found, func(have string) bool { return strings.EqualFold(have, filepath.ToSlash(name)) }) {
					found = append(found, filepath.ToSlash(name))
				}
			}
			sortRules(found)
			return found
		}
	}
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if path != root && skippedDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type().IsRegular() && IsRulesFile(path) {
			if rel, err := filepath.Rel(root, path); err == nil {
				found = append(found, filepath.ToSlash(rel))
			}
		}
		return nil
	})
	sortRules(found)
	return found
}

func sortRules(found []string) {
	sort.SliceStable(found, func(i, j int) bool {
		di, dj := filepath.Dir(found[i]), filepath.Dir(found[j])
		if di != dj {
			return di < dj
		}
		return found[i] < found[j]
	})
}

func inSkippedDir(rel string) bool {
	for _, part := range strings.Split(filepath.ToSlash(filepath.Dir(rel)), "/") {
		if skippedDir(part) {
			return true
		}
	}
	return false
}

// OwnersFile is a file only the owner changes: a rules file, the project's
// .mrcodeignore, which decides what stays private, or its .mcp.json, which
// decides what starts on their computer.
func OwnersFile(path string) bool {
	return IsRulesFile(path) || strings.EqualFold(filepath.ToSlash(filepath.Clean(path)), IgnoreFile) || strings.EqualFold(filepath.Base(path), ".mcp.json")
}

// closedToCommands are the files at the root and below that a command reads
// but never writes: the edit tool changes them, with the owner's yes.
func closedToCommands(root string) []string {
	return append(RulesFiles(root), IgnoreFile, ".mcp.json")
}

// OwnersGuard is a file that holds what the owner allows: their hooks,
// .mrcodeignore, and Mr. Code's own rules, levels and settings. Changing one
// is always theirs to approve, trusted included.
func OwnersGuard(path string) bool {
	path = strings.ToLower(filepath.ToSlash(filepath.Clean(path)))
	if strings.HasPrefix(path, ".mrcode/hooks/") || strings.Contains(path, "/.mrcode/hooks/") || filepath.Base(path) == IgnoreFile {
		return true
	}
	config, err := os.UserConfigDir()
	if err != nil || !filepath.IsAbs(path) {
		return false
	}
	for _, home := range []string{config, resolvedPath(config)} {
		if within(strings.ToLower(filepath.Join(home, "mrcode")), path) {
			switch filepath.Base(path) {
			case "rules.json", "settings.json", "permission", "trusted", "hooks.trusted", "found-keys", "keys-left", "leaks-left":
				return true
			}
			// One of these for each build the owner let use their keys.
			if strings.HasPrefix(filepath.Base(path), "keys-in-builds") {
				return true
			}
		}
	}
	return false
}

// The project's record is the end of its root MRCODE.md, between these two
// lines: the approved plan and the log, written by Mr. Code. Everything else
// in the file is the owner's rules.
const (
	RecordStart = "<!-- mrcode:record -->"
	RecordEnd   = "<!-- /mrcode:record -->"
)

// IsRecordFile reports the project's root MRCODE.md, the one file that holds
// the record.
func IsRecordFile(rel string) bool {
	rel = filepath.ToSlash(filepath.Clean(rel))
	return !strings.Contains(rel, "/") && IsOwnRules(rel)
}

// SplitRecord parts MRCODE.md into the owner's rules and Mr. Code's record.
func SplitRecord(text string) (rules, record string) {
	// A mark counts only on a line of its own: a plan or a rule may quote it.
	start, end := -1, -1
	for at := 0; at < len(text); {
		line := text[at:]
		next := len(text)
		if cut := strings.IndexByte(line, '\n'); cut >= 0 {
			line, next = line[:cut], at+cut+1
		}
		switch strings.TrimSpace(line) {
		case RecordStart:
			if start < 0 {
				start = at
			}
		case RecordEnd:
			if start >= 0 {
				end = at + len(strings.TrimRight(line, "\r"))
			}
		}
		at = next
	}
	if start < 0 {
		return text, ""
	}
	if end < 0 {
		return text[:start], text[start:]
	}
	return text[:start] + strings.TrimPrefix(text[end:], "\n"), text[start:end]
}
