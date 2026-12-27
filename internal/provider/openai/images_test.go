package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// An attached image goes in each provider format's own image part, and a
// missing file never breaks the request.
func TestImageParts(t *testing.T) {
	var out bytes.Buffer
	if err := png.Encode(&out, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(path, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	req := provider.Request{Model: "m", Messages: []provider.Message{{Role: "user", Content: "what is this?", Images: []string{path, "/nope.png"}}}}
	for protocol, want := range map[string]string{Responses: `"type":"input_image"`, Messages: `"media_type":"image/png"`} {
		c := &Client{cfg: Config{Protocol: protocol}}
		body, _, _ := c.nativePayload("m", req)
		data, _ := json.Marshal(body)
		if !strings.Contains(string(data), want) || !strings.Contains(string(data), base64.StdEncoding.EncodeToString(out.Bytes())) || !strings.Contains(string(data), "what is this?") || !strings.Contains(string(data), "The picture nope.png was here") {
			t.Errorf("%s: %s", protocol, data)
		}
	}
}

// The chat completions format sends the text and each image as parts.
func TestImageChatCompletions(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "a.png")
	var out bytes.Buffer
	_ = png.Encode(&out, image.NewRGBA(image.Rect(0, 0, 4, 4)))
	if err := os.WriteFile(path, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := New(Config{BaseURL: server.URL, APIKey: "k", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := client.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: "user", Content: "what is this?", Images: []string{path, "/nope.png"}}}})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if _, err := stream.Next(context.Background()); err != nil && err != io.EOF {
		t.Fatal(err)
	}
	data, _ := json.Marshal(body)
	if !strings.Contains(string(data), "what is this?") || !strings.Contains(string(data), `"type":"image_url"`) || !strings.Contains(string(data), "data:image/png;base64,") || !strings.Contains(string(data), "The picture nope.png was here") {
		t.Fatalf("request %s", data)
	}
}

// Every call's usage reaches the meter with the model that was called.
func TestUsageReachesTheMeter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":3,\"cost\":0.25}}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	client, err := New(Config{BaseURL: server.URL, APIKey: "k", Model: "default"})
	if err != nil {
		t.Fatal(err)
	}
	var heard []string
	OnUsage = func(model string, u provider.Usage) {
		heard = append(heard, fmt.Sprintf("%s %d %d %.2f", model, u.PromptTokens, u.CompletionTokens, *u.Cost))
	}
	defer func() { OnUsage = nil }()
	stream, err := client.Stream(context.Background(), provider.Request{Model: "coder", Messages: []provider.Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	for err == nil {
		_, err = stream.Next(context.Background())
	}
	if len(heard) != 1 || heard[0] != "coder 7 3 0.25" {
		t.Fatalf("heard %q", heard)
	}
}

// A provider that repeats the running total with every piece of a reply is
// counted once, by its last total, also when the reply is stopped halfway or
// ends in an error.
func TestARepeatedTotalIsCountedOnce(t *testing.T) {
	piece := func(n int) string {
		return fmt.Sprintf("data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":%d,\"cost\":0.%d}}\n\n", n, n)
	}
	pieces := piece(1) + piece(2) + piece(3)
	for _, test := range []struct {
		name, ending, fails string
		reads               int
		want                string
	}{
		{"whole", "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", "EOF", 99, "3 0.3"},
		{"stopped", "data: [DONE]\n\n", "", 2, "2 0.2"},
		{"error", "data: {\"error\":{\"code\":402,\"message\":\"no balance\"}}\n\n", "no balance", 99, "3 0.3"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, pieces+test.ending)
			}))
			defer server.Close()
			client, err := New(Config{BaseURL: server.URL, APIKey: "k", Model: "m"})
			if err != nil {
				t.Fatal(err)
			}
			var heard []string
			ctx := WithUsage(context.Background(), func(_ string, u provider.Usage) {
				heard = append(heard, fmt.Sprintf("%d %.1f", u.CompletionTokens, *u.Cost))
			})
			stream, err := client.Stream(ctx, provider.Request{Messages: []provider.Message{{Role: "user", Content: "hi"}}})
			if err != nil {
				t.Fatal(err)
			}
			text, passed := "", 0
			for i := 0; i < test.reads && err == nil; i++ {
				var event provider.Event
				event, err = stream.Next(ctx)
				text += event.TextDelta
				if event.Usage != nil {
					passed++
				}
			}
			stream.Close()
			if len(heard) != 1 || heard[0] != test.want || passed > 1 || test.name == "whole" && passed != 1 || !strings.HasPrefix("aaa", text) || text == "" {
				t.Fatalf("heard %q, passed on %d, text %q", heard, passed, text)
			}
			if test.fails != "" && (err == nil || !strings.Contains(err.Error(), test.fails)) {
				t.Fatalf("ended with %v", err)
			}
		})
	}
}
