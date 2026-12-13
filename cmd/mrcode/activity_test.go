package main

import (
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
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

func TestModelRetryAndFinalStopStayVisible(t *testing.T) {
	m := testModel()
	m.busy = true
	m.turnStarted = time.Now().Add(-time.Minute)
	m.Update(streamMsg{kind: "retry", text: modelRetryMessage("context", 2)})
	view := m.View()
	if !strings.Contains(view, "Retrying") || !strings.Contains(view, "Retry 2") || !strings.Contains(view, "less history") {
		t.Fatalf("retry is not visible: %s", view)
	}
	m.Update(turnDoneMsg{err: agent.ErrModelContext, taskStatus: "0/1 proven · Open"})
	view = m.View()
	if !strings.Contains(view, "Stopped · see chat") || !strings.Contains(m.transcript, "ran out of room") ||
		!strings.Contains(m.transcript, "Saved work stays available") || strings.Contains(view, "Retrying") {
		t.Fatalf("stopped run was not reported: %s", view)
	}
}

func TestAdvisorEventsKeepTheTurnStreamMoving(t *testing.T) {
	m := testModel()
	m.busy = true
	m.streamQueue = make(chan tea.Msg, 1)
	_, next := m.Update(judgeEventMsg{agent.JudgeEvent{Model: "reviewer", Kind: "start"}})
	if next == nil || m.turnPhase() != "Advisor reviewing" {
		t.Fatal("starting a review must show its phase and keep receiving events")
	}
	m.streamQueue <- judgeEventMsg{agent.JudgeEvent{Model: "reviewer", Kind: "ok", Text: "Check confirmed"}}
	_, next = m.Update(next())
	if next == nil || !strings.Contains(m.transcript, "Check confirmed") {
		t.Fatal("the review must be shown and the final turn event must still be read")
	}
	m.streamQueue <- turnDoneMsg{}
	m.Update(next())
	if m.busy {
		t.Fatal("the turn stayed busy after the advisor finished")
	}
}

func TestOrchestraShowsWhichModelActedInWhichFolder(t *testing.T) {
	m := testModel()
	m.root, m.modelName, m.coderModel = "/projects/orchestra-fixture", "provider/main", "provider/coder"
	m.busy = true
	m.Update(judgeEventMsg{agent.JudgeEvent{Role: "Coder", Model: m.coderModel, Kind: "start", Text: "Task 1"}})
	m.Update(streamMsg{kind: "tool", call: provider.ToolCall{ID: "write-1", Name: "write_file", Arguments: []byte(`{"path":"answer.txt"}`)}})
	last := &m.blocks[len(m.blocks)-1]
	if !strings.Contains(last.title, "Coder") || !strings.Contains(last.actor, "provider/coder") || !strings.Contains(last.actor, m.root) {
		t.Fatalf("missing model or folder on the edit: %+v", last)
	}
	last.open = true
	m.refreshTranscript()
	if view := m.View(); !strings.Contains(view, "Folder /projects/orchestra-fixture") || !strings.Contains(view, "provider/coder") {
		t.Fatalf("expanded edit or folder hidden from the terminal:\n%s", view)
	}
	m.Update(judgeEventMsg{agent.JudgeEvent{Role: "Main", Model: m.modelName, Kind: "verify", Text: "Checking task 1"}})
	m.Update(streamMsg{kind: "tool", call: provider.ToolCall{ID: "proof", Name: "run_command", Arguments: []byte(`{"command":"test -f answer.txt"}`)}})
	if actor := m.blocks[len(m.blocks)-1].actor; !strings.Contains(actor, "Main · provider/main") {
		t.Fatalf("verification attributed to the wrong model: %q", actor)
	}
}
