package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// The limits on the owner's work are settings here, in one
// place: /settings shows them and changes them, and the owner's choices are
// kept in settings.json next to the rest of Mr. Code's own files. The
// values below are where a new install starts.

// These are the settings that live in this package.
var (
	checkOutputKB     = 0
	updateMinutes     = 10
	mcpConnectSeconds = 15
	mcpToolSeconds    = 600
	mcpResultKB       = 0
	hookSeconds       = 10
	notesKB           = 16
	instructionsKB    = 128
	diffKB            = 256
	logMB             = 4
	skillsKB          = 8
	selfTurns         = 3
	backgroundMinutes = 1
	mcpToolsMost      = 0
	thinkingLines     = 3
)

// byModel is what 0 means for a size the model's own room decides.
const byModel = "as much as the model has room for"

type setting struct {
	key, about string
	value      *int
	start      int
	// zero says what 0 means, when 0 is allowed.
	zero string
}

// chosen names the settings the owner gave a value, also the standard one.
var chosen = map[string]bool{}

var settings = func() []setting {
	list := []setting{
		{"tries_per_task", "times a task's check may fail before the work moves on to the other tasks; the final proof opens it again", &maxTries, 0, "never set aside"},
		{"context_tokens", "conversation size before it is summarized: less than the model holds, or the size of a model whose provider names none, such as a server that cuts a long conversation without saying so (Ollama)", &contextTokensMost, 0, "as much as the provider says the model holds"},
		{"max_output_tokens", "longest reply asked for, in tokens", &openai.DefaultOutputCap, 0, "as long as the model can"},
		{"parallel_tasks", "tasks Coders may build at once, when they need nothing from each other and change different files; each is still checked alone, one after another", &parallelTasks, 0, "one at a time"},
		{"same_step_pause", "times the same failing step may come back in a row, with nothing changing, before Mr. Code is told to take another way; twice as many, or this many of the same problem in his replies, and the work pauses and asks you", &agent.Limits.SameStepPause, 0, "never pause"},
		{"self_turns", "turns in a row Mr. Code starts by himself for commands that ended in the background, before the next one waits for you", &selfTurns, 0, "no limit"},
		{"background_minutes", "minutes a command may hold the conversation before it goes on in the background", &backgroundMinutes, 0, "never by itself"},
		{"mcp_tools", "tools one MCP server may bring", &mcpToolsMost, 0, "no limit"},
		{"idle_steps", "steps in a row that change no file before Main is told and decides; nothing is stopped", &idleSteps, 0, "never tell"},
		{"network_retries", "times a dropped connection, an empty reply or a busy provider is tried again before the turn stops (in mrcode run, 0 means 10)", &agent.Limits.NetworkRetries, 0, "keep trying until Esc"},
		{"silence_minutes", "minutes a provider may send nothing at all, not even a keep-alive, before the reply is asked for again (in mrcode run, 0 means 10)", &agent.Limits.SilenceMinutes, 0, "wait as long as it takes"},
		{"tool_result_kb", "most of one tool result kept in the conversation; the whole result is saved to a file the model can read", &agent.Limits.ToolResultKB, 0, byModel},
		{"read_kb", "most of a file one read returns; a longer file is read in parts", &tools.Limits.ReadKB, 0, byModel},
		{"file_kb", "largest picture a read opens and largest file a search looks in; a longer text is read in parts", &tools.Limits.FileKB, 0, ""},
		{"edit_kb", "largest file an edit rewrites", &tools.Limits.EditKB, 0, ""},
		{"command_output_kb", "how much of a command's output is kept", &tools.Limits.CommandKB, 0, byModel},
		{"check_output_kb", "how much of a failed check's output the model is shown", &checkOutputKB, 0, "up to 16 KB"},
		{"update_minutes", "during work, remind the model when the owner has not heard from it this long", &updateMinutes, 0, "never remind"},
		{"list_shown", "paths a listing shows before it groups the rest by folder", &tools.Limits.ListShown, 0, ""},
		{"search_matches", "matches one search returns", &tools.Limits.SearchMatches, 0, byModel},
		{"search_kb", "size of one search result", &tools.Limits.SearchKB, 0, byModel},
		{"web_kb", "most of a web page one fetch returns", &tools.Limits.WebKB, 0, ""},
		{"web_seconds", "wait for a web page", &tools.Limits.WebSeconds, 0, "no limit"},
		{"lsp_seconds", "wait for a language server's answer", &tools.Limits.LSPSeconds, 0, "no limit"},
		{"stuck_check_minutes", "tell the owner when a check has printed nothing and used no processor this long; it keeps running", &tools.Limits.StuckMinutes, 0, "never tell"},
		{"edit_check_seconds", "after an edit, wait for the language server's errors in the file", &tools.Limits.EditCheckSeconds, 0, "do not ask"},
		{"checkpoint_days", "days undo keeps a step that changed files", &tools.Limits.CheckpointDays, 0, "keep every step"},
		{"checkpoint_file_mb", "largest file undo keeps; a bigger one is named in the undo preview", &tools.Limits.CheckpointFileMB, 0, "no limit"},
		{"data_copy_mb", "most a copy of a plan's approved data may take where the disk cannot share it with the data itself; a shared copy takes no room", &dataCopyMB, 0, "keep no copy"},
		{"server_tools_kb", "most of the connected servers' tools told in full with every message; past it Mr. Code searches them and calls what is found", &agent.Limits.ServerToolsKB, 0, "always search"},
		{"mcp_connect_seconds", "wait for an MCP server to connect", &mcpConnectSeconds, 0, "no limit"},
		{"mcp_tool_seconds", "wait for one MCP tool call", &mcpToolSeconds, 0, "no limit"},
		{"mcp_result_kb", "most of one MCP result kept", &mcpResultKB, 0, byModel},
		{"hook_seconds", "wait for one hook", &hookSeconds, 0, "no limit"},
		{"notes_kb", "most of your /memory notes sent each turn (the newest are kept)", &notesKB, 0, ""},
		{"instructions_kb", "most of your INSTRUCTIONS.md, a blueprint file or a skill read at once", &instructionsKB, 0, ""},
		{"diff_kb", "most of the project diff shown at once", &diffKB, 0, ""},
		{"log_mb", "size of mrcode.log before it rolls over", &logMB, 0, ""},
		{"paste_fold_lines", "a paste that takes this many lines in the box shows as one row (/open shows it); the model always gets it whole", &pasteFoldLines, 0, "never fold"},
		{"thinking_lines", "lines of the model's thinking, and of each command and change, that stay on screen when it is done; while it goes on you see as much as your window has room for", &thinkingLines, 0, "fold it all into one line"},
		{"image_kb", "largest image sent; a bigger one is made smaller first", &imageKB, 0, "send every image as it is"},
		{"spend_notice", "dollars: each time a chat passes another such amount Mr. Code tells you, and the work goes on", &spendNotice, 0, "never tell me"},
		{"spend_limit_chat", "dollars one chat may spend on models (every call: main model, Coder, advisor, naming, summaries) before the work pauses and asks", &spendLimitChat, 0, "no limit"},
		{"spend_limit_plan", "dollars one plan's work may spend on models before it pauses and asks", &spendLimitPlan, 0, "no limit"},
		{"skills_kb", "most of the skills list sent each turn, one line a skill: Mr. Code's own, the project's, yours and the 8 that fit it best; the rest are counted and found with search", &skillsKB, 0, "list every skill"},
	}
	for i := range list {
		list[i].start = *list[i].value
	}
	return list
}()

func settingsPath() string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "settings.json")
}

// settingsRead is the settings file's time when it was last read here.
var settingsRead time.Time

func settingsTime() time.Time {
	if info, err := os.Stat(settingsPath()); err == nil {
		return info.ModTime()
	}
	return time.Time{}
}

// settingsChanged reads the settings again when another window saved them.
func settingsChanged() string {
	if settingsTime().Equal(settingsRead) {
		return ""
	}
	return loadSettings()
}

// loadSettings applies the owner's saved values. A key it does not know or a
// value that cannot be used is named in the returned note, never dropped
// silently.
func loadSettings() string {
	settingsRead = settingsTime()
	data, err := os.ReadFile(settingsPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) && settingsPath() != "" {
		return "Your settings could not be read, so the ones in use stay: " + err.Error()
	}
	saved := map[string]json.RawMessage{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &saved); err != nil {
			return "settings.json could not be read: " + err.Error()
		}
	}
	// One set back to its default is no longer in the file.
	for key := range chosen {
		s := findSetting(key)
		*s.value = s.start
		delete(chosen, key)
	}
	var problems []string
	for key, raw := range saved {
		var value int
		if err := json.Unmarshal(raw, &value); err != nil {
			problems = append(problems, key+" in settings.json is not a number")
		} else if err := setSetting(key, value); err != nil {
			problems = append(problems, err.Error())
		}
	}
	sort.Strings(problems)
	return strings.Join(problems, "\n")
}

func findSetting(key string) *setting {
	for i := range settings {
		if settings[i].key == key {
			return &settings[i]
		}
	}
	return nil
}

func setSetting(key string, value int) error {
	s := findSetting(key)
	switch {
	case s == nil:
		return fmt.Errorf("%s is not a setting; /settings lists them", key)
	case value < 0 && s.zero != "":
		return fmt.Errorf("%s must be 0 or more", key)
	case value < 0 || value == 0 && s.zero == "":
		return fmt.Errorf("%s must be 1 or more", key)
	}
	*s.value, chosen[key] = value, true
	return nil
}

// saveSettings keeps only the values the owner changed, and what another
// version of Mr. Code wrote there.
func saveSettings() error {
	saved, changed := map[string]json.RawMessage{}, map[string]any{}
	if data, err := os.ReadFile(settingsPath()); err == nil {
		_ = json.Unmarshal(data, &saved)
	}
	for key, value := range saved {
		if findSetting(key) == nil {
			changed[key] = value
		}
	}
	for _, s := range settings {
		if chosen[s.key] || *s.value != s.start {
			changed[s.key] = *s.value
		}
	}
	data, _ := json.MarshalIndent(changed, "", "  ")
	return writeState(settingsPath(), append(data, '\n'), false)
}

// within bounds ctx by seconds; 0 sets no bound.
func within(ctx context.Context, seconds int) (context.Context, context.CancelFunc) {
	if seconds <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
}
