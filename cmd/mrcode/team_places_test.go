package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	tea "github.com/charmbracelet/bubbletea"
)

// A team mixes providers: the Coder chosen with Tab from another provider is
// called there, with that provider's key; the team is saved with its places,
// and stays whole when Main moves to another provider.
func TestATeamMixesProviders(t *testing.T) {
	var mu sync.Mutex
	seen := map[string][]string{}
	serve := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			var request struct{ Model string }
			_ = json.Unmarshal(body, &request)
			mu.Lock()
			seen[name] = append(seen[name], request.Model+" "+r.Header.Get("Authorization"))
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}))
	}
	mainServer, other := serve("main"), serve("other")
	defer mainServer.Close()
	defer other.Close()

	m := testModel()
	m.stateDir, m.agent = t.TempDir(), &agent.Agent{}
	m.baseURL, m.modelName, m.apiKey = mainServer.URL, "main-model", "main-test-value"
	m.client, _ = openai.New(openai.Config{BaseURL: mainServer.URL, APIKey: "main-test-value", Model: "main-model"})
	m.judgeModels = []string{"advisor-on-main"}

	m.pickModelFor("/orchestra")
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.modelPickerStage != 1 || m.otherFor != "/orchestra" {
		t.Fatalf("Tab did not open the providers: stage %d, for %q", m.modelPickerStage, m.otherFor)
	}
	m.backupCatalog(connectionMsg{config: openai.Config{BaseURL: other.URL, APIKey: "other-test-value"}, models: []openai.Model{{ID: "coder-elsewhere"}}, switchProvider: true})
	if !strings.Contains(m.modelPickerView(80), "from "+hostOf(other.URL)) {
		t.Fatalf("the picker does not say where the list comes from:\n%s", m.modelPickerView(80))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.coderModel != "coder-elsewhere" || !strings.Contains(m.memberLabel("coder-elsewhere"), hostOf(other.URL)) {
		t.Fatalf("the Coder is %q (%s)", m.coderModel, m.memberLabel(m.coderModel))
	}

	m.loadBackups()
	for _, id := range []string{"coder-elsewhere", "advisor-on-main"} {
		stream, err := m.memberProvider(id, m.provider()).Stream(context.Background(), provider.Request{Model: id, Messages: []provider.Message{{Role: "user", Content: "hi"}}})
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Close()
	}
	if strings.Join(seen["other"], ",") != "coder-elsewhere Bearer other-test-value" || strings.Join(seen["main"], ",") != "advisor-on-main Bearer main-test-value" {
		t.Fatalf("calls went to %v", seen)
	}

	data, _ := m.teamJSON()
	var saved providerProfile
	_ = json.Unmarshal(data, &saved)
	if len(saved.Places) != 1 || saved.Places["coder-elsewhere"].BaseURL != other.URL {
		t.Fatalf("saved places: %+v", saved.Places)
	}

	// Main moves to the Coder's provider: the Coder joins Main's, the advisor
	// stays where it was.
	m.keepTeamWhere(other.URL, "")
	if _, ok := m.teamPlaces["coder-elsewhere"]; ok || m.teamPlaces["advisor-on-main"].BaseURL != mainServer.URL || m.coderModel == "" || len(m.judgeModels) != 1 {
		t.Fatalf("after the move: coder %q, advisors %v, places %+v", m.coderModel, m.judgeModels, m.teamPlaces)
	}
}

// A member on another provider that runs out goes on with the owner's backup
// models, the same as Main does.
func TestAMemberElsewhereUsesTheBackups(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	serve := func(name string, out bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			var request struct{ Model string }
			_ = json.Unmarshal(body, &request)
			mu.Lock()
			seen = append(seen, name+" "+request.Model)
			mu.Unlock()
			if out {
				w.WriteHeader(http.StatusPaymentRequired)
				_, _ = io.WriteString(w, `{"error":{"message":"no credit"}}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}))
	}
	mainServer, other := serve("main", false), serve("other", true)
	defer mainServer.Close()
	defer other.Close()

	m := testModel()
	m.stateDir = t.TempDir()
	m.baseURL, m.modelName, m.apiKey = mainServer.URL, "main-model", "main-test-value"
	m.client, _ = openai.New(openai.Config{BaseURL: mainServer.URL, APIKey: "main-test-value", Model: "main-model"})
	m.coderModel = "coder-elsewhere"
	m.teamPlaces = map[string]backupModel{"coder-elsewhere": {BaseURL: other.URL, Model: "coder-elsewhere"}}
	m.backupList = []backupModel{{BaseURL: mainServer.URL, Model: "backup-on-main"}}
	m.useBackups()

	stream, err := m.memberProvider("coder-elsewhere", m.provider()).Stream(context.Background(), provider.Request{Model: "coder-elsewhere", Messages: []provider.Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("the member did not go on with a backup: %v (calls %v)", err, seen)
	}
	_ = stream.Close()
	if strings.Join(seen, ",") != "other coder-elsewhere,main backup-on-main" {
		t.Fatalf("calls: %v", seen)
	}
}

// A provider with no model list: the owner types the member's model ID, and it
// joins the team there; Main stays where it is.
func TestAMemberFromAProviderWithNoList(t *testing.T) {
	m := testModel()
	m.stateDir, m.agent = t.TempDir(), &agent.Agent{}
	m.baseURL, m.modelName, m.apiKey = "https://main.test/v1", "main-model", "main-test-value"
	m.client, _ = openai.New(openai.Config{BaseURL: m.baseURL, APIKey: "main-test-value", Model: "main-model"})

	m.pickModelFor("/orchestra")
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	other := openai.Config{BaseURL: "https://other.test/v1", APIKey: "other-test-value"}
	m.Update(connectionMsg{config: other, err: openai.ErrNoList, switchProvider: true})
	if m.connectionStep != 2 || m.otherFor != "/orchestra" {
		t.Fatalf("no ID asked for the member: step %d, for %q", m.connectionStep, m.otherFor)
	}
	// The typed ID comes back as the provider's one model.
	other.Model = "typed-coder"
	m.connectionStep = 0
	m.Update(connectionMsg{config: other, models: []openai.Model{{ID: "typed-coder"}}, switchProvider: true})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.coderModel != "typed-coder" || m.teamPlaces["typed-coder"].BaseURL != "https://other.test/v1" {
		t.Fatalf("coder %q, places %+v", m.coderModel, m.teamPlaces)
	}
	if m.baseURL != "https://main.test/v1" || m.modelName != "main-model" {
		t.Fatalf("Main moved: %s %s", m.baseURL, m.modelName)
	}
}

// A team member Main's provider does not offer is named once; one on its own
// provider is not checked against Main's list.
func TestATeamModelTheProviderLacksIsSaidOnce(t *testing.T) {
	m := testModel()
	m.baseURL = "https://router.example/v1"
	m.coderModel, m.judgeModels = "gone/coder", []string{"here/advisor"}
	m.specialists = map[string]string{"design": "far/designer"}
	m.teamPlaces = map[string]backupModel{"far/designer": {BaseURL: "https://other.example/v1", Model: "far/designer"}}
	m.models = []string{"here/advisor", "main"}
	count := func() (n int, last string) {
		for _, b := range m.blocks {
			if b.kind == "notice" && b.title == "Team" {
				n, last = n+1, b.body
			}
		}
		return
	}
	m.sayMissingMembers()
	m.sayMissingMembers()
	if n, last := count(); n != 1 || last != "router.example does not offer: Coder gone/coder. /team chooses another." {
		t.Fatalf("%d notices, last %q", n, last)
	}
	m.models = append(m.models, "gone/coder")
	m.sayMissingMembers()
	if n, _ := count(); n != 1 {
		t.Fatalf("a team the provider offers was reported")
	}
}

// One model has one place: chosen for a second role at another provider, the
// first role keeps its own and the owner is told.
func TestOneModelHasOnePlace(t *testing.T) {
	m := testModel()
	m.baseURL, m.coderModel = "https://main.example/v1", "same"
	const other = "https://other.example/v1"
	if m.placedElsewhere("same", "/orchestra", other, "") != "" || m.placedElsewhere("same", "/advisor", m.baseURL, "") != "" {
		t.Error("a free choice was refused")
	}
	if why := m.placedElsewhere("same", "/advisor", other, ""); !strings.Contains(why, "main.example") {
		t.Errorf("told %q", why)
	}
	m.placeMember("same", other, "", openai.Model{})
	if m.placedElsewhere("same", "/specialist design", m.baseURL, "") == "" || m.placedElsewhere("same", "/advisor", other, "") != "" {
		t.Error("the place of its own provider does not hold")
	}
}

// A member whose own provider cannot be opened is never asked at Main's.
func TestAMemberIsNeverMovedToMainsProvider(t *testing.T) {
	m := testModel()
	m.stateDir, m.baseURL = t.TempDir(), "https://main.example/v1"
	m.coderModel = "far"
	m.teamPlaces = map[string]backupModel{"far": {BaseURL: "not an address", Model: "far"}}
	if _, err := m.memberProvider("far", m.provider()).Stream(context.Background(), provider.Request{Model: "far"}); err == nil || !strings.Contains(err.Error(), "far at") {
		t.Fatalf("got %v", err)
	}
}

// Words are not a model's ID, and a list is searched by all that was typed.
func TestModelCommandsReadWhatWasTyped(t *testing.T) {
	m := testModel()
	m.stateDir, m.client = t.TempDir(), &openai.Client{}
	m.models = []string{"gpt 5 mini", "other 5"}
	m.runCommand("/advisor foo bar")
	if len(m.judgeModels) != 0 {
		t.Errorf("advisors %q", m.judgeModels)
	}
	for _, command := range []string{"/model gpt 5", "/model list gpt 5"} {
		m.runCommand(command)
		if last := m.blocks[len(m.blocks)-1].body; !strings.Contains(last, "gpt 5 mini") || strings.Contains(last, "other 5") {
			t.Errorf("%s: %s", command, last)
		}
	}
}

// A member at another provider and a backup model hold what their provider's
// list says now, not what it said the day they were chosen; the owner's
// switches stay.
func TestMembersAndBackupsFollowTheirProvidersList(t *testing.T) {
	useHome(t.Setenv, t.TempDir())
	const place = "https://b.test/v1"
	m := testModel()
	m.baseURL, m.coderModel = "https://a.test/v1", "coder"
	m.teamPlaces = map[string]backupModel{"coder": {BaseURL: place, Model: "coder", Context: 8000}}
	m.backupList = []backupModel{{BaseURL: place, Model: "next", Context: 8000, Off: true}}
	var priced = openai.Model{}.Pricing
	priced.Request = "0.01"
	m.useFacts(factsMsg{place: place, models: []openai.Model{{ID: "coder", ContextLength: 1000000, MaxOutput: 64000}, {ID: "next", ContextLength: 500000, Pricing: priced}}})
	if got := m.orchestraBudget("coder"); got != roomFor(1000000) {
		t.Errorf("the Coder has %d bytes", got)
	}
	if got := m.backupList[0]; got.Context != 500000 || !got.Off || got.Each != "0.01" {
		t.Errorf("the backup: %+v", got)
	}
}

// What a model said it holds is known the next day, at that provider only.
func TestARoomIsRemembered(t *testing.T) {
	useHome(t.Setenv, t.TempDir())
	t.Cleanup(func() { agent.LearnRoom("quiet", 0); agent.OnLearned = nil })
	m := testModel()
	m.modelName, m.baseURL, m.seen = "quiet", "https://a.test/v1", openModelRecords()
	m.rememberRooms()
	agent.OnLearned("quiet", 90000)
	for place, want := range map[string]int{"https://a.test/v1": 90000, "https://b.test/v1": 0} {
		agent.LearnRoom("quiet", 0)
		next := testModel()
		next.modelName, next.baseURL, next.seen = "quiet", place, openModelRecords()
		next.rememberRooms()
		if got := next.contextBytes("quiet"); got != want {
			t.Errorf("%s: %d, want %d", place, got, want)
		}
	}
}

// A member at another provider is asked for its own longest reply, and its
// connection is kept for the next question.
func TestAMemberElsewhereAnswersAtFullLength(t *testing.T) {
	var asked map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&asked)
	}))
	defer server.Close()
	place := backupModel{BaseURL: server.URL, Protocol: openai.Messages, Model: "far", Context: 1000000, MaxOutput: 128000}
	client, err := place.open("far", "a-test-value")
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := place.open("far", "a-test-value"); again != client {
		t.Fatal("the connection was made again")
	}
	if stream, err := client.Stream(context.Background(), provider.Request{Model: "far", Messages: []provider.Message{{Role: "user", Content: "hi"}}}); err == nil {
		_ = stream.Close()
	}
	if asked["max_tokens"] != float64(128000) {
		t.Fatalf("asked for %v", asked["max_tokens"])
	}
}

// The provider's size counts for every model; the owner's own counts when it
// is less, and an open window takes one another window saved.
func TestTheSizeIsTheProvidersUnlessTheOwnerSetsLess(t *testing.T) {
	useHome(t.Setenv, t.TempDir())
	t.Cleanup(func() { contextTokensMost, settingsRead = 0, time.Time{}; delete(chosen, "context_tokens") })
	m := teamModel(t)
	m.contextLimits = map[string]int{"small": 128000, "large": 1000000}
	small, large := m.contextBytes("small"), m.contextBytes("large")
	if small != 128000*3 || large != 1000000*3 || m.contextBytes("no size named") != 0 {
		t.Fatal(small, large, m.contextBytes("no size named"))
	}
	if err := os.MkdirAll(filepath.Dir(settingsPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath(), []byte(`{"context_tokens": 200000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m.takeSettings()
	if m.contextBytes("large") != 200000*3 || m.contextBytes("small") != small {
		t.Fatal(m.contextBytes("large"), m.contextBytes("small"))
	}
	// Set back to its default in another window, it is no longer in the file.
	settingsRead = time.Time{}
	if err := os.WriteFile(settingsPath(), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	m.handleSettings([]string{"/settings", "tries_per_task", "7"})
	t.Cleanup(func() { _ = setSetting("tries_per_task", 0); delete(chosen, "tries_per_task") })
	if saved, _ := os.ReadFile(settingsPath()); m.contextBytes("large") != large || strings.Contains(string(saved), "context_tokens") || !strings.Contains(string(saved), `"tries_per_task": 7`) {
		t.Fatal(string(saved), m.contextBytes("large"))
	}
}
