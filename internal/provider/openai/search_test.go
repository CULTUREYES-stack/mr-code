package openai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

func TestSearchReturnsTheAnswerItsPagesAndItsCost(t *testing.T) {
	replies := map[string]string{
		"/responses": `{"output":[{"type":"web_search_call","action":{"type":"search","query":"x","sources":[{"type":"url","url":"https://c.example/three"}]}},{"type":"message","content":[{"type":"output_text","text":"Two companions found.","annotations":[{"type":"url_citation","url":"https://a.example/one","title":"One"},{"type":"url_citation","url_citation":{"url":"https://b.example","title":"Two"}}]}]}],"usage":{"input_tokens":9,"output_tokens":4,"cost":0.01}}`,
		"/messages":  `{"content":[{"type":"server_tool_use","input":{"query":"x"}},{"type":"web_search_tool_result","content":[{"type":"web_search_result","url":"https://a.example/one","title":"One"},{"type":"web_search_result","url":"https://b.example","title":"Two"}]},{"type":"text","text":"Two companions found.","citations":[{"url":"https://a.example/one","title":"One"}]}],"usage":{"input_tokens":9,"output_tokens":4}}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(replies[r.URL.Path]))
	}))
	defer server.Close()
	c, err := New(Config{BaseURL: server.URL, APIKey: "k", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	for path := range replies {
		var spent provider.Usage
		ctx := WithUsage(context.Background(), func(_ string, u provider.Usage) { spent = u })
		got, err := c.search(ctx, "m", path, map[string]any{})
		if err != nil || !strings.Contains(got, "Two companions found.") || strings.Count(got, "https://a.example/one") != 1 || !strings.Contains(got, "https://b.example Two") {
			t.Fatalf("%s: %q %v", path, got, err)
		}
		if path == "/responses" && !strings.Contains(got, "https://c.example/three") {
			t.Fatalf("a page the search found is left out: %q", got)
		}
		if spent.PromptTokens != 9 || spent.CompletionTokens != 4 || path == "/responses" && (spent.Cost == nil || *spent.Cost != 0.01) {
			t.Fatalf("%s: the search's cost was not counted: %+v", path, spent)
		}
	}
	if _, err := c.Search(context.Background(), "m", "x"); !errors.Is(err, ErrNoSearch) {
		t.Fatalf("a provider without search: %v", err)
	}
	if _, usage := searchAnswer(json.RawMessage(`{}`)); usage.Cost != nil {
		t.Fatal("a cost was invented")
	}
}

// Each provider is asked through its own search tool, and its key never
// comes back in what it refuses.
func TestSearchAsksEachProviderItsWay(t *testing.T) {
	for address, want := range map[string]string{openRouter: `"openrouter:web_search"`, openAI: `"type":"web_search"`, AlibabaURL: `"type":"web_search"`, "https://ws1.ap-southeast-1.maas.aliyuncs.com/compatible-mode/v1": `"type":"web_search"`, anthropic: `"web_search_20250305"`} {
		var path, sent string
		transport := roundTrip(func(r *http.Request) (*http.Response, error) {
			data, _ := io.ReadAll(r.Body)
			path, sent = r.URL.Path, string(data)
			return &http.Response{StatusCode: 400, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("bad test-secret-value"))}, nil
		})
		c, err := New(Config{BaseURL: address, APIKey: "test-secret-value", Model: "m", Client: &http.Client{Transport: transport}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Search(context.Background(), "m", "kites")
		if !c.Searches() || !strings.Contains(sent, want) || !strings.Contains(sent, "kites") || strings.HasSuffix(path, "/messages") != (address == anthropic) {
			t.Errorf("%s: %s %s", address, path, sent)
		}
		if err == nil || strings.Contains(err.Error(), "test-secret-value") {
			t.Errorf("%s: %v", address, err)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
