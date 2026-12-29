package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func TestModelPickerConnectsFirstThenShowsPricesAndSearch(t *testing.T) {
	for _, name := range []string{"MR_CODE_BASE_URL", "OPENAI_BASE_URL", "OPENROUTER_API_KEY"} {
		t.Setenv(name, "")
	}
	m := testModel()
	m.stateDir = t.TempDir()
	m.input.SetValue("/model")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if screen := m.View(); !strings.Contains(screen, "Alibaba Cloud") || !strings.Contains(screen, "Groq") {
		t.Fatalf("missing providers: %s", screen)
	}
	m.modelPickerIndex = slices.IndexFunc(pickerProviders, func(p pickerProvider) bool { return p.id == "openrouter" })
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.connectionStep != 3 || m.connectionDraft.BaseURL != openRouterURL {
		t.Fatal("OpenRouter should ask for a key on first connection")
	}
	m.connectionInput.SetValue("fixture")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.connectionStep != 0 || !m.checking || !m.catalogAfterConnect {
		t.Fatal("OpenRouter should load its catalog after the key is entered")
	}
	m.Update(connectionMsg{err: fmt.Errorf("fixture catalog unavailable"), switchProvider: true})
	m.baseURL, m.apiKey = openRouterURL, "fixture"
	var err error
	m.client, err = openai.New(openai.Config{BaseURL: m.baseURL})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 90 {
		m.modelCatalog = append(m.modelCatalog, openai.Model{ID: fmt.Sprintf("provider/model-%d", i)})
	}
	var priced openai.Model
	if err := json.Unmarshal([]byte("{\"id\":\"deepseek/priced\",\"name\":\"DeepSeek Flash\",\"pricing\":{\"prompt\":\"0.00000015\",\"completion\":\"0.0000006\"}}"), &priced); err != nil {
		t.Fatal(err)
	}
	m.modelCatalog = append(m.modelCatalog, priced)
	m.modelPickerIndex = m.activePickerProvider() // as the list opens once connected
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modelPickerStage != 2 {
		t.Fatal("a connected provider did not go directly to its catalog")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("deepseek")})
	if screen := m.View(); !strings.Contains(screen, "1 of 91") || !strings.Contains(screen, "$0.15 in / $0.6 out per 1M") {
		t.Fatalf("search or price unavailable: %s", screen)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modelPickerStage != 0 || m.modelName != "deepseek/priced" {
		t.Fatal("model selection did not apply")
	}
}

func TestTeamPickerAssignsCoderWithoutReplacingMain(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	var err error
	m.client, err = openai.New(openai.Config{BaseURL: openRouterURL})
	if err != nil {
		t.Fatal(err)
	}
	m.modelCatalog = []openai.Model{{ID: "provider/coder", Name: "Coder model"}}
	m.runCommand("/team")
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modelPickerStage != 2 || m.pickerAssignment != "/orchestra" {
		t.Fatal("Coder role did not open the model catalog")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.coderModel != "provider/coder" || m.modelName != "test-model" {
		t.Fatalf("picker replaced the wrong role: Main=%q, Coder=%q", m.modelName, m.coderModel)
	}
	m.runCommand("/orchestra off")
	if m.coderModel != "" || m.modelName != "test-model" {
		t.Fatal("returning to one model changed Main")
	}
}

func TestTerminalKeepsBordersAndScrollPosition(t *testing.T) {
	m := testModel()
	m.Update(tea.WindowSizeMsg{Width: 42, Height: 16})
	var lines []string
	for i := range 60 {
		lines = append(lines, fmt.Sprintf("row-%02d %s", i, strings.Repeat("測", 26)))
	}
	m.addBlock("assistant", "A long title must fit the actual border", strings.Join(lines, "\n"))
	assertBounds := func() {
		t.Helper()
		frame := strings.Split(ansi.Strip(m.View()), "\n")
		if len(frame) > m.height {
			t.Fatalf("rendered %d rows in %d", len(frame), m.height)
		}
		right := false
		for _, line := range frame {
			if w := lipgloss.Width(line); w > m.width {
				t.Fatalf("overwide line (%d cells): %s", w, line)
			}
			if strings.HasPrefix(line, "│") && strings.HasSuffix(line, "│") {
				right = true
			}
		}
		if m.pending != nil && !right {
			t.Fatal("approval should be boxed")
		}
	}
	assertBounds()
	m.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	if !m.transcriptScrolled {
		t.Fatal("page up did not leave the bottom")
	}
	offset := m.viewport.YOffset
	m.addBlock("assistant", "New output", "This must stay outside the page being read.")
	if m.viewport.YOffset != offset || strings.Contains(m.View(), "must stay outside") {
		t.Fatal("new output moved the reader to the bottom")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlL})
	if m.transcriptScrolled || !strings.Contains(m.View(), "must stay outside") {
		t.Fatal("Ctrl+L did not return to latest output")
	}
	m.Update(tea.WindowSizeMsg{Width: 30, Height: 12})
	m.pending = &approvalMsg{prompt: strings.Join(lines, "\n")}
	assertBounds()
	if !regexp.MustCompile(`(?m)^│.*row-00.*│$`).MatchString(ansi.Strip(m.View())) {
		t.Fatal("the card's own words are not inside its box")
	}
	m.pending = nil
	m.enterPicker(1)
	assertBounds()
}

// A first message waits for a model, and the command typed to connect one is
// not joined onto it.
func TestAFirstMessageWaitsWhileTheOwnerConnects(t *testing.T) {
	useHome(t.Setenv, t.TempDir())
	for _, name := range []string{"OPENROUTER_API_KEY", "MR_CODE_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY"} {
		t.Setenv(name, "")
	}
	var opened string
	openPage = func(page string) { opened = page }
	t.Cleanup(func() { openPage = openBrowser })
	m := testModel()
	m.client, m.modelName, m.apiKey, m.baseURL = nil, "", "", ""
	m.stateDir = t.TempDir()
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	m.input.Focus()
	m.input.SetValue("make a tip calculator")
	m.Update(enter)
	for _, r := range "/connect openrouter" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.Update(enter)
	if m.connectionStep != 3 || m.input.Value() != "make a tip calculator" {
		t.Fatalf("step=%d box=%q", m.connectionStep, m.input.Value())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlB})
	if opened != openRouterKeys || m.connectionStep != 3 {
		t.Fatalf("Ctrl+B opened %q", opened)
	}
}

func TestConnectLetsTheOwnerReplaceAKeptKey(t *testing.T) {
	useHome(t.Setenv, t.TempDir())
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("MR_CODE_API_KEY", "")
	m := testModel()
	m.stateDir = t.TempDir()
	m.baseURL, m.apiKey, m.modelName = openRouterURL, "fixture-old", "some/model"
	m.handleConnect([]string{"/connect", "openrouter"})
	if m.connectionStep != 3 || m.connectionDraft.Model != "some/model" || strings.Contains(m.View(), "fixture-old") {
		t.Fatalf("the key field did not open: step=%d %+v", m.connectionStep, m.connectionDraft.Model)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-new" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"some/model"}]}`)
	}))
	defer server.Close()
	m.agent, m.connectionDraft.BaseURL = &agent.Agent{}, server.URL
	m.connectionInput.SetValue("fixture-new")
	press(&m, tea.KeyEnter)
	if m.apiKey != "fixture-new" {
		t.Fatal("the new key is not in use")
	}
}

// A custom address needs nothing else known: its list opens by itself, with
// relatives together, and an address without a list takes the model's name.
func TestACustomProviderOpensItsListOrAsksForTheModel(t *testing.T) {
	list := `{"data":[{"id":"zed/solo-1"},{"id":"Qwen/Qwen4-35B","context_window":262144},{"id":"x/deepseek-v4"},{"id":"qwen/qwen3.8-flash"},{"id":"y/DeepSeek-V4.1"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/bare") {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, list)
	}))
	defer server.Close()
	connect := func(path string) *model {
		m := testModel()
		m.stateDir, m.modelName, m.agent = t.TempDir(), "", &agent.Agent{}
		m.Update(tea.WindowSizeMsg{Width: 90, Height: 44})
		m.handleConnect([]string{"/connect", "custom"})
		m.connectionInput.SetValue(server.URL + path)
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		m.connectionInput.SetValue("fixture")
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		m.Update(m.checkConnection(openai.Config{BaseURL: server.URL + path, APIKey: "fixture"}, true)())
		return &m
	}
	m := connect("/v1")
	var screen string
	for _, line := range strings.Split(ansi.Strip(m.View()), "\n") {
		screen += strings.TrimRight(line, " │") + "\n"
	}
	at := -1
	for _, want := range []string{"deepseek\n", "x/deepseek-v4", "y/DeepSeek-V4.1", "qwen\n", "Qwen/Qwen4-35B", "262144 context", "qwen/qwen3.8-flash", "others", "zed/solo-1"} {
		next := strings.Index(screen, want)
		if next <= at {
			t.Fatalf("%q is missing or out of order:\n%s", want, screen)
		}
		at = next
	}
	m = connect("/bare")
	if m.connectionStep != 2 || m.modelPickerStage != 0 || !strings.Contains(m.View(), "shares no model list") {
		t.Fatalf("no way to name the model: step %d\n%s", m.connectionStep, m.View())
	}
	m.connectionInput.SetValue("own-model")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.connectionStep != 0 || !m.checking {
		t.Fatalf("the key was asked for twice: step %d", m.connectionStep)
	}
	m.Update(m.checkConnection(openai.Config{BaseURL: server.URL + "/bare", APIKey: "fixture", Model: "own-model"}, true)())
	if m.modelName != "own-model" || m.apiStatus != "Connected" {
		t.Fatalf("not connected: %q %q", m.modelName, m.apiStatus)
	}
}

// However long the list, the chosen model is on screen with its family's
// headings counted, so the list never grows past its place.
func TestTheChosenModelIsAlwaysOnScreen(t *testing.T) {
	m := testModel()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for i := range 40 {
		m.modelCatalog = append(m.modelCatalog, openai.Model{ID: fmt.Sprintf("p/%c-%d", 'a'+i/2, i)})
	}
	m.modelCatalog = byFamily(m.modelCatalog)
	m.modelPickerStage = 2
	for i, entry := range m.modelCatalog {
		m.modelPickerIndex = i
		view := ansi.Strip(m.modelPickerView(76))
		if !strings.Contains(view, "❯ "+entry.ID) || strings.Count(view, "\n") > 3+2*max(1, (m.height-12)/2) {
			t.Fatalf("row %d:\n%s", i, view)
		}
	}
}

// Bedrock writes the place and the maker before a model's own name.
func TestBedrockModelsStandByFamily(t *testing.T) {
	for id, want := range map[string]string{
		"anthropic.claude-opus-5-5": "claude", "us.anthropic.claude-sonnet-5-5": "claude", "us-gov.anthropic.claude-sonnet-4-5-v1:0": "claude",
		"meta.llama3-70b-instruct-v1:0": "llama", "openai.gpt-oss-120b-1:0": "gpt", "qwen.qwen3-coder": "qwen", "us.deepseek.r1-v1:0": "deepseek",
		"qwen/qwen3.8-flash": "qwen", "gpt-5.5": "gpt", "z-ai/glm-5.3": "glm", "moonshotai/kimi-k2.6": "kimi",
	} {
		if got := familyName(id); got != want {
			t.Errorf("%s stands under %q, not %q", id, got, want)
		}
	}
}
