package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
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

// otherNames are the names models give a field in other agents' tools, each
// with the fields it can stand for here, the closest first.
var otherNames = map[string][]string{
	"file_path": {"path"}, "filepath": {"path"}, "filename": {"path"}, "file": {"path"}, "absolute_path": {"path"},
	"directory": {"path"}, "dir": {"path"}, "folder": {"path"},
	"file_paths": {"paths"}, "files": {"paths"},
	"old_string": {"old"}, "old_text": {"old"}, "old_str": {"old"},
	"new_string": {"new"}, "new_text": {"new"}, "new_str": {"new"}, "replace_all": {"all"},
	"contents": {"content"}, "file_text": {"content"}, "text": {"content"},
	"glob": {"files", "pattern"}, "include": {"files"}, "regex": {"pattern"}, "is_regex": {"pattern"},
	"cmd": {"command"}, "command": {"action"}, "run_in_background": {"background"},
	"uri": {"url", "address"}, "link": {"url", "address"}, "url": {"address"},
	"todos": {"items"}, "shell_id": {"id"}, "bash_id": {"id"}, "start_line": {"offset"},
}

type declared struct {
	Properties map[string]struct{ Type any }
	// Additional false: the tool takes these fields and no others.
	Additional any `json:"additionalProperties"`
}

func declaredBy(spec provider.ToolSpec) declared {
	var takes declared
	raw, _ := json.Marshal(spec.Parameters)
	_ = json.Unmarshal(raw, &takes)
	return takes
}

// asDeclared writes a call the way its tool declares it: a field sent under
// another name, a number or a yes sent as text, one item where a list is
// taken. It runs before any permission or gate, so all of them read the same
// call. What it cannot place stays as it was sent.
func asDeclared(spec provider.ToolSpec, raw json.RawMessage) json.RawMessage {
	raw = wholeNumbers(raw)
	takes := declaredBy(spec)
	if len(takes.Properties) == 0 {
		return raw
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var args map[string]any
	if decoder.Decode(&args) != nil || args == nil {
		return raw
	}
	changed := false
	for _, key := range slices.Sorted(maps.Keys(args)) {
		if _, known := takes.Properties[key]; known {
			continue
		}
		stands := append([]string{strings.ToLower(key)}, otherNames[strings.ToLower(key)]...)
		for _, name := range stands {
			field, known := takes.Properties[name]
			if _, sent := args[name]; known && !sent && fits(name, field.Type, args[key]) {
				args[name] = args[key]
				delete(args, key)
				changed = true
				break
			}
		}
	}
	for key, value := range args {
		field, known := takes.Properties[key]
		if !known {
			continue
		}
		if _, plain := field.Type.(string); value == nil && !plain {
			continue // a null this field may allow is part of the call
		}
		if value == nil {
			delete(args, key)
			changed = true
			continue
		}
		if now, moved := asType(key, field.Type, value); moved {
			args[key], changed = now, true
		}
	}
	if !changed {
		return raw
	}
	fixed, err := json.Marshal(args)
	if err != nil {
		return raw
	}
	return fixed
}

// fits says whether a value sent under another name can be this field: a file
// filter is not a yes or a no.
func fits(key string, kind, value any) bool {
	if kind != "boolean" {
		return true
	}
	if _, yes := value.(bool); yes {
		return true
	}
	_, moved := asType(key, kind, value)
	return moved
}

func asType(key string, kind, value any) (any, bool) {
	text, isText := value.(string)
	text = strings.TrimSpace(text)
	switch kind {
	case "integer", "number":
		if number := json.Number(text); isText {
			if whole, err := number.Int64(); err == nil {
				return json.Number(strconv.FormatInt(whole, 10)), true
			}
			if _, err := number.Float64(); err == nil && kind == "number" && json.Valid([]byte(text)) {
				return number, true
			}
		}
	case "boolean":
		text = strings.ToLower(text)
		if isText && (text == "yes" || text == "no") {
			return text == "yes", true
		}
		if on, err := strconv.ParseBool(text); isText && err == nil {
			return on, true
		}
	case "string":
		if number, ok := value.(json.Number); ok {
			return number.String(), true
		}
	case "array":
		if _, list := value.([]any); list {
			return value, false
		}
		var items []any
		if isText && strings.HasPrefix(text, "[") && json.Unmarshal([]byte(text), &items) == nil {
			return items, true
		}
		// One text of arguments is several; its tool splits it.
		if key != "args" {
			return []any{value}, true
		}
	}
	return value, false
}

// notTaken names the fields of a call its tool does not have, so a model
// learns that they did nothing.
func notTaken(spec provider.ToolSpec, raw json.RawMessage) string {
	takes := declaredBy(spec)
	var args map[string]json.RawMessage
	if takes.Additional != false || json.Unmarshal(raw, &args) != nil {
		return ""
	}
	var extra, twice []string
	for _, key := range slices.Sorted(maps.Keys(args)) {
		if _, known := takes.Properties[key]; !known {
			if _, known := takes.Properties[strings.ToLower(key)]; known {
				twice = append(twice, key)
				continue
			}
			extra = append(extra, key)
		}
	}
	if len(twice) > 0 {
		return "\n[Sent twice, in other capitals: " + strings.Join(twice, ", ") + ". Send it once.]"
	}
	if len(extra) == 0 {
		return ""
	}
	return "\n[Not used: " + strings.Join(extra, ", ") + ". " + spec.Name + " takes " + strings.Join(slices.Sorted(maps.Keys(takes.Properties)), ", ") + ".]"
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
		return errors.New(name + " needs path, the file to change")
	}
	takes := []string{"path", "content"}
	if name == "edit_file" {
		takes = []string{"path", "old", "new", "all"}
	}
	for _, key := range slices.Sorted(maps.Keys(args)) {
		if !slices.Contains(takes, key) {
			return fmt.Errorf("%s has no %s; it takes %s", name, key, strings.Join(takes, ", "))
		}
	}
	if name == "write_file" {
		if _, ok := args["content"].(string); !ok {
			return errors.New("write_file needs content, the whole file as text")
		}
		return nil
	}
	old, _ := args["old"].(string)
	_, replacement := args["new"].(string)
	all, sent := args["all"]
	_, yesNo := all.(bool)
	if old == "" || !replacement || sent && !yesNo {
		return errors.New("edit_file needs path, old (the passage as it stands, found once unless all is true) and new. Only all (boolean) is optional")
	}
	return nil
}
