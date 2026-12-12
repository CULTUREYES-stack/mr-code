package main

import (
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	tea "github.com/charmbracelet/bubbletea"
)

func TestDiscoveryGroupsKeepCommandsAndFailuresVisible(t *testing.T) {
	m := testModel()
	m.busy = true
	for _, step := range []struct{ name, id, args, result string }{
		{"read_file", "1", `{"path":"first.go","offset":4}`, "first output"},
		{"search_files", "2", `{"query":"TODO"}`, "second output"},
		{"read_file", "3", `{"path":"missing.go"}`, "ERROR: missing file"},
		{"run_command", "4", `{"command":"go test ./..."}`, ""},
	} {
		call := provider.ToolCall{Name: step.name, ID: step.id, Arguments: []byte(step.args)}
		m.handleEvent(uiEvent{kind: "tool", call: call})
		if step.result != "" {
			m.handleEvent(uiEvent{kind: "result", call: call, text: step.result})
		}
	}
	for _, want := range []string{"1 read · 1 search", "missing file", "go test ./...", "Running"} {
		if !strings.Contains(m.transcript, want) {
			t.Fatalf("missing %q in %s", want, m.transcript)
		}
	}
	if strings.Contains(m.transcript, "first.go") {
		t.Fatal("discovery group should start collapsed")
	}
	for range 3 {
		m.navigateActivity(-1)
	}
	m.navigateActivity(0)
	if !strings.Contains(m.transcript, "first.go") || !strings.Contains(m.transcript, "TODO") {
		t.Fatal("expanding the group must recover both calls in order")
	}
	m.toggleTool(0)
	if !strings.Contains(m.transcript, `"offset":4`) || !strings.Contains(m.transcript, "first output") {
		t.Fatal("expanding the call must reveal its exact arguments and output")
	}
	m.runCommand("/activity full")
	if strings.Contains(m.transcript, "Explored project") || !strings.Contains(m.transcript, "second output") {
		t.Fatal("full mode should show calls and output")
	}
}

func TestPlanReviewLeavesResponseInChat(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.height = 24
	m.addBlock("assistant", "Mr. Code", "Here is how the receipt calculation works.")
	draftFor(t, &m, sampleDraft)
	card, err := m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	m.specCard, m.draftReady = &card, true
	if view := m.View(); !strings.Contains(view, "receipt calculation") || !strings.Contains(view, "/plan review") {
		t.Fatalf("plan readiness hid the conversation: %s", view)
	}
	m.runCommand("/plan review")
	if view := m.View(); !strings.Contains(view, "receipt calculation") || !strings.Contains(view, "Spec ready") ||
		len(strings.Split(view, "\n")) > m.height {
		t.Fatalf("plan review replaced chat or overflowed: %s", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.planReviewOpen() || !m.planReviewReady() {
		t.Fatal("closing review should keep the draft available")
	}
}

func TestPhaseTimeIsSeparateFromTurnTime(t *testing.T) {
	m := testModel()
	m.busy, m.status = true, "Waiting for model"
	m.turnStarted = time.Now().Add(-7 * time.Minute)
	m.Update(streamMsg{kind: "text", text: "The answer is streaming"})
	view := m.View()
	for _, want := range []string{"Responding 0s", "Turn 7m0s", "The answer is streaming"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in %s", want, view)
		}
	}
}
