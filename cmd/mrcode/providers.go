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
const anthropicURL = "https://api.anthropic.com/v1"
const togetherURL = "https://api.together.ai/v1"
const groqURL = "https://api.groq.com/openai/v1"
const requestyURL = "https://router.requesty.ai/v1"
const requestyEUURL = "https://router.eu.requesty.ai/v1"

// openRouterKeys is where the owner creates an OpenRouter key.
const openRouterKeys = "https://openrouter.ai/keys"

// openPage is how a web page is opened; tests replace it.
var openPage = openBrowser

// startConnection connects with the key already kept. With askKey the owner
// asked to connect, so the key field opens even when a key is kept: Enter
// keeps that one, a pasted key replaces it.
func (m *model) startConnection(kind string, askKey bool) tea.Cmd {
	m.connectionDraft, m.connectionKind = openai.Config{}, ""
	m.connectionInput = textinput.New()
	m.connectionInput.Width = max(1, m.width-8)
	for _, item := range pickerProviders {
		if item.id == kind || kind == "local" && item.id == "ollama" {
			m.connectionDraft.BaseURL, m.connectionDraft.Protocol = item.endpoint, item.protocol
			break
		}
	}
	switch {
	case kind == "ollama":
		return m.checkConnection(m.connectionDraft, true)
	case kind == "openrouter" || kind == "together" || kind == "groq" || kind == "requesty" || kind == "requesty-eu" || kind == "openai" || kind == "anthropic":
		cfg := m.connectionDraft
		cfg.APIKey = providerEnvKey(cfg.BaseURL)
		if cfg.APIKey == "" && cfg.BaseURL == m.baseURL {
			cfg.APIKey = m.apiKey
		}
		if cfg.APIKey == "" {
			remembered := m.rememberedProvider(cfg.BaseURL)
			cfg.APIKey = remembered.Key
			if cfg.Model == "" {
				cfg.Model = remembered.Model
			}
		}
		if cfg.APIKey != "" && !askKey || cfg.BaseURL == "" {
			m.connectionDraft = openai.Config{}
			return m.checkConnection(cfg, true)
		}
		m.connectionDraft.Model = cfg.Model
		if cfg.BaseURL == m.baseURL && m.modelName != "" {
			m.connectionDraft.Model = m.modelName
		}
		m.connectionStep = 3
		m.input.Blur()
		m.catalogAfterConnect = true
		note := "Paste your API key below."
		if cfg.APIKey != "" {
			note = "A key is already kept. Press Enter to keep it, or paste a new one to replace it."
		} else if kind == "openrouter" {
			note += " Ctrl+B opens the page where you create one."
		}
		m.transcriptScrolled = false
		m.addBlock("notice", "Connect "+kind, note)
		m.connectionInput.EchoMode = textinput.EchoPassword
		m.connectionInput.Placeholder = "Paste API key"
		m.connectionInput.CursorEnd()
		return m.connectionInput.Focus()
	default:
		m.connectionStep, m.connectionKind = 1, kind
		m.input.Blur()
		if help, ok := cloudHelp[kind]; ok {
			m.addBlock("notice", "Connect "+help.name, help.steps)
			m.connectionInput.Placeholder = help.example
			m.connectionInput.CursorEnd()
			return m.connectionInput.Focus()
		}
		m.connectionInput.Placeholder = m.baseURL
		if m.connectionInput.Placeholder == "" {
			m.connectionInput.Placeholder = openAIURL
		}
		m.connectionInput.CursorEnd()
		return m.connectionInput.Focus()
	}
}

// cloudHelp is what the owner gives for a cloud that needs their own address.
var cloudHelp = map[string]struct{ name, label, example, steps string }{
	"bedrock": {"Amazon Bedrock", "AWS Region of your Bedrock key", "for example us-east-1",
		"Type the AWS Region your Bedrock API key belongs to. Then the model ID as Bedrock writes it: this route lists no models, and Claude does not run on it (use Anthropic Messages for Claude). Then a Bedrock API key, made in the Bedrock console under API keys; AWS_BEARER_TOKEN_BEDROCK is used when you leave it empty."},
	"azure": {"Azure OpenAI", "Azure OpenAI resource name, or its address", "for example my-resource",
		"Type your Azure OpenAI resource name, or its whole address. Then your deployment's name as the model. Then the resource's key; AZURE_OPENAI_API_KEY is used when you leave it empty."},
}

// cloudAddress turns what the owner typed for a cloud into its address: a
// whole address stays as it is.
func cloudAddress(kind, typed string) string {
	typed = strings.TrimSpace(typed)
	if typed == "" || strings.Contains(typed, "://") {
		return typed
	}
	switch kind {
	case "bedrock":
		return "https://bedrock-runtime." + typed + ".amazonaws.com/openai/v1"
	case "azure":
		host := strings.TrimRight(typed, "/")
		if !strings.Contains(host, ".") {
			host += ".openai.azure.com"
		}
		return "https://" + host + "/openai/v1"
	}
	return typed
}

// cloudOf names the cloud an address belongs to, or "".
func cloudOf(address string) string {
	switch {
	case strings.Contains(address, "://bedrock-runtime.") && strings.Contains(address, ".amazonaws.com/"), strings.Contains(address, "://bedrock-mantle."):
		return "bedrock"
	case strings.Contains(address, ".openai.azure.com/"), strings.Contains(address, ".services.ai.azure.com/"):
		return "azure"
	}
	return ""
}

// askModelID asks for the model's name when the provider shares no list. The
// address and key already given are kept for the next try.
func (m *model) askModelID(cfg openai.Config) tea.Cmd {
	m.addBlock("notice", "This provider shares no model list", "Type the model's ID as the provider writes it, and Mr. Code uses it. If it should have a list, check the address: "+cfg.BaseURL)
	m.connectionDraft, m.connectionStep = cfg, 2
	m.connectionInput = textinput.New()
	m.connectionInput.Width = max(1, m.width-8)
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
	return filepath.Join(m.settingsDir(), "providers", fmt.Sprintf("%x", sum[:]))
}

// sharedProviderDir is where /remember keeps a key for every project, the way
// a sign-in holds for the whole machine. name is an endpoint's hash, or
// "default" for the last one saved.
func sharedProviderDir(name string) string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "providers", name)
}

func endpointName(endpoint string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimRight(endpoint, "/"))))
}

func (m *model) rememberedProvider(endpoint string) providerProfile {
	for _, dir := range []string{m.providerCredentialDir(endpoint), m.settingsDir(), sharedProviderDir(endpointName(endpoint)), sharedProviderDir("default")} {
		if dir == "" {
			continue
		}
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
	data, err := m.teamJSON()
	if err != nil {
		return err
	}
	// The open chat keeps its own team; the project's is where new chats start.
	if m.sessionPath != "" {
		_ = writeState(m.sessionPath+".team", data, false)
	}
	// The last choice is also every project's starting point, as in other
	// agents; a project that chooses its own keeps it. No key is in it. The
	// home folder is no project: it has no team of its own.
	if path := lastProviderPath(); path != "" {
		_ = writeState(path, data, false)
	}
	if m.launch {
		return nil
	}
	return writeState(filepath.Join(m.settingsDir(), "provider.json"), data, false)
}

// startTeam is the team a session starts with: the project's own, or, for a
// project without one, the team of the window it was opened from. A key
// still goes along to the same provider, so nothing starts logged out.
func startTeam(own providerProfile, ownSaved bool, carried *providerProfile) (providerProfile, bool) {
	if carried == nil || carried.Model == "" && carried.Key == "" {
		return own, false
	}
	if !ownSaved {
		return *carried, true
	}
	if own.Key == "" && strings.TrimRight(own.BaseURL, "/") == strings.TrimRight(carried.BaseURL, "/") {
		own.Key = carried.Key
	}
	return own, false
}

// teamJSON is the connection and models in use, without the key.
func (m *model) teamJSON() ([]byte, error) {
	return json.Marshal(providerProfile{BaseURL: m.baseURL, Model: m.modelName, ReviewModel: m.reviewModel, Protocol: m.protocol, Judges: strings.Join(m.judgeModels, "\n"), CoderModel: m.coderModel, Specialists: m.specialists, Places: m.memberPlaces()})
}

// useChatTeam takes back the team a resumed chat was working with.
// shortcut: only on the same connection; a chat from another provider keeps
// this one until connections are switched per chat.
func (m *model) useChatTeam(chat string) {
	data, err := os.ReadFile(chat + ".team")
	var team providerProfile
	if err != nil || json.Unmarshal(data, &team) != nil || team.Model == "" || strings.TrimRight(team.BaseURL, "/") != strings.TrimRight(m.baseURL, "/") {
		return
	}
	m.modelName, m.reviewModel = team.Model, team.ReviewModel
	m.judgeModels = strings.Fields(team.Judges)
	m.coderModel, m.specialists, m.teamPlaces = team.CoderModel, team.Specialists, team.Places
	if m.agent != nil {
		m.agent.Model = m.modelName
	}
}

// lastProviderPath holds the provider and models chosen last, in any project.
func lastProviderPath() string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "provider.json")
}

func (m *model) startupProvider() providerProfile {
	var profile providerProfile
	data, err := []byte(nil), os.ErrNotExist
	if !m.launch {
		data, err = os.ReadFile(filepath.Join(m.settingsDir(), "provider.json"))
	}
	if err != nil {
		data, err = os.ReadFile(lastProviderPath())
	}
	if err == nil {
		_ = json.Unmarshal(data, &profile)
	}
	profile.Key = ""
	if override := firstEnv("MR_CODE_BASE_URL", "OPENAI_BASE_URL"); override != "" {
		if strings.TrimRight(override, "/") != strings.TrimRight(profile.BaseURL, "/") {
			profile.Model = ""
			profile.ReviewModel, profile.Protocol, profile.Judges = "", "", ""
			profile.CoderModel, profile.Specialists, profile.Places = "", nil, nil
		}
		profile.BaseURL = override
	}
	if model := firstEnv("MR_CODE_MODEL", "OPENAI_MODEL"); model != "" {
		profile.Model = model
	}
	if key := providerEnvKey(profile.BaseURL); key != "" {
		profile.Key = key
	} else {
		keychain := m.rememberedProvider(profile.BaseURL)
		if profile.BaseURL == "" {
			profile.BaseURL, profile.Protocol = keychain.BaseURL, keychain.Protocol
		}
		profile.Key = keychain.Key
		if profile.Model == "" {
			profile.Model = keychain.Model
		}
	}
	if profile.BaseURL == "" {
		profile.BaseURL = openAIURL
		if firstEnv("OPENAI_API_KEY") == "" && firstEnv("OPENROUTER_API_KEY") != "" {
			profile.BaseURL = openRouterURL
		} else if firstEnv("OPENAI_API_KEY", "OPENROUTER_API_KEY") == "" && firstEnv("ANTHROPIC_API_KEY") != "" {
			profile.BaseURL = anthropicURL
		}
	}
	profile.BaseURL = strings.TrimRight(strings.TrimSpace(profile.BaseURL), "/")
	if profile.BaseURL == anthropicURL {
		profile.Protocol = openai.Messages
	}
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
	// A key goes only to its own provider. MR_CODE_API_KEY belongs to the
	// endpoint in MR_CODE_BASE_URL; without one, to a custom endpoint.
	configured := strings.TrimRight(strings.TrimSpace(firstEnv("MR_CODE_BASE_URL")), "/")
	if configured == endpoint {
		if key := firstEnv("MR_CODE_API_KEY"); key != "" {
			return key
		}
	}
	switch endpoint {
	case anthropicURL:
		return firstEnv("ANTHROPIC_API_KEY")
	case openRouterURL:
		return firstEnv("OPENROUTER_API_KEY")
	case openAIURL:
		return firstEnv("OPENAI_API_KEY")
	case togetherURL:
		return firstEnv("TOGETHER_API_KEY")
	case groqURL:
		return firstEnv("GROQ_API_KEY")
	case requestyURL, requestyEUURL:
		return firstEnv("REQUESTY_API_KEY")
	}
	switch cloudOf(endpoint + "/") {
	case "bedrock":
		return firstEnv("AWS_BEARER_TOKEN_BEDROCK")
	case "azure":
		return firstEnv("AZURE_OPENAI_API_KEY")
	}
	if configured == "" {
		return firstEnv("MR_CODE_API_KEY")
	}
	return ""
}
