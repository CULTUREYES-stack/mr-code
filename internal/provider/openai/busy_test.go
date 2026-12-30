package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

func TestBusyRefusalsAndOutputLimits(t *testing.T) {
	for code, want := range map[int]bool{429: true, 529: true, 500: true, 503: true, 400: false, 401: false, 402: false, 404: false} {
		if busyStatus(code) != want {
			t.Fatalf("HTTP %d busy = %t", code, !want)
		}
	}
	if retryAfter("20") != 20*time.Second || retryAfter("") != 0 || retryAfter("soon") != 0 {
		t.Fatal("Retry-After in seconds not read")
	}
	if got := outputCapFrom("max_tokens: 64000 > 32000, which is the maximum allowed number of output tokens for claude-x"); got != 32000 {
		t.Fatalf("cap = %d", got)
	}
	if outputCapFrom("messages: too long") != 0 {
		t.Fatal("a refusal about something else named a cap")
	}
	c := &Client{}
	if c.outputCap("m") != unnamedCap || c.ownCap("m") != 0 {
		t.Fatal("default output room")
	}
	c.setOutputCap("m", 8192)
	if c.outputCap("m") != 8192 || c.outputCap("other") != unnamedCap {
		t.Fatal("caps are per model")
	}
}

// What a provider says about waiting is read in each form it is written in,
// never past a day; no money left is not a wait.
func TestTheWaitAProviderNames(t *testing.T) {
	near := func(got, want time.Duration) bool { return got > want-5*time.Second && got <= want+time.Second }
	if got := retryAfter(time.Now().Add(time.Minute).UTC().Format(http.TimeFormat)); !near(got, time.Minute) {
		t.Errorf("a date: %s", got)
	}
	reset := func(value string) time.Duration {
		return (&Client{}).refusal(func(name string) string {
			return map[string]string{"X-RateLimit-Reset": value, "X-RateLimit-Remaining": "0"}[name]
		}, errors.New("x")).Wait
	}
	soon := time.Now().Add(time.Minute)
	for value, want := range map[string]time.Duration{"60": time.Minute, fmt.Sprint(soon.Unix()): time.Minute, fmt.Sprint(soon.UnixMilli()): time.Minute, "999999": 24 * time.Hour} {
		if got := reset(value); !near(got, want) {
			t.Errorf("reset %s: %s", value, got)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "enforced_spend_limit_reached", http.StatusTooManyRequests)
	}))
	defer server.Close()
	client, err := New(Config{BaseURL: server.URL, APIKey: "test-key", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: "user", Content: "hi"}}})
	var busy *provider.Busy
	if err == nil || errors.As(err, &busy) {
		t.Errorf("a spend limit was called busy: %v", err)
	}
}

// Each provider names a model's room its own way.
func TestAModelsRoomUnderEachName(t *testing.T) {
	for field, room := range map[string]func(Model) int{
		"context_length": func(m Model) int { return m.ContextLength }, "context_window": func(m Model) int { return m.ContextLength },
		"max_context_length": func(m Model) int { return m.ContextLength }, "max_model_len": func(m Model) int { return m.ContextLength },
		"max_completion_tokens": func(m Model) int { return m.MaxOutput }, "max_output_tokens": func(m Model) int { return m.MaxOutput },
	} {
		var m Model
		if err := json.Unmarshal([]byte(`{"id":"x","`+field+`":4096}`), &m); err != nil || room(m) != 4096 {
			t.Errorf("%s: %+v %v", field, m, err)
		}
	}
}

// OpenRouter lists its models to anybody, so its key is checked apart. What
// only it or OpenAI understands is not sent to another address, and the
// company that answered is kept.
func TestWhatEachAddressIsSent(t *testing.T) {
	refuses := roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 401, Header: http.Header{}, Body: http.NoBody}, nil
	})
	c, err := New(Config{BaseURL: openRouter, APIKey: "test-key", Model: "m", Client: &http.Client{Transport: refuses}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Models(context.Background()); err == nil || !strings.Contains(err.Error(), "key check returned HTTP 401") {
		t.Errorf("a wrong key: %v", err)
	}
	var sent string
	tries := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		sent, tries = string(data), tries+1
		if r.URL.Path == "/messages" && tries == 2 {
			http.Error(w, "max_tokens: 64000 > 4096, which is the maximum allowed number of output tokens for m", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, "data: {\"provider\":\"Some Company\",\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	ask := func(protocol string) (provider.Event, error) {
		c, err := New(Config{BaseURL: server.URL, APIKey: "test-key", Model: "m", Protocol: protocol})
		if err != nil {
			t.Fatal(err)
		}
		stream, err := c.Stream(context.Background(), provider.Request{SessionID: "chat-1", Messages: []provider.Message{{Role: "user", Content: "hi"}}})
		if err != nil {
			return provider.Event{}, err
		}
		defer stream.Close()
		return stream.Next(context.Background())
	}
	if event, err := ask(""); err != nil || !strings.Contains(event.ServedBy, "Some Company") || strings.Contains(sent, "chat-1") {
		t.Errorf("served by %q, sent %s, %v", event.ServedBy, sent, err)
	}
	if _, _ = ask(Messages); tries != 3 || !strings.Contains(sent, `"max_tokens":4096`) {
		t.Errorf("after a refusal for its room, sent %s in %d", sent, tries)
	}
}

// Where the protocol wants a number, it is the provider's: from its list, or
// from its refusal when it lists none. The owner can set less, never more.
func TestTheLongestReplyIsTheProviders(t *testing.T) {
	defer func(room int) { DefaultOutputCap = room }(DefaultOutputCap)
	for _, c := range []struct {
		name          string
		listed, owner int
		refuse        func(sent int) string
		want, tries   int // the last number sent, and in how many requests
		next          int // what the request after it asks for
	}{
		{"listed", 128000, 0, nil, 128000, 1, 128000},
		{"the owner's is less", 128000, 9000, nil, 9000, 1, 9000},
		{"the owner's is more", 8192, 9000, nil, 8192, 1, 8192},
		{"named by the refusal", 0, 0, func(sent int) string {
			return map[bool]string{true: "max_tokens: 1048576 > 32000, which is the maximum allowed number of output tokens"}[sent > 32000]
		}, 32000, 2, 32000},
		{"refused without a number", 0, 0, func(sent int) string { return map[bool]string{true: "max_tokens is too large"}[sent > 64000] }, 64000, 5, 64000},
		{"the room is named in words", 0, 0, func(sent int) string {
			return map[bool]string{true: "This model's maximum context length is 131072 tokens. However, you requested 1030000 tokens (6000 in the messages, 1024000 in the completion)."}[sent > 125072]
		}, 125072, 2, unnamedCap},
		{"no room left beside a long chat", 64000, 0, func(sent int) string {
			return map[bool]string{true: "input length and `max_tokens` exceed context limit: 188240 + 64000 > 200000"}[sent > 11760]
		}, 11760, 2, 64000},
	} {
		DefaultOutputCap = c.owner
		var sent []int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Max int `json:"max_tokens"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			sent = append(sent, body.Max)
			if c.refuse != nil && c.refuse(body.Max) != "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, c.refuse(body.Max))
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
		}))
		client, err := New(Config{BaseURL: server.URL, Model: "m", Protocol: Messages})
		if err != nil {
			t.Fatal(err)
		}
		client.UseAnswerRooms([]Model{{ID: "m", ContextLength: 200000, MaxOutput: c.listed}})
		stream, err := client.Stream(t.Context(), provider.Request{Messages: []provider.Message{{Role: "user", Content: "hi"}}})
		if err != nil {
			t.Errorf("%s: %v after %v", c.name, err, sent)
			server.Close()
			continue
		}
		_ = stream.Close()
		if sent[len(sent)-1] != c.want || len(sent) != c.tries || client.outputCap("m") != c.next {
			t.Errorf("%s: sent %v, next %d", c.name, sent, client.outputCap("m"))
		}
		server.Close()
	}
}
