package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Approving a new plan files the open one with its proof instead of refusing,
// and a plan recorded for another project is never shown here.
func TestNewPlanFilesTheOpenOne(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	first := "# Days\n- [ ] **1** list days\n      check: true\n"
	second := "# Months\n- [ ] **1** list months\n      check: true\n"
	one, err := m.lockPlan([]byte(first), "")
	if err != nil || one.Name != "Days" || one.Project != m.root {
		t.Fatalf("first plan: %+v %v", one, err)
	}
	if err := writeState(filepath.Join(m.stateDir, "jobs", one.ID, "receipt.json"), []byte("{}"), true); err != nil {
		t.Fatal(err)
	}
	two, err := m.lockPlan([]byte(second), "")
	if err != nil || two.Name != "Months" {
		t.Fatalf("approving a second plan failed: %v", err)
	}
	if _, plan, _, ok := m.openPlan(); !ok || plan.ID != two.ID {
		t.Fatal("the new plan is not the open one")
	}
	filed, _ := filepath.Glob(filepath.Join(m.stateDir, "closed", "*", "plan.json"))
	if len(filed) != 1 {
		t.Fatalf("the replaced plan was not filed: %v", filed)
	}
	var record planRecord
	data, _ := os.ReadFile(filed[0])
	if json.Unmarshal(data, &record) != nil || record.ID != one.ID || record.Reason == "" || record.Closed == "" {
		t.Fatalf("filed record: %s", data)
	}
	if _, err := os.Stat(filepath.Join(m.stateDir, "jobs", one.ID, "receipt.json")); err != nil {
		t.Fatal("the filed plan lost its proof")
	}

	other := testModel()
	other.root, other.stateDir = t.TempDir(), m.stateDir
	if _, _, _, ok := other.openPlan(); ok {
		t.Fatal("another project's plan was shown")
	}
}
