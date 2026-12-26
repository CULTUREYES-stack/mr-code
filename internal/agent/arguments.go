package agent

import (
	"bytes"
	"encoding/json"
	"errors"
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

// ValidateFileCall runs before a scope approval and for direct tool callers.
func ValidateFileCall(name string, raw json.RawMessage) error {
	if name != "edit_file" && name != "write_file" {
		return nil
	}
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil {
		return err
	}
	path, _ := args["path"].(string)
	if strings.TrimSpace(path) == "" {
		return errors.New("a file path is required")
	}
	if name == "write_file" {
		if _, ok := args["content"].(string); !ok || len(args) != 2 {
			return errors.New("write_file requires only path and content")
		}
		return nil
	}
	old, _ := args["old"].(string)
	_, replacement := args["new"].(string)
	_, all := args["all"].(bool)
	if old == "" || !replacement || len(args) != 3 && !(len(args) == 4 && all) {
		return errors.New("edit_file needs path, old (the passage as it stands, found once unless all is true) and new. Only all (boolean) is optional")
	}
	return nil
}
