package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

const openRouterURL = "https://openrouter.ai/api/v1"
const openAIURL = "https://api.openai.com/v1"

func (m *model) startConnection(kind string, browser bool) tea.Cmd {
	m.connectionDraft = openai.Config{}
	m.connectionInput = textinput.New()
	m.connectionInput.Width = max(1, m.width-8)
	switch kind {
	case "custom":
		m.connectionStep = 1
		m.connectionInput.Placeholder = m.baseURL
		if m.connectionInput.Placeholder == "" {
			m.connectionInput.Placeholder = openAIURL
		}
	case "github", "copilot":
		m.addBlock("notice", "GitHub Copilot", "GitHub Models was retired. Copilot needs its own adapter.")
		return nil
	default:
		for _, item := range pickerProviders {
			if item.id == kind || kind == "local" && item.id == "ollama" {
				m.connectionDraft.BaseURL = item.endpoint
				break
			}
		}
		if m.connectionDraft.BaseURL == "" {
			m.addBlock("notice", "Providers", "Use /providers to see supported shortcuts.")
			return nil
		}
		if m.connectionDraft.BaseURL == m.baseURL {
			m.connectionDraft.Model = m.modelName
		}
		if m.catalogAfterConnect && !browser {
			cfg := m.connectionDraft
			cfg.APIKey = providerEnvKey(cfg.BaseURL)
			if cfg.APIKey == "" {
				cfg.APIKey = m.providerKeys[cfg.BaseURL]
				if cfg.APIKey == "" {
					remembered := m.rememberedProvider(cfg.BaseURL)
					cfg.APIKey = remembered.Key
					if cfg.Model == "" {
						cfg.Model = remembered.Model
					}
				}
			}
			if cfg.APIKey != "" || kind == "ollama" || kind == "openrouter" {
				m.connectionDraft = openai.Config{}
				return m.checkConnection(cfg, true)
			}
		}
		m.connectionStep = 3
		m.connectionInput.EchoMode = textinput.EchoPassword
	}
	if browser {
		m.transcriptScrolled = false
		m.addBlock("notice", "OpenRouter API key", "Sign in at https://openrouter.ai/settings/keys, create a key, and paste it in the masked field.")
	}
	m.connectionInput.CursorEnd()
	m.input.Blur()
	return m.connectionInput.Focus()
}

func (m *model) selectModel(id string) {
	m.modelName, m.lastPromptTokens = id, 0
	if m.agent != nil {
		m.agent.Model = id
	}
	m.addBlock("notice", "Model", "Switched model to "+id)
	if m.client != nil {
		if err := m.saveProvider(); err != nil {
			m.addBlock("notice", "Provider settings", err.Error())
		}
	}
}

func (m *model) providerCredentialDir(endpoint string) string {
	sum := sha256.Sum256([]byte(strings.TrimRight(endpoint, "/")))
	return filepath.Join(m.stateDir, "providers", fmt.Sprintf("%x", sum[:]))
}

func (m *model) rememberedProvider(endpoint string) providerProfile {
	for _, dir := range []string{m.providerCredentialDir(endpoint), m.stateDir} {
		if profile, err := providerKeychain(dir, nil); err == nil &&
			(endpoint == "" || strings.TrimRight(profile.BaseURL, "/") == strings.TrimRight(endpoint, "/")) {
			return profile
		}
	}
	return providerProfile{}
}

func (m *model) saveProvider() error {
	if m.stateDir == "" {
		return nil
	}
	data, err := json.Marshal(providerProfile{BaseURL: m.baseURL, Model: m.modelName, ReviewModel: m.reviewModel})
	if err != nil {
		return err
	}
	return writeState(filepath.Join(m.stateDir, "provider.json"), data, false)
}

func (m *model) startupProvider() providerProfile {
	var profile providerProfile
	if data, err := os.ReadFile(filepath.Join(m.stateDir, "provider.json")); err == nil {
		_ = json.Unmarshal(data, &profile)
	}
	profile.Key = ""
	if override := firstEnv("MR_CODE_BASE_URL", "OPENAI_BASE_URL"); override != "" {
		if strings.TrimRight(override, "/") != strings.TrimRight(profile.BaseURL, "/") {
			profile.Model = ""
			profile.ReviewModel = ""
		}
		profile.BaseURL = override
	}
	if model := firstEnv("MR_CODE_MODEL", "OPENAI_MODEL"); model != "" {
		profile.Model = model
	}
	if providerEnvKey(profile.BaseURL) == "" {
		keychain := m.rememberedProvider(profile.BaseURL)
		if profile.BaseURL == "" {
			profile.BaseURL = keychain.BaseURL
		}
		profile.Key = keychain.Key
		if profile.Model == "" {
			profile.Model = keychain.Model
		}
	}
	if profile.BaseURL == "" {
		profile.BaseURL = openAIURL
		if firstEnv("OPENAI_API_KEY", "MR_CODE_API_KEY") == "" && firstEnv("OPENROUTER_API_KEY") != "" {
			profile.BaseURL = openRouterURL
		}
	}
	profile.BaseURL = strings.TrimRight(strings.TrimSpace(profile.BaseURL), "/")
	if key := providerEnvKey(profile.BaseURL); key != "" {
		profile.Key = key
	}
	return profile
}

func providerEnvKey(endpoint string) string {
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if endpoint == "" {
		return ""
	}
	if endpoint == strings.TrimRight(firstEnv("MR_CODE_BASE_URL", "OPENAI_BASE_URL"), "/") {
		return firstEnv("MR_CODE_API_KEY", "OPENAI_API_KEY")
	}
	switch endpoint {
	case openRouterURL:
		return firstEnv("OPENROUTER_API_KEY")
	case openAIURL:
		if firstEnv("MR_CODE_BASE_URL", "OPENAI_BASE_URL") == "" {
			return firstEnv("MR_CODE_API_KEY", "OPENAI_API_KEY")
		}
		return firstEnv("OPENAI_API_KEY")
	}
	return ""
}
