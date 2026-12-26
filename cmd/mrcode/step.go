package main

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// stepIcons is what a step looks like at a glance. The icon is data, not a
// decision: the tool name picks the row, and one function draws it.
var stepIcons = map[string]string{
	"run_command":     "$",
	"edit_file":       "✎",
	"write_file":      "✎",
	"read_file":       "▤",
	"list_files":      "▤",
	"search_files":    "⌕",
	"find_files":      "⌕",
	"project_map":     "⌗",
	"web_fetch":       "↗",
	"web_search":      "↗",
	"code_navigation": "⇢",
	"ask_owner":       "?",
	"look_at_app":     "◉",
	"browser":         "◉",
	"computer":        "▣",
	"todo_list":       "☑",
	"batch_read":      "▤",
	"fresh_start":     "↺",
	"git":             "⎇",
}

// stepNames are the steps that carry no file or command, in plain words.
var stepNames = map[string]string{
	"set_project_kind":    "☰ Project kind noted",
	"judge_change":        "☰ How big the change is",
	tryInCopy:             "⚒ Tried in a copy",
	"propose_study":       "☰ Study written",
	"propose_design":      "☰ Map and design drawn",
	"propose_plan":        "☰ Plan drafted",
	"start_work":          "▶ Start the work",
	"open_project":        "↪ Open the project",
	"search_conversation": "⌕ Search the conversation",
	"read_imported_chat":  "⌕ Read an imported chat",
	"todo_list":           "☑ Task list",
	"fresh_start":         "↺ Fresh start",
	"ask_owner":           "? A question for you",
	"ask_secret":          "⚿ A key from you",
	"save_key":            "⚿ Keep a key in .env",
	"find_team_models":    "⌕ Look for team models",
	"keep_note":           "✎ Kept for the end",
	causeTool:             "⚑ Found where the fault is",
	tryTool:               "⚒ Try to break it",
	"save_general_rule":   "✎ Rule for every project",
	"shell_output":        "$ Read a shell in the background",
	"stop_shell":          "■ Stop a shell in the background",
	"mcp_servers":         "⚙ Servers and plugins",
	"find_server_tools":   "⌕ Tools of the servers",
	"tell_coder":          "✎ Told the Coder",
	"wait_lane":           "◷ Wait for the work in the background",
	"pause_lane":          "‖ Pause the work in the background",
	"resume_lane":         "▶ Resume the work in the background",
	"stop_lane":           "■ Stop the work in the background",
}

// stepTitle names a step the way a person reads it: the command they would type,
// or the file being touched — never the raw arguments. `command=go test ./...`
// is a function call; `$ go test ./...` is a line in a terminal.
func stepTitle(name string, raw json.RawMessage) string {
	var a struct {
		Command, Path, Query, URL, Pattern, Kind string
		Role, Address                            string
		Whose                                    string
		TaskID                                   string `json:"task_id"`
		Steps                                    []struct{ Do, On, Text string }
		Handoffs                                 []struct {
			TaskID string `json:"task_id"`
		}
	}
	_ = json.Unmarshal(raw, &a)
	switch name {
	case "consult_specialist":
		return "Consult " + firstLineOf(a.Role)
	case "look_at_app":
		return "◉ Look at the app · " + firstLineOf(a.Address)
	case "browser", "computer":
		title := "◉ Browser"
		if name == "computer" {
			title = "▣ Computer"
		} else if a.Whose == "owner" {
			title = "◉ Your browser"
		}
		if a.Address != "" {
			title += " · " + firstLineOf(a.Address)
		}
		for i, step := range a.Steps {
			if i == 3 {
				title += " …"
				break
			}
			title += " · " + strings.TrimSpace(strings.ReplaceAll(step.Do, "_", " ")+" "+firstLineOf(cmp.Or(step.On, step.Text)))
		}
		if a.Address == "" && len(a.Steps) == 0 {
			title += " · look"
		}
		return title
	case "delegate_task":
		return "Coder · task " + firstLineOf(a.TaskID)
	case "delegate_tasks":
		var ids []string
		for _, h := range a.Handoffs {
			ids = append(ids, firstLineOf(h.TaskID))
		}
		return "Coders · tasks " + strings.Join(ids, ", ") + " at once"
	case "use_skill":
		var s struct{ Name string }
		_ = json.Unmarshal(raw, &s)
		return "✦ Skill " + firstLineOf(s.Name)
	}
	if plain, ok := stepNames[name]; ok && a.Command == "" && a.Path == "" && a.Query == "" {
		return plain
	}
	if server, tool, ok := strings.Cut(strings.TrimPrefix(name, "mcp_"), "_"); ok && strings.HasPrefix(name, "mcp_") {
		return "⇄ " + server + " · " + strings.ReplaceAll(tool, "_", " ")
	}
	icon, known := stepIcons[name]
	if !known {
		icon = "•"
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
		return icon + " " + strings.ReplaceAll(name, "_", " ")
	}
	return icon
}

// shortPaths writes a step's paths the way the owner says them: inside the
// project by their name there, elsewhere from the home folder.
func (m *model) shortPaths(s string) string {
	if m.root != "" && !m.launch {
		s = strings.ReplaceAll(s, m.root+string(filepath.Separator), "")
	}
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		s = strings.ReplaceAll(s, home+string(filepath.Separator), "~"+string(filepath.Separator))
	}
	return s
}

// firstLineOf keeps a multi-line command on one row for the folded view.
func firstLineOf(s string) string {
	s = strings.TrimSpace(s)
	if at := strings.IndexByte(s, '\n'); at >= 0 {
		s = s[:at]
	}
	return strings.TrimSpace(s)
}
