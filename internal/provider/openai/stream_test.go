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

// A slow model is waited for, however long it is silent, and Esc still stops it.
func TestSlowModelIsWaitedForAndStillStops(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		time.Sleep(120 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		time.Sleep(120 * time.Millisecond)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ready\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	client, err := New(Config{BaseURL: server.URL, Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := client.Stream(ctx, provider.Request{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	event, err := stream.Next(ctx)
	if err != nil || event.TextDelta != "ready" {
		t.Fatalf("a long wait lost the model response: %+v, %v", event, err)
	}
	if client.cfg.Client.Timeout != 0 {
		t.Fatalf("a reply longer than %s would be cut", client.cfg.Client.Timeout)
	}
	time.AfterFunc(100*time.Millisecond, cancel) // while the read waits
	if _, err := stream.Next(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("stop did not interrupt the waiting turn: %v", err)
	}
}

func TestStreamRequiresACompletionSignal(t *testing.T) {
	for _, tc := range []struct {
		name, ending string
		want         error
	}{
		{"dropped", "", io.ErrUnexpectedEOF},
		{"done", "data: [DONE]\n\n", io.EOF},
		{"finish", "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n", io.EOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n"+tc.ending)
			}))
			defer server.Close()
			client, err := New(Config{BaseURL: server.URL, Model: "fixture"})
			if err != nil {
				t.Fatal(err)
			}
			stream, err := client.Stream(context.Background(), provider.Request{})
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			for {
				if _, err = stream.Next(context.Background()); err != nil {
					break
				}
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("stream ended with %v, want %v", err, tc.want)
			}
		})
	}
}

type providerFixtureTransport struct {
	url       string
	transport http.RoundTripper
}

func (t providerFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.URL.Scheme = "http"
	copy.URL.Host = strings.TrimPrefix(t.url, "http://")
	return t.transport.RoundTrip(copy)
}

func TestOpenRouterUsesStableSessionAndReportsCache(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["session_id"] != "same-chat" {
			t.Errorf("session id not forwarded: %v, %v", body["session_id"], err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"choices":[],"usage":{"prompt_tokens":1200,"completion_tokens":8,"prompt_tokens_details":{"cached_tokens":900,"cache_write_tokens":100}}}`)
		fmt.Fprintln(w, "data: [DONE]")
	}))
	defer server.Close()
	client, err := New(Config{BaseURL: "https://openrouter.ai/api/v1", Model: "fixture", Client: &http.Client{Transport: providerFixtureTransport{server.URL, server.Client().Transport}}})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := client.Stream(context.Background(), provider.Request{SessionID: "same-chat"})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	event, err := stream.Next(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if event.Usage == nil || event.Usage.PromptTokens != 1200 || event.Usage.CachedTokens != 900 || event.Usage.CacheWriteTokens != 100 {
		t.Fatalf("usage=%+v", event.Usage)
	}
}

func TestOpenAISendsTheSavedSessionAsPromptCacheKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["prompt_cache_key"] != "same-chat" {
			t.Errorf("prompt cache key not forwarded: %v, %v", body["prompt_cache_key"], err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, "data: [DONE]")
	}))
	defer server.Close()
	client, err := New(Config{BaseURL: "https://api.openai.com/v1", Model: "fixture", Client: &http.Client{Transport: providerFixtureTransport{server.URL, server.Client().Transport}}})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := client.Stream(context.Background(), provider.Request{SessionID: "same-chat"})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if _, err := stream.Next(context.Background()); err != io.EOF {
		t.Fatalf("stream end=%v", err)
	}
}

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
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":3,\"prompt_tokens_details\":{\"cached_tokens\":7,\"cache_write_tokens\":2}}}\n\n")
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
		fragments = append(fragments, event.ToolCalls...)
		if event.FinishReason == "tool_calls" {
			sawFinish = true
		}
		if event.Usage != nil {
			if event.Usage.PromptTokens != 11 || event.Usage.CachedTokens != 7 || event.Usage.CacheWriteTokens != 2 {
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

func TestProviderStreamReportsUsageLimitAndRedactsCredential(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintln(w, `data: {"error":{"code":429,"message":"limit reached for fixture-key"}}`)
	}))
	defer server.Close()
	client, err := New(Config{BaseURL: server.URL, APIKey: "fixture-key", Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := client.Stream(context.Background(), provider.Request{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	_, err = stream.Next(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") || strings.Contains(err.Error(), "fixture-key") {
		t.Fatalf("unexpected stream error: %v", err)
	}
}

func TestToolRoundTripWireFormat(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Role       string `json:"role"`
				ToolCallID string `json:"tool_call_id"`
				ToolCalls  []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		} else if len(request.Messages) != 2 || len(request.Messages[0].ToolCalls) != 1 {
			t.Errorf("missing tool exchange: %+v", request)
		} else {
			call := request.Messages[0].ToolCalls[0]
			if call.ID != "earlier" || call.Type != "function" || call.Function.Name != "read_file" ||
				call.Function.Arguments != `{"path":"README.md"}` || request.Messages[1].ToolCallID != "earlier" {
				t.Errorf("unexpected tool exchange: %+v", request)
			}
		}
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"one","arguments":"{}"}},{"index":1,"id":"b","function":{"name":"two","arguments":"{}"}}]}}]}`)
	}))
	defer server.Close()
	client, err := New(Config{BaseURL: server.URL, Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := client.Stream(context.Background(), provider.Request{Messages: []provider.Message{
		{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "earlier", Name: "read_file", Arguments: json.RawMessage(`{"path":"README.md"}`)}}},
		{Role: "tool", ToolCallID: "earlier", Content: "saved result"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	event, err := stream.Next(context.Background())
	if err != nil || len(event.ToolCalls) != 2 || event.ToolCalls[0].ID != "a" || event.ToolCalls[1].ID != "b" {
		t.Fatalf("lost simultaneous tool calls: %+v, %v", event, err)
	}
}

// Reasoning text arrives as thinking, apart from the answer.
func TestReasoningArrivesAsThinking(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"weighing \"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning\":\"options\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"answer\"},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	client, err := New(Config{BaseURL: server.URL, Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := client.Stream(context.Background(), provider.Request{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var thinking, text string
	for {
		event, err := stream.Next(context.Background())
		if err != nil {
			break
		}
		thinking += event.ThinkingDelta
		text += event.TextDelta
	}
	if thinking != "weighing options" || text != "answer" {
		t.Fatalf("thinking %q text %q", thinking, text)
	}
}

// Claude reuses what it already read only when asked to, and only Claude is
// asked that way.
func TestOpenRouterAsksClaudeToReuseWhatItRead(t *testing.T) {
	for model, want := range map[string]bool{"anthropic/claude-opus-5.5": true, "~anthropic/claude-opus-latest": true, "deepseek/deepseek-v4.1-flash": false} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Cache map[string]string `json:"cache_control"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || (body.Cache["type"] == "ephemeral") != want {
				t.Errorf("%s: %v %v", model, body.Cache, err)
			}
			fmt.Fprintln(w, "data: [DONE]")
		}))
		client, err := New(Config{BaseURL: "https://openrouter.ai/api/v1", Model: model, Client: &http.Client{Transport: providerFixtureTransport{server.URL, server.Client().Transport}}})
		if err != nil {
			t.Fatal(err)
		}
		stream, err := client.Stream(context.Background(), provider.Request{})
		if err != nil {
			t.Fatal(err)
		}
		stream.Close()
		server.Close()
	}
}

// OpenRouter's own words for a used-up day, before a reply and inside one.
func TestAUsedUpDayIsReadWithItsReset(t *testing.T) {
	reset := time.Now().Add(5 * time.Hour).UnixMilli()
	body := fmt.Sprintf(`{"error":{"message":"Rate limit exceeded: free-models-per-day.","code":429,"metadata":{"headers":{"X-RateLimit-Limit":"50","X-RateLimit-Remaining":"0","X-RateLimit-Reset":"%d"},"provider_name":null}}}`, reset)
	for _, inside := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if inside {
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"half\"}}]}\n\ndata: "+body+"\n\n")
				return
			}
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", fmt.Sprint(reset))
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, body)
		}))
		client, err := New(Config{BaseURL: server.URL, Model: "fixture"})
		if err != nil {
			t.Fatal(err)
		}
		stream, err := client.Stream(context.Background(), provider.Request{})
		for err == nil {
			_, err = stream.Next(context.Background())
		}
		server.Close()
		var busy *provider.Busy
		if !errors.As(err, &busy) || busy.Wait < 4*time.Hour || busy.Wait > 5*time.Hour {
			t.Fatalf("inside=%t err=%v busy=%+v", inside, err, busy)
		}
	}
	client, err := New(Config{BaseURL: openRouter, Model: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	limits := map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": fmt.Sprint(reset)}
	if !client.refusal("", func(name string) string { return limits[name] }, errors.New("429")).Shared {
		t.Fatal("OpenRouter's free models do not share their day")
	}
}

// A model with no price for tokens may still take one for each request, and
// says what it can do: both decide whether it is a free coding model.
func TestTheListKeepsARequestPriceAndWhatAModelTakes(t *testing.T) {
	models, err := decodeModels([]byte(`{"data":[{"id":"music","pricing":{"prompt":"0","completion":"0","request":"0.1"},"supported_parameters":["seed"]},{"id":"code","pricing":{"prompt":"0","completion":"0","request":"0"},"supported_parameters":["tools"]},{"id":"plain"}]}`))
	if err != nil || len(models) != 3 {
		t.Fatalf("%v %+v", err, models)
	}
	if models[0].Pricing.Request != "0.1" || models[0].Supports[0] != "seed" || models[1].Pricing.Request != "" || models[1].Supports[0] != "tools" || models[2].Supports != nil {
		t.Fatalf("%+v", models)
	}
}

// Requesty's list gives each price in dollars for one token, its context
// and its effort levels, as its own fields.
func TestRequestysListKeepsItsPrices(t *testing.T) {
	models, err := decodeModels([]byte(`{"object":"list","data":[{"api":"chat","id":"anthropic/claude-opus-5-6","input_price":0.000004,"output_price":0.00002,"context_window":1000000,"reasoning":{"supported_efforts":["low","high"]},"pricing":[{"prompt_tokens_threshold":0,"input_price":0.000004,"output_price":0.00002}]},{"id":"odd","input_price":4,"output_price":20}]}`))
	if err != nil || len(models) != 2 {
		t.Fatalf("%v %+v", err, models)
	}
	m := models[0]
	if m.Pricing.Prompt != "4e-06" || m.Pricing.Completion != "2e-05" || m.ContextLength != 1000000 || len(m.Reasoning.Efforts) != 2 {
		t.Fatalf("%+v", m)
	}
	if models[1].Pricing.Prompt != "" {
		t.Fatalf("a price too big for one token was kept: %+v", models[1].Pricing)
	}
}

// A key goes only to the address the owner gave: over HTTPS, or to this
// computer, and never where a redirect points.
func TestAKeyStaysWithItsAddress(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://api.test/v1": true, "http://localhost:1234/v1": true, "http://127.0.0.1:1234": true,
		"http://api.test/v1": false, "https://me:pw@api.test/v1": false, "https://api.test/v1?x=1": false, "ftp://api.test": false,
	} {
		if _, err := New(Config{BaseURL: address, APIKey: "made-up", Model: "m"}); (err == nil) != ok {
			t.Errorf("%s: %v", address, err)
		}
	}
	reached := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer other.Close()
	first := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer first.Close()
	client, err := New(Config{BaseURL: first.URL, APIKey: "made-up", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Models(t.Context()); err == nil || reached {
		t.Errorf("the redirect was followed: %v", err)
	}
}

// The room for one reply goes only when the owner set it or the model named
// it, in each provider's own field; a level a model refuses is not sent to it
// again.
func TestTheReplysRoomAndARefusedLevelOnEveryPath(t *testing.T) {
	defer func(room int) { DefaultOutputCap = room }(DefaultOutputCap)
	for protocol, field := range map[string]string{"": "max_tokens", Responses: "max_output_tokens"} {
		DefaultOutputCap = standardOutputCap
		var sent []map[string]any
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			sent = append(sent, body)
			switch {
			case body["reasoning_effort"] != nil || body["reasoning"] != nil:
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"This model does not support reasoning effort."}}`)
			case body[field] == float64(90000):
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"`+field+` is too large: 90000. This model supports at most 8192 tokens."}}`)
			default:
				w.Header().Set("Content-Type", "text/event-stream")
			}
		}))
		c, err := New(Config{BaseURL: server.URL, APIKey: "test-key", Model: "m", Protocol: protocol})
		if err != nil {
			t.Fatal(err)
		}
		ask := func(effort string) map[string]any {
			t.Helper()
			stream, err := c.Stream(context.Background(), provider.Request{Model: "m", Effort: effort, Messages: []provider.Message{{Role: "user", Content: "Go"}}})
			if err != nil {
				t.Fatalf("%q: %v", protocol, err)
			}
			_ = stream.Close()
			return sent[len(sent)-1]
		}
		if body := ask("high"); body[field] != nil || len(sent) != 2 {
			t.Errorf("%q: %d requests, the last %v", protocol, len(sent), body)
		}
		DefaultOutputCap = 90000
		if body := ask("high"); body[field] != float64(8192) || len(sent) != 4 {
			t.Errorf("%q: %d requests, the last %v", protocol, len(sent), body)
		}
		server.Close()
	}
}

// Some providers send a reply's text in parts.
func TestAReplyInPartsIsRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":[{\"type\":\"text\",\"text\":\"Hel\"},{\"type\":\"text\",\"text\":\"lo\"}]},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	c, err := New(Config{BaseURL: server.URL, APIKey: "k", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := c.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: "user", Content: "Go"}}})
	if err != nil {
		t.Fatal(err)
	}
	if text, _, _, _, _, err := read(t, stream); err != nil || text != "Hello" {
		t.Fatalf("%q %v", text, err)
	}
}
