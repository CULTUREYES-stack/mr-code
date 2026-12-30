package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	"library_docs":    "▤",
	"web_fetch":       "↗",
	"web_search":      "↗",
	"code_navigation": "⇢",
	"ask_owner":       "?",
	"look_at_app":     "◉",
	"browser":         "◉",
	"computer":        "▣",
	"batch_read":      "▤",
	"fresh_start":     "↺",
	"git":             "⎇",
}

// stepVerbs are what a step does to the file or words it names.
var stepVerbs = map[string]string{
	"edit_file":    "Edit",
	"write_file":   "Write",
	"read_file":    "Read",
	"list_files":   "List",
	"search_files": "Search",
	"find_files":   "Find",
	"project_map":  "Map",
	"library_docs": "Docs",
	"web_fetch":    "Open",
	"web_search":   "Search the web",
}

// stepNames are the steps that carry no file or command, in plain words.
var stepNames = map[string]string{
	"set_project_kind":    "☰ Project kind noted",
	"choose_plan":         "☰ Which plan it needs",
	"judge_change":        "☰ How big the change is",
	tryInCopy:             "⚒ Tried in a copy",
	"propose_study":       "☰ Study written",
	"propose_design":      "☰ Map and design drawn",
	"propose_plan":        "☰ Plan drafted",
	"start_work":          "▶ Start the work",
	"set_aside":           "☰ Something to set aside",
	"open_project":        "↪ Open the project",
	"search_conversation": "⌕ Search the conversation",
	"read_imported_chat":  "⌕ Read an imported chat",
	"fresh_start":         "↺ Fresh start",
	"ask_owner":           "? A question for you",
	"ask_secret":          "⚿ A key from you",
	"save_key":            "⚿ Keep a key in .env",
	"find_team_models":    "⌕ Look for team models",
	"keep_note":           "✎ Kept a note",
	causeTool:             "⚑ Found where the fault is",
	tryTool:               "⚒ Try to break it",
	"save_general_rule":   "✎ Rule for every project",
	"shell_output":        "$ Read a shell in the background",
	"stop_shell":          "■ Stop a shell in the background",
	"mcp_servers":         "⚙ Servers and plugins",
	"find_server_tools":   "⌕ Tools of the servers",
	"check_task":          "✓ Check a task",
	reportToMain:          "✓ Report to Main",
	"tell_coder":          "✎ Told the Coder",
	"wait_lane":           "◷ Wait for the work in the background",
	"pause_lane":          "‖ Pause the work in the background",
	"resume_lane":         "▶ Resume the work in the background",
	"stop_lane":           "■ Stop the work in the background",
}

// commandTitle names a command: in the words the model gave it, else by the
// programs it runs. The whole command is in the step, one click away.
func commandTitle(command, description string) string {
	if name := firstLineOf(description); name != "" {
		return name
	}
	programs, label := ruleScope("run command", "Command: "+command)
	if len(programs) > 1 {
		programs = slices.DeleteFunc(programs, func(p string) bool { return strings.HasPrefix(p, "cd") })
	}
	if label == exactCommand || len(programs) == 0 {
		programs = nil
		for _, word := range strings.Fields(command) {
			if !strings.Contains(word, "=") {
				programs = []string{filepath.Base(word)}
				break
			}
		}
	}
	const most = 3
	more := ""
	if len(programs) > most {
		programs, more = programs[:most], " …"
	}
	return "Run " + strings.Join(programs, ", ") + more
}

// stepTitle names a step the way a person reads it: what it does and to what,
// never the raw arguments.
func stepTitle(name string, raw json.RawMessage) string {
	var a struct {
		Command, Path, Query, URL, Pattern, Kind string
		Description                              string
		Role, Address                            string
		Whose, Action                            string
		Paths                                    []string
		TaskID                                   string `json:"task_id"`
		Steps                                    []struct{ Do, On, Text string }
		Handoffs                                 []struct {
			TaskID string `json:"task_id"`
		}
	}
	_ = json.Unmarshal(raw, &a)
	switch name {
	case "consult_specialist":
		return "Consult " + cmp.Or(firstLineOf(a.Role), "a specialist")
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
	case "batch_read":
		var names []string
		for _, path := range a.Paths[:min(3, len(a.Paths))] {
			names = append(names, filepath.Base(path))
		}
		if len(a.Paths) > len(names) {
			names = append(names, fmt.Sprintf("%d more", len(a.Paths)-len(names)))
		}
		return strings.TrimSpace("▤ Read " + strings.Join(names, ", "))
	case "git":
		return strings.TrimSpace("⎇ Git " + strings.TrimPrefix(firstLineOf(a.Action), "git "))
	case "delegate_task":
		return "Coder · task " + firstLineOf(a.TaskID)
	case "delegate_tasks":
		var ids []string
		for _, h := range a.Handoffs {
			ids = append(ids, firstLineOf(h.TaskID))
		}
		return "Coders · tasks " + strings.Join(ids, ", ") + " at once"
	case "use_skill":
		var s struct{ Name, Search string }
		_ = json.Unmarshal(raw, &s)
		return "✦ Skill " + firstLineOf(cmp.Or(s.Name, s.Search))
	}
	if name == "run_command" {
		if commands := commandsFromArgs(raw); len(commands) > 1 {
			return stepIcons[name] + " " + cmp.Or(firstLineOf(a.Description), fmt.Sprintf("Run %d commands", len(commands)))
		} else if len(commands) == 1 {
			a.Command = commands[0]
		}
	}
	if plain, ok := stepNames[name]; ok && a.Command == "" && a.Path == "" && a.Query == "" {
		return plain
	}
	if server, tool, ok := strings.Cut(strings.TrimPrefix(name, "mcp_"), "_"); ok && strings.HasPrefix(name, "mcp_") {
		return "⇄ " + server + " · " + strings.ReplaceAll(tool, "_", " ")
	}
	icon, known := stepIcons[name]
	if name == "code_navigation" && a.Path == "" && a.Query == "" {
		return icon + " Follow the code"
	}
	if name == "run_command" && strings.TrimSpace(a.Command) == "" {
		return icon + " Run a command"
	}
	if !known {
		icon = "•"
	}
	if name == "read_file" && strings.HasPrefix(a.Path, ".mrcode/artifacts/output-") {
		return icon + " Saved command output"
	}
	if name == "run_command" && strings.TrimSpace(a.Command) != "" {
		return icon + " " + commandTitle(a.Command, a.Description)
	}
	if verb := stepVerbs[name]; verb != "" {
		icon += " " + verb
	}
	if name == "read_file" || name == "edit_file" || name == "write_file" {
		a.Path = filepath.Base(cmp.Or(a.Path, ".")) // the whole path is in the step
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
