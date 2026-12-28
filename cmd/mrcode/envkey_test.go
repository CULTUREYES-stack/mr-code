package main

import (
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// A key already in the environment is used at startup. Making the owner paste a
// key they already exported is the kind of small failure that stops work.
func TestStartupUsesEnvKey(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "test-key")
	t.Setenv("MR_CODE_BASE_URL", openRouterURL)
	m := testModel()
	m.stateDir = t.TempDir()
	profile := m.startupProvider()
	if profile.Key != "test-key" {
		t.Fatalf("env key was not used: got %q", profile.Key)
	}
	if profile.BaseURL == "" {
		t.Fatal("base URL was lost")
	}
}

// A saved credential still wins when the environment has nothing.
func TestStartupPrefersSavedWhenNoEnv(t *testing.T) {
	ownSettings(t)
	for _, name := range []string{"MR_CODE_BASE_URL", "OPENAI_BASE_URL", "OPENROUTER_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "MR_CODE_API_KEY"} {
		t.Setenv(name, "")
	}
	store := stubKeys(t)
	m := testModel()
	m.stateDir = t.TempDir()
	if got := m.startupProvider(); got.Key != "" {
		t.Fatalf("invented a key from nothing: %q", got.Key)
	}
	store[sharedProviderDir("default")] = []byte(`{"BaseURL":"https://kept.example.com/v1","Key":"kept-test-value"}`)
	if got := m.startupProvider(); got.Key != "kept-test-value" || got.BaseURL != "https://kept.example.com/v1" {
		t.Fatalf("the saved one was not used: %+v", got.BaseURL)
	}
}

// A key goes only to its own provider: the OpenAI key never reaches a custom
// endpoint, and MR_CODE_API_KEY belongs to MR_CODE_BASE_URL alone.
func TestKeysGoOnlyToTheirOwnProvider(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "openai-key")
	t.Setenv("OPENROUTER_API_KEY", "router-key")
	t.Setenv("TOGETHER_API_KEY", "together-key")
	t.Setenv("GROQ_API_KEY", "groq-key")
	t.Setenv("REQUESTY_API_KEY", "requesty-key")
	t.Setenv("MR_CODE_API_KEY", "mine")
	t.Setenv("MR_CODE_BASE_URL", "https://llm.example.com/v1")
	for endpoint, want := range map[string]string{
		"https://llm.example.com/v1": "mine", openRouterURL: "router-key", togetherURL: "together-key", groqURL: "groq-key", requestyURL: "requesty-key", requestyEUURL: "requesty-key", openAIURL: "openai-key", "https://other.example.com/v1": "",
	} {
		if got := providerEnvKey(endpoint); got != want {
			t.Errorf("%s got %q, want %q", endpoint, got, want)
		}
	}
	t.Setenv("MR_CODE_BASE_URL", "")
	if got := providerEnvKey("https://other.example.com/v1"); got != "mine" {
		t.Errorf("a custom endpoint without MR_CODE_BASE_URL got %q", got)
	}
}

// A key typed on /connect is kept for every project without a separate step.
func TestTypedKeyIsKeptForEveryProject(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	stubKeys(t)
	m := testModel()
	m.stateDir = t.TempDir()
	m.agent = &agent.Agent{}
	_, cmd := m.Update(connectionMsg{config: openai.Config{BaseURL: "https://llm.example.com/v1", Model: "m", APIKey: "typed"}, switchProvider: true})
	if cmd == nil {
		t.Fatal("the typed key was not kept")
	}
	if saved, ok := cmd().(keySavedMsg); !ok || saved.err != nil {
		t.Fatalf("keeping the key did not report back: %#v", saved)
	}
	other := testModel()
	other.stateDir = t.TempDir()
	if got := other.rememberedProvider("https://llm.example.com/v1"); got.Key != "typed" {
		t.Fatal("another project does not have the key")
	}
}

// /connect together asks for a key and connects to Together AI's address.
func TestConnectTogetherAsksForItsKey(t *testing.T) {
	t.Setenv("TOGETHER_API_KEY", "")
	m := testModel()
	m.handleConnect([]string{"/connect", "together"})
	if m.connectionStep != 3 || m.connectionDraft.BaseURL != togetherURL {
		t.Fatalf("step %d, address %q", m.connectionStep, m.connectionDraft.BaseURL)
	}
}

// /connect groq, requesty and requesty-eu ask for a key and connect to
// their own address.
func TestConnectGroqAndRequestyAskForTheirKey(t *testing.T) {
	for kind, url := range map[string]string{"groq": groqURL, "requesty": requestyURL, "requesty-eu": requestyEUURL} {
		t.Setenv("GROQ_API_KEY", "")
		t.Setenv("REQUESTY_API_KEY", "")
		m := testModel()
		m.handleConnect([]string{"/connect", kind})
		if m.connectionStep != 3 || m.connectionDraft.BaseURL != url {
			t.Fatalf("%s: step %d, address %q", kind, m.connectionStep, m.connectionDraft.BaseURL)
		}
	}
}
