package openai

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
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

func (c *Client) nativePayload(model string, req provider.Request) (map[string]any, string) {
	body := map[string]any{"model": model, "stream": true}
	input := []any{}
	tools := []any{}
	if c.cfg.Protocol == Responses {
		for _, message := range req.Messages {
			if message.Replay != nil {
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
		return body, "/responses"
	}
	system, turns := turnsOf(req.Messages)
	if c.cfg.Protocol == Converse {
		return c.conversePayload(model, system, turns, req.Tools)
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
	return body, "/messages"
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
		if message.Replay != nil {
			blocks = replayed(&message)
		}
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
			blocks = append(blocks, toolUse(call))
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
		Type, ID, Name, Text      string
		Thinking, Signature, Data string
		CallID                    string `json:"call_id"`
		Input                     json.RawMessage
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
		part := s.thought.part(frame.Index, frame.Block.Type)
		part.text.WriteString(frame.Block.Text + frame.Block.Thinking)
		part.id, part.data, part.signature = frame.Block.ID, frame.Block.Data, frame.Block.Signature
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
			Type, Text, Thinking, Signature string

			PartialJSON string `json:"partial_json"`
			StopReason  string `json:"stop_reason"`
		}
		if err := json.Unmarshal(frame.Delta, &delta); err != nil {
			return event, err
		}
		switch delta.Type {
		case "text_delta":
			event.TextDelta = delta.Text
			s.thought.part(frame.Index, "text").text.WriteString(delta.Text)
		case "thinking_delta":
			event.ThinkingDelta = delta.Thinking
			s.thought.part(frame.Index, "thinking").text.WriteString(delta.Thinking)
		case "signature_delta":
			s.thought.part(frame.Index, "thinking").signature += delta.Signature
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
		event.Usage, event.FinishReason, event.Replay = &s.usage, "stop", s.thought.blocks(s.scope)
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

// A model that thinks between its steps goes on from its own thinking when it
// gets it back. Each provider gives it in its own form, and gets it back in
// that form: only the same model at the same connection reads it.

// scope names the model and connection a reply's thinking belongs to.
func (c *Client) scope(model string) string {
	of := c.cfg.BaseURL + "\x00" + model + "\x00" + c.cfg.APIKey
	if c.cfg.Protocol != Responses {
		of += "\x00" + c.cfg.Protocol
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(of)))
}

// thinkingBack leaves in messages only the thinking this model takes back.
func (c *Client) thinkingBack(model, scope string, messages []provider.Message) []provider.Message {
	from := 0
	if c.turnedDown(model, "old thinking") {
		from = 1 + lastIndex(messages, func(m provider.Message) bool { return m.Role == "user" && !m.Note })
	}
	if c.turnedDown(model, "thinking") {
		from = len(messages)
	}
	messages = slices.Clone(messages)
	for i, m := range messages {
		if m.Replay != nil && (i < from || m.Role != "assistant" || m.Replay.Scope != scope) {
			messages[i].Replay = nil
		}
	}
	return messages
}

func lastIndex(messages []provider.Message, is func(provider.Message) bool) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if is(messages[i]) {
			return i
		}
	}
	return -1
}

// sendsThinkingLess reads a refusal of the thinking that went back. The
// request goes again with only this turn's, then with none, and so do that
// model's later ones. A model can also refuse a step that has none.
func (c *Client) sendsThinkingLess(model, message string, messages []provider.Message) bool {
	said := strings.ToLower(message)
	if strings.Contains(said, "reasoning_content") && !c.turnedDown(model, "no thinking") &&
		(strings.Contains(said, "passed back") || strings.Contains(said, "missing") || strings.Contains(said, "required") || strings.Contains(said, "must be p")) {
		c.turnDown(model, "no thinking")
		return true
	}
	if !slices.ContainsFunc(messages, func(m provider.Message) bool { return m.Replay != nil }) ||
		!strings.Contains(said, "reasoning") && !strings.Contains(said, "thinking") && !strings.Contains(said, "thought") && !strings.Contains(said, "signature") {
		return false
	}
	for _, what := range []string{"old thinking", "thinking"} {
		if !c.turnedDown(model, what) {
			c.turnDown(model, what)
			return true
		}
	}
	return false
}

// thought gathers a reply's thinking as it streams in.
type thought struct {
	content, reasoning strings.Builder
	// details are OpenRouter's pieces, with signatures and hidden thinking.
	details []map[string]any
	parts   []*thoughtPart
}

// thoughtPart is one block of a reply, in the order the model wrote them.
type thoughtPart struct {
	index               int
	kind                string
	id, data, signature string
	text                strings.Builder
}

func (t *thought) part(index int, kind string) *thoughtPart {
	if n := len(t.parts); n > 0 && t.parts[n-1].index == index {
		return t.parts[n-1]
	}
	part := &thoughtPart{index: index, kind: kind}
	t.parts = append(t.parts, part)
	return part
}

// add joins the pieces of one entry, which share its number and kind.
func (t *thought) add(details []map[string]any) {
	if details != nil && t.details == nil {
		t.details = []map[string]any{} // a model can say it had none
	}
	for _, piece := range details {
		if n := len(t.details); n > 0 && t.details[n-1]["index"] == piece["index"] && t.details[n-1]["type"] == piece["type"] && piece["type"] != "reasoning.encrypted" {
			last := t.details[n-1]
			for name, value := range piece {
				more, isText := value.(string)
				if before, _ := last[name].(string); isText && (name == "text" || name == "summary") {
					last[name] = before + more
				} else if value != nil {
					last[name] = value
				}
			}
			continue
		}
		t.details = append(t.details, piece)
	}
}

// fields is the thinking under the names it came with.
func (t *thought) fields(scope string) *provider.Replay {
	fields := map[string]any{}
	if t.content.Len() > 0 {
		fields["reasoning_content"] = t.content.String()
	}
	if len(t.details) > 0 {
		fields = map[string]any{"reasoning_details": t.details}
	} else if t.reasoning.Len() > 0 {
		fields["reasoning"] = t.reasoning.String()
	} else if t.details != nil && len(fields) == 0 {
		fields["reasoning_details"] = t.details
	}
	if len(fields) == 0 {
		return nil
	}
	item, err := json.Marshal(fields)
	if err != nil {
		return nil
	}
	return &provider.Replay{Scope: scope, Items: []json.RawMessage{item}, Beside: true}
}

// blocks is the thinking with its place among the reply's words and steps.
func (t *thought) blocks(scope string) *provider.Replay {
	replay, thinks := &provider.Replay{Scope: scope, Beside: true}, false
	for _, part := range t.parts {
		block := map[string]any{"type": part.kind}
		switch part.kind {
		case "text":
			block["text"] = part.text.String()
		case "tool_use":
			block["id"] = part.id
		case "thinking":
			thinks, block["thinking"] = true, part.text.String()
			if part.signature != "" {
				block["signature"] = part.signature
			}
		case "redacted_thinking":
			thinks, block["data"] = true, part.data
		default:
			continue
		}
		item, err := json.Marshal(block)
		if err != nil {
			return nil
		}
		replay.Items = append(replay.Items, item)
	}
	if !thinks {
		return nil
	}
	return replay
}

// replayed is a reply's blocks as they came, and takes from message what they
// hold. A step goes as Mr. Code keeps it.
func replayed(message *provider.Message) []any {
	var blocks []any
	calls := slices.Clone(message.ToolCalls)
	for _, item := range message.Replay.Items {
		var block map[string]any
		if json.Unmarshal(item, &block) != nil {
			continue
		}
		switch block["type"] {
		case "text":
			message.Content = ""
			if block["text"] == "" {
				continue
			}
		case "tool_use":
			at := slices.IndexFunc(calls, func(call provider.ToolCall) bool { return call.ID == block["id"] })
			if at < 0 {
				continue
			}
			block = toolUse(calls[at])
			calls = slices.Delete(calls, at, at+1)
		}
		blocks = append(blocks, block)
	}
	message.ToolCalls = calls
	return blocks
}

func toolUse(call provider.ToolCall) map[string]any {
	return map[string]any{"type": "tool_use", "id": callID(call.ID), "name": call.Name, "input": effectiveArguments(call.Arguments)}
}
