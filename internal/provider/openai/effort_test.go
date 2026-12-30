package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// The owner's /effort goes in each kind of request under its own name, and
// nothing is sent when it is not set.
func TestEffortIsSentInEachProvidersOwnWay(t *testing.T) {
	defer SetEffort("")
	for _, tc := range []struct{ effort, rule, protocol, field, sent string }{
		{"high", "", "", "reasoning_effort", "high"},
		{"high", "low", Responses, "reasoning", "high"},
		{"high", "low", Messages, "output_config", "high"},
		{"", "low", "", "reasoning_effort", "low"},
		{"", "low", Responses, "reasoning", "low"},
		{"", "low", Messages, "output_config", "low"},
		{"", "low", Converse, "outputConfig", "low"},
		{"", "low", "openrouter", "reasoning", "low"},
		{"high", "low", "openrouter", "reasoning", "high"},
		{OwnEffort, "low", "", "", ""},
		{"", "", "", "", ""},
	} {
		SetEffort(tc.effort)
		body := make(chan map[string]any, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			var decoded map[string]any
			json.Unmarshal(data, &decoded)
			body <- decoded
			w.WriteHeader(500)
		}))
		cfg := Config{BaseURL: server.URL, APIKey: "k", Model: "m", Protocol: tc.protocol}
		if tc.protocol == "openrouter" { // known by its address
			cfg = Config{BaseURL: "https://openrouter.ai/api/v1", Model: "m", Client: &http.Client{Transport: providerFixtureTransport{server.URL, server.Client().Transport}}}
		}
		client, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if stream, err := client.Stream(context.Background(), provider.Request{Effort: tc.rule, Messages: []provider.Message{{Role: "user", Content: "hi"}}}); err == nil {
			stream.Close()
		}
		got := within(t, body)
		server.Close()
		for _, name := range []string{"reasoning_effort", "reasoning", "output_config", "outputConfig"} {
			if _, sent := got[name]; sent != (name == tc.field) {
				t.Fatalf("effort %q, protocol %q: %s sent=%v", tc.effort, tc.protocol, name, sent)
			}
			if name == tc.field && !strings.Contains(fmt.Sprint(got[name]), tc.sent) {
				t.Fatalf("%+v: sent %v", tc, got[name])
			}
		}
	}
}

// A provider that names each model's kind keeps only the chat models, and a
// model's effort setting is read from the parameters the provider lists.
func TestOnlyChatModelsAndWhoThinks(t *testing.T) {
	list, err := decodeModels([]byte(`[{"id":"a","type":"chat"},{"id":"b","type":"language"},{"id":"c","type":"embedding"},{"id":"d","type":"model"},{"id":"e"}]`))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range list {
		ids = append(ids, m.ID)
	}
	if strings.Join(ids, ",") != "a,d,e" {
		t.Fatalf("kept %v", ids)
	}
	if list, err = decodeModels([]byte(`[{"id":"a","type":"language"},{"id":"b","type":"embedding"}]`)); err != nil || len(list) != 1 || list[0].ID != "a" {
		t.Fatalf("kept %v, %v", list, err)
	}
	models, err := decodeModels([]byte(`[{"id":"own","reasoning":{"supported_efforts":["max","high","low","none"],"default_effort":"max"}},{"id":"all","reasoning":{"supported_efforts":null}},{"id":"fixed","reasoning":{"mandatory":true}},{"id":"plain","supported_parameters":["tools"]},{"id":"silent"}]`))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range models {
		levels, listed := m.Efforts()
		got[m.ID] = fmt.Sprint(listed, levels)
	}
	want := map[string]string{"own": "true [none low high max]", "all": "true [none minimal low medium high xhigh max]", "fixed": "true []", "plain": "true []", "silent": "false []"}
	for id, w := range want {
		if got[id] != w {
			t.Fatalf("%s: %s, want %s", id, got[id], w)
		}
	}
	if models[0].Reasoning.Default != "max" {
		t.Fatal("the model's own default was lost")
	}
}

// The owner's choice of company goes to OpenRouter only, and nothing is sent
// when none is set.
func TestTheCompanyChoiceIsSentToOpenRouterOnly(t *testing.T) {
	defer SetRoute("")
	for _, tc := range []struct{ route, address, want string }{
		{"throughput", "https://openrouter.ai/api/v1", "map[sort:throughput]"},
		{"", "https://openrouter.ai/api/v1", "<nil>"},
		{"price", "https://api.openai.com/v1", "<nil>"},
	} {
		SetRoute(tc.route)
		body := make(chan map[string]any, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var decoded map[string]any
			json.NewDecoder(r.Body).Decode(&decoded)
			body <- decoded
			w.WriteHeader(500)
		}))
		client, err := New(Config{BaseURL: tc.address, Model: "m", Client: &http.Client{Transport: providerFixtureTransport{server.URL, server.Client().Transport}}})
		if err != nil {
			t.Fatal(err)
		}
		if stream, err := client.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: "user", Content: "hi"}}}); err == nil {
			stream.Close()
		}
		got := within(t, body)
		server.Close()
		if fmt.Sprint(got["provider"]) != tc.want {
			t.Fatalf("%+v: sent %v", tc, got["provider"])
		}
	}
}

// Each provider writes a model's levels its own way; all are read, in the
// provider's own words, a new one too.
func TestEveryProvidersOwnEffortLevels(t *testing.T) {
	models, err := decodeModels([]byte(`[
		{"id":"anthropic","capabilities":{"effort":{"supported":true,"max":{"supported":true},"low":{"supported":true},"high":{"supported":true},"medium":{"supported":true},"xhigh":null}}},
		{"id":"anthropic without","capabilities":{"effort":{"supported":false,"low":{"supported":false}}}},
		{"id":"deepseek","effort":{"supported_levels":["low","high","max"],"default_level":"high"}},
		{"id":"mistral","capabilities":{"reasoning":true},"reasoning_efforts":["none","high"]},
		{"id":"requesty","reasoning":{"supported_efforts":["none","min","low","ultra"]}},
		{"id":"mistral silent","capabilities":{"reasoning":true},"reasoning_efforts":null}]`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"anthropic": "true [low medium high max] ", "anthropic without": "true [] ", "deepseek": "true [low high max] high",
		"mistral": "true [none high] ", "requesty": "true [none min low ultra] ", "mistral silent": "false [] "}
	for _, m := range models {
		levels, listed := m.Efforts()
		own := ""
		if m.Reasoning != nil {
			own = m.Reasoning.Default
		}
		if got := fmt.Sprint(listed, levels) + " " + own; got != want[m.ID] {
			t.Errorf("%s: %q, want %q", m.ID, got, want[m.ID])
		}
	}
}
