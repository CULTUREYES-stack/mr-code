package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Undo puts back the owner's rules in MRCODE.md and keeps Mr. Code's record,
// written after the step, as it is.
func TestUndoKeepsTheRecord(t *testing.T) {
	project, err := NewProject(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	project.StateDir, project.ApproveCommand = t.TempDir(), approveAll
	target := filepath.Join(project.Root, "MRCODE.md")
	rec := RecordStart + "\n### Log\n- one\n" + RecordEnd + "\n"
	os.WriteFile(target, []byte("- use tabs\n\n"+rec), 0644)
	if _, err := project.edit(context.Background(), json.RawMessage(`{"path":"MRCODE.md","old":"use tabs","new":"use spaces"}`)); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(target)
	os.WriteFile(target, []byte(strings.Replace(string(data), "- one\n", "- one\n- two\n", 1)), 0644)
	preview, id, err := project.RewindPreview(false)
	if err != nil || !strings.Contains(preview, "puts back: MRCODE.md") || strings.Contains(preview, "two") {
		t.Fatalf("preview: %q (%v)", preview, err)
	}
	if _, err := project.Rewind(false, id); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(target)
	if got := string(data); !strings.HasPrefix(got, "- use tabs\n") || !strings.Contains(got, "- one\n- two\n") {
		t.Fatalf("after undo:\n%s", got)
	}
}
