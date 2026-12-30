package openai

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// bedrockHost is a Region's own Bedrock address. With a path after it
// (/openai/v1) the owner chose another way to call it, and that stays.
var bedrockHost = regexp.MustCompile(`^https://bedrock-runtime\.[a-z0-9-]+\.amazonaws\.com$`)

// bedrockModels lists the models of the Region that can hold a chat. Bedrock
// keeps its lists beside the address that answers: the models, and the
// inference profiles, the only way to call many of them.
func (c *Client) bedrockModels(ctx context.Context) ([]Model, error) {
	lists := strings.Replace(c.cfg.BaseURL, "://bedrock-runtime.", "://bedrock.", 1)
	type summary struct {
		ModelID          string   `json:"modelId"`
		ModelName        string   `json:"modelName"`
		ProviderName     string   `json:"providerName"`
		InputModalities  []string `json:"inputModalities"`
		OutputModalities []string `json:"outputModalities"`
		Streams          bool     `json:"responseStreamingSupported"`
		Inference        []string `json:"inferenceTypesSupported"`
		Lifecycle        struct {
			Status string `json:"status"`
		} `json:"modelLifecycle"`
	}
	var found struct {
		Models []summary `json:"modelSummaries"`
	}
	if err := c.bedrockList(ctx, lists+"/foundation-models?byOutputModality=TEXT", &found); err != nil {
		return nil, err
	}
	has := func(list []string, want string) bool {
		for _, one := range list {
			if strings.EqualFold(one, want) {
				return true
			}
		}
		return false
	}
	var models []Model
	chat := map[string]Model{}
	for _, entry := range found.Models {
		if !entry.Streams || !has(entry.InputModalities, "TEXT") || !has(entry.OutputModalities, "TEXT") || entry.Lifecycle.Status == "LEGACY" {
			continue
		}
		model := Model{ID: entry.ModelID, Name: strings.TrimSpace(entry.ProviderName + " " + entry.ModelName)}
		for _, kind := range entry.InputModalities {
			model.Architecture.InputModalities = append(model.Architecture.InputModalities, strings.ToLower(kind))
		}
		chat[entry.ModelID] = model
		if has(entry.Inference, "ON_DEMAND") {
			models = append(models, model)
		}
	}
	for next := ""; ; {
		var page struct {
			Profiles []struct {
				ID     string `json:"inferenceProfileId"`
				Name   string `json:"inferenceProfileName"`
				Status string `json:"status"`
				Models []struct {
					ARN string `json:"modelArn"`
				} `json:"models"`
			} `json:"inferenceProfileSummaries"`
			Next string `json:"nextToken"`
		}
		err := c.bedrockList(ctx, lists+"/inference-profiles?type=SYSTEM_DEFINED&maxResults=1000"+next, &page)
		if errors.Is(err, ErrNoList) && len(models) > 0 {
			return models, nil // the key may list models, not profiles
		}
		if err != nil {
			return nil, err
		}
		for _, profile := range page.Profiles {
			if profile.Status != "ACTIVE" || len(profile.Models) == 0 {
				continue
			}
			arn := profile.Models[0].ARN
			if model, ok := chat[arn[strings.LastIndex(arn, "/")+1:]]; ok {
				model.ID, model.Name = profile.ID, profile.Name
				models = append(models, model)
			}
		}
		if page.Next == "" {
			return models, nil
		}
		next = "&nextToken=" + url.QueryEscape(page.Next)
	}
}

func (c *Client) bedrockList(ctx context.Context, address string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	c.authorize(req)
	resp, err := c.cfg.Client.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach Amazon Bedrock; check the Region: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("could not read the provider's model list: %w", err)
	}
	if resp.StatusCode == http.StatusOK {
		if json.Unmarshal(data, into) != nil {
			return ErrNoList
		}
		return nil
	}
	said := strings.TrimSpace(string(data[:min(len(data), 2048)]))
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden && strings.Contains(said, "not authorized to perform") {
		return ErrNoList // a key that may call models but not list them
	}
	if c.cfg.APIKey != "" {
		said = strings.ReplaceAll(said, c.cfg.APIKey, "[redacted]")
	}
	return fmt.Errorf("provider returned HTTP %d: %s", resp.StatusCode, said)
}

// plainID is what Anthropic and Bedrock take as the ID of a tool call; a chat
// brought from another provider can hold others.
var plainID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func callID(id string) string {
	if plainID.MatchString(id) {
		return id
	}
	return fmt.Sprintf("call_%x", sha256.Sum256([]byte(id)))[:40]
}

func text(value any) map[string]any {
	said, _ := value.(string)
	if strings.TrimSpace(said) == "" {
		said = "(empty)" // Bedrock refuses a blank text
	}
	return map[string]any{"text": said}
}

// conversePayload writes the conversation the way Converse takes it.
func (c *Client) conversePayload(model string, system []string, turns []turn, tools []provider.ToolSpec) (map[string]any, string) {
	for i := range turns {
		var blocks []any
		for _, each := range turns[i].Content {
			block := each.(map[string]any)
			switch block["type"] {
			case "text":
				blocks = append(blocks, text(block["text"]))
			case "tool_result":
				blocks = append(blocks, map[string]any{"toolResult": map[string]any{"toolUseId": block["tool_use_id"], "content": []any{text(block["content"])}}})
			case "thinking":
				said := map[string]any{"text": block["thinking"]}
				if block["signature"] != nil {
					said["signature"] = block["signature"]
				}
				blocks = append(blocks, map[string]any{"reasoningContent": map[string]any{"reasoningText": said}})
			case "redacted_thinking":
				blocks = append(blocks, map[string]any{"reasoningContent": map[string]any{"redactedContent": block["data"]}})
			case "tool_use":
				blocks = append(blocks, map[string]any{"toolUse": map[string]any{"toolUseId": block["id"], "name": block["name"], "input": block["input"]}})
			case "image":
				source := block["source"].(map[string]any)
				format := strings.TrimPrefix(source["media_type"].(string), "image/")
				if format != "png" && format != "jpeg" && format != "gif" && format != "webp" {
					blocks = append(blocks, text("(a picture Bedrock cannot read: "+format+")"))
					continue
				}
				blocks = append(blocks, map[string]any{"image": map[string]any{"format": format, "source": map[string]any{"bytes": source["data"]}}})
			}
		}
		turns[i].Content = blocks
	}
	body := map[string]any{}
	// Claude and Nova reuse what they already read only when asked to.
	cached := (strings.Contains(model, "anthropic.claude") || strings.Contains(model, "amazon.nova")) && !c.turnedDown(model, "cache")
	mark := map[string]any{"cachePoint": map[string]string{"type": "default"}}
	if len(system) > 0 {
		said := []any{text(strings.Join(system, "\n\n"))}
		if cached {
			said = append(said, mark)
		}
		body["system"] = said
	}
	if cached && len(turns) > 0 {
		last := &turns[len(turns)-1]
		last.Content = append(last.Content, mark)
	}
	body["messages"] = turns
	// Without a number the model's own limit holds, and the list names none.
	// So one goes only when the owner set it, or a refusal named it.
	if room := c.ownCap(model); room > 0 {
		body["inferenceConfig"] = map[string]any{"maxTokens": room}
	}
	if len(tools) > 0 {
		var specs []any
		for _, tool := range tools {
			spec := map[string]any{"name": tool.Name, "inputSchema": map[string]any{"json": tool.Parameters}}
			if tool.Description != "" {
				spec["description"] = tool.Description
			}
			specs = append(specs, map[string]any{"toolSpec": spec})
		}
		body["toolConfig"] = map[string]any{"tools": specs}
	}
	return body, "/model/" + url.PathEscape(model) + "/converse-stream"
}

func (c *Client) turnedDown(model, what string) bool {
	c.capsMu.Lock()
	defer c.capsMu.Unlock()
	return c.refused[model+" "+what]
}

// sendsLess reads a refusal of the cache mark or of the effort. The request
// goes again without it, and so do that model's later ones: a team with one
// effort can hold models that offer no choice.
func (c *Client) sendsLess(model, message string, body map[string]any) bool {
	said, what := strings.ToLower(message), ""
	switch {
	case c.cfg.Protocol == Converse && (strings.Contains(said, "cachepoint") || strings.Contains(said, "caching")), c.marks(model) && strings.Contains(said, "cache_control"):
		what = "cache"
	case (body["outputConfig"] != nil || body["output_config"] != nil || body["reasoning"] != nil || body["reasoning_effort"] != nil) &&
		(strings.Contains(said, "effort") || strings.Contains(said, "outputconfig") || strings.Contains(said, "output_config")):
		what = "effort"
	}
	if what == "" || c.turnedDown(model, what) {
		return false
	}
	c.turnDown(model, what)
	return true
}

func (c *Client) turnDown(model, what string) {
	c.capsMu.Lock()
	defer c.capsMu.Unlock()
	if c.refused == nil {
		c.refused = map[string]bool{}
	}
	c.refused[model+" "+what] = true
}

// frame reads one message of AWS's event stream: its headers and its body.
func frame(from io.Reader) (map[string]string, []byte, error) {
	var head [12]byte
	if _, err := io.ReadFull(from, head[:]); err != nil {
		return nil, nil, err
	}
	total, names := binary.BigEndian.Uint32(head[:4]), binary.BigEndian.Uint32(head[4:8])
	if crc32.ChecksumIEEE(head[:8]) != binary.BigEndian.Uint32(head[8:]) || total > 25<<20 || uint64(total) < uint64(names)+16 {
		return nil, nil, errBrokenFrame
	}
	rest := make([]byte, total-12)
	if _, err := io.ReadFull(from, rest); err != nil {
		return nil, nil, io.ErrUnexpectedEOF
	}
	end := len(rest) - 4
	if crc32.Update(crc32.ChecksumIEEE(head[:]), crc32.IEEETable, rest[:end]) != binary.BigEndian.Uint32(rest[end:]) {
		return nil, nil, errBrokenFrame
	}
	headers := map[string]string{}
	// The size of each kind of header value; a string and bytes carry theirs.
	sizes := map[byte]int{0: 0, 1: 0, 2: 1, 3: 2, 4: 4, 5: 8, 8: 8, 9: 16}
	for left := rest[:names]; len(left) > 0; {
		n := 1 + int(left[0])
		if len(left) < n+1 {
			return nil, nil, errBrokenFrame
		}
		name, kind := string(left[1:n]), left[n]
		left = left[n+1:]
		size, known := sizes[kind]
		if kind == 6 || kind == 7 {
			if len(left) < 2 {
				return nil, nil, errBrokenFrame
			}
			size, known, left = int(binary.BigEndian.Uint16(left)), true, left[2:]
		}
		if !known || len(left) < size {
			return nil, nil, errBrokenFrame
		}
		if kind == 7 {
			headers[name] = string(left[:size])
		}
		left = left[size:]
	}
	return headers, rest[names:end], nil
}

var errBrokenFrame = fmt.Errorf("%w: the provider's reply arrived damaged", provider.ErrTransient)

// converseNext reads the next event of a Converse reply.
func (s *sseStream) converseNext() (provider.Event, error) {
	headers, data, err := frame(s.reader)
	if err != nil {
		if cause := context.Cause(s.ctx); cause != nil {
			return provider.Event{}, cause
		}
		if errors.Is(err, io.EOF) {
			if s.finish != "" {
				return s.converseEnd(), nil // it ended without the usage
			}
			err = io.ErrUnexpectedEOF
		}
		return provider.Event{}, err
	}
	if heard := provider.Heard(s.ctx); heard != nil {
		heard()
	}
	if headers[":message-type"] != "event" {
		var failure struct{ Message string }
		_ = json.Unmarshal(data, &failure)
		kind := headers[":exception-type"] + headers[":error-code"]
		detail := strings.TrimSpace(kind + " " + failure.Message + headers[":error-message"])
		if s.apiKey != "" {
			detail = strings.ReplaceAll(detail, s.apiKey, "[redacted]")
		}
		err := fmt.Errorf("provider reported a stream error: %s", detail)
		switch kind {
		case "throttlingException", "internalServerException", "serviceUnavailableException", "modelStreamErrorException":
			return provider.Event{}, &provider.Busy{Err: err}
		}
		return provider.Event{}, err
	}
	var body struct {
		Index int `json:"contentBlockIndex"`
		Start struct {
			ToolUse *struct {
				ID   string `json:"toolUseId"`
				Name string `json:"name"`
			} `json:"toolUse"`
		} `json:"start"`
		Delta struct {
			Text      string `json:"text"`
			Reasoning struct {
				Text      string `json:"text"`
				Signature string `json:"signature"`
				Redacted  string `json:"redactedContent"`
			} `json:"reasoningContent"`
			ToolUse struct {
				Input string `json:"input"`
			} `json:"toolUse"`
		} `json:"delta"`
		StopReason string `json:"stopReason"`
		Usage      struct {
			Input      int `json:"inputTokens"`
			Output     int `json:"outputTokens"`
			CacheRead  int `json:"cacheReadInputTokens"`
			CacheWrite int `json:"cacheWriteInputTokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return provider.Event{}, fmt.Errorf("decode provider stream event: %w", err)
	}
	var event provider.Event
	switch headers[":event-type"] {
	case "contentBlockStart":
		if call := body.Start.ToolUse; call != nil {
			if s.toolInput == nil {
				s.toolInput = make(map[int]json.RawMessage)
			}
			s.toolInput[body.Index] = json.RawMessage("{}")
			event.ToolCalls = []provider.ToolCall{{Index: &body.Index, ID: call.ID, Name: call.Name}}
			s.thought.part(body.Index, "tool_use").id = call.ID
		}
	case "contentBlockDelta":
		event.TextDelta, event.ThinkingDelta = body.Delta.Text, body.Delta.Reasoning.Text
		switch thinking := body.Delta.Reasoning; {
		case thinking.Redacted != "":
			s.thought.part(body.Index, "redacted_thinking").data += thinking.Redacted
		case thinking.Text != "" || thinking.Signature != "":
			part := s.thought.part(body.Index, "thinking")
			part.text.WriteString(thinking.Text)
			part.signature += thinking.Signature
		case event.TextDelta != "":
			s.thought.part(body.Index, "text").text.WriteString(event.TextDelta)
		}
		if part := body.Delta.ToolUse.Input; part != "" {
			delete(s.toolInput, body.Index)
			event.ToolCalls = []provider.ToolCall{{Index: &body.Index, Arguments: json.RawMessage(part)}}
		}
	case "contentBlockStop":
		if input, ok := s.toolInput[body.Index]; ok {
			event.ToolCalls = []provider.ToolCall{{Index: &body.Index, Arguments: input}}
			delete(s.toolInput, body.Index)
		}
	case "messageStop":
		s.finish = body.StopReason
		if strings.HasPrefix(s.finish, "malformed_") {
			return event, &provider.Busy{Err: errors.New("provider reported a stream error: the model's reply came out broken (" + s.finish + ")")}
		}
	case "metadata":
		s.usage = provider.Usage{PromptTokens: body.Usage.Input + body.Usage.CacheRead + body.Usage.CacheWrite, CompletionTokens: body.Usage.Output,
			CachedTokens: body.Usage.CacheRead, CacheWriteTokens: body.Usage.CacheWrite}
		if s.finish != "" {
			event = s.converseEnd()
			event.Usage = &s.usage
		}
	}
	return event, nil
}

func (s *sseStream) converseEnd() provider.Event {
	s.finished = true
	event := provider.Event{FinishReason: "stop", Replay: s.thought.blocks(s.scope)}
	switch s.finish {
	case "max_tokens":
		event.FinishReason = "length"
	case "model_context_window_exceeded":
		event.FinishReason = "context_limit"
	case "guardrail_intervened", "content_filtered", "refusal":
		event.FinishReason = "content_filter"
	}
	return event
}
