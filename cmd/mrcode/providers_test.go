package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

func TestProviderSettingsRestoreWithoutStoringKey(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.baseURL, m.modelName, m.apiKey = openRouterURL, "deepseek/test-model", "secret-fixture"
	for _, name := range []string{"MR_CODE_BASE_URL", "OPENAI_BASE_URL", "MR_CODE_MODEL", "OPENAI_MODEL", "MR_CODE_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY"} {
		t.Setenv(name, "")
	}
	t.Setenv("OPENROUTER_API_KEY", m.apiKey)
	if err := m.saveProvider(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(m.stateDir, "provider.json"))
	if err != nil || strings.Contains(string(data), m.apiKey) {
		t.Fatalf("invalid profile file: %q %v", data, err)
	}
	if got := m.startupProvider(); got.BaseURL != m.baseURL || got.Model != m.modelName || got.Key != m.apiKey {
		t.Fatal("saved endpoint and model did not restore with the provider environment key")
	}
	t.Setenv("MR_CODE_BASE_URL", "https://other.invalid/v1")
	if got := m.startupProvider(); got.Key != "" || got.Model != "" {
		t.Fatal("OpenRouter credentials or model leaked to another provider")
	}
}

// Each chat keeps the team it worked with: a team chosen in another chat of
// the project does not come with it when it is resumed.
func TestEachChatKeepsItsOwnTeam(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.baseURL, m.modelName, m.judgeModels = openRouterURL, "first/main", []string{"first/advisor"}
	if err := m.saveSession([]provider.Message{{Role: "user", Content: "build the shop"}}); err != nil {
		t.Fatal(err)
	}
	first := strings.TrimSuffix(filepath.Base(m.sessionPath), ".json")
	m.sessionPath, m.messages = "", nil
	m.modelName, m.judgeModels, m.coderModel = "second/main", nil, "second/coder"
	if err := m.saveSession([]provider.Message{{Role: "user", Content: "fix the site"}}); err != nil {
		t.Fatal(err)
	}
	if err := m.saveProvider(); err != nil {
		t.Fatal(err)
	}
	if err := m.resume(first); err != nil {
		t.Fatal(err)
	}
	if m.modelName != "first/main" || m.coderModel != "" || len(m.judgeModels) != 1 || m.judgeModels[0] != "first/advisor" {
		t.Fatalf("the first chat came back with another team: %s %s %v", m.modelName, m.coderModel, m.judgeModels)
	}
	t.Setenv("MR_CODE_MODEL", "launch/main")
	m.modelName = "launch/main"
	if m.useChatTeam(m.sessionPath); m.modelName != "launch/main" {
		t.Fatalf("the model set for this launch became %s", m.modelName)
	}
	t.Setenv("MR_CODE_MODEL", "")
	if got := m.startupProvider(); got.Model != "second/main" {
		t.Fatalf("a new chat in the project should start with its last team, got %s", got.Model)
	}
}

// A connected tool the owner allowed for the session runs without asking
// again, whatever it is given; another tool of the same server still asks.
func TestAConnectedToolCanBeAllowed(t *testing.T) {
	m := testModel()
	m.stateDir, m.permissionMode = t.TempDir(), "ask"
	const action = "MCP · github · create_issue"
	rules, label := ruleScope(action, `{"title":"one"}`)
	card := approvalMsg{rules: rules, tool: normalizeTool(action)}
	if !slices.Contains(card.approvalChoices(), "always") || label != "github · create_issue" {
		t.Fatalf("the card offers no lasting yes: %v %q", card.approvalChoices(), label)
	}
	if m.decide(action, `{"title":"one"}`) != "ask" {
		t.Fatal("allowed before the owner said so")
	}
	m.sessionRules = append(m.sessionRules, approvalRule{Tool: card.tool, Pattern: rules[0], Action: "allow"})
	if m.decide(action, `{"title":"two"}`) != "allow" {
		t.Fatal("the owner's yes for the session did not hold")
	}
	if m.decide("MCP · github · delete_repo", `{}`) != "ask" || m.decide("MCP · github · create", `{}`) != "ask" {
		t.Fatal("one tool's yes covered another")
	}
}

// A provider still away when the limits are asked for again says nothing new.
func TestAQuietLimitCheckStaysQuiet(t *testing.T) {
	m := testModel()
	m.checking = true
	m.Update(connectionMsg{err: errors.New("connection refused"), quiet: true})
	if m.checking || len(m.blocks) != 0 || m.apiStatus != "Setup required" {
		t.Fatalf("a quiet check spoke: %d blocks, %q", len(m.blocks), m.apiStatus)
	}
	if m.refreshLimits() != nil {
		t.Fatal("asked again with no provider")
	}
}

// /new alone starts a fresh session here; with a name it makes that folder
// beside the open project and opens it as a new project.
func TestNewStartsASessionOrAProject(t *testing.T) {
	m := testModel()
	parent := t.TempDir()
	m.root = filepath.Join(parent, "shop")
	m.stateDir = t.TempDir()
	if err := os.Mkdir(m.root, 0o755); err != nil {
		t.Fatal(err)
	}
	m.messages = []provider.Message{{Role: "user", Content: "old talk"}}
	m.runCommand("/new")
	if len(m.messages) != 0 || m.nextProject != "" {
		t.Fatal("/new did not start a fresh session here")
	}
	_, cmd := m.runCommand("/new garden")
	want, _ := filepath.EvalSymlinks(filepath.Join(parent, "garden"))
	if cmd == nil || want == "" || m.nextProject != want || m.openSession != "" {
		t.Fatalf("no new project: next=%q want=%q", m.nextProject, want)
	}
}

// Bedrock and Azure OpenAI ask for the owner's own Region or resource, and
// make the address from it; each takes its key from its own variable.
func TestCloudsTakeTheOwnersAddress(t *testing.T) {
	for _, c := range []struct{ kind, typed, want string }{
		{"bedrock", "eu-west-1", "https://bedrock-runtime.eu-west-1.amazonaws.com"},
		{"azure", "my-resource", "https://my-resource.openai.azure.com/openai/v1"},
		{"azure", "team.services.ai.azure.com", "https://team.services.ai.azure.com/openai/v1"},
		{"azure", "https://x.openai.azure.com/openai/v1", "https://x.openai.azure.com/openai/v1"},
	} {
		if got := cloudAddress(c.kind, c.typed); got != c.want || cloudOf(got+"/") != c.kind {
			t.Errorf("%s %q: %s", c.kind, c.typed, got)
		}
	}
	for _, name := range []string{"MR_CODE_BASE_URL", "MR_CODE_API_KEY"} {
		t.Setenv(name, "")
	}
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "bedrock-fixture")
	if providerEnvKey("https://bedrock-runtime.eu-west-1.amazonaws.com") != "bedrock-fixture" || providerEnvKey("https://bedrock-runtime.eu-west-1.amazonaws.com/openai/v1") != "bedrock-fixture" || providerEnvKey("https://my-resource.openai.azure.com/openai/v1") != "" {
		t.Fatal("a key went to the wrong cloud")
	}
	m := testModel()
	m.startConnection("azure", true)
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.connectionStep != 1 {
		t.Fatal("an empty resource was taken")
	}
	m.connectionInput.SetValue("my-resource")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.connectionStep != 2 || m.connectionDraft.BaseURL != "https://my-resource.openai.azure.com/openai/v1" {
		t.Fatalf("step %d, %q", m.connectionStep, m.connectionDraft.BaseURL)
	}
}

// Bedrock's Region is chosen from a list, found by its name or its city, or
// typed; then comes the key. A key kept under the older address still counts.
func TestBedrockRegionIsChosenFromAList(t *testing.T) {
	secret := secretStore
	t.Cleanup(func() { secretStore = secret })
	older := "https://bedrock-runtime.me-central-1.amazonaws.com/openai/v1"
	secretStore = func(dir, _ string, _ []byte) ([]byte, error) {
		if strings.HasSuffix(dir, endpointName(older)) {
			return json.Marshal(providerProfile{BaseURL: older, Key: "older-fixture"})
		}
		return nil, os.ErrNotExist
	}
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "")
	for typed, want := range map[string]string{
		"":              "https://bedrock-runtime.us-east-1.amazonaws.com",
		"frankfurt":     "https://bedrock-runtime.eu-central-1.amazonaws.com",
		"uae":           "https://bedrock-runtime.me-central-1.amazonaws.com",
		"xx-new-9":      "https://bedrock-runtime.xx-new-9.amazonaws.com",
		older:           older,
		"US-GOV-WEST-1": "https://bedrock-runtime.us-gov-west-1.amazonaws.com",
	} {
		made := testModel()
		m := &made
		m.stateDir = t.TempDir()
		m.startConnection("bedrock", true)
		if m.menu == nil || len(m.menu.shown()) != len(bedrockRegions) {
			t.Fatal("no list of Regions")
		}
		if typed != "" {
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(typed)})
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if m.menu != nil || m.connectionStep != 3 || m.connectionDraft.BaseURL != want {
			t.Errorf("%q: step %d, %q", typed, m.connectionStep, m.connectionDraft.BaseURL)
		}
	}
	made := testModel()
	m := &made
	m.stateDir = t.TempDir()
	if got := m.keptKey("https://bedrock-runtime.me-central-1.amazonaws.com").Key; got != "older-fixture" {
		t.Fatalf("the key kept before is asked for again: %q", got)
	}
	m.startConnection("bedrock", true)
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.menu != nil || m.connectionStep != 0 || m.connectionDraft.BaseURL != "" {
		t.Fatal("Esc did not leave the list of Regions")
	}
}

// Opening a project from another window keeps the project's own team, with
// the key brought along for the same provider; a project without a team
// takes the window's.
func TestOpeningAProjectKeepsItsOwnTeam(t *testing.T) {
	own := providerProfile{BaseURL: openRouterURL, Model: "project/main", CoderModel: "project/coder"}
	carried := &providerProfile{BaseURL: openRouterURL + "/", Model: "window/main", CoderModel: "window/coder", Key: "key-fixture"}
	got, saveIt := startTeam(own, true, carried)
	if saveIt || got.Model != "project/main" || got.CoderModel != "project/coder" || got.Key != "key-fixture" {
		t.Fatalf("the project's team was replaced or logged out: %+v %t", got, saveIt)
	}
	if got, saveIt = startTeam(providerProfile{}, false, carried); !saveIt || got.Model != "window/main" {
		t.Fatalf("a new project did not take the window's team: %+v", got)
	}
	other := providerProfile{BaseURL: "https://other.invalid/v1", Model: "other/main"}
	if got, _ = startTeam(other, true, carried); got.Key != "" {
		t.Fatal("a key went to another provider")
	}
}

// A command in the background is outside /undo, so below trusted it asks.
func TestABackgroundCommandAsks(t *testing.T) {
	m := testModel()
	m.stateDir, m.permissionMode = t.TempDir(), "auto"
	detail := "Working directory: /p\nNetwork: closed\n" + tools.BackgroundLine + "the conversation goes on\nCommand: npm run dev"
	if m.decide("run command", detail) != "ask" {
		t.Fatal("a background command went ahead without asking")
	}
	if m.decide("run command", "Working directory: /p\nNetwork: closed\nCommand: npm test") != "allow" {
		t.Fatal("an ordinary command asked at this level")
	}
}

// Bedrock lists no levels, so every level is offered at both its addresses.
func TestBedrockEffortLevels(t *testing.T) {
	for _, base := range []string{"https://bedrock-runtime.eu-west-1.amazonaws.com", "https://bedrock-runtime.eu-west-1.amazonaws.com/openai/v1"} {
		made := testModel()
		m := &made
		m.stateDir, m.baseURL = t.TempDir(), base
		m.effortMenu(openai.Model{ID: "eu.anthropic.claude-opus-5-5"})
		if m.menu == nil || len(m.menu.items) != 2+len(openai.AllEfforts) {
			t.Errorf("%s: wrong levels", base)
		}
	}
}
