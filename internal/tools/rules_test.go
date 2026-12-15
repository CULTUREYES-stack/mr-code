package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRulesFilesAreFoundInEveryFolderButDependencies(t *testing.T) {
	for _, git := range []bool{false, true} {
		root := t.TempDir()
		for _, rel := range []string{"AGENTS.md", "sub/CLAUDE.md", "a/b/GEMINI.md", "node_modules/x/AGENTS.md", "README.md"} {
			path := filepath.Join(root, rel)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("rule\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if git {
			if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
				t.Fatal(err, string(out))
			}
		}
		if got := strings.Join(RulesFiles(root), " "); got != "AGENTS.md a/b/GEMINI.md sub/CLAUDE.md" {
			t.Errorf("git=%t: %s", git, got)
		}
	}
}
