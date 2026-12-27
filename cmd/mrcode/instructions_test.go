package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInstructionRemovalRequiresConfirmationAndStaysWithinProject(t *testing.T) {
	m := testModel()
	m.root, m.projectTrusted = t.TempDir(), true
	path := filepath.Join(m.root, "MRCODE.md")
	if err := os.WriteFile(path, []byte("project instructions"), 0600); err != nil {
		t.Fatal(err)
	}
	m.handleInstructions([]string{"/instructions", "remove", "MRCODE.md"})
	if _, err := os.Stat(path); err != nil || m.instructionDeletePending != "MRCODE.md" {
		t.Fatalf("first request should keep the file and ask for confirmation: pending=%q err=%v", m.instructionDeletePending, err)
	}
	m.handleInstructions([]string{"/instructions", "remove", "MRCODE.md", "confirm"})
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("confirmed removal did not remove the instruction file: %v", err)
	}

	outside := filepath.Join(filepath.Dir(m.root), "AGENTS.md")
	for _, file := range []string{filepath.Join(m.root, "AGENTS.md"), outside} {
		if err := os.WriteFile(file, []byte("rules"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m.handleInstructions([]string{"/instructions", "remove", "../AGENTS.md"})
	m.handleInstructions([]string{"/instructions", "remove", "../AGENTS.md", "confirm"})
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("a file outside the project was removed")
	}
	m.instructionDeletePending = "MRCODE.md"
	m.handleInstructions([]string{"/instructions", "remove", "AGENTS.md", "confirm"})
	if _, err := os.Stat(filepath.Join(m.root, "AGENTS.md")); err != nil || m.instructionDeletePending != "" {
		t.Fatalf("confirmation for a different file changed the source: pending=%q err=%v", m.instructionDeletePending, err)
	}
}
