package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// /export writes the chat's words and steps to the file named; /hooks says
// which moments have a hook.
func TestExportAndHooks(t *testing.T) {
	m := testModel()
	m.root = t.TempDir()
	m.addBlock("user", "You", "fix the receipts")
	m.addBlock("assistant", "Mr. Code", "Done: receipts add up.")
	out := filepath.Join(t.TempDir(), "chat.md")
	if said := m.exportChat(out); !strings.HasPrefix(said, "Saved: ") {
		t.Fatal(said)
	}
	data, err := os.ReadFile(out)
	if err != nil || !strings.Contains(string(data), "fix the receipts") || !strings.Contains(string(data), "receipts add up") {
		t.Fatalf("export lost the chat: %v %s", err, data)
	}
	if said := m.exportChat(out); !strings.HasPrefix(said, "Not saved") {
		t.Fatalf("export replaced a file: %q", said)
	}
	if err := os.MkdirAll(filepath.Join(m.root, ".mrcode", "hooks"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.root, ".mrcode", "hooks", "stop"), []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	text := m.hooksText()
	if !strings.Contains(text, "stop     set · does not run: the project's own files are not in use") || !strings.Contains(text, "start    not set") {
		t.Fatalf("hooks list is wrong:\n%s", text)
	}
}

// /effort is kept for every project and can be given back to each model;
// /add-dir lets a folder be read without asking; /loop needs a time and words.
func TestEffortAddDirAndLoop(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	defer openai.SetEffort("")
	if said := m.setEffort("turbo"); openai.CurrentEffort() != "" || !strings.Contains(said, "Choose") {
		t.Fatalf("a level a provider refuses was taken: %q", said)
	}
	if said := m.setEffort("high"); openai.CurrentEffort() != "high" || !strings.Contains(said, "in this project") {
		t.Fatalf("effort not set: %q", said)
	}
	openai.SetEffort("")
	m.loadEffort()
	if openai.CurrentEffort() != "high" {
		t.Fatal("effort was not kept for the project")
	}
	other := testModel()
	other.stateDir = t.TempDir()
	other.loadEffort()
	if openai.CurrentEffort() != "" {
		t.Fatal("another project took this project's effort")
	}
	m.setEffort("default")
	m.loadEffort()
	if openai.CurrentEffort() != "" {
		t.Fatal("default did not give effort back to the model")
	}
	project, err := tools.NewProject(m.root, func(context.Context, string, string) (bool, error) { return false, nil })
	if err != nil {
		t.Fatal(err)
	}
	m.project = project
	folder := t.TempDir()
	if said := m.handleAddDir(folder); !strings.HasPrefix(said, "Added") || !project.Added(filepath.Join(folder, "a.txt")) {
		t.Fatalf("folder not added: %q", said)
	}
	if project.Added(filepath.Join(t.TempDir(), "b.txt")) {
		t.Fatal("a folder not added reads without asking")
	}
	m.handleAddDir("remove " + folder)
	if project.Added(filepath.Join(folder, "a.txt")) {
		t.Fatal("a removed folder still reads without asking")
	}

	if cmd := m.handleLoop("5m"); cmd != nil || m.loopPrompt != "" {
		t.Fatal("a loop without words started")
	}
	if cmd := m.handleLoop("check the deploy"); cmd != nil || m.loopPrompt != "" {
		t.Fatal("a loop without a time started")
	}
	if cmd := m.handleLoop("5m check the deploy"); cmd == nil || m.loopPrompt != "check the deploy" || m.loopEvery != 5*time.Minute {
		t.Fatal("the loop did not start")
	}
	m.sessionPath = "another chat"
	if m.loopTick(loopTickMsg{m.loopGen}) != nil || m.loopPrompt != "" {
		t.Fatal("the loop went on in another chat")
	}
	m.sessionPath = ""
	m.handleLoop("5m check the deploy")
	gen := m.loopGen
	m.handleLoop("stop")
	if m.loopTick(loopTickMsg{gen}) != nil {
		t.Fatal("a stopped loop sent again")
	}
}

// Choosing a model that thinks offers its effort; one that does not gives
// the effort back to the model.
func TestEffortComesWithTheModel(t *testing.T) {
	defer openai.SetEffort("")
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	own := openai.Model{ID: "x/thinker", Reasoning: &openai.Reasoning{Listed: true, Efforts: []string{"max", "high", "low"}, Default: "max"}}
	m.effortMenu(own)
	if m.menu == nil || !strings.Contains(m.menu.title, "its own levels") {
		t.Fatal("no effort choice for a model with its own levels")
	}
	var labels []string
	for _, item := range m.menu.items {
		labels = append(labels, item.label)
	}
	if strings.Join(strings.Fields(strings.Join(labels, " ")), ",") != "default,own,low,high,max" || m.menu.items[1].detail != "the model's own, always: max" {
		t.Fatalf("not the model's own levels: %v %q", labels, m.menu.items[0].detail)
	}
	m.menu.items[4].pick(&m)
	if openai.CurrentEffort() != "max" {
		t.Fatal("the chosen effort was not set")
	}
	// A model that does not take the level set gives it back to the model.
	m.menu = nil
	m.effortMenu(openai.Model{ID: "x/other", Reasoning: &openai.Reasoning{Listed: true, Efforts: []string{"high", "low"}}})
	if openai.CurrentEffort() != "" || m.menu == nil {
		t.Fatal("a level the model does not take was kept")
	}
	// A model with no choice of effort shows none.
	m.menu = nil
	m.effortMenu(openai.Model{ID: "x/plain", Supports: []string{"tools"}})
	if m.menu != nil {
		t.Fatal("a model with no choice of effort was offered one")
	}
	// A provider whose list says nothing: every level there is, said as such.
	m.baseURL = "https://api.together.ai/v1"
	m.effortMenu(openai.Model{ID: "x/silent"})
	if m.menu == nil || len(m.menu.items) != 9 || !strings.Contains(m.menu.title, "does not list its levels") {
		t.Fatalf("a silent provider's levels: %+v", m.menu)
	}
}

// A loop begun before the chat's first save goes on in that chat, and says so
// when another chat ends it.
func TestALoopStaysWithItsNewChat(t *testing.T) {
	m, _ := workerModel(t, "")
	m.sessionPath = ""
	m.handleLoop("5m check the deploy")
	if err := m.saveSession([]provider.Message{{Role: "user", Content: "hello"}}); err != nil {
		t.Fatal(err)
	}
	m.busy = true
	if m.loopTick(loopTickMsg{m.loopGen}) == nil || m.loopPrompt == "" {
		t.Fatal("the loop ended with the chat's first save")
	}
	m.sessionPath = "another.json"
	if m.loopTick(loopTickMsg{m.loopGen}) != nil || !strings.Contains(m.blocks[len(m.blocks)-1].body, "check the deploy") {
		t.Fatal("it ended in silence")
	}
}

// Each command does what its line in the list says when it is typed.
func TestCommandsAsTyped(t *testing.T) {
	ownSettings(t)
	m, root := workerModel(t, "")
	m.project.ApproveCommand = approveAll
	m.width, m.height = 100, 40
	m.messages = []provider.Message{{Role: "user", Content: "fix the receipts"}, {Role: "assistant", Content: "Done."}}
	if err := m.saveSession(m.messages); err != nil {
		t.Fatal(err)
	}
	typed := func(text string, wants ...string) tea.Cmd {
		t.Helper()
		m.menu, m.blocks = nil, nil
		_, cmd := m.runCommand(text)
		shown := m.status + "\n"
		for _, b := range m.blocks {
			shown += b.title + "\n" + b.body + "\n"
		}
		if m.menu != nil {
			shown += m.menu.title + "\n"
			for _, item := range m.menu.items {
				shown += item.label + " " + item.detail + "\n"
			}
		}
		for _, want := range wants {
			if !strings.Contains(shown, want) {
				t.Errorf("%s does not say %q:\n%s", text, want, shown)
			}
		}
		return cmd
	}
	// With no model each says what is missing, and nothing runs.
	for _, text := range []string{"/discuss the receipts", "/goal receipts add up", "/recap", "/init", "/security-review", "/helper other do it"} {
		if typed(text, "/connect"); m.busy {
			t.Errorf("%s runs without a model", text)
		}
	}
	typed("/start", "Where things stand")
	typed("/context", root, "Saved messages in context: 2")
	typed("/remember", "Connect a provider first")
	typed("/stop", "Nothing is running")
	typed("/close", "No plan is open")
	typed("/hooks", "not set", "Add one")
	typed("/alerts", "Alerts when work finishes")
	typed("/plugins", "Plugins")
	typed("/effort high", "high")
	typed("/route", "Which company answers", "fastest")
	typed("/add-dir "+t.TempDir(), "Added: ")
	if typed("/loop 10m check it", "Every 10m0s", "check it") == nil {
		t.Error("/loop never comes round")
	}
	typed("/loop stop", "Stopped")
	typed("/tui", "Applied on next launch")
	if typed("/changelog", "Reading the releases") == nil {
		t.Error("/changelog reads nothing")
	}
	typed("/handoff")
	if before := m.sessionPath; true {
		if typed("/fork"); m.sessionPath == before || !fileReadable(before) {
			t.Error("/fork made no chat of its own, or lost the first")
		}
	}
	defer openai.SetEffort("")

	// With one, each starts the turn it promises.
	m.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "test-model"})
	m.modelName, m.apiKey = "test-model", "test-key"
	for text, reviewing := range map[string]bool{"/discuss the receipts": false, "/goal receipts add up": false, "/init": true, "/security-review": true, "/security-review all": true, "/helper other do it": false} {
		m.busy, m.reviewing = false, false
		if typed(text) == nil || !m.busy || m.reviewing != reviewing {
			t.Errorf("%s: busy %v, read only %v", text, m.busy, m.reviewing)
		}
	}
	m.busy, m.reviewing, m.initing = false, false, false
	typed("/security-review everything", "/security-review all")
	stopped := false
	m.cancelTurn = func() { stopped = true }
	if typed("/stop", "Cancelling"); !stopped {
		t.Error("/stop stopped nothing")
	}
	m.cancelTurn = nil

	m, _ = workerModel(t, fullPlan(twoTasks))
	m.width, m.height = 100, 40
	typed("/close", "Not every check has passed yet")
	if typed("/unlock", "filed with its proof"); m.readSpec().ID != "" {
		t.Error("/unlock left the plan open")
	}
}

// The doctor begins with what needs mending and how; the facts follow.
func TestTheDoctorSaysWhatToMend(t *testing.T) {
	ownSettings(t)
	m, root := workerModel(t, "")
	if said := m.doctorReport(); !strings.HasPrefix(said, "To mend\n") || !strings.Contains(said, "No model is connected. /connect") {
		t.Fatal(said)
	}
	m.client, _ = openai.New(openai.Config{BaseURL: "http://127.0.0.1", Model: "local"})
	m.baseURL, m.modelName, m.apiStatus = "http://127.0.0.1", "local", "Connected"
	if said := m.doctorReport(); strings.Contains(said, "/connect") {
		t.Fatalf("a connected model is called missing:\n%s", said)
	}
	writeTree(t, root, map[string]string{"MRCODE.md": "Use tabs.\n"})
	if said := m.doctorReport(); !strings.Contains(said, "own rules are not in use. /trust") {
		t.Fatal(said)
	}
	out := runProgram(t, root, localModel(t, func(int, string) []frame { return saysText("x") }), nil, "doctor")
	if out.code != 0 || strings.Contains(out.stdout, "No model is connected") || !strings.Contains(out.stdout, "not tried here") {
		t.Fatalf("%+v", out)
	}
}

// Choosing a model says what its provider gives it, and where the owner sets
// their own; a level only this model has can be typed too.
func TestAChosenModelSaysItsProvidersLimits(t *testing.T) {
	defer openai.SetEffort("")
	m := testModel()
	m.stateDir = t.TempDir()
	entry := openai.Model{ID: "x/big", ContextLength: 1000000, MaxOutput: 128000, Reasoning: &openai.Reasoning{Listed: true, Efforts: []string{"low", "ultra"}}}
	entry.Pricing.Prompt, entry.Pricing.Completion = "0.000004", "0.00002"
	m.useCatalog([]openai.Model{entry, {ID: "x/silent"}})
	m.selectModel("x/big")
	if said := m.blocks[len(m.blocks)-1].body; !strings.Contains(said, "From its provider: 1,000,000 tokens of memory · replies up to 128,000 · $4 in / $20 out per 1M.") || !strings.Contains(said, "/settings") {
		t.Fatal(said)
	}
	if said := m.setEffort("ultra"); openai.CurrentEffort() != "ultra" {
		t.Fatal(said)
	}
	if said := m.setEffort("medium"); !strings.Contains(said, "Choose low, ultra, own or default") {
		t.Fatal(said)
	}
	m.selectModel("x/silent")
	if said := m.blocks[len(m.blocks)-1].body; !strings.Contains(said, "lists no limits") {
		t.Fatal(said)
	}
}

// So does choosing a team member, also one at another provider.
func TestAChosenMemberSaysItsProvidersLimits(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	here := openai.Model{ID: "x/here", ContextLength: 200000}
	m.useCatalog([]openai.Model{here})
	away := openai.Model{ID: "y/away", ContextLength: 1000000}
	away.Pricing.Prompt, away.Pricing.Completion = "0.000004", "0.00002"
	m.placeMember("y/away", "https://other.example/v1", "", away)
	if said := m.memberGives("x/here"); !strings.Contains(said, "200,000 tokens of memory") || !strings.Contains(said, "/settings") {
		t.Error(said)
	}
	if said := m.memberGives("y/away"); !strings.Contains(said, "1,000,000 tokens of memory · $4 in / $20 out per 1M.") {
		t.Error(said)
	}
	if said := m.memberGives("z/unknown"); said != "" {
		t.Error(said)
	}
}

// Nothing changes in the turn that sent a card; a card from before does not
// hold what the owner asks for now.
func TestASentCardHoldsTheRestOfItsTurn(t *testing.T) {
	m, _ := workerModel(t, "")
	change := provider.ToolCall{Name: "write_file", Arguments: json.RawMessage(`{"path":"a.txt","content":"x"}`)}
	send := func(text string) {
		if err := writeState(m.beginPath("study.draft.md"), []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}
	turn := func() (*agent.Agent, func()) {
		work := &agent.Agent{}
		return work, m.holdWhileChanging(work)
	}
	work, done := turn()
	if err := work.BeforeTool(t.Context(), change); err != nil {
		t.Fatal(err)
	}
	send("# A study\n")
	if err := work.BeforeTool(t.Context(), change); err == nil || !strings.Contains(err.Error(), "waits for the owner") {
		t.Fatalf("a change went on while its card waits: %v", err)
	}
	for _, look := range []string{"read_file", "run_command"} {
		if err := work.BeforeTool(t.Context(), provider.ToolCall{Name: look}); err != nil {
			t.Fatal(err)
		}
	}
	done()
	work, done = turn()
	defer done()
	if err := work.BeforeTool(t.Context(), change); err != nil {
		t.Fatalf("the owner's own ask was held by an older card: %v", err)
	}
}
