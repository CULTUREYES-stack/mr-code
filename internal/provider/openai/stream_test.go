package openai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mohamedhajeri/mr-code/internal/provider"
)

func TestStreamTextAndToolFragment(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-secret" {
			t.Error("authorization header missing")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"read_file\",\"arguments\":\"{\\\"path\\\":\\\"README.md\\\"}\"}}]}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	client, err := New(Config{BaseURL: server.URL + "/v1", APIKey: "test-secret", Model: "mock-model"})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := client.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: "user", Content: "hello"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	e1, err := stream.Next(context.Background())
	if err != nil || e1.TextDelta != "hello" {
		t.Fatalf("event=%+v err=%v", e1, err)
	}
	e2, err := stream.Next(context.Background())
	if err != nil || e2.ToolCall == nil {
		t.Fatalf("event=%+v err=%v", e2, err)
	}
	if e2.ToolCall.ID != "call_1" || e2.ToolCall.Name != "read_file" || !strings.Contains(string(e2.ToolCall.Arguments), "README.md") {
		t.Fatalf("tool call=%+v", e2.ToolCall)
	}
	if _, err := stream.Next(context.Background()); err == nil {
		t.Fatal("expected end of stream")
	}
}

func TestHTTPErrorDoesNotLeakCredential(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream rejected super-secret", http.StatusUnauthorized)
	}))
	defer server.Close()
	client, err := New(Config{BaseURL: server.URL, APIKey: "super-secret", Model: "mock"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Stream(context.Background(), provider.Request{})
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "super-secret") {
		t.Fatalf("credential leaked: %v", err)
	}
}
