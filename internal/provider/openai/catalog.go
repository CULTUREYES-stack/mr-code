package openai

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// ErrNoList says the address answered without a list of models, so the owner
// names the model.
var ErrNoList = errors.New("this address shares no model list")

// decodeModels reads a provider's list: {"data": [...]}, or a bare list.
func decodeModels(data []byte) ([]Model, error) {
	var list struct {
		Data []Model `json:"data"`
	}
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
		if json.Unmarshal(data, &list.Data) != nil {
			return nil, ErrNoList
		}
	} else if json.Unmarshal(data, &list) != nil || list.Data == nil {
		return nil, ErrNoList
	}
	// A provider that names each model's kind (Together) lists base, image,
	// embedding and other models that cannot chat: only chat models are kept.
	// Where no kind is called chat, language is the one that chats (Vercel).
	named := slices.ContainsFunc(list.Data, func(m Model) bool { return m.Type == "chat" })
	chat := list.Data[:0]
	for _, entry := range list.Data {
		if !notChat[entry.Type] || entry.Type == "language" && !named {
			chat = append(chat, entry)
		}
	}
	return chat, nil
}

// notChat are the kinds a provider gives models that cannot hold a chat.
var notChat = map[string]bool{"language": true, "code": true, "image": true, "embedding": true, "moderation": true, "rerank": true, "audio": true, "transcribe": true, "video": true}

// AllEfforts are the levels providers name, from least to most thinking.
var AllEfforts = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

// Efforts are the levels the model takes, from least to most thinking, as
// its provider's list gives them. listed is false when the list says nothing
// of effort; then levels is nil.
func (m Model) Efforts() (levels []string, listed bool) {
	if m.Reasoning != nil {
		if !m.Reasoning.Listed {
			return nil, true // the model offers no choice of effort
		}
		if m.Reasoning.Efforts == nil {
			return AllEfforts, true
		}
		// Every level it names, in its own words; one no other names goes last.
		place := func(level string) int {
			if level == "min" {
				level = "minimal"
			}
			if at := slices.Index(AllEfforts, level); at >= 0 {
				return at
			}
			return len(AllEfforts)
		}
		levels = slices.Clone(m.Reasoning.Efforts)
		slices.SortStableFunc(levels, func(a, b string) int { return place(a) - place(b) })
		return levels, true
	}
	if len(m.Supports) != 0 {
		return nil, true // a list of parameters without effort: no choice
	}
	return nil, false
}

// UnmarshalJSON reads one model the way each provider writes it. Every
// provider names the price and the context its own way, and one field in an
// unknown shape must never lose the whole list.
func (m *Model) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*m = Model{}
	_ = json.Unmarshal(raw["id"], &m.ID)
	_ = json.Unmarshal(raw["type"], &m.Type)
	var reasoning map[string]json.RawMessage
	if json.Unmarshal(raw["reasoning"], &reasoning) == nil && reasoning != nil {
		m.Reasoning = &Reasoning{}
		_ = json.Unmarshal(reasoning["default_effort"], &m.Reasoning.Default)
		if list, ok := reasoning["supported_efforts"]; ok {
			m.Reasoning.Listed = true
			_ = json.Unmarshal(list, &m.Reasoning.Efforts)
		}
	}
	m.efforts(raw)
	_ = json.Unmarshal(raw["name"], &m.Name)
	_ = json.Unmarshal(raw["display_name"], &m.DisplayName)
	_ = json.Unmarshal(raw["architecture"], &m.Architecture)
	_ = json.Unmarshal(raw["supported_parameters"], &m.Supports)
	var top map[string]json.RawMessage
	_ = json.Unmarshal(raw["top_provider"], &top)
	for _, said := range []json.RawMessage{top["max_completion_tokens"], raw["max_completion_tokens"], raw["max_output_tokens"], raw["max_tokens"]} {
		if n, ok := number(said); ok && n > 0 && m.MaxOutput == 0 {
			m.MaxOutput = int(n)
		}
	}
	var metadata map[string]json.RawMessage
	_ = json.Unmarshal(raw["metadata"], &metadata)
	for _, fields := range []map[string]json.RawMessage{raw, metadata} {
		for _, name := range []string{"context_length", "context_window", "max_context_length", "max_model_len", "max_input_tokens"} {
			if n, ok := number(fields[name]); ok && n > 0 && m.ContextLength == 0 {
				m.ContextLength = int(n)
			}
		}
		// Requesty's list: input_price and output_price, dollars for one token.
		inEach, inSaid := number(fields["input_price"])
		outEach, outSaid := number(fields["output_price"])
		if m.Pricing.Prompt == "" && inSaid && outSaid && inEach < 0.001 && outEach < 0.001 {
			m.Pricing.Prompt = json.Number(strconv.FormatFloat(inEach, 'g', -1, 64))
			m.Pricing.Completion = json.Number(strconv.FormatFloat(outEach, 'g', -1, 64))
			if cached, ok := number(fields["cached_price"]); ok && cached < 0.001 {
				m.Pricing.Cached = json.Number(strconv.FormatFloat(cached, 'g', -1, 64))
			}
		}
		var pricing map[string]json.RawMessage
		if json.Unmarshal(fields["pricing"], &pricing) != nil || m.Pricing.Prompt != "" {
			continue
		}
		inName, outName := "input_tokens", "output_tokens"
		if _, together := pricing["hourly"]; together {
			// Together's price block: input and output, each for a million.
			inName, outName = "input", "output"
		}
		in, inOK := tokenPrice(pricing, "prompt", inName)
		out, outOK := tokenPrice(pricing, "completion", outName)
		if inOK && outOK {
			m.Pricing.Prompt, m.Pricing.Completion = in, out
			// Remembered text: OpenRouter's name for it, and Together's.
			for _, name := range []string{"input_cache_read", "cached_input"} {
				if cached, ok := number(pricing[name]); ok && m.Pricing.Cached == "" {
					if name == "cached_input" {
						cached /= 1e6
					}
					m.Pricing.Cached = json.Number(strconv.FormatFloat(cached, 'g', -1, 64))
				}
			}
			if each, ok := number(pricing["request"]); ok && each > 0 {
				m.Pricing.Request = json.Number(strconv.FormatFloat(each, 'g', -1, 64))
			}
		}
	}
	// OpenRouter: the company that serves it can give less room than the model has.
	if n, ok := number(top["context_length"]); ok && n > 0 && int(n) < m.ContextLength {
		m.ContextLength = int(n)
	}
	m.steps(raw["pricing"])
	m.takes(raw)
	return nil
}

// efforts reads the levels where a list writes them its own way: Anthropic,
// each level with yes or no; DeepSeek; Mistral.
func (m *Model) efforts(raw map[string]json.RawMessage) {
	if m.Reasoning != nil {
		return
	}
	var able struct {
		Effort map[string]json.RawMessage
	}
	if json.Unmarshal(raw["capabilities"], &able) == nil && able.Effort != nil {
		m.Reasoning = &Reasoning{}
		for level, data := range able.Effort {
			var one struct{ Supported bool }
			if json.Unmarshal(data, &one) == nil && one.Supported {
				m.Reasoning.Listed = true
				m.Reasoning.Efforts = append(m.Reasoning.Efforts, level)
			}
		}
		slices.Sort(m.Reasoning.Efforts)
		return
	}
	var own struct {
		Levels  []string `json:"supported_levels"`
		Default string   `json:"default_level"`
	}
	_ = json.Unmarshal(raw["effort"], &own)
	if len(own.Levels) == 0 {
		_ = json.Unmarshal(raw["reasoning_efforts"], &own.Levels)
	}
	if len(own.Levels) > 0 {
		m.Reasoning = &Reasoning{Efforts: own.Levels, Listed: true, Default: own.Default}
	}
}

// steps reads the prices of longer requests: Requesty's list of thresholds,
// OpenRouter's overrides.
func (m *Model) steps(data json.RawMessage) {
	var list []map[string]json.RawMessage
	var one struct{ Overrides []map[string]json.RawMessage }
	from, in, out, cached := "prompt_tokens_threshold", "input_price", "output_price", "cached_price"
	if json.Unmarshal(data, &list) != nil {
		if json.Unmarshal(data, &one) != nil {
			return
		}
		list = one.Overrides
		from, in, out, cached = "min_prompt_tokens", "prompt", "completion", "input_cache_read"
	}
	for _, step := range list {
		var p Price
		over, ok := number(step[from])
		for name, into := range map[string]*json.Number{in: &p.Prompt, out: &p.Completion, cached: &p.Cached} {
			if each, said := number(step[name]); said && each >= 0 && each < 0.001 {
				*into = json.Number(strconv.FormatFloat(each, 'g', -1, 64))
			}
		}
		switch {
		case !ok || p.Prompt == "" || p.Completion == "":
		case over == 0:
			m.Pricing.Price = p
		default:
			m.Pricing.Above = append(m.Pricing.Above, PriceAbove{p, int(over)})
		}
	}
}

// takes reads whether a model sees pictures and calls tools, where the list
// says so in words of its own: Mistral, Moonshot, Requesty and Anthropic.
func (m *Model) takes(raw map[string]json.RawMessage) {
	yes := func(data json.RawMessage) (is, said bool) {
		var one struct{ Supported *bool }
		if json.Unmarshal(data, &is) == nil && len(data) > 0 && string(data) != "null" {
			return is, true
		}
		if json.Unmarshal(data, &one) == nil && one.Supported != nil {
			return *one.Supported, true
		}
		return false, false
	}
	var able map[string]json.RawMessage
	_ = json.Unmarshal(raw["capabilities"], &able)
	if len(m.Architecture.InputModalities) == 0 {
		for _, data := range []json.RawMessage{able["vision"], able["image_input"], raw["supports_image_in"], raw["supports_vision"]} {
			if sees, said := yes(data); said {
				m.Architecture.InputModalities = []string{"text"}
				if sees {
					m.Architecture.InputModalities = []string{"text", "image"}
				}
				break
			}
		}
	}
	if chats, said := yes(able["completion_chat"]); said && !chats && m.Type == "" {
		m.Type = "embedding" // it holds no chat
	}
}

// tokenPrice is the price of one token in dollars, only where the provider's
// own way of writing it says the unit: OpenRouter's quoted price of one token
// (prompt, completion), a price named for a million, DeepInfra's
// input_tokens and output_tokens, or Together's input and output, each for a
// million (Requesty's input_price and output_price are read above). Any other price is left out:
// a guessed unit would show and count a wrong one.
func tokenPrice(pricing map[string]json.RawMessage, each, million string) (json.Number, bool) {
	raw := pricing[each]
	price, ok := number(raw)
	if ok && (raw[0] != '"' || price >= 0.001) {
		return "", false
	}
	if !ok {
		var parts map[string]json.RawMessage
		_ = json.Unmarshal(raw, &parts)
		if price, ok = number(parts["price_per_m_decimal"]); !ok {
			price, ok = number(pricing[million])
		}
		price /= 1e6
	}
	return json.Number(strconv.FormatFloat(price, 'g', -1, 64)), ok
}

// number reads a JSON number, written plain or in quotes.
func number(raw json.RawMessage) (float64, bool) {
	n, err := strconv.ParseFloat(strings.Trim(string(raw), `"`), 64)
	return n, err == nil
}
