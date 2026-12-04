package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mohamedhajeri/mr-code/internal/provider"
)

func TestStreamTextToolFragmentsAndUsage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path=%s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Error("authorization header missing")
		}
		var body struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
			Tools  []any  `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if body.Model != "test-model" || !body.Stream || len(body.Tools) != 1 {
			t.Errorf("request body=%+v", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"read_\",\"arguments\":\"{\\\"path\\\":\"}}]}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"name\":\"file\",\"arguments\":\"\\\"README.md\\\"}\"}}]}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":3}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	client, err := New(Config{BaseURL: server.URL + "/v1", APIKey: "test-secret", Model: "test-model"})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := client.Stream(context.Background(), provider.Request{Tools: []provider.ToolSpec{{Name: "read_file", Parameters: map[string]any{"type": "object"}}}})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var text strings.Builder
	var fragments []provider.ToolCall
	var sawFinish, sawUsage bool
	for {
		event, e := stream.Next(context.Background())
		if e != nil {
			break
		}
		text.WriteString(event.TextDelta)
		if event.ToolCall != nil {
			fragments = append(fragments, *event.ToolCall)
		}
		if event.FinishReason == "tool_calls" {
			sawFinish = true
		}
		if event.Usage != nil {
			if event.Usage.PromptTokens != 11 {
				t.Errorf("usage=%+v", event.Usage)
			}
			sawUsage = true
		}
	}
	if text.String() != "hello" {
		t.Fatalf("text=%q", text.String())
	}
	if len(fragments) != 2 {
		t.Fatalf("fragments=%+v", fragments)
	}
	if fragments[0].Index == nil || *fragments[0].Index != 0 || fragments[1].Index == nil || *fragments[1].Index != 0 {
		t.Fatal("missing tool indexes")
	}
	if fragments[0].Name != "read_" || fragments[1].Name != "file" {
		t.Fatalf("fragment names=%q,%q", fragments[0].Name, fragments[1].Name)
	}
	if !json.Valid(append(append([]byte{}, fragments[0].Arguments...), fragments[1].Arguments...)) {
		t.Fatal("argument fragments did not reconstruct valid JSON")
	}
	if !sawFinish || !sawUsage {
		t.Fatalf("finish=%v usage=%v", sawFinish, sawUsage)
	}
}

func TestHTTPErrorRedactsAPIKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream echoed super-secret", http.StatusUnauthorized)
	}))
	defer server.Close()
	client, err := New(Config{BaseURL: server.URL, APIKey: "super-secret", Model: "mock"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Stream(context.Background(), provider.Request{})
	if err == nil {
		t.Fatal("expected HTTP error")
	}
	if strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("credential leaked: %v", err)
	}
}
