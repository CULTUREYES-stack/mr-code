package main

import "github.com/CULTUREYES-stack/mr-code/internal/provider"

// The tool kinds are the one place that says what each tool does. The proof,
// the turns that only talk, the activity row and the alignment test all read
// them, so a new tool is placed once and is wired everywhere.

// readTools read the project or talk to the owner and change no file. Turns
// that only talk (chat, plan review, advisors) get these.
var readTools = toolSet("read_file", "batch_read", "list_files", "search_files", "find_files", "project_map", "code_navigation", "search_conversation", "ask_owner", "web_search", "web_fetch", "use_skill")

// workTools steer the work itself (plan, tasks, project, team) and change no file.
var workTools = toolSet("todo_list", "fresh_start", "propose_plan", "start_work", "open_project", "consult_specialist", "find_team_models")

// changeTools can change the project; after each one the proof looks again.
// A tool in no kind (an MCP tool) is treated as a change.
var changeTools = toolSet("run_command", "edit_file", "write_file", "git", "delegate_task")

// discoveryTools read project files; a run of them folds into one row.
var discoveryTools = toolSet("read_file", "batch_read", "list_files", "search_files", "find_files", "project_map", "code_navigation")

func toolSet(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

func projectChange(call provider.ToolCall) bool {
	return !readTools[call.Name] && !workTools[call.Name]
}

func discoveryTool(name string) bool { return discoveryTools[name] }

// commandAliases are other names for a listed command; they run the same code.
var commandAliases = map[string]string{
	"config":    "settings",
	"judge":     "advisor",
	"tasks":     "proof",
	"skill":     "skills",
	"tabs":      "tab",
	"plugin":    "plugins",
	"mcps":      "mcp",
	"new":       "clear",
	"reset":     "clear",
	"sessions":  "resume",
	"models":    "model",
	"providers": "model",
	"auto":      "permissions",
	"exit":      "quit",
	"cancel":    "stop",
}
