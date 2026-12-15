package openai

import (
	"bytes"
	"context"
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
		if !strings.Contains(string(data), want) || !strings.Contains(string(data), "what is this?") {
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
	stream, err := client.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: "user", Content: "what is this?", Images: []string{path}}}})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if _, err := stream.Next(context.Background()); err != nil && err != io.EOF {
		t.Fatal(err)
	}
	data, _ := json.Marshal(body)
	if !strings.Contains(string(data), `"type":"image_url"`) || !strings.Contains(string(data), "data:image/png;base64,") {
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
