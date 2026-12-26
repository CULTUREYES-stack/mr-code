package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	m.input.SetValue("/sessions")
	m.Update(enter)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("earlier")})
	m.Update(enter)
	m.Update(tea.KeyMsg{Type: tea.KeyEnter}) // Open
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

func TestDeleteSavedSessionRequiresASeparateConfirmationAndKeepsProjectBlueprint(t *testing.T) {
	m := testModel()
	m.stateDir, m.root = t.TempDir(), t.TempDir()
	m.projectTrusted = true
	path := filepath.Join(m.stateDir, "session-old.json")
	for name, data := range map[string]string{
		path: `[{"role":"user","content":"old chat"}]`,
		filepath.Join(m.stateDir, "session-old.json.draft.md"): "draft plan",
		filepath.Join(m.stateDir, "session-old.json.plan"):     "locked-project-plan",
		filepath.Join(m.root, "REQUIREMENTS.md"):               "project blueprint",
	} {
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m.input.SetValue("/sessions delete session-old")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if _, err := os.Stat(path); err != nil || m.sessionDeletePending != "session-old" {
		t.Fatalf("first request should only ask confirmation: pending=%q err=%v", m.sessionDeletePending, err)
	}
	m.input.SetValue("/sessions delete session-old confirm")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	for _, name := range []string{path, filepath.Join(m.stateDir, "session-old.json.draft.md"), filepath.Join(m.stateDir, "session-old.json.plan")} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Errorf("conversation file remains %s: %v", name, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(m.root, "REQUIREMENTS.md")); err != nil || string(data) != "project blueprint" {
		t.Fatalf("project blueprint changed: %q, %v", data, err)
	}
}

func TestLockedBlueprintAndResultsSurviveProviderSwitch(t *testing.T) {
	ownSettings(t)
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	m.projectTrusted = true
	blueprint := filepath.Join(m.root, "DESIGN.md")
	rules := filepath.Join(m.root, "AGENTS.md")
	if err := os.WriteFile(blueprint, []byte(strings.Replace(fullPlan(workerBlueprint), "Plain files", "locked decision", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	m.input.SetValue("/lock DESIGN.md")
	_, judge := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(judge())
	if !m.planReviewOpen() {
		t.Fatalf("a plan from files should open the plan card: %s", m.transcript)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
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
		if !strings.Contains(system, "locked decision") || !strings.Contains(system, "- AGENTS.md (1 line, new since the last plan)") || strings.Contains(system, "current working rules") || strings.Contains(system, "unapproved edit") {
			t.Errorf("incorrect instructions: %s", system)
		}
		if request.Model == "second" {
			if len(request.Messages) < 5 || !slices.ContainsFunc(request.Messages, func(m provider.Message) bool { return m.Content == "tests passed" }) {
				t.Errorf("saved result missing: %+v", request.Messages)
			}
			fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"Resumed with prior result."}}]}`)
		} else if !slices.ContainsFunc(request.Messages, func(m provider.Message) bool { return m.Role == "tool" }) {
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
	m.reviewTools = registry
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
	reopened.reviewTools = registry
	reopened.runTurn("continue")()
	result := (<-reopened.streamQueue).(turnDoneMsg)
	if result.err != nil || result.turn.AssistantText != "Resumed with prior result." {
		t.Fatalf("resume failed: %+v", result)
	}
}

func TestNewConversationFindsProjectPlanWithoutAttachingOldSession(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	blueprint := filepath.Join(m.stateDir, "blueprint.md")
	if err := os.WriteFile(blueprint, []byte(sampleDraft), 0600); err != nil {
		t.Fatal(err)
	}
	m.sessionPath = filepath.Join(m.stateDir, "session-new.json")
	if err := os.WriteFile(m.sessionPath, []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.sessionPath+".draft.md", []byte(strings.Replace(sampleDraft, "days of the week", "weekdays", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	m.restoreSessionPlan()
	if !m.blueprintLocked || m.sessionPlan != "" || !m.planReviewReady() {
		t.Fatalf("new chat must see the project plan and retain its own draft: locked=%t sessionPlan=%q draft=%t", m.blueprintLocked, m.sessionPlan, m.planReviewReady())
	}
	client, err := openai.New(openai.Config{BaseURL: "https://example.test/v1", Model: "test-model", APIKey: "x"})
	if err != nil {
		t.Fatal(err)
	}
	m.client, m.modelName, m.baseURL = client, "test-model", "https://example.test/v1"
	if _, cmd := m.runTaskCommand("work", "/work"); cmd == nil || !m.working {
		t.Fatal("a new conversation did not start from the project's approved plan")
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
	// The plan comes with its record in MRCODE.md; no other file is written.
	root, err := os.ReadDir(to.root)
	record, _ := os.ReadFile(filepath.Join(to.root, tools.OwnRules))
	if err != nil || len(root) != 1 || !strings.HasPrefix(string(record), tools.RecordStart) || len(to.messages) != 3 || !to.blueprintLocked {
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
	m.projectTrusted, m.permissionMode = true, "auto"
	plan := m.readSpec().ID
	jobPath := filepath.Join(m.stateDir, "session-old.json")
	old := []byte(`[{"role":"user","content":"old session"}]`)
	if err := os.WriteFile(jobPath, old, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jobPath+".plan", []byte(plan), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.resume(); err != nil || m.sessionPlan != plan {
		t.Fatal("could not resume existing work", err)
	}
	m.input.SetValue("/new")
	m.updateCommandPicker()
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.sessionPlan != "" || m.sessionPath != "" || len(m.messages) != 0 || !m.blueprintLocked {
		t.Fatal("new chat lost the project blueprint or retained the old conversation")
	}
	trace := filepath.Join(m.stateDir, "trace")
	t.Setenv("GIT_TRACE", trace)
	tools, _ := agent.NewToolRegistry(m.project.Tools()...)
	m.reviewTools, _ = agent.NewToolRegistry(tools.Lookup("read_file"))
	m.agent = &agent.Agent{Tools: tools, Provider: orchestraScript(func(req provider.Request) (provider.Stream, error) {
		for _, msg := range req.Messages {
			if strings.Contains(msg.Content, "old session") {
				t.Fatal("old conversation leaked into new chat")
			}
		}
		return &scriptStream{events: []provider.Event{{TextDelta: "Hello!"}}}, nil
	})}
	cmd := m.sendMessage("hi")
	m.handleTick()
	m.queueEnter("next")
	if m.turnPhase() != "Thinking" {
		t.Fatal("a message sent during the turn changed its phase")
	}
	m.queued, m.waiting = nil, nil
	for len(m.steer) > 0 {
		<-m.steer
	}
	cmd()
	done := (<-m.streamQueue).(turnDoneMsg)
	m.Update(done)
	data, _ := os.ReadFile(jobPath)
	calls, _ := os.ReadFile(trace)
	if done.err != nil || done.turn.AssistantText != "Hello!" || m.busy || string(data) != string(old) || strings.Contains(string(calls), "rev-parse HEAD") {
		t.Fatal("chat triggered work", done.err, string(calls))
	}
	a := strings.TrimSuffix(filepath.Base(m.sessionPath), ".json")
	first := "**1. Requirements**\n- **R1** The orange file exists.\n  - **C1** WHEN the work ends THEN orange.txt exists. because: you asked for it. proof: 1\n**2. Design**\n- Plain text\n**3. Tasks**\n" + strings.ReplaceAll(strings.ReplaceAll(workerBlueprint, "      needs", "      serves: R1\n      needs"), "      needs 1\n", "      needs 1\n      takes: the file it makes\n")
	if _, n, err := m.proposedBlueprint(first, false); err != nil || n != 2 {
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
	if fresh.readSpec().ID != spec.Parse(first).ID {
		t.Fatal("locked the wrong draft")
	}
	filed, _ := filepath.Glob(filepath.Join(m.stateDir, "closed", "*", "plan.json"))
	if len(filed) != 1 || plan == fresh.readSpec().ID {
		t.Fatalf("the plan it replaced was not filed: %v", filed)
	}
}

// Picking a chat in /sessions offers Open and Remove: removing asks first, and
// removing it leaves the other chats.
func TestResumeListRemovesAChatAfterAsking(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	for _, id := range []string{"session-keep", "session-drop"} {
		if err := os.WriteFile(filepath.Join(m.stateDir, id+".json"), []byte(`[{"role":"user","content":"`+id+`"}]`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	m.runCommand("/sessions")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("drop")})
	m.Update(enter)
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(enter)
	if screen := m.View(); !strings.Contains(screen, "Remove the chat") {
		t.Fatalf("removing did not ask first: %s", screen)
	}
	if _, err := os.Stat(filepath.Join(m.stateDir, "session-drop.json")); err != nil {
		t.Fatal("the chat was removed before the answer")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m.Update(enter)
	if _, err := os.Stat(filepath.Join(m.stateDir, "session-drop.json")); err == nil {
		t.Fatal("the chat was not removed")
	}
	if _, err := os.Stat(filepath.Join(m.stateDir, "session-keep.json")); err != nil {
		t.Fatal("the other chat was removed too")
	}
}

// Mr. Code knows where to look for free APIs, MCP servers and open-source
// tools, without downloading them.
func TestHeKnowsWhereToLook(t *testing.T) {
	m := testModel()
	useHome(t.Setenv, t.TempDir())
	if err := putOwnSkills(); err != nil {
		t.Fatal(err)
	}
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	found, _ := m.skillTool().Call(context.Background(), json.RawMessage(`{"search":"a free public API for weather"}`))
	page, err := m.skillTool().Call(context.Background(), json.RawMessage(`{"name":"about-mr-code","file":"where-to-look.md"}`))
	if err != nil || !strings.Contains(found.Content, "where-to-look.md") {
		t.Errorf("a search does not lead there: %v\n%s", err, found.Content)
	}
	for _, want := range []string{"github.com/public-apis/public-apis", "github.com/punkpeye/awesome-mcp-servers", "Nothing is downloaded"} {
		if !strings.Contains(page.Content, want) {
			t.Errorf("missing %q", want)
		}
	}
}

// Another chat's task list, reply figure and refusals are not carried over.
func TestAnotherChatCarriesNothingOver(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.messages = []provider.Message{{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "t", Name: "todo_list", Arguments: json.RawMessage(`{"items":["sweep the floor"]}`)}}}}
	m.lastCachedPromptTokens, m.buildKeysNo, m.strayTold = 9, "make release", []string{"a"}
	list := func() string {
		m.blocks = nil
		m.handleTodo()
		return m.blocks[len(m.blocks)-1].body
	}
	if got := list(); !strings.Contains(got, "- [ ] 1. sweep the floor") {
		t.Fatalf("this chat's list: %s", got)
	}
	m.runCommand("/clear")
	if got := list(); strings.Contains(got, "sweep") {
		t.Fatalf("the old list is shown: %s", got)
	}
	if m.lastCachedPromptTokens != 0 || m.buildKeysNo != "" || m.strayTold != nil {
		t.Fatalf("carried over: %d %q %q", m.lastCachedPromptTokens, m.buildKeysNo, m.strayTold)
	}
}

// Files left in a plan's job folder by an older version say nothing to the
// model, and closing the work drops what was kept for it alone.
func TestClosedWorkLeavesNothingBehind(t *testing.T) {
	m, _ := specModel(t, "- [ ] **1** a\n      check: true\n")
	job := filepath.Join(m.stateDir, "jobs", m.readSpec().ID)
	failed := filepath.Join(m.stateDir, "failed", "x.json")
	for _, path := range []string{filepath.Join(job, "decisions"), failed} {
		if err := writeState(path, []byte("use the old server"), false); err != nil {
			t.Fatal(err)
		}
	}
	note, _, err := m.turnInstructions(context.Background(), nil, true)
	if err != nil || !strings.Contains(note, "Locked blueprint") || strings.Contains(note, "use the old server") {
		t.Fatalf("instructions: %v\n%s", err, note)
	}
	m.buildKeysNo = "make release"
	if err := m.closePlan("replaced by a newly approved plan"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(failed); err != nil || m.buildKeysNo == "" {
		t.Fatalf("a revised plan keeps them: %v %q", err, m.buildKeysNo)
	}
	if err := os.WriteFile(filepath.Join(m.stateDir, "blueprint.md"), []byte("- [ ] **1** b\n      check: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(m.stateDir, "jobs", m.readSpec().ID, "scope-pending")
	if err := writeState(pending, []byte("x"), false); err != nil {
		t.Fatal(err)
	}
	if err := m.closePlan("unlocked by the owner"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Fatalf("an older version's scope-pending stays: %v", err)
	}
	if _, err := os.Stat(failed); !os.IsNotExist(err) || m.buildKeysNo != "" {
		t.Fatalf("left behind: %v %q", err, m.buildKeysNo)
	}
}
