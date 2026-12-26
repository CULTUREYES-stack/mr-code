package openai

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

type seenRequests []*http.Request

func (s *seenRequests) RoundTrip(req *http.Request) (*http.Response, error) {
	*s = append(*s, req)
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"data":[]}`)), Request: req}, nil
}

// Every request to every provider carries the name, and only OpenRouter gets
// the app's address.
func TestEveryProviderSeesTheName(t *testing.T) {
	for _, at := range []struct {
		url, protocol string
		requests      int
	}{
		{openRouter, "", 4}, // key check, model list, answer, web search
		{openAI, Responses, 3},
		{anthropic + "/v1", Messages, 3},
		{"https://bedrock-runtime.us-east-1.amazonaws.com", Converse, 2},
		{"http://localhost:11434/v1", "", 2},
	} {
		var seen seenRequests
		c, err := New(Config{BaseURL: at.url, APIKey: "k", Model: "m", Protocol: at.protocol, Client: &http.Client{Transport: &seen}})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = c.Models(context.Background())
		if stream, err := c.Stream(context.Background(), provider.Request{Messages: []provider.Message{{Role: "user", Content: "hi"}}}); err == nil {
			stream.Close()
		}
		_, _ = c.Search(context.Background(), "m", "news")
		if len(seen) < at.requests {
			t.Fatalf("%s: only %d requests seen", at.url, len(seen))
		}
		for _, req := range seen {
			if got := req.Header.Get("User-Agent"); got != "Mr. Code" {
				t.Errorf("%s: the provider sees %q", req.URL, got)
			}
			title, address := req.Header.Get("X-OpenRouter-Title"), req.Header.Get("HTTP-Referer")
			if open := at.url == openRouter; open != (title == "Mr. Code") || open != (address != "") {
				t.Errorf("%s: title %q, address %q", req.URL, title, address)
			}
		}
	}
}
