package main

import (
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestBeginRuleCarriesTheFixWay(t *testing.T) {
	m, _ := workerModel(t, "")
	chose(t, m, fixPlanKind)
	rule := m.planShape()
	if strings.Contains(rule, "## Requirements") {
		t.Fatal("a fix is shown the shape of a full plan too")
	}
	for _, want := range []string{"## Findings", "The cause, not only the sign", "touches: only files named under Located", "walks only the part it changed"} {
		if !strings.Contains(rule, want) {
			t.Fatalf("begin rule lacks %q:\n%s", want, rule)
		}
	}
}

// What belongs to a project is not saved while none is open.
func TestNothingIsSavedWithNoProjectOpen(t *testing.T) {
	m, _ := workerModel(t, "")
	if !strings.Contains(m.beginRule(), ": propose_study") {
		t.Fatal("a new project is told what comes next")
	}
	m.launch = true
	for _, tool := range append(m.proposeBeginTools(false, func(string) {}), m.proposePlanTool(func(int) { t.Error("a plan was saved with no project open") })) {
		if name := tool.Spec().Name; name != "propose_plan" && name != "set_project_kind" && name != "propose_study" {
			continue
		}
		got, _ := tool.Call(t.Context(), json.RawMessage(`{"kind":"app","text":"x","plan":"x"}`))
		if !got.IsError || !strings.Contains(got.Content, noFolderYet) {
			t.Errorf("%s with no project open: %+v", tool.Spec().Name, got)
		}
	}
}

// While a study waits for the owner's yes, no other step is named as next.
func TestAWaitingCardIsTheOnlyNextStep(t *testing.T) {
	m, _ := workerModel(t, "")
	m.streamQueue = make(chan tea.Msg, 1024)
	here := func() (all string) {
		for _, message := range roleRequests(t, m, "")[m.modelName][0].Messages {
			if message.Role == "system" || message.Note {
				all += message.Content + "\n"
			}
		}
		return all
	}
	if got := here(); !strings.Contains(got, ": propose_study") {
		t.Fatalf("a new project is not told what comes next:\n%s", got)
	}
	if err := writeState(m.beginPath("study.draft.md"), []byte("## Study\nA waiting one."), false); err != nil {
		t.Fatal(err)
	}
	if got := here(); !strings.Contains(got, "waits for the owner's yes") || !strings.Contains(got, m.studyShape()) || strings.Contains(got, ": propose_study") {
		t.Fatalf("another step beside the waiting card:\n%s", got)
	}
}
