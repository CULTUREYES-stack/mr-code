package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A folder without Git history must still produce a workspace fingerprint, and
// that fingerprint must change when a file changes. Without it no evidence can
// be verified in a new project.
func TestWorkspaceWithoutGit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p := &Project{Root: dir}
	first := p.Workspace(context.Background())
	if first == "" {
		t.Fatal("no fingerprint without Git: evidence can never be verified here")
	}
	if again := p.Workspace(context.Background()); again != first {
		t.Fatal("fingerprint is not stable across identical states")
	}
	if err := os.WriteFile(path, []byte("two\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if changed := p.Workspace(context.Background()); changed == first {
		t.Fatal("fingerprint did not change after a file changed")
	}
}
