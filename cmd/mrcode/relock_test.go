package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Re-locking a blueprint must replace the snapshot. An owner who unlocks,
// revises and locks again is the normal path, not an error.
func TestBlueprintCanBeRelocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "blueprint.md")
	if err := writeState(path, []byte("- [ ] first :: true"), false); err != nil {
		t.Fatal(err)
	}
	if err := writeState(path, []byte("- [ ] second :: true"), false); err != nil {
		t.Fatalf("re-lock failed: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "- [ ] second :: true" {
		t.Fatalf("blueprint is %q, want the new snapshot", got)
	}
}

// Evidence must never be overwritten: two runs of the same command are two
// separate facts, and the newest one decides.
func TestEvidenceIsNeverOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.json")
	if err := writeState(path, []byte("first"), true); err != nil {
		t.Fatal(err)
	}
	if err := writeState(path, []byte("second"), true); err == nil {
		t.Fatal("a recorded run was overwritten")
	}
}
