package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

const (
	openRouter = "https://openrouter.ai/api/v1"
	openAI     = "https://api.openai.com/v1"
	anthropic  = "https://api.anthropic.com"
)

// ErrNoSearch is returned for a provider with no web search of its own.
var ErrNoSearch = errors.New("the connected model provider has no web search (OpenRouter, OpenAI, Anthropic and Alibaba Cloud have one); open a page you know the address of with web_fetch, or ask the owner for one")

// Searches reports whether the connected provider has a web search.
func (c *Client) Searches() bool {
	return c.cfg.BaseURL == openRouter || c.cfg.BaseURL == openAI || strings.HasPrefix(c.cfg.BaseURL, anthropic) || c.alibabaSearch()
}

func (c *Client) alibabaSearch() bool {
	return Alibaba(c.cfg.BaseURL) && strings.HasSuffix(c.cfg.BaseURL, "/compatible-mode/v1")
}

// Search asks the provider to search the web and returns what it found, with
// the address of every page it used.
func (c *Client) Search(ctx context.Context, model, query string) (string, error) {
	ask := "Search the web for: " + query + "\nList the results that answer it, best first: the page's title, its full address, its date when shown, and the facts on it that matter here. Use only what the search returned."
	path, body := "/responses", map[string]any{"model": model, "input": ask}
	switch {
	case c.cfg.BaseURL == openRouter:
		body["tools"] = []any{map[string]any{"type": "openrouter:web_search", "parameters": map[string]any{"max_results": 8}}}
	case c.cfg.BaseURL == openAI, c.alibabaSearch():
		body["tools"], body["store"] = []any{map[string]any{"type": "web_search"}}, false
	case strings.HasPrefix(c.cfg.BaseURL, anthropic):
		path = "/messages"
		body = map[string]any{"model": model, "max_tokens": c.outputCap(model), "messages": []any{map[string]any{"role": "user", "content": ask}},
			"tools": []any{map[string]any{"type": "web_search_20250305", "name": "web_search", "max_uses": 3}}}
	default:
		return "", ErrNoSearch
	}
	found, err := c.search(ctx, model, path, body)
	if err != nil && body["max_tokens"] != nil {
		if own := outputCapFrom(err.Error()); own > 0 && own < c.outputCap(model) {
			c.setOutputCap(model, own)
			body["max_tokens"] = own
			return c.search(ctx, model, path, body)
		}
	}
	return found, err
}

func (c *Client) search(ctx context.Context, model, path string, body map[string]any) (string, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL+path, bytes.NewReader(encoded))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	c.authorize(req)
	resp, err := c.cfg.Client.Do(req)
	if err != nil {
		return "", fmt.Errorf("web search failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", fmt.Errorf("web search failed: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := strings.TrimSpace(string(data[:min(len(data), 1024)]))
		if c.cfg.APIKey != "" {
			message = strings.ReplaceAll(message, c.cfg.APIKey, "[redacted]")
		}
		return "", fmt.Errorf("web search returned HTTP %d: %s", resp.StatusCode, message)
	}
	text, usage := searchAnswer(data)
	hear := OnUsage
	if own, _ := ctx.Value(usageKey{}).(func(string, provider.Usage)); own != nil {
		hear = own
	}
	if hear != nil {
		hear(model, usage)
	}
	if text == "" {
		return "", errors.New("the web search returned nothing")
	}
	return text, nil
}

// searchAnswer reads the text and the page addresses out of a Responses or a
// Messages reply.
func searchAnswer(data []byte) (string, provider.Usage) {
	type cited struct {
		URL, Title string
		Nested     struct{ URL, Title string } `json:"url_citation"`
	}
	type part struct {
		Type, Text  string
		Annotations []cited
		Citations   []cited
		Content     json.RawMessage
		Action      struct{ Sources []cited } // the pages a search found
	}
	var reply struct {
		Output  []part
		Content []part
		Status  string
		Stop    string `json:"stop_reason"`
		Usage   struct {
			Input  int `json:"input_tokens"`
			Output int `json:"output_tokens"`
			Cost   *float64
		}
	}
	if json.Unmarshal(data, &reply) != nil {
		return "", provider.Usage{}
	}
	var text strings.Builder
	var pages []string
	seen := map[string]bool{}
	add := func(found []cited) {
		for _, page := range found {
			if page.URL == "" {
				page.URL, page.Title = page.Nested.URL, page.Nested.Title
			}
			if page.URL != "" && !seen[page.URL] {
				seen[page.URL] = true
				pages = append(pages, strings.TrimSpace("- "+page.URL+" "+page.Title))
			}
		}
	}
	read := func(parts []part) {
		for _, p := range parts {
			if p.Type == "text" || p.Type == "output_text" {
				text.WriteString(p.Text)
			}
			add(p.Annotations)
			add(p.Citations)
			if p.Type == "web_search_tool_result" {
				var results []cited
				_ = json.Unmarshal(p.Content, &results)
				add(results)
			}
		}
	}
	read(reply.Content)
	for _, item := range reply.Output {
		var parts []part
		_ = json.Unmarshal(item.Content, &parts)
		if item.Type == "message" {
			read(parts)
		}
		add(item.Action.Sources)
	}
	out := strings.TrimSpace(text.String())
	if out != "" && (reply.Status == "incomplete" || reply.Stop == "max_tokens") {
		out += "\n(cut here: the provider ended the answer before it was whole)"
	}
	if len(pages) > 0 {
		out = strings.TrimSpace(out + "\n\nPages found:\n" + strings.Join(pages, "\n"))
	}
	return out, provider.Usage{PromptTokens: reply.Usage.Input, CompletionTokens: reply.Usage.Output, Cost: reply.Usage.Cost}
}
