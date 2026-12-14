package main

import (
	"encoding/json"
	"strings"
)

// stepIcons is what a step looks like at a glance. The icon is data, not a
// decision: the tool name picks the row, and one function draws it.
var stepIcons = map[string]string{
	"run_command":   "$",
	"edit_file":     "✎",
	"write_file":    "✎",
	"read_file":     "▤",
	"list_files":    "▤",
	"search_files":  "⌕",
	"find_files":    "⌕",
	"project_map":   "⌗",
	"web_fetch":     "↗",
	"go_navigation": "⇢",
	"ask_owner":     "?",
	"todo_list":     "☑",
	"batch_read":    "▤",
	"fresh_start":   "↺",
}

// stepTitle names a step the way a person reads it: the command they would type,
// or the file being touched — never the raw arguments. `command=go test ./...`
// is a function call; `$ go test ./...` is a line in a terminal.
func stepTitle(name string, raw json.RawMessage) string {
	var a struct {
		Command, Path, Query, URL, Pattern, Kind string
		Role                                     string
		TaskID                                   string `json:"task_id"`
	}
	_ = json.Unmarshal(raw, &a)
	switch name {
	case "consult_specialist":
		return "Consult " + firstLineOf(a.Role)
	case "delegate_task":
		return "Coder · task " + firstLineOf(a.TaskID)
	}
	icon, known := stepIcons[name]
	if !known {
		icon = "▸"
	}
	if name == "read_file" && strings.HasPrefix(a.Path, ".mrcode/artifacts/output-") {
		return icon + " Saved command output"
	}
	// The first non-empty subject wins, so every tool reads as one line.
	for _, subject := range []string{a.Command, a.Path, a.Pattern, a.Query, a.URL, a.Kind} {
		if s := firstLineOf(subject); s != "" {
			return icon + " " + s
		}
	}
	if !known {
		return icon + " " + name
	}
	return icon
}

// firstLineOf keeps a multi-line command on one row for the folded view.
func firstLineOf(s string) string {
	s = strings.TrimSpace(s)
	if at := strings.IndexByte(s, '\n'); at >= 0 {
		s = s[:at]
	}
	return strings.TrimSpace(s)
}
