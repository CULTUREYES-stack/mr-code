package tools

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// RulesNames are the files other agents keep their project rules in.
var RulesNames = []string{"AGENTS.md", "CLAUDE.md", "GEMINI.md"}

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
	// In a repository git already knows the files: no walk of the tree.
	if info, err := os.Stat(filepath.Join(root, ".git")); err == nil && info.IsDir() {
		cmd := exec.Command("git", "--no-optional-locks", "-c", "core.fsmonitor=false", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", ":(glob)**/AGENTS.md", ":(glob)**/CLAUDE.md", ":(glob)**/GEMINI.md")
		cmd.Dir = root
		if out, err := cmd.Output(); err == nil {
			for _, rel := range strings.Split(string(out), "\x00") {
				if rel != "" && !inSkippedDir(rel) {
					if info, err := os.Lstat(filepath.Join(root, rel)); err == nil && info.Mode().IsRegular() {
						found = append(found, rel)
					}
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

// OwnersFile is a file only the owner changes: a rules file, or the
// project's .mrcodeignore, which decides what stays private.
func OwnersFile(path string) bool {
	return IsRulesFile(path) || strings.EqualFold(filepath.ToSlash(filepath.Clean(path)), IgnoreFile)
}
