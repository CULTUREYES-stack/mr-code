package openai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

func TestSearchReturnsTheAnswerItsPagesAndItsCost(t *testing.T) {
	replies := map[string]string{
		"/responses": `{"output":[{"type":"web_search_call"},{"type":"message","content":[{"type":"output_text","text":"Two companions found.","annotations":[{"type":"url_citation","url":"https://a.example/one","title":"One"},{"type":"url_citation","url_citation":{"url":"https://b.example","title":"Two"}}]}]}],"usage":{"input_tokens":9,"output_tokens":4,"cost":0.01}}`,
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
