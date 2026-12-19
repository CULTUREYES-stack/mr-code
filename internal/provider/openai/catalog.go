package openai

import (
	"bytes"
	"encoding/json"
	"errors"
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
	return list.Data, nil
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
	_ = json.Unmarshal(raw["name"], &m.Name)
	_ = json.Unmarshal(raw["display_name"], &m.DisplayName)
	_ = json.Unmarshal(raw["architecture"], &m.Architecture)
	_ = json.Unmarshal(raw["supported_parameters"], &m.Supports)
	var metadata map[string]json.RawMessage
	_ = json.Unmarshal(raw["metadata"], &metadata)
	for _, fields := range []map[string]json.RawMessage{raw, metadata} {
		for _, name := range []string{"context_length", "context_window", "max_context_length", "max_model_len"} {
			if n, ok := number(fields[name]); ok && n > 0 && m.ContextLength == 0 {
				m.ContextLength = int(n)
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
			if each, ok := number(pricing["request"]); ok && each > 0 {
				m.Pricing.Request = json.Number(strconv.FormatFloat(each, 'g', -1, 64))
			}
		}
	}
	return nil
}

// tokenPrice is the price of one token in dollars, only where the provider's
// own way of writing it says the unit: OpenRouter's quoted price of one token
// (prompt, completion), a price named for a million, DeepInfra's
// input_tokens and output_tokens, or Together's input and output, each for a million. Any other price is left out:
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
