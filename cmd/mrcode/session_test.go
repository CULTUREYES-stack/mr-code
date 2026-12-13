package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

func TestSessionPickerOpensTheSelectedConversation(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	base := time.Now()
	for index, id := range []string{"session-earlier", "session-later"} {
		path := filepath.Join(m.stateDir, id+".json")
		if err := os.WriteFile(path, []byte(`[{"role":"user","content":"`+id+`"}]`), 0600); err != nil {
			t.Fatal(err)
		}
		updated := base.Add(time.Duration(index) * time.Second)
		if err := os.Chtimes(path, updated, updated); err != nil {
			t.Fatal(err)
		}
	}
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	m.input.SetValue("/resume latest")
	m.Update(enter)
	if len(m.messages) != 1 || m.messages[0].Content != "session-later" {
		t.Fatal("resume did not open the latest saved conversation")
	}
	m.input.SetValue("/new")
	m.Update(enter)
	if m.sessionPath != "" || len(m.messages) != 0 {
		t.Fatal("new conversation retained the old history")
	}
	m.input.SetValue("/resume")
	m.Update(enter)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("earlier")})
	m.Update(enter)
	if m.modelPickerStage != 0 || m.sessionPath != filepath.Join(m.stateDir, "session-earlier.json") ||
		len(m.messages) != 1 || m.messages[0].Content != "session-earlier" {
		t.Fatalf("wrong session opened: %s %+v", m.sessionPath, m.messages)
	}
	stale := testModel()
	stale.stateDir = m.stateDir
	if err := stale.resume("session-earlier"); err != nil {
		t.Fatal(err)
	}
	if err := m.saveSession(append(m.messages, provider.Message{Role: "assistant", Content: "continued"})); err != nil {
		t.Fatal(err)
	}
	if err := stale.saveSession(append(stale.messages, provider.Message{Role: "user", Content: "stale turn"})); err == nil {
		t.Fatal("a stale terminal overwrote a newer continuation")
	}
	if err := stale.resume("session-earlier"); err != nil {
		t.Fatal(err)
	}
	sessions, err := stale.savedSessions()
	if err != nil || len(sessions) != 2 || len(stale.messages) != 2 || stale.messages[1].Content != "continued" {
		t.Fatalf("continuation changed the session identity or history: %+v, %+v, %v", sessions, stale.messages, err)
	}

}

func TestLockedBlueprintAndResultsSurviveProviderSwitch(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	m.projectTrusted = true
	blueprint := filepath.Join(m.root, "DESIGN.md")
	rules := filepath.Join(m.root, "AGENTS.md")
	if err := os.WriteFile(blueprint, []byte("locked decision"), 0600); err != nil {
		t.Fatal(err)
	}
	m.input.SetValue("/lock DESIGN.md")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.blueprintLocked {
		t.Fatalf("lock failed: %s", m.transcript)
	}
	for path, content := range map[string]string{blueprint: "unapproved edit", rules: "current working rules"} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	registry, err := agent.NewToolRegistry(agent.ToolFunc{ToolSpec: provider.ToolSpec{Name: "read_file", Parameters: map[string]string{"type": "object"}}, Run: func(context.Context, json.RawMessage) (agent.ToolResult, error) {
		return agent.ToolResult{Content: "tests passed"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model    string
			Messages []provider.Message
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		system := request.Messages[0].Content
		if !strings.Contains(system, "locked decision") || !strings.Contains(system, "current working rules") || strings.Contains(system, "unapproved edit") {
			t.Errorf("incorrect instructions: %s", system)
		}
		if request.Model == "second" {
			if len(request.Messages) < 5 || request.Messages[3].Content != "tests passed" {
				t.Errorf("saved result missing: %+v", request.Messages)
			}
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"Resumed with prior result."}}]}`)
		} else if len(request.Messages) == 2 {
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"check-1","function":{"name":"read_file","arguments":"{}"}}]}}]}`)
		} else {
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"Verified."}}]}`)
		}
		fmt.Fprintln(w, "data: [DONE]")
	}))
	defer server.Close()
	first, err := openai.New(openai.Config{BaseURL: server.URL, Model: "first"})
	if err != nil {
		t.Fatal(err)
	}
	m.agent = &agent.Agent{Provider: first, Tools: registry}
	m.runTurn("run checks")()
	if result := (<-m.streamQueue).(turnDoneMsg); result.err != nil {
		t.Fatal(result.err)
	}

	reopened := testModel()
	reopened.root, reopened.stateDir = m.root, m.stateDir
	reopened.projectTrusted = m.projectTrusted
	if err := reopened.resume(); err != nil {
		t.Fatal(err)
	}
	if len(reopened.messages) != 4 || reopened.messages[2].Content != "tests passed" {
		t.Fatalf("reopened session lacks verification: %+v", reopened.messages)
	}
	second, err := openai.New(openai.Config{BaseURL: server.URL, Model: "second"})
	if err != nil {
		t.Fatal(err)
	}
	reopened.agent = &agent.Agent{Provider: second, Tools: registry}
	reopened.runTurn("continue")()
	result := (<-reopened.streamQueue).(turnDoneMsg)
	if result.err != nil || result.turn.AssistantText != "Resumed with prior result." {
		t.Fatalf("resume failed: %+v", result)
	}
}

func TestReviewModelUsesTheSameBlueprintAndReadOnlyTools(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	for _, args := range [][]string{{"init"}, {"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-m", "Initial"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = m.root
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	if err := os.WriteFile(filepath.Join(m.stateDir, "blueprint.md"), []byte("locked release criteria"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{
		"new file.txt": "new work under review\n", ".gitignore": "secret.txt\n", "secret.txt": "ignored content\n",
	} {
		if err := os.WriteFile(filepath.Join(m.root, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	diff, err := m.projectDiff(context.Background())
	if err != nil || !strings.Contains(diff, "+new work under review") || strings.Contains(diff, "ignored content") {
		t.Fatalf("wrong project diff: %q, %v", diff, err)
	}
	type modelRequest struct {
		Model    string
		Messages []provider.Message
		Tools    []struct{ Function struct{ Name string } }
	}
	requests := make(chan modelRequest, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request modelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		select {
		case requests <- request:
		case <-r.Context().Done():
			return
		}
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"I reviewed the project."}}]}`)
		fmt.Fprintln(w, "data: [DONE]")
	}))
	defer server.Close()
	m.sessionPlan = m.readSpec().ID
	m.baseURL = server.URL
	m.client, err = openai.New(openai.Config{BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	m.project, err = tools.NewProject(m.root, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.agent = &agent.Agent{Provider: m.client, Model: m.modelName}
	m.agent.Tools, err = agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, err = agent.NewToolRegistry()
	if err != nil {
		t.Fatal(err)
	}
	m.input.SetValue("/model review reviewer")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	data, err := os.ReadFile(filepath.Join(m.stateDir, "provider.json"))
	var saved providerProfile
	if err != nil || json.Unmarshal(data, &saved) != nil || saved.ReviewModel != "reviewer" || saved.BaseURL != server.URL {
		t.Fatalf("review route was not saved for its provider: %+v, %v", saved, err)
	}
	for _, review := range []bool{false, true} {
		m.reviewing = review
		m.runTurn("check this project")()
		if result := (<-m.streamQueue).(turnDoneMsg); result.err != nil {
			t.Fatal(result.err)
		}
	}
	build, review := <-requests, <-requests
	if build.Model != m.modelName || review.Model != "reviewer" || len(build.Tools) == 0 || len(review.Tools) != 0 ||
		len(build.Messages) == 0 || len(review.Messages) == 0 ||
		!strings.Contains(build.Messages[0].Content, "locked release criteria") ||
		!strings.Contains(review.Messages[0].Content, "locked release criteria") ||
		!strings.Contains(review.Messages[len(review.Messages)-1].Content, "+new work under review") {
		t.Fatalf("unexpected requests: build %+v, review %+v", build, review)
	}
}

func TestHandoffTransfersContextWithoutApplyingFiles(t *testing.T) {
	from, to := testModel(), testModel()
	from.root, from.stateDir = t.TempDir(), t.TempDir()
	to.root, to.stateDir = t.TempDir(), t.TempDir()
	from.messages = []provider.Message{{Role: "user", Content: "Finish the work"}, {Role: "assistant", Content: "Checks completed"}}
	from.project, _ = tools.NewProject(from.root, nil)
	to.project, _ = tools.NewProject(to.root, nil)
	if err := writeState(filepath.Join(from.stateDir, "blueprint.md"), []byte("locked decision"), true); err != nil {
		t.Fatal(err)
	}
	from.sessionPlan = from.readSpec().ID
	if _, err := from.exportHandoff(); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(from.stateDir, "handoff-*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one handoff: %v %v", files, err)
	}
	if _, err := to.importHandoff(files[0]); err != nil {
		t.Fatal(err)
	}
	root, err := os.ReadDir(to.root)
	if err != nil || len(root) != 0 || len(to.messages) != 3 || !to.blueprintLocked {
		t.Fatalf("unexpected import state: %v %v %+v", root, err, to.messages)
	}
	if err := writeState(filepath.Join(to.stateDir, "blueprint.md"), []byte("other decisions"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := to.importHandoff(files[0]); err == nil {
		t.Fatal("import replaced the destination's locked blueprint")
	}
}

func TestNewChatIsolatedFromProjectAndOtherDrafts(t *testing.T) {
	m, root := workerModel(t, workerBlueprint)
	m.projectTrusted, m.autoMode = true, true
	plan := m.readSpec().ID
	jobPath := filepath.Join(m.stateDir, "session-job-"+plan+".json")
	old := []byte(`[{"role":"user","content":"old session"}]`)
	if err := os.WriteFile(jobPath, old, 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.resume(); err != nil || m.sessionPlan != plan {
		t.Fatal("could not resume existing work", err)
	}
	m.input.SetValue("/new")
	m.updateCommandPicker()
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.sessionPlan != "" || m.sessionPath != "" || len(m.messages) != 0 || strings.Contains(m.View(), "Plan locked") {
		t.Fatal("chat retained the old plan")
	}
	trace := filepath.Join(m.stateDir, "trace")
	t.Setenv("GIT_TRACE", trace)
	tools, _ := agent.NewToolRegistry(m.project.Tools()...)
	m.reviewTools, _ = agent.NewToolRegistry(tools.Lookup("read_file"))
	m.agent = &agent.Agent{Tools: tools, Provider: orchestraScript(func(req provider.Request) (provider.Stream, error) {
		for _, msg := range req.Messages {
			if strings.Contains(msg.Content, "old session") || strings.Contains(msg.Content, "test -f a.txt") {
				t.Fatal("old work leaked into new chat")
			}
		}
		for _, tool := range req.Tools {
			if projectChange(provider.ToolCall{Name: tool.Name}) {
				t.Fatal("new chat has work tools", tool.Name)
			}
		}
		return &scriptStream{events: []provider.Event{{TextDelta: "Hello!"}}}, nil
	})}
	cmd := m.sendMessage("hi")
	m.handleTick()
	m.queueEnter("next")
	if m.turnPhase() != "Thinking" {
		t.Fatal("queue changed turn phase")
	}
	m.queued = nil
	cmd()
	done := (<-m.streamQueue).(turnDoneMsg)
	m.Update(done)
	data, _ := os.ReadFile(jobPath)
	calls, _ := os.ReadFile(trace)
	if done.err != nil || done.turn.AssistantText != "Hello!" || m.busy || string(data) != string(old) || strings.Contains(string(calls), "rev-parse HEAD") {
		t.Fatal("chat triggered work", done.err, string(calls))
	}
	a := strings.TrimSuffix(filepath.Base(m.sessionPath), ".json")
	first := "**1. Objective**\nCreate the orange file.\n**2. Decisions taken**\n- Plain text\n**3. Tasks**\n" + workerBlueprint
	if _, n, err := proposedBlueprint(first, false); err != nil || n != 2 {
		t.Fatal("missed live model's bold headings", err)
	}
	draftFor(t, m, first)
	m.runCommand("/plan review")
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.initTabs()
	m.newTab()
	if m.planReviewReady() {
		t.Fatal("draft crossed tabs")
	}
	draftFor(t, m, sampleDraft)
	m.switchTab(0)
	if !m.planReviewReady() || string(m.specCard.blueprint) != first {
		t.Fatal("tab lost its draft")
	}
	fresh := testModel()
	fresh.root, fresh.stateDir = root, m.stateDir
	if err := fresh.resume(a); err != nil || !fresh.planReviewReady() || string(fresh.specCard.blueprint) != first {
		t.Fatal("resume loaded another draft", err)
	}
	fresh.runCommand("/lock draft")
	if fresh.readSpec().ID != plan {
		t.Fatal("another session replaced an approved plan")
	}
	fresh.runCommand("/unlock")
	fresh.runCommand("/lock draft")
	if fresh.readSpec().ID != blueprintHash(first) {
		t.Fatal("locked the wrong draft")
	}
}
