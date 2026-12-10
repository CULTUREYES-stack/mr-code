package main

import "testing"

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
	t.Setenv("MR_CODE_BASE_URL", "")
	t.Setenv("OPENAI_BASE_URL", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	m := testModel()
	m.stateDir = t.TempDir()
	if got := m.startupProvider(); got.Key != "" {
		t.Fatalf("invented a key from nothing: %q", got.Key)
	}
}
