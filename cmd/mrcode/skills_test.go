package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectSkillsAreLoadedOnlyWhenSelected(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(m.root, "skills.md"), []byte("project guide"), 0600); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(m.root, ".agents", "skills", "review")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("---\nname: review\ndescription: Review changes\n---\nCheck untracked files."), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := m.skills([]string{"/skills"})
	if err != nil || !strings.Contains(rows, "project") || !strings.Contains(rows, "review") {
		t.Fatalf("skills missing: %s %v", rows, err)
	}
	note, err := m.turnInstructions(context.Background())
	if err != nil || strings.Contains(note, "Check untracked files") {
		t.Fatalf("unselected skill was used: %s %v", note, err)
	}
	if _, err := m.skills([]string{"/skills", "use", "review"}); err != nil {
		t.Fatal(err)
	}
	note, err = m.turnInstructions(context.Background())
	if err != nil || !strings.Contains(note, "Check untracked files") {
		t.Fatalf("selected skill was not used: %s %v", note, err)
	}
	if _, err := m.skills([]string{"/skills", "off"}); err != nil || m.activeSkill != "" {
		t.Fatal("skill could not be deactivated")
	}
}
