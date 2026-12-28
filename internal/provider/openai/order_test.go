package openai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// Mr. Code's own messages (the board, a correction) and the owner's words mid-
// work arrive as user turns between rounds. Every provider format must still
// get a valid order: each tool call answered before anything else, and for
// Anthropic strictly alternating turns with the results first.
func TestNotesAndSteeringKeepAValidOrder(t *testing.T) {
	call := provider.ToolCall{ID: "c1", Name: "read_file", Arguments: json.RawMessage(`{"path":"a"}`)}
	history := []provider.Message{
		{Role: "system", Content: "rules"},
		{Role: "user", Content: "fix it"},
		{Role: "assistant", Content: "reading", ToolCalls: []provider.ToolCall{call}},
		{Role: "tool", ToolCallID: "c1", Content: "file"},
		{Role: "user", Content: "Task 1 is open", Note: true},
		{Role: "assistant", Content: "rejected words"},
		{Role: "user", Content: "Correction", Note: true},
		{Role: "user", Content: "also keep the colors"},
	}
	for _, protocol := range []string{"", Responses, Messages} {
		t.Run("protocol="+protocol, func(t *testing.T) {
			body := make(chan map[string]any, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, _ := io.ReadAll(r.Body)
				var decoded map[string]any
				json.Unmarshal(data, &decoded)
				body <- decoded
				w.WriteHeader(500)
			}))
			defer server.Close()
			client, err := New(Config{BaseURL: server.URL, APIKey: "k", Model: "m", Protocol: protocol})
			if err != nil {
				t.Fatal(err)
			}
			if stream, err := client.Stream(context.Background(), provider.Request{Messages: history}); err == nil {
				stream.Close()
			}
			got := within(t, body)
			calls := map[string]string{"": `"tool_calls":[`, Responses: `"type":"function_call"`, Messages: `"type":"tool_use"`}[protocol]
			if whole, _ := json.Marshal(got); strings.Count(string(whole), calls) != 1 {
				t.Fatalf("the tool call was not sent once: %s", whole)
			}
			switch protocol {
			case "":
				msgs := got["messages"].([]any)
				for i, raw := range msgs {
					msg := raw.(map[string]any)
					if _, note := msg["note"]; note {
						t.Fatal("the note marker was sent to the provider")
					}
					if calls, ok := msg["tool_calls"].([]any); ok && len(calls) > 0 {
						next := msgs[i+1].(map[string]any)
						if next["role"] != "tool" {
							t.Fatalf("a tool call was not answered next: %v", next)
						}
					}
				}
			case Responses:
				items := got["input"].([]any)
				for i, raw := range items {
					if raw.(map[string]any)["type"] == "function_call" {
						if items[i+1].(map[string]any)["type"] != "function_call_output" {
							t.Fatalf("a function call was not answered next: %v", items[i+1])
						}
					}
				}
			case Messages:
				turns := got["messages"].([]any)
				for i, raw := range turns {
					turn := raw.(map[string]any)
					if i > 0 && turns[i-1].(map[string]any)["role"] == turn["role"] {
						t.Fatalf("two %s turns in a row", turn["role"])
					}
					for _, block := range turn["content"].([]any) {
						if block.(map[string]any)["type"] == "tool_use" {
							first := turns[i+1].(map[string]any)["content"].([]any)[0].(map[string]any)
							if first["type"] != "tool_result" {
								t.Fatalf("a tool use was not answered first: %v", first)
							}
						}
					}
				}
				if first := turns[0].(map[string]any)["role"]; first != "user" {
					t.Fatalf("the conversation starts with %v", first)
				}
			}
		})
	}
}

// within is what was sent, or the end of the test when nothing was.
func within[T any](t *testing.T, sent chan T) T {
	t.Helper()
	select {
	case got := <-sent:
		return got
	case <-time.After(20 * time.Second):
		t.Fatal("nothing was sent")
		panic("")
	}
}
