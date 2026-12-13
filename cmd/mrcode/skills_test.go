package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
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
	note, _, err := m.turnInstructions(context.Background(), m.activeSkills, false)
	if err != nil || strings.Contains(note, "Check untracked files") {
		t.Fatalf("unselected skill was used: %s %v", note, err)
	}
	if _, err := m.skills([]string{"/skills", "use", "review"}); err != nil {
		t.Fatal(err)
	}
	note, _, err = m.turnInstructions(context.Background(), m.activeSkills, false)
	if err != nil || !strings.Contains(note, "Check untracked files") {
		t.Fatalf("selected skill was not used: %s %v", note, err)
	}
	if _, err := m.skills([]string{"/skills", "off"}); err != nil || len(m.activeSkills) != 0 {
		t.Fatal("skill could not be deactivated")
	}
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	m.busy = true
	m.input.SetValue("/skills")
	m.Update(enter)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("review")})
	if screen := m.View(); !strings.Contains(screen, "Browse skills") || !strings.Contains(screen, "/skills use review") {
		t.Fatalf("skill picker lacks results or action: %s", screen)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	if m.extensionInput.Value() != "/skills use review" || m.input.Value() != "" || len(m.activeSkills) != 0 {
		t.Fatal("picker did not draft the action without applying it")
	}
	m.Update(enter)
	if !strings.Contains(m.activeSkills[0], "Check untracked files") {
		t.Fatal("drafted skill action did not activate the skill")
	}
	if m.modelPickerStage != 3 || !strings.Contains(m.extensionDetail, "Active from your next turn") || len(m.blocks) != 0 {
		t.Fatal("skill activation should stay in its own panel")
	}
}
