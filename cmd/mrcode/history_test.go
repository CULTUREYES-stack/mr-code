package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

func TestSearchConversationFindsOlderPlanAndOwnerDecisions(t *testing.T) {
	messages := []provider.Message{
		{Role: "user", Content: "For the garden project, keep the locked blueprint and require proof for every task."},
		{Role: "assistant", Content: "I will have the main orchestrate, advisors advise, and the coder edit."},
		{Role: "user", Content: "who are you?"},
	}
	tool := conversationSearchTool(func() []provider.Message { return messages }, t.TempDir(), func() string { return "" }, nil)
	result, err := tool.Call(context.Background(), json.RawMessage(`{"query":"garden blueprint"}`))
	if err != nil || !strings.Contains(result.Content, "locked blueprint") || !strings.Contains(result.Content, "Message 1 (user)") {
		t.Fatalf("older decision was not retrievable: %+v, %v", result, err)
	}
}

type conversationHistoryProvider struct {
	t     *testing.T
	round int
}

func (p *conversationHistoryProvider) Stream(_ context.Context, request provider.Request) (provider.Stream, error) {
	if p.round == 0 {
		found := false
		for _, tool := range request.Tools {
			found = found || tool.Name == "search_conversation"
		}
		if !found {
			p.t.Fatal("conversation search was not offered to the model")
		}
		p.round++
		return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "history", Name: "search_conversation", Arguments: json.RawMessage(`{"query":"garden blueprint"}`)}}}}}, nil
	}
	for _, message := range request.Messages {
		if message.Role == "tool" && message.ToolCallID == "history" {
			if !strings.Contains(message.Content, "locked blueprint") {
				p.t.Fatalf("saved decision did not reach the model: %s", message.Content)
			}
			p.round++
			return &scriptStream{events: []provider.Event{{TextDelta: "We agreed to keep the garden blueprint and prove every task."}}}, nil
		}
	}
	return nil, fmt.Errorf("conversation search result was missing from the next model request")
}

func TestRunTurnActuallyUsesSavedConversationSearch(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	oldMessages := []provider.Message{
		{Role: "user", Content: "For the garden project, keep the locked blueprint and prove every task."},
		{Role: "assistant", Content: "Agreed. The blueprint remains the project contract."},
	}
	data, err := json.Marshal(oldMessages)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.stateDir, "session-older.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	tool := conversationSearchTool(func() []provider.Message { return m.messages }, m.stateDir, func() string { return m.sessionPath }, nil)
	registry, err := agent.NewToolRegistry(tool)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools = registry
	m.agent = &agent.Agent{Provider: &conversationHistoryProvider{t: t}, Tools: registry}
	m.runTurn("what did we agree?", "discuss")()
	for {
		message := <-m.streamQueue
		if done, ok := message.(turnDoneMsg); ok {
			if done.err != nil || !strings.Contains(done.turn.AssistantText, "blueprint") {
				t.Fatalf("conversation lookup did not complete: %+v", done)
			}
			return
		}
	}
}

func TestLockedBlueprintIsIncludedWithoutConversationPlanLink(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	m.blueprintLocked, m.projectTrusted = true, false
	blueprint := "- [ ] **1** Prove the whole project\n  touches: engine.go\n  scope: complete project\n  check: git hash-object engine.go\n"
	if err := os.WriteFile(filepath.Join(m.stateDir, "blueprint.md"), []byte(blueprint), 0600); err != nil {
		t.Fatal(err)
	}
	instructions, job, err := m.turnInstructions(context.Background(), nil, false)
	if err != nil || job == nil || !strings.Contains(instructions, "Prove the whole project") {
		t.Fatalf("project plan not available to a session without a sidecar link: job=%v err=%v", job, err)
	}
}
