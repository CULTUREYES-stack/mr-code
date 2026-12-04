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
	"strings"

	"github.com/mohamedhajeri/mr-code/internal/provider"
)

type Config struct {
	BaseURL, APIKey, Model string
	Client                 *http.Client
}
type Client struct{ cfg Config }

func New(cfg Config) (*Client, error) {
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.openai.com/v1"
	}
	if cfg.Model == "" {
		return nil, errors.New("provider model is required")
	}
	if cfg.Client == nil {
		cfg.Client = http.DefaultClient
	}
	return &Client{cfg: cfg}, nil
}
func (c *Client) Stream(ctx context.Context, req provider.Request) (provider.Stream, error) {
	model := req.Model
	if model == "" {
		model = c.cfg.Model
	}
	body := map[string]any{"model": model, "messages": req.Messages, "stream": true, "stream_options": map[string]any{"include_usage": true}}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Description, "parameters": t.Parameters}})
		}
		body["tools"] = tools
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode provider request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.BaseURL+"/chat/completions", bytes.NewReader(encoded))
	if err != nil {
		return nil, fmt.Errorf("create provider request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if c.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}
	resp, err := c.cfg.Client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("provider request failed: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		limited, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		message := strings.TrimSpace(string(limited))
		if c.cfg.APIKey != "" {
			message = strings.ReplaceAll(message, c.cfg.APIKey, "[redacted]")
		}
		return nil, fmt.Errorf("provider returned HTTP %d: %s", resp.StatusCode, message)
	}
	return &sseStream{body: resp.Body, reader: bufio.NewReader(resp.Body)}, nil
}

type sseStream struct {
	body   io.ReadCloser
	reader *bufio.Reader
	closed bool
}
type chunk struct {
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
	Usage *provider.Usage `json:"usage"`
}

func (s *sseStream) Next(ctx context.Context) (provider.Event, error) {
	if s.closed {
		return provider.Event{}, io.EOF
	}
	for {
		if err := ctx.Err(); err != nil {
			return provider.Event{}, err
		}
		line, err := s.reader.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				return provider.Event{}, io.EOF
			}
			return provider.Event{}, err
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, ":") || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			return provider.Event{}, io.EOF
		}
		var ch chunk
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return provider.Event{}, fmt.Errorf("decode provider stream event: %w", err)
		}
		event := provider.Event{Usage: ch.Usage}
		if len(ch.Choices) > 0 {
			d := ch.Choices[0].Delta
			if text, ok := d.Content.(string); ok {
				event.TextDelta = text
			}
			if fr := ch.Choices[0].FinishReason; fr != nil {
				event.FinishReason = *fr
			}
			if len(d.ToolCalls) > 0 {
				index := d.ToolCalls[0].Index
				event.ToolCall = &provider.ToolCall{Index: &index, ID: d.ToolCalls[0].ID, Name: d.ToolCalls[0].Function.Name, Arguments: json.RawMessage(d.ToolCalls[0].Function.Arguments)}
				return event, nil
			}
		}
		if event.TextDelta != "" || event.FinishReason != "" || event.Usage != nil {
			return event, nil
		}
	}
}
func (s *sseStream) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.body.Close()
}
