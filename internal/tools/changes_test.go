package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUndoAndRedoPreserveUserChanges(t *testing.T) {
	project, err := NewProject(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	project.StateDir, project.TrustedEdits = t.TempDir(), true
	target := filepath.Join(project.Root, "file")
	if err := os.WriteFile(target, []byte("user work\nold\n"), 0755); err != nil {
		t.Fatal(err)
	}
	original := json.RawMessage(`{"path":"file","old":"old","new":"new"}`)
	if _, err := project.edit(context.Background(), original); err != nil {
		t.Fatal(err)
	}
	preview, err := project.Rewind(false, "")
	if err != nil || !strings.Contains(preview, "file") {
		t.Fatalf("missing undo preview: %q (%v)", preview, err)
	}
	entries, err := os.ReadDir(filepath.Join(project.StateDir, "edits"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("edit journal: %v %v", entries, err)
	}
	id := entries[0].Name()
	if err := os.WriteFile(target, []byte("later user edit\nnew\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := project.Rewind(false, id); err == nil {
		t.Fatal("undo accepted a file that changed after the recorded edit")
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "later user edit\nnew\n" {
		t.Fatalf("undo modified later user edits: %q %v", got, err)
	}
	if err := os.WriteFile(target, []byte("user work\nnew\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := project.Rewind(false, id); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(target)
	if err != nil || string(got) != "user work\nold\n" {
		t.Fatalf("undo lost preexisting work: %q %v", got, err)
	}
	if _, err := project.Rewind(true, id); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(target)
	if err != nil || string(got) != "user work\nnew\n" {
		t.Fatalf("redo did not restore the change: %q %v", got, err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0755 {
		t.Fatalf("file mode changed: %v %v", info, err)
	}
}

func TestCommandProofChangesWithWorkspace(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=Mr Code Test", "-c", "user.email=example@example.invalid", "-c", "core.hooksPath=/dev/null", "commit", "--allow-empty", "-qm", "Fixture"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("setup Git fixture: %v %s", err, out)
		}
	}
	project, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	result, err := project.runCommand(context.Background(), json.RawMessage(`{"command":"printf 'checks complete'"}`))
	if err != nil || result.Execution == nil || result.Execution.ExitCode == nil || *result.Execution.ExitCode != 0 || result.Execution.Workspace == "" {
		t.Fatalf("command lacked evidence: %+v %v", result, err)
	}
	changed, err := project.RunCommand(context.Background(), "echo modified > self-modified.txt")
	if err != nil || changed.Execution == nil || changed.Execution.Status != "passed" || changed.Execution.Workspace != "" {
		t.Fatalf("a command that changed its scope must not earn current proof: %+v %v", changed, err)
	}
	if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("human change"), 0600); err != nil {
		t.Fatal(err)
	}
	if next := project.Workspace(context.Background()); next == "" || next == result.Execution.Workspace {
		t.Fatal("proof remained current after a change")
	}
}
