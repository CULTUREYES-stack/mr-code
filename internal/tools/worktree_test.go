package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func TestWorktreeCreateAndList(t *testing.T) {
	if os.Getenv("MRCODE_TEST_WORKTREE") == "" {
		t.Skip("requires a git repo; set MRCODE_TEST_WORKTREE=1")
	}
	root := t.TempDir()

	runGit(t, root, "init")
	runGit(t, root, "config", "user.email", "test@test.com")
	runGit(t, root, "config", "user.name", "Test")
	runGit(t, root, "commit", "--allow-empty", "-m", "initial")

	m := newWorktreeManager(root)
	ctx := context.Background()

	list, err := m.worktrees(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 worktree (main), got %d", len(list))
	}

	_, err = m.create(ctx, "writer-a", "feature-a")
	if err != nil {
		t.Fatal(err)
	}

	list, err = m.worktrees(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 worktrees, got %d", len(list))
	}

	wtPath := filepath.Join(m.wtDir, "writer-a")
	if err := m.remove(ctx, wtPath); err != nil {
		t.Fatal(err)
	}

	list, err = m.worktrees(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 worktree after removal, got %d", len(list))
	}
}

func TestWorktreeToolsRegistered(t *testing.T) {
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range p.Tools() {
		names[tool.Spec().Name] = true
	}
	for _, wanted := range []string{"worktree_list", "worktree_create", "worktree_remove"} {
		if !names[wanted] {
			t.Fatal("worktree tool not registered: " + wanted)
		}
	}
}
