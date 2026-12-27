package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// modelAtFirst works at first.test with a team; lists answers every other
// provider's list.
func modelAtFirst(t *testing.T) (*model, *string) {
	t.Helper()
	for _, name := range []string{"OPENAI_API_KEY", "OPENROUTER_API_KEY", "ANTHROPIC_API_KEY", "TOGETHER_API_KEY", "GROQ_API_KEY", "REQUESTY_API_KEY", "AWS_BEARER_TOKEN_BEDROCK", "AZURE_OPENAI_API_KEY", "MR_CODE_API_KEY", "MR_CODE_BASE_URL", "OPENAI_BASE_URL", "MR_CODE_MODEL", "OPENAI_MODEL"} {
		t.Setenv(name, "")
	}
	list := `{"data":[{"id":"new/main","context_length":100000},{"id":"new/other","context_length":100000}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if list == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if list == "refused" {
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, list)
	}))
	t.Cleanup(server.Close)
	real := pickerProviders
	t.Cleanup(func() { pickerProviders = real })
	pickerProviders = append([]pickerProvider(nil), real...)
	for i := range pickerProviders {
		if pickerProviders[i].endpoint != "" {
			pickerProviders[i].endpoint = server.URL + "/" + pickerProviders[i].id
		}
	}
	made := testModel()
	m := &made
	m.width, m.height, m.stateDir, m.root = 100, 40, t.TempDir(), t.TempDir()
	m.agent = &agent.Agent{}
	m.baseURL, m.modelName, m.apiKey = "https://first.test/v1", "old/main", "first-test-value"
	m.coderModel, m.judgeModels = "old/coder", []string{"old/advisor"}
	m.providerKeys = map[string]string{}
	m.client, _ = openai.New(openai.Config{BaseURL: m.baseURL, APIKey: m.apiKey, Model: m.modelName})
	m.modelCatalog, m.models, m.catalogUpdated = []openai.Model{{ID: "old/main"}}, []string{"old/main"}, time.Now()
	if err := m.saveProvider(); err != nil {
		t.Fatal(err)
	}
	return m, &list
}

// answer runs the provider checks a command started, and nothing else.
func answer(m *model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		switch msg := msg.(type) {
		case tea.BatchMsg:
			for _, next := range msg {
				answer(m, next)
			}
		case connectionMsg:
			_, next := m.Update(msg)
			answer(m, next)
		}
	case <-time.After(3 * time.Second):
		panic("a command of the test did not end in 3 seconds")
	}
}

func press(m *model, keys ...tea.KeyType) {
	for _, key := range keys {
		_, cmd := m.Update(tea.KeyMsg{Type: key})
		answer(m, cmd)
	}
}

func savedMain(t *testing.T, m *model) providerProfile {
	t.Helper()
	var saved providerProfile
	data, err := os.ReadFile(filepath.Join(m.settingsDir(), "provider.json"))
	if err != nil || json.Unmarshal(data, &saved) != nil {
		t.Fatalf("saved provider: %v", err)
	}
	return saved
}

// choose opens a provider from the picker, with a key kept for it.
func choose(t *testing.T, m *model, id string) pickerProvider {
	t.Helper()
	for i, item := range pickerProviders {
		if item.id == id {
			secret := secretStore
			t.Cleanup(func() { secretStore = secret })
			secretStore = func(dir, _ string, value []byte) ([]byte, error) {
				if value != nil {
					return value, nil
				}
				// A model remembered with the key must not become Main by itself.
				return json.Marshal(providerProfile{BaseURL: item.endpoint, Key: "kept-test-value", Model: "stale/model"})
			}
			m.modelPickerStage, m.modelPickerIndex = 1, i
			press(m, tea.KeyEnter)
			return item
		}
	}
	t.Fatalf("no provider %q", id)
	return pickerProvider{}
}

// Choosing a provider changes nothing until one of its models is chosen; the
// old one stays also after the list is closed and Mr. Code starts again.
func TestMainStaysUntilAModelOfTheNewProviderIsChosen(t *testing.T) {
	for _, item := range pickerProviders {
		if item.endpoint == "" {
			continue
		}
		t.Run(item.id, func(t *testing.T) {
			m, _ := modelAtFirst(t)
			chosen := choose(t, m, item.id)
			if m.modelPickerStage != 2 || m.modelName != "old/main" || m.baseURL != "https://first.test/v1" || savedMain(t, m).Model != "old/main" {
				t.Fatalf("list open=%d main=%q at %s, saved %q", m.modelPickerStage, m.modelName, m.baseURL, savedMain(t, m).Model)
			}
			if view := m.modelPickerView(90); !strings.Contains(view, "main stays until you choose") || !strings.Contains(view, "new/main") {
				t.Fatalf("the list does not say what is open:\n%s", view)
			}
			press(m, tea.KeyEsc, tea.KeyEsc)
			again := (&model{root: m.root, stateDir: m.stateDir}).startupProvider()
			if m.modelName != "old/main" || again.Model != "old/main" || again.BaseURL != "https://first.test/v1" || again.CoderModel != "old/coder" {
				t.Fatalf("after closing the list: main=%q, started again: %+v", m.modelName, again)
			}

			choose(t, m, item.id)
			press(m, tea.KeyEnter)
			saved := savedMain(t, m)
			if m.modelName != "new/main" || m.baseURL != chosen.endpoint || saved.Model != "new/main" || saved.BaseURL != chosen.endpoint || saved.Protocol != item.protocol || m.agent.Model != "new/main" {
				t.Fatalf("after choosing: main=%q at %s, saved %+v", m.modelName, m.baseURL, saved)
			}
			if m.coderModel != "old/coder" || saved.Places["old/coder"].BaseURL != "https://first.test/v1" || m.contextLimits["new/main"] != 100000 {
				t.Fatalf("team after the move: coder=%q places=%+v limits=%v", m.coderModel, saved.Places, m.contextLimits)
			}
			if item.id != "ollama" && m.apiKey != "kept-test-value" {
				t.Fatal("the new provider is called without its key")
			}

			// The same provider again, its list not loaded: the model stays.
			m.modelCatalog = nil
			choose(t, m, item.id)
			if m.modelName != "new/main" || savedMain(t, m).Model != "new/main" {
				t.Fatalf("choosing the same provider lost Main: %q", m.modelName)
			}
		})
	}
}

// Bedrock (its whole address), Azure and a custom address are typed in: with a model named, Main
// moves; with none, their list opens and Main stays until one is chosen.
func TestTypedProvidersKeepMainUntilAModelIsNamed(t *testing.T) {
	for _, kind := range []string{"bedrock", "azure", "custom"} {
		m, _ := modelAtFirst(t)
		address := pickerProviders[0].endpoint
		fill := func(values ...string) {
			answer(m, m.startConnection(kind, true))
			if kind == "bedrock" {
				// Its address is typed into the list of Regions, and its list
				// asks for no model first.
				m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(values[0])})
				press(m, tea.KeyEnter)
				m.connectionDraft.Model = values[1]
				values = values[2:]
			}
			for _, value := range values {
				m.connectionInput.SetValue(value)
				press(m, tea.KeyEnter)
			}
		}
		fill(address, "", "typed-test-value")
		if m.modelName != "old/main" || savedMain(t, m).Model != "old/main" || m.modelPickerStage != 2 {
			t.Fatalf("%s, no model named: main=%q stage=%d", kind, m.modelName, m.modelPickerStage)
		}
		press(m, tea.KeyEsc, tea.KeyEsc)
		fill(address, "typed/model", "typed-test-value")
		if m.modelName != "typed/model" || m.baseURL != address || m.apiKey != "typed-test-value" || savedMain(t, m).Model != "typed/model" {
			t.Fatalf("%s, model named: main=%q at %s", kind, m.modelName, m.baseURL)
		}
	}
}

// A provider without a list, or with an empty one, asks for the model's name;
// one that refuses changes nothing.
func TestAProviderWithoutModelsAsksForTheName(t *testing.T) {
	for _, body := range []string{"", `{"data":[]}`} {
		m, list := modelAtFirst(t)
		*list = body
		choose(t, m, "requesty")
		if m.connectionStep != 2 || m.modelName != "old/main" {
			t.Fatalf("list %q: step=%d main=%q", body, m.connectionStep, m.modelName)
		}
		m.connectionInput.SetValue("named/model")
		press(m, tea.KeyEnter)
		if m.modelName != "named/model" || savedMain(t, m).Model != "named/model" {
			t.Fatalf("list %q: main=%q", body, m.modelName)
		}
	}
	m, list := modelAtFirst(t)
	for _, answer := range []string{"not a list", "refused"} {
		*list = answer
		choose(t, m, "groq")
		if m.modelName != "old/main" || savedMain(t, m).Model != "old/main" {
			t.Fatalf("%s changed Main to %q", answer, m.modelName)
		}
	}
}

// The check of the provider in use may end while another is being opened: it
// neither opens its list for it nor replaces the new one's afterwards.
func TestALateListOfTheOldProviderChangesNothing(t *testing.T) {
	m, _ := modelAtFirst(t)
	old := connectionMsg{client: m.client, models: []openai.Model{{ID: "old/main"}}}
	m.modelPickerStage, m.modelPickerIndex = 1, 0
	m.providerKeys[pickerProviders[0].endpoint] = "kept-test-value"
	secret := secretStore
	defer func() { secretStore = secret }()
	secretStore = func(string, string, []byte) ([]byte, error) {
		return json.Marshal(providerProfile{BaseURL: pickerProviders[0].endpoint, Key: "kept-test-value"})
	}
	_, opening := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m.Update(old)
	if m.modelPickerStage != 0 || !m.catalogAfterConnect {
		t.Fatal("the old provider's answer opened the new one's list")
	}
	answer(m, opening)
	if m.modelPickerStage != 2 || m.backupFrom == nil {
		t.Fatalf("the new list did not open: stage=%d", m.modelPickerStage)
	}
	press(m, tea.KeyEnter)
	m.Update(old)
	if m.modelName != "new/main" || len(m.modelCatalog) != 2 {
		t.Fatalf("a late answer replaced the list: main=%q list=%v", m.modelName, m.modelCatalog)
	}
}

// A message sent while the provider in use is only being checked, as after
// every start, goes; it was answered with "No model connected".
func TestAMessageGoesDuringTheStartCheck(t *testing.T) {
	m, _ := modelAtFirst(t)
	m.checkConnection(openai.Config{}, false)
	if m.noModel() {
		t.Fatal("a check of the provider in use closed sending")
	}
	if _, goes := m.submitLine("sent now"); goes == nil || m.unsent != "" || strings.Contains(m.transcript, "No model connected") {
		t.Fatalf("the message did not go: kept %q", m.unsent)
	}
	m, _ = modelAtFirst(t)
	m.checkConnection(openai.Config{BaseURL: "https://other.test/v1"}, true)
	m.submitLine("hello")
	if m.input.Value() != "hello" || !strings.Contains(m.status, "Connecting") {
		t.Fatalf("box=%q status=%q", m.input.Value(), m.status)
	}
	for _, block := range m.blocks {
		if block.title == "No model connected" {
			t.Fatal("a provider being opened was called no model")
		}
	}
}

// A chat goes on with its own provider and team, whatever another window of
// the project uses now; without a key for it, the window's stays.
func TestAResumedChatKeepsItsOwnProvider(t *testing.T) {
	m, _ := modelAtFirst(t)
	chat := filepath.Join(m.stateDir, "session-1.json")
	team, _ := m.teamJSON()
	if err := os.WriteFile(chat+".team", team, 0o600); err != nil {
		t.Fatal(err)
	}
	elsewhere := func() {
		m.baseURL, m.modelName, m.apiKey, m.coderModel = groqURL, "g/main", "groq-test-value", "g/coder"
	}
	elsewhere()
	m.providerKeys["https://first.test/v1"] = "first-test-value"
	m.useChatTeam(chat)
	if m.baseURL != "https://first.test/v1" || m.modelName != "old/main" || m.apiKey != "first-test-value" || m.coderModel != "old/coder" || m.agent.Model != "old/main" || len(m.modelCatalog) != 0 {
		t.Fatalf("resumed at %s with main=%q coder=%q", m.baseURL, m.modelName, m.coderModel)
	}
	if m.providerKeys[groqURL] != "groq-test-value" {
		t.Fatal("the key of the provider left is not known any more")
	}

	elsewhere()
	lost, _ := json.Marshal(providerProfile{BaseURL: pickerProviders[3].endpoint, Model: "r/main"})
	if err := os.WriteFile(chat+".team", lost, 0o600); err != nil {
		t.Fatal(err)
	}
	told := m.useChatTeam(chat)
	if !strings.Contains(told, "r/main") || !strings.Contains(told, "goes on with g/main") {
		t.Fatalf("the owner is not told their team changed: %q", told)
	}
	if m.baseURL != groqURL || m.modelName != "g/main" {
		t.Fatalf("without a key the chat moved to %s", m.baseURL)
	}
}
