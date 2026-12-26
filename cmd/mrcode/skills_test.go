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
	if screen := m.View(); !strings.Contains(screen, "Skills") || !strings.Contains(screen, "review") {
		t.Fatalf("the skills list lacks the skill: %s", screen)
	}
	m.Update(enter)
	if screen := m.View(); !strings.Contains(screen, "Turn it on for this session") || len(m.activeSkills) != 0 {
		t.Fatalf("picking a skill should offer its choices without applying any: %s", screen)
	}
	m.Update(enter)
	if len(m.activeSkills) != 1 || !strings.Contains(m.activeSkills[0], "Check untracked files") {
		t.Fatal("the choice did not turn the skill on")
	}
	if screen := m.View(); !strings.Contains(screen, "Active from your next turn") {
		t.Fatalf("turning it on during work should say when it applies: %s", screen)
	}
}

// The model sees the skills list with descriptions and loads one itself; a
// project's skills count only once the project is trusted.
func TestModelSeesSkillsAndLoadsOne(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	folder := filepath.Join(m.root, ".agents", "skills", "review")
	_ = os.MkdirAll(folder, 0700)
	_ = os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("---\nname: review\ndescription: Review changes before a commit\n---\nCheck untracked files."), 0600)
	if note, _, _ := m.turnInstructions(context.Background(), nil, false); strings.Contains(note, "review: Review changes") {
		t.Fatal("an untrusted project's skill was offered")
	}
	m.projectTrusted = true
	note, _, _ := m.turnInstructions(context.Background(), nil, false)
	if !strings.Contains(note, "- review: Review changes before a commit") || strings.Contains(note, "Check untracked files") {
		t.Fatalf("skills list: %s", note)
	}
	got, err := m.skillTool().Call(context.Background(), []byte(`{"name":"review"}`))
	if err != nil || !strings.Contains(got.Content, "Check untracked files") {
		t.Fatalf("use_skill: %+v %v", got, err)
	}
}

// Only a skill's front matter describes it.
func TestASkillIsDescribedByItsFrontMatter(t *testing.T) {
	if got := descriptionIn("---\nname: x\n---\n# Use\ndescription: of an example\n"); got != "" {
		t.Errorf("read from the text: %q", got)
	}
	if got := descriptionIn("---\nname: x\ndescription: Real one\n---\ndescription: no\n"); got != "Real one" {
		t.Errorf("%q", got)
	}
}
