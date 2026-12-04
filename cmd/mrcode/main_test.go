package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/mohamedhajeri/mr-code/internal/provider"
)

func testModel() model {
	input := textarea.New()
	input.SetHeight(3)
	v := viewport.New(80, 20)
	return model{modelName: "test-model", root: "/tmp/project", input: input, viewport: v, width: 80, height: 24, status: "Ready", transcript: "", streamQueue: make(chan uiEvent, 8), approvalQueue: make(chan approvalMsg)}
}
func TestTUILayoutShowsProjectComposerAndStatus(t *testing.T) {
	m := testModel()
	m.transcript = m.welcome()
	m.viewport.SetContent(m.transcript)
	view := m.View()
	for _, want := range []string{"MR.CODE", "project", "test-model", "MESSAGE", "Ready", "/help", "/quit"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view lacks %q: %s", want, view)
		}
	}
}
func TestApprovalRenderedInUIAndApprovalDecisionDelivered(t *testing.T) {
	m := testModel()
	answer := make(chan bool, 1)
	m.pending = &approvalMsg{prompt: "run command\nCommand: go test ./...", answer: answer}
	view := m.View()
	if !strings.Contains(view, "APPROVAL REQUIRED") || !strings.Contains(view, "go test ./...") {
		t.Fatalf("approval not visible: %s", view)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if got := <-answer; !got {
		t.Fatal("approval was not sent")
	}
}
func TestToolAndStreamEventsAreVisibleInViewport(t *testing.T) {
	m := testModel()
	m.handleEvent(uiEvent{kind: "tool", call: provider.ToolCall{Name: "read_file", Arguments: []byte(`{"path":"README.md"}`)}})
	m.handleEvent(uiEvent{kind: "result", call: provider.ToolCall{Name: "read_file"}, text: "read contents"})
	if !strings.Contains(m.viewport.View(), "read_file") || !strings.Contains(m.viewport.View(), "read contents") {
		t.Fatalf("tool activity absent: %s", m.viewport.View())
	}
}
func TestCancelKeyCancelsActiveTurnWithoutQuitting(t *testing.T) {
	m := testModel()
	ctxCanceled := false
	m.busy = true
	m.cancelTurn = func() { ctxCanceled = true }
	got, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd != nil {
		t.Fatal("Ctrl+C should not quit while a turn is running")
	}
	if !ctxCanceled {
		t.Fatal("Ctrl+C did not cancel active turn")
	}
	if got.(*model).status != "Cancelling turn…" {
		t.Fatalf("unexpected status: %s", got.(*model).status)
	}
}
func TestNarrowTerminalViewDoesNotPanic(t *testing.T) {
	m := testModel()
	m.width = 20
	m.height = 10
	m.viewport = viewport.New(20, 3)
	_ = m.View()
}
