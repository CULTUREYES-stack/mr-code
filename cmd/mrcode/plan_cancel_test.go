package main

import (
	"os"
	"strings"
	"testing"
)

// /plan cancel throws away the way to a plan (the drafted plan, a study
// waiting, the design agreed for a plan that never came) and tells the model.
// A closed study is no part of a plan and stays.
func TestPlanCancelThrowsAwayWhatWaits(t *testing.T) {
	base := testModel()
	m := &base
	m.stateDir = t.TempDir()
	draftFor(t, m, sampleDraft)
	card, err := m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	m.specCard, m.draftReady, m.specReview = &card, true, true
	if err := os.MkdirAll(m.beginPath(""), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"study.md": "old study", "design.md": "old design", "design.draft.md": "a new design"} {
		if err := os.WriteFile(m.beginPath(name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m.runCommand("/plan cancel")
	for _, name := range []string{"design.md", "design.draft.md"} {
		if _, err := os.Stat(m.beginPath(name)); err == nil {
			t.Errorf("%s is still there", name)
		}
	}
	if _, err := os.Stat(m.sessionPath + ".draft.md"); err == nil {
		t.Error("the drafted plan is still there")
	}
	if m.specCard != nil || m.planReviewReady() || m.planReviewOpen() {
		t.Error("the plan card stayed")
	}
	if m.beginText("study.md") != "old study" {
		t.Error("the closed study went with the plan")
	}
	last := m.messages[len(m.messages)-1]
	if !last.Note || !strings.Contains(last.Content, "cancelled") || !strings.Contains(last.Content, "the drafted plan") {
		t.Fatalf("the model was not told: %+v", last)
	}
	if b := m.blocks[len(m.blocks)-1]; b.title != "Cancelled" || !strings.Contains(b.body, "the drafted plan") {
		t.Fatalf("notice = %q %q", b.title, b.body)
	}

	// The choice for the closed study goes with the next one.
	m.runCommand("/plan cancel")
	if m.beginText("study.md") != "" || !strings.Contains(m.blocks[len(m.blocks)-1].body, "the choice of a plan") {
		t.Fatal(m.blocks[len(m.blocks)-1].body)
	}
	// Nothing left: it says so and changes nothing.
	n := len(m.messages)
	m.runCommand("/plan cancel")
	if len(m.messages) != n || !strings.Contains(m.blocks[len(m.blocks)-1].body, "Nothing waits") {
		t.Fatal("a second cancel did more than say nothing waits")
	}
}

// Beside an open plan, /plan cancel throws away only the revision waiting
// for a yes: the open plan, its study and its design stay.
func TestPlanCancelLeavesTheOpenPlan(t *testing.T) {
	m, _ := workerModel(t, fullPlan(twoTasks))
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	m.width, m.height, m.blueprintLocked = 100, 60, true
	open := m.readSpec().ID
	if err := os.MkdirAll(m.beginPath(""), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"study.md": "the agreed study", "design.md": "the agreed design"} {
		if err := os.WriteFile(m.beginPath(name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	revised := map[string]string{"plan": strings.Replace(fullPlan(twoTasks), "the second note", "a spoken note", 1), "why": "She speaks."}
	if got := callTool(t, m.proposePlanTool(func(int) {}), revised); got.IsError {
		t.Fatal(got.Content)
	}
	if _, waiting := m.waitingDraft(); !waiting {
		t.Fatal("no revision waits")
	}
	m.runCommand("/plan cancel")
	if _, waiting := m.waitingDraft(); waiting || m.specCard != nil {
		t.Fatal("the revision still waits")
	}
	if m.readSpec().ID != open || !m.blueprintLocked {
		t.Fatal("the open plan was touched")
	}
	if m.beginText("study.md") != "the agreed study" || m.beginText("design.md") != "the agreed design" {
		t.Fatal("the open plan's study or design was thrown away")
	}
	if b := m.blocks[len(m.blocks)-1]; !strings.Contains(b.body, "The open plan stays") {
		t.Fatalf("notice = %q", b.body)
	}
}
