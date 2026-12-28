package openai

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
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
			first, second := within(t, reqs), within(t, reqs)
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
				req.Messages = other.thinkingBack("another", other.scope("another"), req.Messages)
				payload, _ := other.nativePayload("another", req)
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
	body, _ := client.nativePayload("fixture", provider.Request{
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

// An error in the middle of a reply is told in the provider's own words, and a
// short trouble is asked again.
func TestAStreamErrorKeepsTheProvidersWords(t *testing.T) {
	for name, c := range map[string]struct {
		event, want string
		again       bool
	}{
		"flat":     {`{"type":"error","code":"server_error","message":"The server had a fault."}`, "The server had a fault.", true},
		"flat, no": {`{"type":"error","code":"invalid_prompt","message":"Not this prompt."}`, "Not this prompt.", false},
		"nested":   {`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, "Overloaded", true},
		"failed":   {`{"type":"response.failed","response":{"error":{"code":"rate_limit_exceeded","message":"Too fast."}}}`, "Too fast.", true},
	} {
		_, err := (&sseStream{}).nativeEvent([]byte(c.event))
		var busy *provider.Busy
		if err == nil || !strings.Contains(err.Error(), c.want) || errors.As(err, &busy) != c.again {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A reply stopped halfway is counted with what it had used, and once.
func TestAStoppedNativeReplyIsCounted(t *testing.T) {
	start := "data: " + `{"type":"message_start","message":{"usage":{"input_tokens":70}}}` + "\n\n"
	word := "data: " + `{"type":"content_block_delta","delta":{"type":"text_delta","text":"Hi"}}` + "\n\n"
	end := "data: " + `{"type":"message_stop"}` + "\n\n"
	for name, body := range map[string]string{"stopped": start + word + word, "whole": start + word + end} {
		var heard []int
		ctx := WithUsage(context.Background(), func(_ string, u provider.Usage) { heard = append(heard, u.PromptTokens) })
		s := &sseStream{ctx: ctx, cancel: func(error) {}, protocol: Messages, body: io.NopCloser(strings.NewReader("")), reader: bufio.NewReader(strings.NewReader(body))}
		if _, err := s.Next(ctx); err != nil {
			t.Fatal(err)
		}
		if name == "whole" {
			if _, err := s.Next(ctx); err != nil {
				t.Fatal(err)
			}
		}
		_ = s.Close()
		if !slices.Equal(heard, []int{70}) {
			t.Errorf("%s: counted %v", name, heard)
		}
	}
}

// How a reply ended is told the same way whatever the provider calls it, and
// one cut before its end is not a whole one.
func TestHowANativeReplyEnded(t *testing.T) {
	stopped := func(why string) string {
		return `{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"hm"}}|{"type":"message_delta","delta":{"stop_reason":"` + why + `"}}|{"type":"message_stop"}`
	}
	short := func(why string) string {
		return `{"type":"response.incomplete","response":{"incomplete_details":{"reason":"` + why + `"}}}`
	}
	for _, c := range []struct{ protocol, sent, want string }{
		{Messages, stopped("end_turn"), "stop"}, {Messages, stopped("max_tokens"), "length"},
		{Messages, stopped("model_context_window_exceeded"), "context_limit"}, {Messages, stopped("refusal"), "content_filter"},
		{Messages, `{"type":"content_block_delta","delta":{"type":"text_delta","text":"Hi"}}`, ""},
		{Responses, `{"type":"response.completed","response":{}}`, "stop"}, {Responses, short("max_output_tokens"), "length"},
		{Responses, short("content_filter"), "content_filter"}, {Responses, short("context_length_exceeded"), "context_limit"},
		{Responses, `{"type":"response.output_text.delta","delta":"Hi"}`, ""},
	} {
		body := "data: " + strings.ReplaceAll(c.sent, "|", "\n\ndata: ") + "\n\n"
		s := &sseStream{ctx: context.Background(), cancel: func(error) {}, protocol: c.protocol, body: io.NopCloser(strings.NewReader("")), reader: bufio.NewReader(strings.NewReader(body))}
		finish, thought := "", ""
		var err error
		for err == nil {
			var event provider.Event
			event, err = s.Next(context.Background())
			finish, thought = finish+event.FinishReason, thought+event.ThinkingDelta
		}
		if finish != c.want || (c.want == "") != errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(c.sent, "thinking") != (thought == "hm") {
			t.Errorf("%s: ended %q, thought %q, %v", c.sent, finish, thought, err)
		}
	}
}

// A model gets its own thinking back with the step it came with, in the form
// it came in, and no other model gets it.
func TestThinkingGoesBackToItsModel(t *testing.T) {
	var frames string
	for _, f := range [][2]string{
		{"contentBlockDelta", `{"contentBlockIndex":0,"delta":{"reasoningContent":{"text":"h"}}}`},
		{"contentBlockDelta", `{"contentBlockIndex":0,"delta":{"reasoningContent":{"text":"m"}}}`},
		{"contentBlockDelta", `{"contentBlockIndex":0,"delta":{"reasoningContent":{"signature":"s1"}}}`},
		{"contentBlockDelta", `{"contentBlockIndex":1,"delta":{"reasoningContent":{"redactedContent":"b3BhcXVl"}}}`},
		{"contentBlockDelta", `{"contentBlockIndex":2,"delta":{"text":"Look"}}`},
		{"contentBlockStart", `{"contentBlockIndex":3,"start":{"toolUse":{"toolUseId":"c1","name":"look"}}}`},
		{"contentBlockStop", `{"contentBlockIndex":3}`},
		{"messageStop", `{"stopReason":"tool_use"}`},
		{"metadata", `{"usage":{"inputTokens":1}}`},
	} {
		frames += string(awsFrame("event", f[0], f[1]))
	}
	chat := func(deltas ...string) string {
		out := ""
		for _, delta := range append(deltas, `"content":"Look"`, `"tool_calls":[{"index":0,"id":"c1","function":{"name":"look","arguments":"{}"}}]`) {
			out += `data: {"choices":[{"delta":{` + delta + "}}]}\n\n"
		}
		return out + "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"
	}
	for name, c := range map[string]struct{ protocol, reply, back string }{
		"its own field": {"", chat(`"reasoning_content":"h"`, `"reasoning_content":"m"`), `"reasoning_content":"hm"`},
		"plain":         {"", chat(`"reasoning":"h"`, `"reasoning":"m"`), `"reasoning":"hm"`},
		"details": {"", chat(`"reasoning":"h","reasoning_details":[{"type":"reasoning.text","text":"h","index":0,"format":"f"}]`, `"reasoning":"m","reasoning_details":[{"type":"reasoning.text","text":"m","index":0}]`,
			`"reasoning_details":[{"type":"reasoning.text","signature":"s1","index":0}]`, `"reasoning_details":[{"type":"reasoning.encrypted","data":"opaque","index":1}]`),
			`"reasoning_details":[{"format":"f","index":0,"signature":"s1","text":"hm","type":"reasoning.text"},{"data":"opaque","index":1,"type":"reasoning.encrypted"}]`},
		"none, as it says": {"", chat(`"reasoning_details":[]`), `"reasoning_details":[]`},
		"messages": {Messages, `data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hm"}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"s1"}}

data: {"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"opaque"}}

data: {"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}

data: {"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"Look"}}

data: {"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"c1","name":"look","input":{}}}

data: {"type":"content_block_stop","index":3}

data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{}}

data: {"type":"message_stop"}

`, `"content":[{"signature":"s1","thinking":"hm","type":"thinking"},{"data":"opaque","type":"redacted_thinking"},{"text":"Look","type":"text"},{"id":"c1","input":{},"name":"look","type":"tool_use"}]`},
		"converse": {Converse, frames, `"content":[{"reasoningContent":{"reasoningText":{"signature":"s1","text":"hm"}}},{"reasoningContent":{"redactedContent":"b3BhcXVl"}},{"text":"Look"},{"toolUse":{"input":{},"name":"look","toolUseId":"c1"}}]`},
	} {
		sent, refuse := "", 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, _ := io.ReadAll(r.Body)
			sent = string(data)
			if refuse > 0 && strings.Contains(sent, c.back) {
				refuse--
				http.Error(w, "the reasoning or thinking blocks cannot be modified", http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, c.reply)
		}))
		client, err := New(Config{BaseURL: server.URL, Model: "m", Protocol: c.protocol})
		if err != nil {
			t.Fatal(err)
		}
		reply := provider.Message{Role: "assistant", Content: "Look", ToolCalls: []provider.ToolCall{{ID: "c1", Name: "look", Arguments: json.RawMessage(`{}`)}}}
		talk := []provider.Message{{Role: "user", Content: "Go"}, reply, {Role: "tool", ToolCallID: "c1", Content: "seen"}}
		ask := func(model string) {
			t.Helper()
			stream, err := client.Stream(context.Background(), provider.Request{Model: model, Messages: talk})
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			for {
				event, err := stream.Next(context.Background())
				if err != nil {
					break
				}
				if event.Replay != nil {
					talk[1].Replay = event.Replay
				}
			}
			_ = stream.Close()
		}
		ask("m")
		if strings.Contains(sent, c.back) {
			t.Fatalf("%s: sent before it was thought", name)
		}
		if ask("m"); !strings.Contains(sent, c.back) {
			t.Errorf("%s: sent\n%s\nwithout\n%s", name, sent, c.back)
		}
		if provider.Size(talk[1:2]) <= provider.Size([]provider.Message{reply}) {
			t.Errorf("%s: the thinking takes no room", name)
		}
		if ask("another"); strings.Contains(sent, c.back) {
			t.Errorf("%s: another model got it", name)
		}
		ask("m") // the thinking kept is this model's again
		// Refused twice, it stays out, and the work goes on.
		refuse = 2
		if ask("m"); refuse != 0 || strings.Contains(sent, c.back) || !strings.Contains(sent, "Look") {
			t.Errorf("%s: after a refusal, sent %s", name, sent)
		}
		server.Close()
	}
}

// DeepSeek refuses a step without the field, such as one another model took.
func TestAStepWithoutThinkingIsSaidSo(t *testing.T) {
	var sent []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if sent = append(sent, string(data)); len(sent) == 1 {
			http.Error(w, "The `reasoning_content` in the thinking mode must be passed back to the API.", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	client, _ := New(Config{BaseURL: server.URL, Model: "m"})
	stream, err := client.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: "user", Content: "Go"},
		{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "c1", Name: "look", Arguments: json.RawMessage(`{}`)}}}, {Role: "tool", ToolCallID: "c1", Content: "seen"}}})
	if err != nil || len(sent) != 2 || !strings.Contains(sent[1], `"reasoning_content":" "`) {
		t.Fatalf("%v %q", err, sent)
	}
	_ = stream.Close()
}
