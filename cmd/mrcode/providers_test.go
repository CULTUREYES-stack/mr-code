package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
