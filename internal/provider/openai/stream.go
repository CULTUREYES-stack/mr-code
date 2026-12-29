package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

type Config struct {
	BaseURL, APIKey, Model string
	Protocol               string
	Client                 *http.Client
}

const (
	Responses = "responses"
	Messages  = "messages"
	// Converse is Amazon Bedrock's own way, the one nearly all its models take.
	Converse = "converse"
)

type Client struct {
	cfg Config
	// caps are output limits a provider named for a model.
	capsMu sync.Mutex
	caps   map[string]int
	// refused is what a model on Bedrock turned down, by model and kind.
	refused map[string]bool
}

// defaultOutputCap is the output room asked for until the provider names a
// model's real limit; replies stream, so a large room costs nothing unused.
// It is the max_output_tokens setting.
var DefaultOutputCap = standardOutputCap

const standardOutputCap = 64000

// effort is how hard the model thinks, as the owner set it with /effort:
// one of AllEfforts. Empty sends nothing, so the model uses its own.
var effort atomic.Value

// SetEffort sets the effort every request sends; empty sends none.
func SetEffort(level string) { effort.Store(level) }

// OwnEffort is the owner's word for: every model at its own level, always.
const OwnEffort = "own"

// effortFor is the level a request asks for: the owner's before any other.
func effortFor(req provider.Request) string {
	switch owner := CurrentEffort(); owner {
	case "":
		return req.Effort
	case OwnEffort:
		return ""
	default:
		return owner
	}
}

// CurrentEffort is the effort requests send now.
func CurrentEffort() string {
	level, _ := effort.Load().(string)
	return level
}

// route is which of the companies serving a model answers, in OpenRouter's own
// words, as the owner set it. Empty sends nothing: OpenRouter balances.
var route atomic.Value

// SetRoute sets how OpenRouter picks the company for every request.
func SetRoute(by string) { route.Store(by) }

// CurrentRoute is how requests ask for it now.
func CurrentRoute() string {
	by, _ := route.Load().(string)
	return by
}

func (c *Client) outputCap(model string) int {
	c.capsMu.Lock()
	defer c.capsMu.Unlock()
	if cap, ok := c.caps[model]; ok {
		return cap
	}
	return DefaultOutputCap
}

// ownCap is that room where a provider asks for none: 0, so nothing is sent,
// unless the owner set one or the model named its own.
func (c *Client) ownCap(model string) int {
	if room := c.outputCap(model); room != standardOutputCap {
		return room
	}
	return 0
}

// goneImage stands in a request for a picture that can no longer be read.
func goneImage(path string) string {
	return "[The picture " + filepath.Base(path) + " was here; its file can no longer be read.]"
}

func (c *Client) setOutputCap(model string, cap int) {
	c.capsMu.Lock()
	defer c.capsMu.Unlock()
	if c.caps == nil {
		c.caps = map[string]int{}
	}
	c.caps[model] = cap
}

// outputCapFrom reads the limit from a refusal like "max_tokens: 64000 >
// 32000, which is the maximum allowed number of output tokens", or Bedrock's
// "The maximum tokens you requested exceeds the model limit of 8192".
func outputCapFrom(message string) int {
	if !strings.Contains(message, "max_tokens") && !strings.Contains(message, "max_completion_tokens") && !strings.Contains(message, "max_output_tokens") && !strings.Contains(message, "maximum tokens you requested") {
		return 0
	}
	match := regexp.MustCompile(`>\s*(\d+)`).FindStringSubmatch(message)
	if match == nil {
		match = regexp.MustCompile(`(?i)(?:maximum|at most)[^0-9]{0,60}(\d+)`).FindStringSubmatch(message)
	}
	if match == nil {
		return 0
	}
	cap, _ := strconv.Atoi(match[1])
	return cap
}

// busyStatus is a refusal that passes: too many requests, a timeout, a
// server error or an overload.
func busyStatus(code int) bool {
	switch code {
	case 408, 425, 429, 500, 502, 503, 504, 529:
		return true
	}
	return false
}

// refusal is a busy answer with the provider's own wait: Retry-After, or the
// moment its allowance starts again.
func (c *Client) refusal(wait string, limits func(string) string, err error) *provider.Busy {
	busy := &provider.Busy{Wait: retryAfter(wait), Err: err}
	if reset, bad := strconv.ParseFloat(strings.TrimSpace(limits("X-RateLimit-Reset")), 64); bad == nil && reset > 0 && strings.TrimSpace(limits("X-RateLimit-Remaining")) == "0" {
		if busy.Wait == 0 {
			switch {
			case reset > 1e12:
				busy.Wait = time.Until(time.UnixMilli(int64(reset)))
			case reset > 1e9:
				busy.Wait = time.Until(time.Unix(int64(reset), 0))
			default:
				busy.Wait = time.Duration(reset * float64(time.Second))
			}
			busy.Wait = min(max(0, busy.Wait), 24*time.Hour)
		}
		busy.Shared = c.cfg.BaseURL == openRouter
	}
	return busy
}

// retryAfter reads the provider's wait, in seconds or as a date.
func retryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(0, time.Until(at))
	}
	return 0
}

type Model struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	DisplayName   string `json:"display_name"`
	ContextLength int    `json:"context_length"`
	// MaxOutput is the longest reply, when the provider's list says it.
	MaxOutput int `json:"-"`
	Pricing   struct {
		Price
		// Request is a price for each request, whatever its length.
		Request json.Number `json:"request"`
		// Above are the dearer prices of longer requests.
		Above []PriceAbove `json:"-"`
	} `json:"pricing"`
	Architecture struct {
		InputModalities []string `json:"input_modalities"`
	} `json:"architecture"`
	// Supports is what the provider says the model takes: nil when it says
	// nothing, empty when it takes nothing.
	Supports []string `json:"supported_parameters"`
	// Type is the kind a provider gives the model, such as chat or embedding.
	Type string `json:"type"`
	// Reasoning is what the provider's list says of the model's effort.
	Reasoning *Reasoning `json:"reasoning"`
}

// Price is what one token costs, in dollars. Cached is one the provider still
// has from the request before.
type Price struct {
	Prompt     json.Number `json:"prompt"`
	Completion json.Number `json:"completion"`
	Cached     json.Number `json:"input_cache_read"`
}

// PriceAbove is the price of a request with more than Over tokens.
type PriceAbove struct {
	Price
	Over int
}

// Reasoning is a model's own effort levels, as its provider lists them.
type Reasoning struct {
	// Efforts are the levels it takes; nil with Listed means every level the
	// provider takes, and not Listed means it offers no choice.
	Efforts []string `json:"supported_efforts"`
	Listed  bool     `json:"-"`
	Default string   `json:"default_effort"`
}

func New(cfg Config) (*Client, error) {
	if cfg.Protocol != "" && cfg.Protocol != Responses && cfg.Protocol != Messages && cfg.Protocol != Converse {
		return nil, errors.New("unsupported provider protocol")
	}
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if cfg.Protocol == "" && bedrockHost.MatchString(cfg.BaseURL) {
		cfg.Protocol = Converse
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.openai.com/v1"
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	endpoint, err := url.Parse(cfg.BaseURL)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" ||
		(endpoint.Scheme != "https" && (endpoint.Scheme != "http" || (cfg.APIKey != "" && endpoint.Hostname() != "localhost" && endpoint.Hostname() != "127.0.0.1" && endpoint.Hostname() != "::1"))) {
		return nil, errors.New("enter a valid HTTPS API base URL (HTTP with a key is supported only on localhost)")
	}
	return &Client{cfg: cfg}, nil
}

func (c *Client) Models(ctx context.Context) ([]Model, error) {
	if c.cfg.BaseURL == openRouter && c.cfg.APIKey != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.BaseURL+"/key", nil)
		if err != nil {
			return nil, err
		}
		c.sign(req)
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
		check, err := c.cfg.Client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("could not verify the OpenRouter key: %w", err)
		}
		check.Body.Close()
		if check.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("OpenRouter key check returned HTTP %d", check.StatusCode)
		}
	}
	if c.cfg.Protocol == Converse {
		return c.bedrockModels(ctx)
	}
	catalog := c.cfg.BaseURL + "/models"
	if c.cfg.Protocol == Messages {
		catalog += "?limit=1000"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, catalog, nil)
	if err != nil {
		return nil, err
	}
	c.authorize(req)
	resp, err := c.cfg.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach the provider: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return nil, ErrNoList
	default:
		return nil, fmt.Errorf("provider returned HTTP %d while listing models", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("could not read the provider's model list: %w", err)
	}
	listed, err := decodeModels(data)
	if err != nil {
		return nil, err
	}
	var models []Model
	for _, model := range listed {
		if model.ID != "" {
			if model.Name == "" {
				model.Name = model.DisplayName
			}
			models = append(models, model)
		}
	}
	if Alibaba(c.cfg.BaseURL + "/") {
		return c.alibabaFacts(ctx, models), nil
	}
	return models, nil
}
func (c *Client) Stream(ctx context.Context, req provider.Request) (provider.Stream, error) {
	model := req.Model
	if model == "" {
		model = c.cfg.Model
	}
	if model == "" {
		return nil, errors.New("choose a provider model before sending a prompt")
	}
	path, scope := "/chat/completions", c.scope(model)
	req.Messages = c.thinkingBack(model, scope, req.Messages)
	var body map[string]any
	if c.cfg.Protocol != "" {
		body, path = c.nativePayload(model, req)
	} else {
		messages := make([]map[string]any, 0, len(req.Messages))
		for _, msg := range req.Messages {
			wire := map[string]any{"role": msg.Role}
			if msg.Content != "" || len(msg.ToolCalls) == 0 {
				wire["content"] = msg.Content
			}
			if len(msg.Images) > 0 {
				parts := []any{map[string]any{"type": "text", "text": msg.Content}}
				for _, path := range msg.Images {
					if media, data, err := provider.ImageData(path); err == nil {
						parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:" + media + ";base64," + data}})
					} else {
						parts = append(parts, map[string]any{"type": "text", "text": goneImage(path)})
					}
				}
				wire["content"] = parts
			}
			if msg.ToolCallID != "" {
				wire["tool_call_id"] = msg.ToolCallID
			}
			if len(msg.ToolCalls) > 0 {
				calls := make([]map[string]any, 0, len(msg.ToolCalls))
				for _, call := range msg.ToolCalls {
					calls = append(calls, map[string]any{"id": call.ID, "type": "function", "function": map[string]string{"name": call.Name, "arguments": string(call.Arguments)}})
				}
				wire["tool_calls"] = calls
				if msg.Replay == nil && c.turnedDown(model, "no thinking") {
					wire["reasoning_content"] = " " // it wants the field at every step
				}
			}
			if msg.Replay != nil {
				for _, item := range msg.Replay.Items {
					_ = json.Unmarshal(item, &wire)
				}
			}
			messages = append(messages, wire)
		}
		body = map[string]any{"model": model, "messages": messages, "stream": true, "stream_options": map[string]any{"include_usage": true}}
		if len(req.Tools) > 0 {
			tools := make([]map[string]any, 0, len(req.Tools))
			for _, t := range req.Tools {
				tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Parameters}})
			}
			body["tools"] = tools
		}
		if room := c.ownCap(model); room > 0 {
			body[map[bool]string{true: "max_completion_tokens", false: "max_tokens"}[c.cfg.BaseURL == openAI]] = room
		}
	}
	if req.SessionID != "" {
		switch c.cfg.BaseURL {
		case openRouter:
			body["session_id"] = req.SessionID
		case "https://api.openai.com/v1":
			body["prompt_cache_key"] = req.SessionID
		}
	}
	if c.cfg.BaseURL == openRouter && c.cfg.Protocol == "" && strings.HasPrefix(strings.TrimPrefix(model, "~"), "anthropic/") {
		// Claude reuses what it already read only when asked to.
		body["cache_control"] = map[string]string{"type": "ephemeral"}
	}
	if by := CurrentRoute(); by != "" && c.cfg.BaseURL == openRouter {
		body["provider"] = map[string]string{"sort": by}
	}
	if level := effortFor(req); level != "" && !c.turnedDown(model, "effort") {
		// Each kind of endpoint names it its own way.
		switch {
		case c.cfg.Protocol == Converse:
			body["outputConfig"] = map[string]any{"effort": level}
		case c.cfg.Protocol == Messages:
			body["output_config"] = map[string]any{"effort": level}
		case c.cfg.Protocol == Responses || c.cfg.BaseURL == openRouter:
			body["reasoning"] = map[string]any{"effort": level}
		default:
			body["reasoning_effort"] = level
		}
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode provider request: %w", err)
	}
	requestCtx, cancel := context.WithCancelCause(ctx)
	httpReq, err := http.NewRequestWithContext(requestCtx, http.MethodPost, c.cfg.BaseURL+path, bytes.NewReader(encoded))
	if err != nil {
		cancel(nil)
		return nil, fmt.Errorf("create provider request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if c.cfg.Protocol == Converse {
		httpReq.Header.Set("Accept", "application/vnd.amazon.eventstream")
	}
	c.authorize(httpReq)
	resp, err := c.cfg.Client.Do(httpReq)
	if err != nil {
		if cause := context.Cause(requestCtx); cause != nil {
			err = cause
		}
		cancel(nil)
		return nil, fmt.Errorf("provider request failed: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer cancel(nil)
		defer resp.Body.Close()
		limited, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		if cause := context.Cause(requestCtx); cause != nil {
			return nil, cause
		}
		message := strings.TrimSpace(string(limited))
		if c.cfg.APIKey != "" {
			message = strings.ReplaceAll(message, c.cfg.APIKey, "[redacted]")
		}
		err := fmt.Errorf("provider returned HTTP %d: %s", resp.StatusCode, message)
		if cap := outputCapFrom(message); resp.StatusCode == http.StatusBadRequest && (c.cfg.Protocol == Messages || c.cfg.Protocol == Converse || c.ownCap(model) > 0) && cap > 0 && cap < c.outputCap(model) {
			// The model's real output limit is in the refusal: send again with it.
			c.setOutputCap(model, cap)
			return c.Stream(ctx, req)
		}
		if (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity || resp.StatusCode == http.StatusForbidden && c.cfg.Protocol == Converse) &&
			(c.sendsLess(model, message, body) || c.sendsThinkingLess(model, message, req.Messages)) {
			return c.Stream(ctx, req)
		}
		if busyStatus(resp.StatusCode) && !strings.Contains(message, "enforced_spend_limit_reached") {
			return nil, c.refusal(resp.Header.Get("Retry-After"), resp.Header.Get, err)
		}
		return nil, err
	}
	return &sseStream{body: resp.Body, reader: bufio.NewReader(resp.Body), ctx: requestCtx, cancel: cancel, apiKey: c.cfg.APIKey, protocol: c.cfg.Protocol, scope: scope, model: model, client: c}, nil
}

type sseStream struct {
	body                    io.ReadCloser
	reader                  *bufio.Reader
	ctx                     context.Context
	cancel                  context.CancelCauseFunc
	apiKey                  string
	closed                  bool
	finished                bool
	protocol, scope, finish string
	model                   string
	reported                string // the model the reply names
	client                  *Client
	usage                   provider.Usage
	toolInput               map[int]json.RawMessage
	thought                 thought
	// total is the reply's latest usage, not passed on yet; end is what
	// followed it; hear is who counts it.
	total *provider.Usage
	end   error
	hear  func(model string, usage provider.Usage)
}
type chunk struct {
	Model    string          `json:"model"`
	Provider json.RawMessage `json:"provider"`
	Error    *struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
		Meta    json.RawMessage `json:"metadata"`
	} `json:"error"`
	Choices []struct {
		Delta struct {
			Content any `json:"content"`
			// Reasoning text: reasoning_content (DeepSeek and others) or
			// reasoning (OpenRouter).
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
			// Details is the same with what the model needs to know it again.
			Details   []map[string]any `json:"reasoning_details"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int      `json:"prompt_tokens"`
		CompletionTokens int      `json:"completion_tokens"`
		Cost             *float64 `json:"cost"`
		Details          struct {
			CachedTokens     int `json:"cached_tokens"`
			CacheWriteTokens int `json:"cache_write_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

// OnUsage hears every call's usage, with the model that was called, so
// spend is counted wherever a call comes from.
var OnUsage func(model string, usage provider.Usage)

type usageKey struct{}

// WithUsage sends the usage of the calls read with this context to hear, in
// place of OnUsage.
func WithUsage(ctx context.Context, hear func(model string, usage provider.Usage)) context.Context {
	return context.WithValue(ctx, usageKey{}, hear)
}

func (s *sseStream) Next(ctx context.Context) (provider.Event, error) {
	if s.end != nil {
		return provider.Event{}, s.end
	}
	s.hear = OnUsage
	if own, _ := ctx.Value(usageKey{}).(func(string, provider.Usage)); own != nil {
		s.hear = own
	}
	event, err := s.next(ctx)
	if err != nil && s.total != nil {
		s.end = err
		event, err = provider.Event{Usage: s.total}, nil
		s.total = nil
	}
	if event.Usage != nil && s.hear != nil {
		s.hear(s.model, *event.Usage)
	}
	return event, err
}

func (s *sseStream) next(ctx context.Context) (provider.Event, error) {
	if s.closed || s.protocol != "" && s.finished {
		return provider.Event{}, io.EOF
	}
	for {
		if err := ctx.Err(); err != nil {
			return provider.Event{}, err
		}
		if s.protocol == Converse {
			event, err := s.converseNext()
			if err != nil || event.TextDelta != "" || event.ThinkingDelta != "" || len(event.ToolCalls) != 0 || event.FinishReason != "" {
				return event, err
			}
			continue
		}
		line, err := s.reader.ReadString('\n')
		if err != nil && (!errors.Is(err, io.EOF) || line == "") {
			if cause := context.Cause(s.ctx); cause != nil {
				return provider.Event{}, cause
			}
			if errors.Is(err, io.EOF) && !s.finished {
				return provider.Event{}, io.ErrUnexpectedEOF
			}
			return provider.Event{}, err
		}
		if heard := provider.Heard(s.ctx); heard != nil {
			heard()
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, ":") || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			s.finished = true
			return provider.Event{}, io.EOF
		}
		if s.protocol != "" {
			event, err := s.nativeEvent([]byte(data))
			event.Model = s.reported
			if err != nil || event.TextDelta != "" || event.ThinkingDelta != "" || len(event.ToolCalls) != 0 || event.FinishReason != "" || event.Usage != nil {
				return event, err
			}
			continue
		}
		var ch chunk
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return provider.Event{}, fmt.Errorf("decode provider stream event: %w", err)
		}
		if ch.Error != nil {
			message := ch.Error.Message
			if s.apiKey != "" {
				message = strings.ReplaceAll(message, s.apiKey, "[redacted]")
			}
			code := strings.Trim(string(ch.Error.Code), "\"")
			status, _ := strconv.Atoi(code)
			switch {
			case busyStatus(status):
				var meta struct {
					Headers map[string]string `json:"headers"`
				}
				_ = json.Unmarshal(ch.Error.Meta, &meta)
				return provider.Event{}, s.client.refusal("", func(name string) string { return meta.Headers[name] }, fmt.Errorf("provider returned HTTP %s: %s", code, message))
			case status >= 401 && status <= 404:
				return provider.Event{}, fmt.Errorf("provider returned HTTP %s: %s", code, message)
			default:
				return provider.Event{}, fmt.Errorf("provider reported a stream error: %s %s", code, message)
			}
		}
		// Some providers repeat the running total with every piece of a reply,
		// so Next passes on only the last one, once, when the reply ends.
		if ch.Usage != nil {
			s.total = &provider.Usage{PromptTokens: ch.Usage.PromptTokens, CompletionTokens: ch.Usage.CompletionTokens, Cost: ch.Usage.Cost,
				CachedTokens: ch.Usage.Details.CachedTokens, CacheWriteTokens: ch.Usage.Details.CacheWriteTokens}
		}
		event := provider.Event{ServedBy: strings.Trim(string(ch.Provider), `"`), Model: ch.Model}
		if len(ch.Choices) > 0 {
			d := ch.Choices[0].Delta
			switch content := d.Content.(type) {
			case string:
				event.TextDelta = content
			case []any: // Mistral and others send it in parts
				for _, each := range content {
					part, _ := each.(map[string]any)
					said, _ := part["text"].(string)
					event.TextDelta += said
				}
			}
			event.ThinkingDelta = d.ReasoningContent
			if d.Reasoning != d.ReasoningContent { // some send it under both names
				event.ThinkingDelta += d.Reasoning
			}
			s.thought.content.WriteString(d.ReasoningContent)
			s.thought.reasoning.WriteString(d.Reasoning)
			s.thought.add(d.Details)
			if fr := ch.Choices[0].FinishReason; fr != nil {
				event.FinishReason = *fr
				if *fr != "" {
					s.finished = true
					event.Replay = s.thought.fields(s.scope)
				}
			}
			for _, call := range d.ToolCalls {
				event.ToolCalls = append(event.ToolCalls, provider.ToolCall{Index: &call.Index, ID: call.ID, Name: call.Function.Name, Arguments: json.RawMessage(call.Function.Arguments)})
			}
		}
		if event.TextDelta != "" || event.ThinkingDelta != "" || len(event.ToolCalls) != 0 || event.FinishReason != "" {
			return event, nil
		}
	}
}
func (s *sseStream) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	// A reply stopped halfway still cost what it had used.
	if s.total != nil && s.hear != nil {
		s.hear(s.model, *s.total)
	}
	s.cancel(nil)
	return s.body.Close()
}
