package agent

import (
	"bytes"
	"encoding/json"
	"strings"
)

// wholeNumbers writes a whole number sent as 50.0 as 50, which is the same
// value and the form a line number or a limit is read in.
func wholeNumbers(raw json.RawMessage) json.RawMessage {
	if !bytes.Contains(raw, []byte(".0")) {
		return raw
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil || decoder.More() {
		return raw
	}
	changed := false
	var walk func(any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case json.Number:
			if whole, zeros, ok := strings.Cut(v.String(), "."); ok && strings.Trim(zeros, "0") == "" {
				changed = true
				return json.Number(whole)
			}
		case map[string]any:
			for key := range v {
				v[key] = walk(v[key])
			}
		case []any:
			for i := range v {
				v[i] = walk(v[i])
			}
		}
		return v
	}
	value = walk(value)
	if !changed {
		return raw
	}
	fixed, err := json.Marshal(value)
	if err != nil {
		return raw
	}
	return fixed
}
