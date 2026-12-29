package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
)

// The whole way: the first provider's day is used up, as OpenRouter says it,
// and a smaller model at another provider goes on in the same turn, with the
// conversation summarized to fit it.
func TestABackupAtAnotherProviderGoesOnInTheSameTurn(t *testing.T) {
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", fmt.Sprint(time.Now().Add(5*time.Hour).UnixMilli()))
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"message":"Rate limit exceeded: free-models-per-day.","code":429}}`)
	}))
	defer first.Close()
	var bodies []string
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer second-test-value" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		all := body.Model
		for _, message := range body.Messages {
			all += "\n" + message.Role + ": " + message.Content
		}
		bodies = append(bodies, all)
		said := "done"
		if strings.Contains(all, "Write the running summary") {
			said = "SUMMARY of what was decided"
		}
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", said)
	}))
	defer second.Close()

	m := testModel()
	m.stateDir = t.TempDir()
	m.providerKeys = map[string]string{second.URL: "second-test-value"}
	var told []string
	m.notify = func(text string) { told = append(told, text) }
	m.baseURL, m.modelName = first.URL, "big/first:free"
	m.client, _ = openai.New(openai.Config{BaseURL: first.URL, Model: m.modelName})
	m.loadBackups()
	t.Cleanup(func() { _ = os.Remove(backupsPath()) })
	m.saveBackups([]backupModel{{BaseURL: second.URL, Model: "small/next", Context: 16000}})

	var history []provider.Message
	for i := range 40 {
		history = append(history, provider.Message{Role: "user", Content: fmt.Sprintf("decision %d %s", i, strings.Repeat("word ", 400))}, provider.Message{Role: "assistant", Content: "noted"})
	}
	tools, err := agent.NewToolRegistry()
	if err != nil {
		t.Fatal(err)
	}
	work := agent.Agent{Provider: m.provider(), Tools: tools, Model: m.modelName, ContextBytes: roomFor(200000, 0)}
	result, err := work.RunTurn(context.Background(), history, "go on")
	if err != nil || len(bodies) != 2 {
		t.Fatalf("err=%v requests=%d", err, len(bodies))
	}
	if len(bodies[0]) > roomFor(16000, 0) {
		t.Fatalf("the summary request is %d bytes, more than the model takes", len(bodies[0]))
	}
	last := bodies[1]
	if !strings.HasPrefix(last, "small/next") || !strings.Contains(last, "SUMMARY of what was decided") || !strings.Contains(last, "go on") || len(last) > roomFor(16000, 0) {
		t.Fatalf("the next model was sent %d bytes: %.300s", len(last), last)
	}
	if result.Messages[len(result.Messages)-1].Content != "done" {
		t.Fatalf("messages=%v", result.Messages[len(result.Messages)-1])
	}
	if len(told) != 1 || !strings.Contains(told[0], "first:free reached its limit until ") || !strings.Contains(told[0], "next goes on from the same place") {
		t.Fatalf("told %q", told)
	}
	if m.servingModel(m.modelName) != "small/next" || !strings.Contains(m.View(), "backup: next") {
		t.Fatal("the footer does not say which model answers")
	}
	if m.modelName != "big/first:free" {
		t.Fatal("the owner's choice changed")
	}
}

// A backup is chosen from another provider's own list while the provider in
// use stays, and the saved list holds no key.
func TestABackupIsChosenFromAnotherProvider(t *testing.T) {
	m := testModel()
	m.stateDir, m.agent = t.TempDir(), &agent.Agent{}
	m.width, m.height = 110, 36
	m.baseURL, m.apiKey, m.modelName = "https://first.test/v1", "first-test-value", "a/main"
	m.client, _ = openai.New(openai.Config{BaseURL: m.baseURL, Model: m.modelName})
	m.modelCatalog = []openai.Model{{ID: "a/main"}, {ID: "a/second"}}
	m.loadBackups()
	t.Cleanup(func() { _ = os.Remove(backupsPath()) })
	m.runCommand("/backup add a/second")
	m.menu, m.backupAdding = nil, true
	m.Update(connectionMsg{switchProvider: true, client: m.client, config: openai.Config{BaseURL: "https://other.test/v1/", APIKey: "other-test-value"},
		models: []openai.Model{{ID: "b/free", ContextLength: 64000}}})
	if !strings.Contains(m.View(), "Choose a backup model · 1 of 1") {
		t.Fatalf("no list:\n%s", m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.baseURL != "https://first.test/v1" || m.modelName != "a/main" || len(m.modelCatalog) != 2 {
		t.Fatalf("the provider in use changed: %s %s", m.baseURL, m.modelName)
	}
	data, err := os.ReadFile(backupsPath())
	if err != nil || strings.Contains(string(data), "test-value") {
		t.Fatalf("saved %s %v", data, err)
	}
	again := testModel()
	again.loadBackups()
	if len(again.backupList) != 2 || again.backupList[1].BaseURL != "https://other.test/v1" || again.backupList[1].Context != 64000 {
		t.Fatalf("another window reads %+v", again.backupList)
	}
	m.runCommand("/backup up 2")
	if m.backupList[0].Model != "b/free" {
		t.Fatalf("order %+v", m.backupList)
	}
	m.runCommand("/backup remove 1")
	if len(m.backupList) != 1 || m.backupList[0].Model == "b/free" {
		t.Fatalf("after removing the first: %+v", m.backupList)
	}
	m.runCommand("/backup clear")
	if len(m.backupList) != 0 {
		t.Fatal("not removed")
	}
}

// After a restart the key typed for a backup's provider comes from the
// credential store.
func TestABackupKeepsItsKeyAfterARestart(t *testing.T) {
	store := map[string][]byte{}
	defer func(real func(string, string, []byte) ([]byte, error)) { secretStore = real }(secretStore)
	secretStore = func(dir, _ string, value []byte) ([]byte, error) {
		if value != nil {
			store[dir] = value
		}
		if store[dir] == nil {
			return nil, os.ErrNotExist
		}
		return store[dir], nil
	}
	var keys []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Authorization"))
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	out := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer out.Close()
	t.Cleanup(func() { _ = os.Remove(backupsPath()) })
	start := func() *model {
		m := testModel()
		m.stateDir, m.agent = t.TempDir(), &agent.Agent{}
		m.baseURL, m.modelName = out.URL, "first"
		m.client, _ = openai.New(openai.Config{BaseURL: out.URL, Model: "first"})
		m.loadBackups()
		return &m
	}
	answer := func(m *model) {
		t.Helper()
		stream, err := m.provider().Stream(context.Background(), provider.Request{Model: "first", Messages: []provider.Message{{Role: "user", Content: "hi"}}})
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Close()
	}
	m := start()
	m.backupAdding = true
	keep := m.backupCatalog(connectionMsg{config: openai.Config{BaseURL: server.URL, APIKey: "typed-test-value"}, models: []openai.Model{{ID: "next"}}})
	if batch, ok := keep().(tea.BatchMsg); ok {
		for _, work := range batch {
			if work != nil {
				work()
			}
		}
	} else {
		t.Fatal("the key is not kept")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	answer(m)
	answer(start())
	if len(keys) != 2 || keys[0] != "Bearer typed-test-value" || keys[1] != keys[0] {
		t.Fatalf("keys sent: %q", keys)
	}
}

func priced(id, in, out string, room int, supports ...string) openai.Model {
	entry := openai.Model{ID: id, ContextLength: room, Supports: supports}
	entry.Pricing.Prompt, entry.Pricing.Completion = json.Number(in), json.Number(out)
	return entry
}

// The free models of a provider are one line to pick, in every picker: it
// answers as the first of them, the others take over, and it follows the list.
func TestAllFreeModelsAreOneGroup(t *testing.T) {
	m := testModel()
	m.stateDir, m.agent = t.TempDir(), &agent.Agent{}
	m.width, m.height = 110, 40
	m.baseURL, m.apiKey = "https://first.test/v1", "first-test-value"
	m.client, _ = openai.New(openai.Config{BaseURL: m.baseURL, Model: "paid/main"})
	m.loadBackups()
	t.Cleanup(func() { _ = os.Remove(backupsPath()) })
	m.modelCatalog = []openai.Model{
		priced("paid/main", "0.000001", "0.000002", 900000, "tools"), priced("a/small:free", "0", "0", 60000, "tools"),
		priced("b/big:free", "0", "0", 500000, "tools"), priced("c/music", "0", "0", 900000, "temperature"),
		{ID: "c/song", ContextLength: 900000, Supports: []string{}, Pricing: priced("", "0", "0", 0).Pricing}, priced("~b/latest:free", "0", "0", 500000, "tools"), priced("d/unknown", "", "", 900000, "tools"),
	}
	each := priced("e/each", "0", "0", 900000, "tools")
	each.Pricing.Request = "0.1"
	if got := priceOf("0", "0", each.Pricing.Request); got != "$0.1 per request" {
		t.Fatalf("a price for each request shows as %q", got)
	}
	m.modelCatalog = append(m.modelCatalog, each)
	m.catalogUpdated = time.Now()
	m.enterPicker(2)
	if !strings.Contains(m.View(), "All free models (2)") {
		t.Fatalf("no group in the picker:\n%s", m.View())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.modelName != "b/big:free" {
		t.Fatalf("the group answers as %q", m.modelName)
	}
	members := func() string {
		var ids []string
		for _, entry := range m.backupList {
			for _, member := range entry.members() {
				ids = append(ids, member.BaseURL+" "+member.Model)
			}
		}
		return strings.Join(ids, ", ")
	}
	if got := members(); got != "https://first.test/v1 b/big:free, https://first.test/v1 a/small:free" {
		t.Fatalf("members: %s", got)
	}
	m.runCommand("/backup leave 1 b/big:free")
	if got := members(); got != "https://first.test/v1 a/small:free" {
		t.Fatalf("after leaving one out: %s", got)
	}
	m.refreshFree(m.baseURL, append(m.modelCatalog, priced("e/new:free", "0", "0", 70000, "tools")))
	if got := members(); got != "https://first.test/v1 e/new:free, https://first.test/v1 a/small:free" {
		t.Fatalf("after the provider's list changed: %s", got)
	}
	m.runCommand("/backup back 1 b/big:free")
	if got := members(); !strings.Contains(got, "b/big:free") || len(m.backupList) != 1 {
		t.Fatalf("after putting it back: %s", got)
	}
	// A provider that says no price offers no group.
	m.modelCatalog = []openai.Model{{ID: "x"}, {ID: "y"}}
	if rows := m.pickerCatalog(); len(rows) != 2 {
		t.Fatalf("a group was guessed: %+v", rows)
	}
}

// The list shows every backup model by name, on or off; one switch turns them
// all off and on, and each model turns on or off by itself.
func TestEveryBackupShowsByNameAndTurnsOnAndOff(t *testing.T) {
	m := testModel()
	m.stateDir, m.agent = t.TempDir(), &agent.Agent{}
	m.width, m.height = 120, 40
	m.baseURL, m.apiKey, m.modelName = "https://first.test/v1", "first-test-value", "a/main"
	m.client, _ = openai.New(openai.Config{BaseURL: m.baseURL, Model: m.modelName})
	m.modelCatalog = []openai.Model{priced("a/main", "0.1", "0.1", 9000, "tools"), priced("a/one:free", "0", "0", 1048576, "tools"), priced("a/two:free", "0", "0", 60000, "tools"), priced("a/paid", "0.1", "0.1", 9000, "tools")}
	m.loadBackups()
	t.Cleanup(func() { _ = os.Remove(backupsPath()) })
	m.runCommand("/backup add free")
	m.runCommand("/backup add a/paid")
	view := m.View()
	for _, want := range []string{"Backups are on", "a/one:free", "a/two:free", "1,048,576 context", "1. All free models (2) · first.test", "2. a/paid · first.test"} {
		if !strings.Contains(view, want) {
			t.Fatalf("%q is not shown:\n%s", want, view)
		}
	}
	if backupsOn(m.backupList) != 3 {
		t.Fatalf("on: %d", backupsOn(m.backupList))
	}
	m.runCommand("/backup off")
	if backupsOn(m.backupList) != 0 || !strings.Contains(m.View(), "Backups are off") || m.backups.Serving(m.baseURL, "a/main").Model != "a/main" {
		t.Fatalf("still on: %d\n%s", backupsOn(m.backupList), m.View())
	}
	again := testModel()
	again.loadBackups()
	if backupsOn(again.backupList) != 0 || len(again.backupList) != 2 {
		t.Fatalf("another window reads %+v", again.backupList)
	}
	m.runCommand("/backup leave 1 a/two:free")
	m.runCommand("/backup on")
	if backupsOn(m.backupList) != 2 {
		t.Fatalf("the choice left out was lost: %d", backupsOn(m.backupList))
	}
	m.runCommand("/backup off 2")
	if got := m.backupList[0].members(); backupsOn(m.backupList) != 1 || got[0].Model != "a/one:free" {
		t.Fatalf("one line off: %+v", m.backupList)
	}
	m.runCommand("/backup back 1 a/two:free")
	if backupsOn(m.backupList) != 2 || m.menu.items[m.menu.index].label != "a/two:free" {
		t.Fatalf("put back: %d, chosen row %q", backupsOn(m.backupList), m.menu.items[m.menu.index].label)
	}
}

// Each backup keeps its own choice when they are all turned off and on, one
// turned on alone is the only one on, and the provider's list changes nothing
// the owner chose.
func TestEachBackupKeepsItsOwnChoice(t *testing.T) {
	m := testModel()
	m.stateDir, m.agent = t.TempDir(), &agent.Agent{}
	m.width, m.height = 120, 40
	m.baseURL, m.apiKey, m.modelName = "https://first.test/v1", "first-test-value", "a/main"
	m.client, _ = openai.New(openai.Config{BaseURL: m.baseURL, Model: m.modelName})
	m.modelCatalog = []openai.Model{priced("a/main", "0.1", "0.1", 9000, "tools"), priced("a/one:free", "0", "0", 90000, "tools"), priced("a/two:free", "0", "0", 60000, "tools"), priced("a/paid", "0.1", "0.1", 9000, "tools")}
	m.loadBackups()
	t.Cleanup(func() { _ = os.Remove(backupsPath()) })
	m.runCommand("/backup add free")
	m.runCommand("/backup add a/paid")
	on := func() string {
		var ids []string
		for _, entry := range m.backupList {
			for _, member := range entry.members() {
				ids = append(ids, member.Model)
			}
		}
		return strings.Join(ids, " ")
	}
	for _, step := range []struct{ commands, want string }{
		{"/backup off 2|/backup off", ""},
		{"/backup on", "a/one:free a/two:free"},
		{"/backup off|/backup back 1 a/two:free", "a/two:free"},
		{"/backup off|/backup on 2", "a/paid"},
		{"/backup off 2|/backup on", "a/one:free a/two:free a/paid"},
		{"/backup off", ""},
	} {
		for _, command := range strings.Split(step.commands, "|") {
			m.runCommand(command)
		}
		if on() != step.want {
			t.Fatalf("after %s: on %q, want %q", step.commands, on(), step.want)
		}
	}
	m.refreshFree(m.baseURL, append(m.modelCatalog, priced("a/new:free", "0", "0", 70000, "tools")))
	if on() != "" || len(m.backupList[0].Group) != 3 {
		t.Fatalf("the provider's list turned on %q", on())
	}
	// Chosen for a role while backups are off: nothing claims they go on.
	if chosen := m.chooseFree(m.baseURL, "", m.modelCatalog); chosen.ID != "a/one:free" || on() != "" || !strings.Contains(m.blocks[len(m.blocks)-1].body, "Backups are off") {
		t.Fatalf("chose %q, on %q, said %q", chosen.ID, on(), m.blocks[len(m.blocks)-1].body)
	}
	m.runCommand("/backup on")
	m.runCommand("/backup leave 1 a/one:free")
	if chosen := m.chooseFree(m.baseURL, "", m.modelCatalog); chosen.ID != "a/two:free" {
		t.Fatalf("a model left out was chosen: %q", chosen.ID)
	}
	// From another provider's list the group joins the backups too.
	if chosen := m.chooseFree("https://other.test/v1", "", []openai.Model{priced("o/x:free", "0", "0", 9000, "tools")}); chosen.ID != "o/x:free" || !strings.Contains(on(), "o/x:free") {
		t.Fatalf("from another provider: %q, on %q", chosen.ID, on())
	}
}

// A member called at its own provider has the room that provider lists.
func TestAMemberElsewhereHasItsOwnRoom(t *testing.T) {
	m := testModel()
	m.baseURL = "https://first.test/v1"
	m.contextLimits = map[string]int{"near": 50000, "far": 1000}
	m.teamPlaces = map[string]backupModel{"far": {BaseURL: "https://other.test/v1", Context: 200000}}
	if m.orchestraBudget("far") != roomFor(200000, 0) || m.orchestraBudget("near") != roomFor(50000, 0) {
		t.Fatalf("far %d, near %d", m.orchestraBudget("far"), m.orchestraBudget("near"))
	}
}
