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

func TestNativeProviderCatalogAndToolContinuation(t *testing.T) {
	for _, tc := range []struct {
		protocol string
		sse      string
	}{
		{Responses, `
{"type":"response.output_text.delta","delta":"First"}
{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","call_id":"call_1","name":"lookup"}}
{"type":"response.function_call_arguments.delta","output_index":2,"delta":"{\"q\":"}
{"type":"response.function_call_arguments.delta","output_index":2,"delta":"\"x\"}"}
{"type":"response.function_call_arguments.done","output_index":2,"arguments":"{\"q\":\"x\"}"}
{"type":"response.completed","response":{"usage":{"input_tokens":3,"output_tokens":4},"output":[{"type":"reasoning","encrypted_content":"opaque"},{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{\"q\":\"x\"}"}]}}`},
		{Messages, `
{"type":"message_start","message":{"usage":{"input_tokens":2,"cache_read_input_tokens":1}}}
{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"First"}}
{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_1","name":"lookup","input":{}}}
{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"q\":\"x\"}"}}
{"type":"content_block_stop","index":1}
{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":4}}
{"type":"message_stop"}`},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			reqs := make(chan string, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.protocol == Messages {
					if r.Header.Get("x-api-key") != "fixture" || r.Header.Get("anthropic-version") == "" || r.Header.Get("Authorization") != "" {
						t.Error("missing Anthropic API headers")
					}
				} else if r.Header.Get("Authorization") != "Bearer fixture" {
					t.Error("missing OpenAI API key")
				}
				if r.URL.Path == "/models" {
					fmt.Fprint(w, `{"data":[{"id":"native","display_name":"Native Test"}]}`)
					return
				}
				if r.URL.Path != "/"+tc.protocol {
					t.Errorf("wrong stream route %s", r.URL.Path)
				}
				data, _ := io.ReadAll(r.Body)
				reqs <- string(data)
				w.Header().Set("Content-Type", "text/event-stream")
				for _, line := range strings.Split(strings.TrimSpace(tc.sse), "\n") {
					fmt.Fprintf(w, "data: %s\n\n", line)
				}
			}))
			defer server.Close()
			ctx := context.Background()
			client, err := New(Config{BaseURL: server.URL, Model: "native", APIKey: "fixture", Protocol: tc.protocol})
			if err != nil {
				t.Fatal(err)
			}
			models, err := client.Models(ctx)
			if err != nil || len(models) != 1 || models[0].Name != "Native Test" {
				t.Fatalf("catalog = %v, %v", models, err)
			}
			req := provider.Request{
				Messages: []provider.Message{{Role: "system", Content: "Use tools"}, {Role: "user", Content: "Find x"}},
				Tools:    []provider.ToolSpec{{Name: "lookup", Parameters: map[string]string{"type": "object"}}},
			}
			stream, err := client.Stream(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			var reply provider.Message
			reply.Role = "assistant"
			var call provider.ToolCall
			var usage *provider.Usage
			for {
				event, err := stream.Next(ctx)
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				reply.Content += event.TextDelta
				if event.Replay != nil {
					reply.Replay = event.Replay
				}
				if event.Usage != nil {
					usage = event.Usage
				}
				for _, frag := range event.ToolCalls {
					if frag.ID != "" {
						call.ID, call.Name = frag.ID, frag.Name
					}
					call.Arguments = append(call.Arguments, frag.Arguments...)
				}
			}
			stream.Close()
			if reply.Content != "First" || call.ID != "call_1" || call.Name != "lookup" || string(call.Arguments) != `{"q":"x"}` || usage == nil || usage.PromptTokens != 3 || usage.CompletionTokens != 4 || (tc.protocol == Messages && usage.CachedTokens != 1) {
				t.Fatalf("reply=%+v, call=%+v, usage=%+v", reply, call, usage)
			}
			reply.ToolCalls = []provider.ToolCall{call}
			req.Messages = append(req.Messages, reply, provider.Message{Role: "tool", ToolCallID: call.ID, Content: "found"})
			continuation, err := client.Stream(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			continuation.Close()
			first, second := <-reqs, <-reqs
			if !json.Valid([]byte(second)) {
				t.Fatal(second)
			}
			expected := []string{`"type":"tool_result"`, `"tool_use_id":"call_1"`, `"input_schema":`}
			if tc.protocol == Responses {
				expected = []string{`"type":"function_call_output"`, `"call_id":"call_1"`, `"encrypted_content":"opaque"`, `"store":false`}
				if !strings.Contains(first, `"reasoning.encrypted_content"`) || reply.Replay == nil {
					t.Fatal("missing opt-in or replay")
				}
				other, _ := New(Config{BaseURL: server.URL, Model: "another", APIKey: "fixture", Protocol: Responses})
				payload, _, _ := other.nativePayload("another", req)
				data, _ := json.Marshal(payload)
				if strings.Contains(string(data), `"encrypted_content":`) {
					t.Fatal("replayed opaque output through a different model")
				}
			}
			for _, prefix := range expected {
				if !strings.Contains(second, prefix) {
					t.Errorf("missing %s in %s", prefix, second)
				}
			}
		})
	}
}

func TestAnthropicPayloadMarksReusablePrefixForPromptCaching(t *testing.T) {
	// The address Mr. Code really uses for Anthropic.
	client, err := New(Config{BaseURL: "https://api.anthropic.com/v1", Model: "fixture", Protocol: Messages})
	if err != nil {
		t.Fatal(err)
	}
	body, _, _ := client.nativePayload("fixture", provider.Request{
		Messages: []provider.Message{{Role: "system", Content: "Stable instructions"}, {Role: "user", Content: "Question"}},
		Tools:    []provider.ToolSpec{{Name: "read_file", Parameters: map[string]string{"type": "object"}}},
	})
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"cache_control":{"type":"ephemeral"}`, `"text":"Stable instructions"`} {
		if !strings.Contains(string(encoded), want) {
			t.Fatalf("Anthropic reusable prefix missing %s: %s", want, encoded)
		}
	}
	// Anthropic refuses more than four marks: one on the instructions, one on
	// the newest block, none per tool.
	if marks := strings.Count(string(encoded), "cache_control"); marks != 2 {
		t.Fatalf("%d cache marks: %s", marks, encoded)
	}
}
