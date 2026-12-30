package main

import (
	"encoding/json"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// The tool kinds are the one place that says what each tool does. The proof,
// the turns that only talk, the activity row and the alignment test all read
// them, so a new tool is placed once and is wired everywhere.

// readTools read the project or talk to the owner and change no file. Turns
// that only talk (chat, plan review, advisors) get these.
var readTools = toolSet("read_file", "batch_read", "list_files", "search_files", "find_files", "project_map", "code_navigation", "library_docs", "search_conversation", "read_imported_chat", "ask_owner", "ask_secret", "web_search", "web_fetch", "use_skill", "shell_output", "find_server_tools")

// workTools steer the work itself (plan, tasks, project, team) and change no file.
var workTools = toolSet("fresh_start", "save_key", "set_project_kind", "judge_change", "choose_plan", tryInCopy, "propose_study", "propose_design", "propose_plan", "start_work", "set_aside", "open_project", "consult_specialist", "find_team_models", "keep_note", causeTool, tryTool, "save_general_rule", "look_at_app", "browser", "computer", "stop_shell", "mcp_servers", "check_task", "tell_coder", "wait_lane", "pause_lane", "resume_lane", "stop_lane")

// changeTools can change the project; after each one the proof looks again.
// A tool in no kind (an MCP tool) is treated as a change.
var changeTools = toolSet("run_command", "edit_file", "write_file", "git", "delegate_task", "delegate_tasks")

// coderOnly are the steps that need a Coder: Main working alone has none.
var coderOnly = toolSet("delegate_task", "delegate_tasks", "check_task", "tell_coder", "pause_lane", "resume_lane", "find_team_models")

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
	if startsApp(call) {
		return true
	}
	return !readTools[call.Name] && !workTools[call.Name]
}

// startsApp reports a look that runs the app's command first. The command
// keeps to the task's files like any other; once the plan is proven it may
// still run, for the look at the end.
func startsApp(call provider.ToolCall) bool {
	var a struct{ Start string }
	return call.Name == "look_at_app" && json.Unmarshal(call.Arguments, &a) == nil && strings.TrimSpace(a.Start) != ""
}

func discoveryTool(name string) bool { return discoveryTools[name] }

// commandAliases are other names for a listed command; they run the same code.
var commandAliases = map[string]string{
	"config":    "settings",
	"judge":     "advisor",
	"tasks":     "todo",
	"skill":     "skills",
	"tabs":      "tab",
	"plugin":    "plugins",
	"mcps":      "mcp",
	"reset":     "clear",
	"resume":    "sessions",
	"models":    "model",
	"providers": "model",
	"auto":      "permissions",
	"exit":      "quit",
	"cancel":    "stop",
	"shell":     "shells",
	"worktrees": "worktree",
	"schedules": "schedule",
	"shortcuts": "shortcut",
}
