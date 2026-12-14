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
	"strings"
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
)

type Client struct {
	cfg         Config
	idleTimeout time.Duration
}

var errProviderIdle = fmt.Errorf("%w: the provider stopped responding; retry or choose another model with /model", provider.ErrTransient)

type Model struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	DisplayName   string `json:"display_name"`
	ContextLength int    `json:"context_length"`
	Pricing       struct {
		Prompt     json.Number `json:"prompt"`
		Completion json.Number `json:"completion"`
	} `json:"pricing"`
}

func New(cfg Config) (*Client, error) {
	if cfg.Protocol != "" && cfg.Protocol != Responses && cfg.Protocol != Messages {
		return nil, errors.New("unsupported provider protocol")
	}
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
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
	return &Client{cfg: cfg, idleTimeout: 45 * time.Second}, nil
}

func (c *Client) Models(ctx context.Context) ([]Model, error) {
	if c.cfg.BaseURL == "https://openrouter.ai/api/v1" && c.cfg.APIKey != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.BaseURL+"/key", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
		check, err := c.cfg.Client.Do(req)
		if err != nil {
			return nil, errors.New("could not verify the OpenRouter key")
		}
		check.Body.Close()
		if check.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("OpenRouter key check returned HTTP %d", check.StatusCode)
		}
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
		return nil, errors.New("could not reach the provider")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("provider returned HTTP %d while listing models", resp.StatusCode)
	}
	var list struct {
		Data []Model `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list) != nil || list.Data == nil {
		return nil, errors.New("provider did not return a model list")
	}
	var models []Model
	for _, model := range list.Data {
		if model.ID != "" {
			if model.Name == "" {
				model.Name = model.DisplayName
			}
			models = append(models, model)
		}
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
	path, scope := "/chat/completions", ""
	var body map[string]any
	if c.cfg.Protocol != "" {
		body, path, scope = c.nativePayload(model, req)
	} else {
		messages := make([]map[string]any, 0, len(req.Messages))
		for _, msg := range req.Messages {
			wire := map[string]any{"role": msg.Role}
			if msg.Content != "" || len(msg.ToolCalls) == 0 {
				wire["content"] = msg.Content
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
	}
	if req.SessionID != "" {
		switch c.cfg.BaseURL {
		case "https://openrouter.ai/api/v1":
			body["session_id"] = req.SessionID
		case "https://api.openai.com/v1":
			body["prompt_cache_key"] = req.SessionID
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
	c.authorize(httpReq)
	idle := c.idleTimeout
	if req.WaitForModel {
		idle = 0
	}
	var timer *time.Timer
	if idle > 0 {
		timer = time.AfterFunc(idle, func() { cancel(errProviderIdle) })
		defer timer.Stop()
	}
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
		return nil, fmt.Errorf("provider returned HTTP %d: %s", resp.StatusCode, message)
	}
	return &sseStream{body: resp.Body, reader: bufio.NewReader(resp.Body), ctx: requestCtx, cancel: cancel, idleTimeout: idle, apiKey: c.cfg.APIKey, protocol: c.cfg.Protocol, scope: scope}, nil
}

type sseStream struct {
	body                    io.ReadCloser
	reader                  *bufio.Reader
	ctx                     context.Context
	cancel                  context.CancelCauseFunc
	idleTimeout             time.Duration
	apiKey                  string
	closed                  bool
	finished                bool
	protocol, scope, finish string
	usage                   provider.Usage
	toolInput               map[int]json.RawMessage
}
type chunk struct {
	Error *struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
	} `json:"error"`
	Choices []struct {
		Delta struct {
			Content   any `json:"content"`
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
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		Details          struct {
			CachedTokens     int `json:"cached_tokens"`
			CacheWriteTokens int `json:"cache_write_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

func (s *sseStream) Next(ctx context.Context) (provider.Event, error) {
	if s.closed || s.protocol != "" && s.finished {
		return provider.Event{}, io.EOF
	}
	for {
		if err := ctx.Err(); err != nil {
			return provider.Event{}, err
		}
		var timer *time.Timer
		if s.idleTimeout > 0 {
			timer = time.AfterFunc(s.idleTimeout, func() { s.cancel(errProviderIdle) })
		}
		line, err := s.reader.ReadString('\n')
		if timer != nil {
			timer.Stop()
		}
		if err != nil && (!errors.Is(err, io.EOF) || line == "") {
			if cause := context.Cause(s.ctx); cause != nil {
				return provider.Event{}, cause
			}
			if errors.Is(err, io.EOF) && !s.finished {
				return provider.Event{}, io.ErrUnexpectedEOF
			}
			return provider.Event{}, err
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
			if err != nil || event.TextDelta != "" || len(event.ToolCalls) != 0 || event.FinishReason != "" || event.Usage != nil {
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
			switch code {
			case "401", "402", "403", "404", "429":
				return provider.Event{}, fmt.Errorf("provider returned HTTP %s: %s", code, message)
			default:
				return provider.Event{}, fmt.Errorf("provider reported a stream error: %s %s", code, message)
			}
		}
		var usage *provider.Usage
		if ch.Usage != nil {
			usage = &provider.Usage{PromptTokens: ch.Usage.PromptTokens, CompletionTokens: ch.Usage.CompletionTokens,
				CachedTokens: ch.Usage.Details.CachedTokens, CacheWriteTokens: ch.Usage.Details.CacheWriteTokens}
		}
		event := provider.Event{Usage: usage}
		if len(ch.Choices) > 0 {
			d := ch.Choices[0].Delta
			if text, ok := d.Content.(string); ok {
				event.TextDelta = text
			}
			if fr := ch.Choices[0].FinishReason; fr != nil {
				event.FinishReason = *fr
				s.finished = s.finished || *fr != ""
			}
			for _, call := range d.ToolCalls {
				event.ToolCalls = append(event.ToolCalls, provider.ToolCall{Index: &call.Index, ID: call.ID, Name: call.Function.Name, Arguments: json.RawMessage(call.Function.Arguments)})
			}
		}
		if event.TextDelta != "" || len(event.ToolCalls) != 0 || event.FinishReason != "" || event.Usage != nil {
			return event, nil
		}
	}
}
func (s *sseStream) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	s.cancel(nil)
	return s.body.Close()
}
