package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A state file written again holds the new words, as a plan locked again does.
func TestAStateFileIsReplaced(t *testing.T) {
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

// A state file written once is never written over, as the record of a run.
func TestAStateFileWrittenOnceStays(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.json")
	if err := writeState(path, []byte("first"), true); err != nil {
		t.Fatal(err)
	}
	if err := writeState(path, []byte("second"), true); err == nil {
		t.Fatal("a recorded run was overwritten")
	}
}
