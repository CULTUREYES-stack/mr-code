package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHarnessSaveLoadAndTamper(t *testing.T) {
	root := t.TempDir()
	blueprint := "# Blueprint\n\n## Objective\nBuild X\n\n## Out of scope\nNothing else\n"
	if err := saveHarness(root, blueprint); err != nil {
		t.Fatal(err)
	}
	record, found, err := loadHarness(root)
	if err != nil || !found || record.Blueprint != blueprint {
		t.Fatalf("load: found=%v err=%v blueprint=%q", found, err, record.Blueprint)
	}
	// Editing the stored blueprint outside Mr. Code must be detected.
	data, _ := os.ReadFile(harnessFile(root))
	tampered := strings.Replace(string(data), "Build X", "Build Y", 1)
	if err := os.WriteFile(harnessFile(root), []byte(tampered), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadHarness(root); err == nil {
		t.Fatal("a tampered harness was accepted")
	}
}

func TestHydrateHarnessRestoresBlueprint(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	m.projectTrusted = true
	blueprint := "locked blueprint with tasks and scopes"
	if err := saveHarness(m.root, blueprint); err != nil {
		t.Fatal(err)
	}
	if notice := m.hydrateHarness(); notice == "" {
		t.Fatal("a trusted project with a harness did not reconnect")
	}
	if !m.blueprintLocked {
		t.Fatal("hydrating did not re-lock the blueprint")
	}
	data, _ := os.ReadFile(filepath.Join(m.stateDir, "blueprint.md"))
	if string(data) != blueprint {
		t.Fatalf("blueprint not restored into the active slot: %q", data)
	}
}

func TestHydrateSkippedWhenUntrusted(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	m.projectTrusted = false
	if err := saveHarness(m.root, "x"); err != nil {
		t.Fatal(err)
	}
	if m.hydrateHarness() != "" || m.blueprintLocked {
		t.Fatal("an untrusted project's harness must not load")
	}
}
