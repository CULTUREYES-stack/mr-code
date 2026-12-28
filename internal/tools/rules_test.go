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

// A rules file the owner keeps out of git holds all the same.
func TestARulesFileKeptOutOfGitIsFound(t *testing.T) {
	root := t.TempDir()
	for rel, text := range map[string]string{".gitignore": "CLAUDE.md\n", "CLAUDE.md": "rule\n", "AGENTS.md": "rule\n"} {
		if err := os.WriteFile(filepath.Join(root, rel), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if got := strings.Join(RulesFiles(root), " "); got != "AGENTS.md CLAUDE.md" {
		t.Error(got)
	}
}

// What is typed to a program that runs it is judged; an answer to one that
// asks a question is not.
func TestAProgramThatRunsWhatIsTypedIsKnown(t *testing.T) {
	for command, want := range map[string]bool{"python3": true, "python3 -i app.py": true, "python3 app.py": false, "psql shop": true, "node": true, "node server.js": false, "npm init": false} {
		if got := readsCode(strings.Fields(command)); got != want {
			t.Errorf("%s: %v", command, got)
		}
	}
}
