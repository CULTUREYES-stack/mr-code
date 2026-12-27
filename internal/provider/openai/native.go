package openai

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// sign names Mr. Code to the provider: the name only, nothing about the owner
// or the project. OpenRouter knows an app by its address.
func (c *Client) sign(req *http.Request) {
	req.Header.Set("User-Agent", "Mr. Code")
	if c.cfg.BaseURL == openRouter {
		req.Header.Set("HTTP-Referer", "https://www.cultureyes.ae/mr-code.html")
		req.Header.Set("X-OpenRouter-Title", "Mr. Code")
		req.Header.Set("X-OpenRouter-Categories", "cli-agent")
	}
}

func (c *Client) authorize(req *http.Request) {
	c.sign(req)
	if c.cfg.Protocol == Messages {
		req.Header.Set("anthropic-version", "2023-06-01")
		if c.cfg.APIKey != "" {
			req.Header.Set("x-api-key", c.cfg.APIKey)
		}
	} else if c.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}
}

func effectiveArguments(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage("{}")
	}
	return raw
}

func (c *Client) nativePayload(model string, req provider.Request) (map[string]any, string, string) {
	body := map[string]any{"model": model, "stream": true}
	input := []any{}
	tools := []any{}
	if c.cfg.Protocol == Responses {
		scope := fmt.Sprintf("%x", sha256.Sum256([]byte(c.cfg.BaseURL+"\x00"+model+"\x00"+c.cfg.APIKey)))
		for _, message := range req.Messages {
			if message.Replay != nil && message.Role == "assistant" && message.Replay.Scope == scope {
				for _, item := range message.Replay.Items {
					input = append(input, item)
				}
				continue
			}
			if message.Role == "tool" {
				input = append(input, map[string]any{"type": "function_call_output", "call_id": message.ToolCallID, "output": message.Content})
				continue
			}
			if len(message.Images) > 0 {
				parts := []any{map[string]any{"type": "input_text", "text": message.Content}}
				for _, path := range message.Images {
					if media, data, err := provider.ImageData(path); err == nil {
						parts = append(parts, map[string]any{"type": "input_image", "image_url": "data:" + media + ";base64," + data})
					} else {
						parts = append(parts, map[string]any{"type": "input_text", "text": goneImage(path)})
					}
				}
				input = append(input, map[string]any{"role": message.Role, "content": parts})
			} else if message.Content != "" {
				input = append(input, map[string]any{"role": message.Role, "content": message.Content})
			}
			for _, call := range message.ToolCalls {
				input = append(input, map[string]any{"type": "function_call", "call_id": call.ID, "name": call.Name, "arguments": string(effectiveArguments(call.Arguments))})
			}
		}
		for _, tool := range req.Tools {
			tools = append(tools, map[string]any{"type": "function", "name": tool.Name, "description": tool.Description, "parameters": tool.Parameters, "strict": false})
		}
		body["store"], body["input"], body["include"] = false, input, []string{"reasoning.encrypted_content"}
		if len(tools) > 0 {
			body["tools"] = tools
		}
		if room := c.ownCap(model); room > 0 {
			body["max_output_tokens"] = room
		}
		return body, "/responses", scope
	}
	system, turns := turnsOf(req.Messages)
	if c.cfg.Protocol == Converse {
		body, path := c.conversePayload(model, system, turns, req.Tools)
		return body, path, ""
	}
	for _, tool := range req.Tools {
		tools = append(tools, map[string]any{"name": tool.Name, "description": tool.Description, "input_schema": tool.Parameters})
	}
	// Anthropic caches a prefix up to a marked block, with at most four marks:
	// one after the instructions (stable for the conversation) and one on the
	// newest block, so each request reuses everything sent before it.
	anthropic := strings.HasPrefix(c.cfg.BaseURL, "https://api.anthropic.com")
	if anthropic && len(turns) > 0 {
		last := turns[len(turns)-1].Content
		if block, ok := last[len(last)-1].(map[string]any); ok {
			block["cache_control"] = map[string]string{"type": "ephemeral"}
		}
	}
	body["messages"], body["max_tokens"] = turns, c.outputCap(model)
	if len(system) > 0 {
		if anthropic {
			body["system"] = []any{map[string]any{"type": "text", "text": strings.Join(system, "\n\n"), "cache_control": map[string]string{"type": "ephemeral"}}}
		} else {
			body["system"] = strings.Join(system, "\n\n")
		}
	}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	return body, "/messages", ""
}

type turn struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

// turnsOf writes a conversation as Anthropic Messages does: the instructions
// apart, and turns that alternate, with tool results in the user's.
func turnsOf(messages []provider.Message) (system []string, turns []turn) {
	for _, message := range messages {
		role := message.Role
		if role == "system" {
			system = append(system, message.Content)
			continue
		}
		var blocks []any
		if role == "tool" {
			role = "user"
			blocks = append(blocks, map[string]any{"type": "tool_result", "tool_use_id": callID(message.ToolCallID), "content": message.Content})
		} else if message.Content != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": message.Content})
		}
		for _, path := range message.Images {
			if media, data, err := provider.ImageData(path); err == nil {
				blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": media, "data": data}})
			} else {
				blocks = append(blocks, map[string]any{"type": "text", "text": goneImage(path)})
			}
		}
		for _, call := range message.ToolCalls {
			blocks = append(blocks, map[string]any{"type": "tool_use", "id": callID(call.ID), "name": call.Name, "input": effectiveArguments(call.Arguments)})
		}
		if len(blocks) == 0 {
			continue
		}
		if last := len(turns) - 1; last >= 0 && turns[last].Role == role {
			turns[last].Content = append(turns[last].Content, blocks...)
		} else {
			turns = append(turns, turn{role, blocks})
		}
	}
	return system, turns
}

func (s *sseStream) nativeEvent(data []byte) (provider.Event, error) {
	type usage struct {
		Input        int `json:"input_tokens"`
		Output       int `json:"output_tokens"`
		CacheRead    int `json:"cache_read_input_tokens"`
		CacheWrite   int `json:"cache_creation_input_tokens"`
		InputDetails struct {
			Cached int `json:"cached_tokens"`
		} `json:"input_tokens_details"`
	}
	type item struct {
		Type, ID, Name, Text string
		CallID               string `json:"call_id"`
		Input                json.RawMessage
	}
	type streamError struct{ Code, Type, Message string }
	var kind struct{ Type string }
	if json.Unmarshal(data, &kind) == nil && kind.Type == "error" {
		// Its message is text, where a message's own event has an object.
		var frame struct {
			streamError
			Error *streamError
		}
		if err := json.Unmarshal(data, &frame); err != nil {
			return provider.Event{}, fmt.Errorf("decode provider stream event: %w", err)
		}
		if frame.Error == nil {
			frame.Type = ""
			frame.Error = &frame.streamError
		}
		return provider.Event{}, s.streamFailure(frame.Error.Code, frame.Error.Type, frame.Error.Message)
	}
	var frame struct {
		Error       *streamError
		Type        string
		Index       int
		OutputIndex int `json:"output_index"`
		Item        item
		Block       item `json:"content_block"`
		Delta       json.RawMessage
		Arguments   string
		Usage       usage
		Message     struct {
			Model string
			Usage usage
		}
		Response struct {
			Model      string
			Usage      usage
			Error      *streamError
			Output     []json.RawMessage
			Incomplete struct{ Reason string } `json:"incomplete_details"`
		}
	}
	if err := json.Unmarshal(data, &frame); err != nil {
		return provider.Event{}, fmt.Errorf("decode provider stream event: %w", err)
	}
	if named := frame.Message.Model + frame.Response.Model; named != "" {
		s.reported = named
	}
	var event provider.Event
	switch frame.Type {
	case "response.output_text.delta", "response.refusal.delta":
		if err := json.Unmarshal(frame.Delta, &event.TextDelta); err != nil {
			return event, err
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if err := json.Unmarshal(frame.Delta, &event.ThinkingDelta); err != nil {
			return event, err
		}
	case "response.output_item.added":
		if frame.Item.Type == "function_call" {
			event.ToolCalls = []provider.ToolCall{{Index: &frame.OutputIndex, ID: frame.Item.CallID, Name: frame.Item.Name}}
		}
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		key := frame.OutputIndex
		if s.toolInput == nil {
			s.toolInput = make(map[int]json.RawMessage)
		}
		var fragment string
		if frame.Type == "response.function_call_arguments.delta" {
			if err := json.Unmarshal(frame.Delta, &fragment); err != nil {
				return event, err
			}
			if fragment != "" {
				s.toolInput[key] = nil
			}
		} else if _, streamed := s.toolInput[key]; !streamed {
			fragment = frame.Arguments
		}
		if fragment != "" {
			event.ToolCalls = []provider.ToolCall{{Index: &key, Arguments: json.RawMessage(fragment)}}
		}
	case "response.completed", "response.incomplete":
		s.finished = true
		event.Usage = &provider.Usage{PromptTokens: frame.Response.Usage.Input, CompletionTokens: frame.Response.Usage.Output,
			CachedTokens: frame.Response.Usage.InputDetails.Cached}
		event.FinishReason = "stop"
		if frame.Type == "response.completed" && len(frame.Response.Output) > 0 {
			event.Replay = &provider.Replay{Scope: s.scope, Items: frame.Response.Output}
		}
		if frame.Type == "response.incomplete" {
			event.FinishReason = "length"
			switch frame.Response.Incomplete.Reason {
			case "content_filter":
				event.FinishReason = "content_filter"
			case "context_length_exceeded", "context_window_exceeded", "model_context_window_exceeded":
				event.FinishReason = "context_limit"
			}
		}
	case "message_start":
		u := frame.Message.Usage
		s.usage.PromptTokens = u.Input + u.CacheRead + u.CacheWrite
		s.usage.CachedTokens, s.usage.CacheWriteTokens = u.CacheRead, u.CacheWrite
		s.total = &s.usage
	case "content_block_start":
		if frame.Block.Type == "text" {
			event.TextDelta = frame.Block.Text
		} else if frame.Block.Type == "tool_use" {
			if s.toolInput == nil {
				s.toolInput = make(map[int]json.RawMessage)
			}
			s.toolInput[frame.Index] = effectiveArguments(frame.Block.Input)
			event.ToolCalls = []provider.ToolCall{{Index: &frame.Index, ID: frame.Block.ID, Name: frame.Block.Name}}
		}
	case "content_block_delta", "message_delta":
		var delta struct {
			Type, Text, Thinking string
			PartialJSON          string `json:"partial_json"`
			StopReason           string `json:"stop_reason"`
		}
		if err := json.Unmarshal(frame.Delta, &delta); err != nil {
			return event, err
		}
		switch delta.Type {
		case "text_delta":
			event.TextDelta = delta.Text
		case "thinking_delta":
			event.ThinkingDelta = delta.Thinking
		case "input_json_delta":
			if delta.PartialJSON != "" {
				delete(s.toolInput, frame.Index)
				event.ToolCalls = []provider.ToolCall{{Index: &frame.Index, Arguments: json.RawMessage(delta.PartialJSON)}}
			}
		}
		if frame.Type == "message_delta" {
			s.usage.CompletionTokens = frame.Usage.Output
			s.finish = delta.StopReason
		}
	case "content_block_stop":
		if input, ok := s.toolInput[frame.Index]; ok {
			event.ToolCalls = []provider.ToolCall{{Index: &frame.Index, Arguments: input}}
			delete(s.toolInput, frame.Index)
		}
	case "message_stop":
		s.finished, s.total = true, nil
		event.Usage, event.FinishReason = &s.usage, "stop"
		switch s.finish {
		case "max_tokens":
			event.FinishReason = "length"
		case "model_context_window_exceeded":
			event.FinishReason = "context_limit"
		case "refusal":
			event.FinishReason = "content_filter"
		}
	case "response.failed":
		failure := cmp.Or(frame.Error, frame.Response.Error, &streamError{})
		return event, s.streamFailure(failure.Code, failure.Type, failure.Message)
	}
	return event, nil
}

// streamFailure is what the provider says went wrong in the middle of a reply.
func (s *sseStream) streamFailure(code, kind, message string) error {
	detail := strings.Join(strings.Fields(code+" "+kind+" "+message), " ")
	if s.apiKey != "" {
		detail = strings.ReplaceAll(detail, s.apiKey, "[redacted]")
	}
	if detail == "" {
		return errors.New("provider reported a stream error; retry or choose another model with /model")
	}
	err := fmt.Errorf("provider reported a stream error: %s", detail)
	for _, name := range []string{kind, code} {
		switch name {
		case "overloaded_error", "rate_limit_error", "api_error", "server_error", "rate_limit_exceeded":
			// The provider is busy or failed for a moment: ask again.
			return &provider.Busy{Err: err}
		}
	}
	return err
}
