package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	tea "github.com/charmbracelet/bubbletea"
)

// runCommand handles a line that starts with a slash and returns the next
// command, or nil when the line was not a command. It is separate from Update so
// the event loop and the commands are not one function doing two jobs.
func (m *model) runCommand(text string) (*model, tea.Cmd) {
	if !strings.HasPrefix(text, "/") {
		// Not a command: the caller carries on with it as a request.
		return nil, nil
	}
	parts := strings.Fields(text)
	command := strings.TrimPrefix(parts[0], "/")
	switch command {
	case "cancel":
		return m.handleCancel()
	case "resume", "sessions":
		return m.handleResume(command, parts)
	case "instructions":
		return m.handleInstructions(parts)
	case "context":
		return m.handleContext()
	case "permissions":
		return m.handlePermissions()
	case "update":
		if m.updateInstalled {
			m.addBlock("notice", "Update installed", "Type /quit and start mrcode again.")
			return m, nil
		}
		if m.updateInstalling {
			m.addBlock("notice", "Update", "An update is already installing.")
			return m, nil
		}
		if len(parts) == 2 && parts[1] == "later" {
			m.updateVersion = ""
			m.addBlock("notice", "Update deferred", "Use /update whenever you want to check again.")
			return m, nil
		}
		if len(parts) == 1 {
			m.addBlock("notice", "Update", "Checking for the latest release…")
			return m, func() tea.Msg { return checkUpdate(true) }
		}
		if len(parts) != 2 || parts[1] != "install" {
			m.addBlock("notice", "Update", "Use /update to check, /update install to install, or /update later to dismiss.")
			return m, nil
		}
		if m.busy {
			m.addBlock("notice", "Update", "Finish or cancel the current turn before installing an update.")
			return m, nil
		}
		if runtime.GOOS == "windows" {
			m.addBlock("notice", "Update", "Close Mr. Code and follow the Windows update instructions at "+installGuide)
			return m, nil
		}
		m.updateInstalling = true
		return m, func() tea.Msg {
			output, err := installUpdate()
			return updateInstalledMsg{err: err, output: output}
		}
	case "rewind":
		return m.handleRewind(parts)
	case "handoff", "import":
		return m.handleHandoffImport(command, text)
	case "trust":
		return m.handleTrust(text)
	case "auto":
		return m.handleAuto(parts)
	case "rules":
		return m.handleRules(parts)
	case "fork":
		return m.handleFork()
	case "rename":
		return m.handleRename(text)
	case "todo":
		return m.handleTodo()
	case "memory":
		return m.handleMemory(text)
	case "settings":
		return m.handleSettings()
	case "activity":
		return m.handleActivity(text)
	case "theme":
		return m.handleTheme(text)
	case "mouse":
		return m.handleMouse(text)
	case "tui":
		return m.handleTUI()
	case "doctor":
		if len(parts) == 2 && parts[1] == "organize" {
			return m, m.doctorOrganize()
		}
		return m.handleDoctor()
	case "copy":
		return m.handleCopy()
	case "undo", "redo":
		if m.busy {
			m.status = "Stop or finish the current turn first"
			return m, nil
		}
		confirm := ""
		if len(parts) > 1 {
			confirm = parts[1]
		}
		body, err := m.project.Rewind(command == "redo", confirm)
		if err != nil {
			body = err.Error()
		} else if confirm != "" {
			m.messages = append(m.messages, provider.Message{Role: "user", Content: "Workspace change made by the owner: " + body + ". Inspect the current file before further edits."})
			if err := m.saveSession(m.messages); err != nil {
				body += "\nSession note could not be saved: " + err.Error()
			}
		}
		m.addBlock("notice", "File history", body)
		return m, nil
	case "tab", "tabs":
		m.initTabs()
		if command == "tabs" || len(parts) == 1 {
			var items []string
			for i, t := range m.tabs {
				marker := " "
				if i == m.tabIndex {
					marker = "*"
				}
				preview := "empty"
				if len(t.messages) > 0 {
					preview = t.messages[0].Content
					if len(preview) > 40 {
						preview = preview[:40] + "..."
					}
				}
				items = append(items, fmt.Sprintf("%s %d. %s", marker, i+1, preview))
			}
			m.addBlock("notice", "Tabs", fmt.Sprintf("%d tab(s)\n%s", len(m.tabs), strings.Join(items, "\n")))
			return m, nil
		}
		if m.busy {
			m.status = "Stop or finish the current turn first"
			return m, nil
		}
		switch parts[1] {
		case "new":
			m.newTab()
		case "close":
			m.closeTab(m.tabIndex)
		default:
			var n int
			if _, scanErr := fmt.Sscanf(parts[1], "%d", &n); scanErr == nil {
				m.switchTab(n - 1)
			} else {
				m.addBlock("notice", "Tab", "Use /tab new, /tab <number>, /tab close, or /tabs.")
			}
		}
		return m, nil
	case "helper":
		return m.handleHelper(parts)
	case "orchestra", "specialist":
		return m.handleOrchestra(command, text, parts)
	case "advisor", "judge", "team":
		return m.handleAdvisor(command, text, parts)
	case "mode":
		return m.handleMode(parts)
	case "work", "goal", "discuss", "plan", "btw":
		return m.runTaskCommand(command, text)
	case "proof", "tasks", "fresh":
		return m.handleProof(command, text)
	case "review":
		return m.handleReview()
	case "diff":
		diff, err := m.projectDiff(context.Background())
		if err != nil {
			m.addBlock("notice", "Project diff", err.Error())
		} else if len(diff) == 0 {
			m.addBlock("notice", "Project diff", "No Git changes.")
		} else {
			m.addBlock("notice", "Project diff", diff)
		}
		return m, nil
	case "lock", "unlock":
		return m.handleLock(command, text)
	case "open":
		return m.handleOpen(parts)
	case "stop":
		return m.handleStop()
	case "state":
		return m.handleState()
	case "project":
		return m.handleProject(text)
	case "start":
		return m.handleStart()
	case "connect":
		return m.handleConnect(parts)
	case "remember":
		return m.handleRemember()
	case "status", "usage":
		return m.handleStatus()
	case "help":
		return m.handleHelp()
	case "model", "models", "providers":
		return m.handleModel(command, parts)
	case "skill", "skills":
		return m.handleSkill(parts)
	case "mcp", "mcps":
		return m, m.mcpCommand(text)
	default:
		return m.handleUnknown(command)
	}
}

// handleCancel handles /cancel.
func (m *model) handleCancel() (*model, tea.Cmd) {
	if m.cancelTurn != nil {
		m.cancelTurn()
		m.cancelRequested = true
		m.status = "Cancelling · Ctrl+C exits"
	} else {
		m.addBlock("notice", "Cancel", "There is no active turn.")
	}
	return m, nil
}

// handleContext handles /context.
func (m *model) handleContext() (*model, tea.Cmd) {
	body := fmt.Sprintf("Workspace: %s\nModel: %s\nSaved messages in context: %d", m.root, m.modelName, len(m.messages))
	if m.sessionPlan != "" {
		body += "\nLocked blueprint is included."
	}
	if len(m.activeSkills) > 0 {
		body += "\n" + fmt.Sprintf("%d skills are active.", len(m.activeSkills))
	}
	if m.lastPromptTokens > 0 {
		body += fmt.Sprintf("\nLast reported prompt: %d tokens", m.lastPromptTokens)
	}
	m.addBlock("notice", "Context", body)
	return m, nil
}

// handlePermissions handles /permissions.
func (m *model) handlePermissions() (*model, tea.Cmd) {
	body := "Project reads are scoped to " + m.root + ".\nMCP tool calls ask for approval."
	trusted := m.project != nil && m.project.TrustedEdits
	if trusted {
		body += "\nTrusted mode permits direct file edits."
	} else {
		body += "\nDirect file edits ask for approval."
	}
	if m.project != nil && m.project.SandboxImage != "" {
		body += "\nShell commands use Docker without network access."
		if trusted {
			body += " Trusted mode permits those commands without a prompt."
		} else {
			body += " Commands ask for approval."
		}
	} else {
		body += "\nShell commands ask for approval and run with your OS account's permissions."
	}
	m.addBlock("notice", "Permissions", body)
	return m, nil
}

// handleCopy handles /copy.
func (m *model) handleCopy() (*model, tea.Cmd) {
	m.copyLastResponse()
	return m, nil
}

// handleDoctor handles /doctor.
func (m *model) handleDoctor() (*model, tea.Cmd) {
	m.addBlock("notice", "Diagnostics", m.doctorReport()+"\n\nUse /doctor organize for a read-only proposal to shorten and sort your instructions. Review them with /instructions; removals require a separate confirmation.")
	return m, nil
}

// handleOpen handles /open.
func (m *model) handleOpen(parts []string) (*model, tea.Cmd) {
	index := 0
	if len(parts) > 1 {
		fmt.Sscanf(parts[1], "%d", &index)
	}
	m.addBlock("notice", "Pasted text", m.openPaste(index))
	return m, nil
}

// handleStop handles /stop.
func (m *model) handleStop() (*model, tea.Cmd) {
	if m.workerRunning {
		m.stopWorker("/stop")
		return m, nil
	}
	if m.cancelTurn != nil {
		m.cancelTurn()
		m.cancelRequested = true
		m.status = "Cancelling · Ctrl+C exits"
	} else {
		m.addBlock("notice", "Stop", "Nothing is running.")
	}
	return m, nil
}

// handleState handles /state.
func (m *model) handleState() (*model, tea.Cmd) {
	m.addBlock("notice", "State", m.stateReport())
	return m, nil
}

// handleStart handles /start.
func (m *model) handleStart() (*model, tea.Cmd) {
	m.addBlock("notice", "Where things stand", m.startSession())
	return m, nil
}

// handleUnknown handles an unrecognised command.
func (m *model) handleUnknown(command string) (*model, tea.Cmd) {
	message := "No command /" + command + ". Type / to browse available commands."
	if len(command) >= 2 {
		var matches []string
		for _, candidate := range slashCommands {
			if strings.HasPrefix(candidate.Name, command[:2]) {
				matches = append(matches, "/"+candidate.Name)
			}
		}
		if len(matches) != 0 {
			message += " Try " + strings.Join(matches, ", ") + "."
		}
	}
	m.addBlock("notice", "Unknown command", message)
	return m, nil
}

// handleUpdate handles /update.
func (m *model) handleUpdate(parts []string) (*model, tea.Cmd) {
	if m.updateInstalled {
		m.addBlock("notice", "Update installed", "Type /quit and start mrcode again.")
		return m, nil
	}
	if m.updateInstalling {
		m.addBlock("notice", "Update", "An update is already installing.")
		return m, nil
	}
	if len(parts) == 2 && parts[1] == "later" {
		m.addBlock("notice", "Update deferred", "Use /update whenever you want to check again.")
		return m, nil
	}
	if len(parts) == 1 {
		m.addBlock("notice", "Update", "Checking for the latest release…")
		return m, func() tea.Msg { return checkUpdate(true) }
	}
	if len(parts) != 2 || parts[1] != "install" {
		m.addBlock("notice", "Update", "Use /update to check, /update install to install, or /update later to dismiss.")
		return m, nil
	}
	if m.busy {
		m.addBlock("notice", "Update", "Finish or cancel the current turn before installing an update.")
		return m, nil
	}
	if runtime.GOOS == "windows" {
		m.addBlock("notice", "Update", "Close Mr. Code and follow the Windows update instructions at "+installGuide)
		return m, nil
	}
	m.updateInstalling = true
	return m, func() tea.Msg {
		output, err := installUpdate()
		return updateInstalledMsg{err: err, output: output}
	}
}

// handleResume handles /resume and /sessions.
func (m *model) handleResume(command string, parts []string) (*model, tea.Cmd) {
	if command == "sessions" && len(parts) > 1 && parts[1] == "delete" {
		if m.busy {
			m.addBlock("notice", "Remove a conversation", "Finish or stop the current turn first.")
			return m, nil
		}
		if len(parts) < 3 || len(parts) > 4 {
			m.addBlock("notice", "Remove a conversation", "Use /sessions delete <ID>, then review the message and repeat it with confirm. The project blueprint and files stay in place.")
			return m, nil
		}
		id := parts[2]
		if len(parts) == 3 {
			m.sessionDeletePending = id
			m.addBlock("notice", "Confirm conversation removal", fmt.Sprintf("This removes the saved chat, its draft, and its link to the project plan:\n%s\n\nThe project blueprint and files stay in place. Close any other Mr. Code window using this chat first. To continue, type:\n/sessions delete %s confirm", id, id))
			return m, nil
		}
		if parts[3] != "confirm" || m.sessionDeletePending != id {
			m.sessionDeletePending = ""
			m.addBlock("notice", "Conversation kept", "Nothing was removed. Start again with /sessions delete <ID> if you still want to remove it.")
			return m, nil
		}
		m.sessionDeletePending = ""
		if err := m.deleteSavedSession(id); err != nil {
			m.addBlock("notice", "Conversation kept", err.Error())
		} else {
			m.addBlock("notice", "Conversation removed", "The saved chat and its conversation-only attachments were removed. The project blueprint and files remain.")
		}
		return m, nil
	}
	if command == "resume" && len(parts) > 1 {
		if len(parts) != 2 {
			m.addBlock("notice", "Resume", "Use /resume, /resume latest, or /resume <session ID>.")
			return m, nil
		}
		if m.busy {
			m.addBlock("notice", "Resume", "Finish or cancel the current turn before switching conversations.")
			return m, nil
		}
		if parts[1] == "latest" {
			parts = parts[:1]
		}
		if err := m.resume(parts[1:]...); err != nil {
			m.addBlock("notice", "Resume", err.Error())
		}
		return m, nil
	}
	sessions, err := m.savedSessions()
	if err != nil || len(sessions) == 0 {
		body := "Your conversations will appear here after you send a message."
		if err != nil {
			body = err.Error()
		}
		m.addBlock("notice", "Sessions", body)
		return m, nil
	}
	m.extensionChoices = nil
	for _, session := range sessions {
		detail := session.updated.Local().Format("Jan 2, 2006 at 15:04")
		if session.preview != "" {
			detail = session.preview + " · " + detail
		}
		if filepath.Base(m.sessionPath) == session.id+".json" {
			detail += " · current"
		}
		m.extensionChoices = append(m.extensionChoices, extensionChoice{name: session.id, detail: detail})
	}
	return m, m.enterPicker(5)
}

// handleRewind handles /rewind.
func (m *model) handleRewind(parts []string) (*model, tea.Cmd) {
	if m.busy {
		m.status = "Stop or finish the current turn first"
		return m, nil
	}
	switch {
	case len(parts) == 2 && parts[1] == "chat":
		for i := len(m.messages) - 1; i >= 0; i-- {
			if m.messages[i].Role != "user" {
				continue
			}
			if i == 0 {
				m.addBlock("notice", "Rewind chat", "Use /clear to start over. The saved session remains on disk.")
				return m, nil
			}
			draft := m.messages[i].Content
			path := m.sessionPath
			m.sessionPath = ""
			if err := m.saveSession(m.messages[:i]); err != nil {
				m.sessionPath = path
				m.addBlock("notice", "Rewind chat", err.Error())
				return m, nil
			}
			m.messages = m.messages[:i]
			m.restoreTranscript()
			m.input.SetValue(draft)
			m.input.CursorEnd()
			m.addBlock("notice", "Chat rewound", "Files are unchanged. The previous conversation remains saved.")
			return m, nil
		}
		m.addBlock("notice", "Rewind chat", "No earlier prompt to rewind to.")
	case len(parts) == 2 && parts[1] == "code":
		body, err := m.project.Rewind(false, "")
		if err != nil {
			body = err.Error()
		}
		m.addBlock("notice", "File history", body)
	default:
		m.addBlock("notice", "Rewind", "Use /rewind chat to open the last prompt as a draft, or /rewind code to preview a file undo.")
	}
	return m, nil
}

// handleHandoffImport handles /handoff and /import.
func (m *model) handleHandoffImport(command, text string) (*model, tea.Cmd) {
	if m.busy {
		m.status = "Stop or finish the current turn first"
		return m, nil
	}
	if command == "handoff" {
		body, err := m.exportHandoff()
		if err != nil {
			body = err.Error()
		}
		m.addBlock("notice", "Project handoff", body)
		return m, nil
	}
	arg := strings.TrimSpace(strings.TrimPrefix(text, "/import"))
	if arg == "" {
		home, _ := os.UserHomeDir()
		configDir, _ := os.UserConfigDir()
		if configDir == "" {
			configDir = filepath.Join(home, ".config")
		}
		var found []string
		if data, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json")); err == nil {
			var s struct{ Model string }
			if json.Unmarshal(data, &s) == nil && s.Model != "" {
				found = append(found, "Claude Code: model="+s.Model)
			}
		}
		if data, err := os.ReadFile(filepath.Join(configDir, "opencode", "opencode.json")); err == nil {
			var s struct{ Model string }
			if json.Unmarshal(data, &s) == nil && s.Model != "" {
				found = append(found, "OpenCode: model="+s.Model)
			}
		}
		if _, err := os.Stat(filepath.Join(m.root, "CLAUDE.md")); err == nil {
			found = append(found, "CLAUDE.md found")
		}
		if _, err := os.Stat(filepath.Join(m.root, "AGENTS.md")); err == nil {
			found = append(found, "AGENTS.md found")
		}
		if len(found) == 0 {
			found = append(found, "No settings found from other agents.")
		}
		m.addBlock("notice", "Import", strings.Join(found, "\n")+"\n\nUse /connect, /model, /mcps to set these up. Use /import <path> to import a handoff file.")
		return m, nil
	}
	body, err := m.importHandoff(arg)
	if err != nil {
		body = err.Error()
	}
	m.addBlock("notice", "Project handoff", body)
	return m, nil
}

// handleTrust handles /trust.
func (m *model) handleTrust(text string) (*model, tea.Cmd) {
	answer := strings.TrimSpace(strings.TrimPrefix(text, "/trust"))
	switch answer {
	case "yes":
		if err := m.setTrust(true); err != nil {
			m.addBlock("notice", "Trust", err.Error())
			return m, nil
		}
		m.projectTrusted = true
		m.addBlock("notice", "Trust", "Project trusted. Its instruction files and hooks will load on the next turn.")
	case "no":
		if err := m.setTrust(false); err != nil {
			m.addBlock("notice", "Trust", err.Error())
			return m, nil
		}
		m.projectTrusted = false
		m.addBlock("notice", "Trust", "Project not trusted. Instruction files and hooks stay unloaded. Use /trust yes to change.")
	default:
		m.addBlock("notice", "Trust", "Use /trust yes or /trust no.")
	}
	return m, nil
}

// handleAuto handles /auto.
func (m *model) handleAuto(parts []string) (*model, tea.Cmd) {
	arg := ""
	if len(parts) > 1 {
		arg = strings.ToLower(parts[1])
	}
	switch arg {
	case "on", "yes", "true":
		m.setAutoMode(true)
		m.addBlock("notice", "Auto mode", "On — Mr. Code proceeds without asking. /auto off to stop.")
	case "off", "no", "false":
		m.setAutoMode(false)
		m.addBlock("notice", "Auto mode", "Off — approvals are back.")
	default:
		state := "off"
		if m.autoMode {
			state = "on"
		}
		m.addBlock("notice", "Auto mode", "Currently "+state+". Use /auto on or /auto off.")
	}
	return m, nil
}

// handleRules handles /rules.
func (m *model) handleRules(parts []string) (*model, tea.Cmd) {
	if len(parts) == 1 {
		m.addBlock("notice", "Approval rules", m.rulesDisplay())
		return m, nil
	}
	if parts[1] == "remove" && len(parts) >= 4 {
		if m.removeRule(parts[2], strings.Join(parts[3:], " ")) {
			m.addBlock("notice", "Rule removed", parts[2]+" → removed")
		} else {
			m.addBlock("notice", "Rule remove", "No matching rule found.")
		}
		return m, nil
	}
	if parts[1] == "add" && len(parts) >= 4 {
		action := "allow"
		if len(parts) >= 5 {
			action = parts[4]
		}
		m.addRule(parts[2], strings.Join(parts[3:], " "), action)
		m.addBlock("notice", "Rule added", parts[2]+" → "+action)
		return m, nil
	}
	m.addBlock("notice", "Approval rules", "Use /rules to view, /rules add <tool> <pattern> <allow|deny>, /rules remove <tool> <pattern>.")
	return m, nil
}

// handleFork handles /fork.
func (m *model) handleFork() (*model, tea.Cmd) {
	if m.busy {
		m.status = "Stop or finish the current turn first"
		return m, nil
	}
	if err := m.saveSession(m.messages); err != nil {
		m.addBlock("notice", "Fork failed", err.Error())
		return m, nil
	}
	oldPath := m.sessionPath
	m.sessionPath = ""
	m.messages = append([]provider.Message(nil), m.messages...)
	m.restoreSessionPlan()
	m.addBlock("notice", "Session forked", "Original session preserved. This copy can diverge independently.")
	logEvent("session", fmt.Sprintf("forked from %s", oldPath), nil)
	return m, nil
}

// handleRename handles /rename.
func (m *model) handleRename(text string) (*model, tea.Cmd) {
	name := strings.TrimSpace(strings.TrimPrefix(text, "/rename"))
	if name == "" {
		m.addBlock("notice", "Rename", "Use /rename <name> to name this session.")
		return m, nil
	}
	if m.sessionPath != "" {
		metaPath := strings.TrimSuffix(m.sessionPath, ".json") + ".name"
		writeState(metaPath, []byte(name), false)
	}
	m.addBlock("notice", "Session renamed", name)
	return m, nil
}

// handleTodo handles /todo.
func (m *model) handleTodo() (*model, tea.Cmd) {
	if data, err := os.ReadFile(filepath.Join(m.stateDir, "todo.md")); err == nil && len(data) > 0 {
		m.addBlock("notice", "Task list", string(data))
	} else {
		m.addBlock("notice", "Task list", "No task list yet. Ask Mr. Code to create one with the todo_list tool.")
	}
	return m, nil
}

// handleMemory handles /memory.
func (m *model) handleMemory(text string) (*model, tea.Cmd) {
	action := strings.TrimSpace(strings.TrimPrefix(text, "/memory"))
	memFile := filepath.Join(m.stateDir, "memory.md")
	if action == "" || action == "show" {
		data, err := os.ReadFile(memFile)
		if err != nil || len(data) == 0 {
			m.addBlock("notice", "Memory", "No project memory yet. Use /memory add <entry> to record a decision.")
			return m, nil
		}
		m.addBlock("notice", "Memory", string(data))
		return m, nil
	}
	if strings.HasPrefix(action, "add ") {
		entry := strings.TrimPrefix(action, "add ")
		f, err := os.OpenFile(memFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			m.addBlock("notice", "Memory", err.Error())
			return m, nil
		}
		defer f.Close()
		fmt.Fprintf(f, "- %s (%s)\n", entry, time.Now().Local().Format("2006-01-02 15:04"))
		m.addBlock("notice", "Memory saved", entry)
		return m, nil
	}
	m.addBlock("notice", "Memory", "Use /memory show to view, or /memory add <entry> to save.")
	return m, nil
}

// handleSettings handles /settings.
func (m *model) handleSettings() (*model, tea.Cmd) {
	info := fmt.Sprintf("Version: %s\nModel: %s\nProvider: %s\nWorkspace: %s\nInline: %t\nGuided: %t", version, m.modelName, m.baseURL, m.root, m.inline, m.guided)
	if m.sessionPlan != "" {
		info += "\nBlueprint: locked"
	}
	info += fmt.Sprintf("\nTheme: %s\nMouse: %t\nState: %s", m.themeName, m.mouseOn, m.stateDir)
	rules := m.loadRules()
	if len(rules) > 0 {
		info += fmt.Sprintf("\nRules: %d saved", len(rules))
	}
	m.addBlock("notice", "Settings", info)
	return m, nil
}

// handleActivity handles /activity.
func (m *model) handleActivity(text string) (*model, tea.Cmd) {
	mode := strings.TrimSpace(strings.TrimPrefix(text, "/activity"))
	switch mode {
	case "compact", "normal", "full":
		if m.stateDir != "" {
			if err := writeState(filepath.Join(m.stateDir, "activity"), []byte(mode), false); err != nil {
				m.addBlock("notice", "Tool activity", "Could not save preference: "+err.Error())
				return m, nil
			}
		}
		m.activityMode = mode
		m.activityFocus = nil
	}
	current := m.activityMode
	if current == "" {
		current = "normal"
	}
	m.addBlock("notice", "Tool activity", "Mode: "+current+" · /activity compact, normal, or full\nClick a row to expand it. Ctrl+Up/Down selects a row; Ctrl+O expands it.")
	return m, nil
}

// handleTheme handles /theme.
func (m *model) handleTheme(text string) (*model, tea.Cmd) {
	name := strings.TrimSpace(strings.TrimPrefix(text, "/theme"))
	if name == "" {
		name = "dark"
	}
	message := m.applyTheme(name)
	if name == m.themeName && m.stateDir != "" {
		if err := writeState(filepath.Join(m.stateDir, "theme"), []byte(name), false); err != nil {
			message += "\nCould not save the preference: " + err.Error()
		}
	}
	m.addBlock("notice", "Theme", message)
	return m, nil
}

// handleMouse handles /mouse.
func (m *model) handleMouse(text string) (*model, tea.Cmd) {
	switch strings.TrimSpace(strings.TrimPrefix(text, "/mouse")) {
	case "":
		m.mouseOn = !m.mouseOn
	case "on":
		m.mouseOn = true
	case "off":
		m.mouseOn = false
	default:
		m.addBlock("notice", "Mouse", "Use /mouse on or /mouse off.")
		return m, nil
	}
	if m.stateDir != "" {
		value := "off"
		if m.mouseOn {
			value = "on"
		}
		writeState(filepath.Join(m.stateDir, "mouse"), []byte(value), false)
	}
	if m.mouseOn {
		m.addBlock("notice", "Mouse", "On. Drag across visible text and release to copy. Click a tool to open it or click in the draft to move the cursor.")
		return m, func() tea.Msg { return tea.EnableMouseCellMotion() }
	}
	m.addBlock("notice", "Mouse", "OFF — select and copy text natively. Scroll with PgUp/PgDn. /copy copies the last reply.")
	return m, func() tea.Msg { return tea.DisableMouse() }
}

// handleTUI handles /tui.
func (m *model) handleTUI() (*model, tea.Cmd) {
	m.inline = !m.inline
	mode := "Fullscreen"
	if m.inline {
		mode = "Scrollback"
	}
	if m.stateDir != "" {
		writeState(filepath.Join(m.stateDir, "tui-mode"), []byte(mode), false)
	}
	m.addBlock("notice", "Display mode", mode+"\nApplied on next launch.")
	return m, nil
}

// handleHelper handles /helper.
func (m *model) handleHelper(parts []string) (*model, tea.Cmd) {
	if m.coderModel != "" {
		m.addBlock("notice", "Orchestra", "Send the task to Main or use /work. Main delegates through the locked blueprint.")
		return m, nil
	}
	if len(parts) < 3 {
		m.addBlock("notice", "Helper", "Use /helper <model-id> <task> to start a sub-agent for a specific piece of work.")
		return m, nil
	}
	modelID := parts[1]
	if modelID == "" {
		m.addBlock("notice", "Helper", "Set a helper model ID first.")
		return m, nil
	}
	task := strings.Join(parts[2:], " ")
	m.addBlock("notice", "Helper started", modelID+" · "+task)
	return m, m.startHelper(modelID, task)
}

// handleOrchestra handles /orchestra and /specialist.
func (m *model) handleOrchestra(command, text string, parts []string) (*model, tea.Cmd) {
	if m.busy || m.workerRunning || m.client == nil {
		m.addBlock("notice", "Orchestra", "Finish the current turn and connect a provider before changing roles.")
		return m, nil
	}
	if command == "orchestra" && len(parts) == 1 || command == "specialist" && len(parts) == 2 {
		return m, m.pickModelFor(text)
	}
	previousCoder, previousSpecialists := m.coderModel, m.specialists
	var status string
	if command == "orchestra" {
		if len(parts) != 2 {
			m.addBlock("notice", "Orchestra", "Use /orchestra <coder-model-id> to enable Orchestra, /orchestra off to disable, and /team to see the roles.")
			return m, nil
		}
		m.coderModel = parts[1]
		status = "Main: " + m.modelName + "\nCoder: " + m.coderModel + "\nUse /work after the blueprint is locked."
		if parts[1] == "off" {
			m.coderModel = ""
			status = "Orchestra off."
		}
	} else {
		if len(parts) != 3 {
			m.addBlock("notice", "Specialist", "Use /specialist <role> <model-id> to assign a role, or /specialist <role> off to remove it.")
			return m, nil
		}
		m.specialists = maps.Clone(m.specialists)
		if m.specialists == nil {
			m.specialists = make(map[string]string)
		}
		if parts[2] == "off" {
			delete(m.specialists, parts[1])
			status = "Removed specialist " + parts[1] + "."
		} else {
			m.specialists[parts[1]] = parts[2]
			status = "Specialist " + parts[1] + " uses " + parts[2] + "."
		}
	}
	if err := m.saveProvider(); err != nil {
		m.coderModel, m.specialists = previousCoder, previousSpecialists
		status = err.Error()
	}
	m.addBlock("notice", "Orchestra", status)
	return m, nil
}

// handleAdvisor handles /advisor, /judge, /team.
func (m *model) handleAdvisor(command, text string, parts []string) (*model, tea.Cmd) {
	if command == "team" {
		if len(parts) == 1 && m.client != nil && !m.busy && !m.workerRunning {
			coder := m.coderModel
			if coder == "" {
				coder = "Main handles edits"
			}
			m.extensionChoices = []extensionChoice{
				{name: "Main", detail: m.modelName, action: "/model"},
				{name: "Coder", detail: coder, action: "/orchestra"},
				{name: "Add advisor", detail: strings.Join(m.judgeModels, ", "), action: "/advisor"},
			}
			for _, name := range slices.Sorted(maps.Keys(m.specialists)) {
				m.extensionChoices = append(m.extensionChoices, extensionChoice{name: "Specialist " + name, detail: m.specialists[name], action: "/specialist " + name})
			}
			if m.coderModel != "" {
				m.extensionChoices = append(m.extensionChoices, extensionChoice{name: "Use Main for edits", detail: "Remove the dedicated Coder", action: "/orchestra off"})
			}
			if len(m.judgeModels) > 0 {
				m.extensionChoices = append(m.extensionChoices, extensionChoice{name: "Clear advisors", detail: "Remove advisor assignments", action: "/advisor off"})
			}
			return m, m.enterPicker(6)
		}
		msg := "Worker: " + m.modelName
		if m.coderModel != "" {
			msg = "Folder: " + m.root + "\nMain: " + m.modelName + "\nCoder: " + m.coderModel
		}
		for _, name := range slices.Sorted(maps.Keys(m.specialists)) {
			msg += "\nSpecialist " + name + ": " + m.specialists[name]
		}
		if len(m.judgeModels) == 0 {
			msg += "\nNo advisors active. Use /advisor <model-id> to add one."
		} else {
			for _, j := range m.judgeModels {
				msg += "\nAdvisor: " + j
			}
		}
		m.addBlock("notice", "Team", msg)
		return m, nil
	}
	if m.busy || m.client == nil {
		m.status = "Stop the current turn or connect a provider first"
		return m, nil
	}
	if len(parts) == 1 {
		return m, m.pickModelFor("/advisor")
	}
	if parts[1] == "off" {
		previous := m.judgeModels
		m.judgeModels = nil
		if err := m.saveProvider(); err != nil {
			m.judgeModels = previous
			m.addBlock("notice", "Advisor", err.Error())
		} else {
			m.addBlock("notice", "Advisor", "All advisors removed.")
		}
		return m, nil
	}
	modelID := strings.Join(parts[1:], " ")
	if m.modelName == "" {
		m.addBlock("notice", "Advisor", "Set a worker model first with /model <id>.")
		return m, nil
	}
	if modelID == m.modelName {
		m.addBlock("notice", "Advisor", "The advisor model must be different from the worker.")
		return m, nil
	}
	for _, existing := range m.judgeModels {
		if existing == modelID {
			m.addBlock("notice", "Advisor", modelID+" is already an advisor.")
			return m, nil
		}
	}
	previous := m.judgeModels
	m.judgeModels = append(m.judgeModels, modelID)
	if err := m.saveProvider(); err != nil {
		m.judgeModels = previous
		m.addBlock("notice", "Advisor", err.Error())
		return m, nil
	}
	m.addBlock("notice", "Advisor", "Added advisor: "+modelID)
	return m, nil
}

// handleMode handles /mode.
func (m *model) handleMode(parts []string) (*model, tea.Cmd) {
	switch {
	case len(parts) == 1:
		mode := "Developer"
		if m.guided {
			mode = "Guided"
		}
		m.addBlock("notice", "Working mode", mode+" · /mode guided or /mode developer")
	case len(parts) == 2 && (parts[1] == "guided" || parts[1] == "developer"):
		if m.busy {
			m.status = "Stop or finish the current turn first"
			return m, nil
		}
		if err := writeState(filepath.Join(m.stateDir, "mode"), []byte(parts[1]), false); err != nil {
			m.addBlock("notice", "Working mode", err.Error())
			return m, nil
		}
		m.guided = parts[1] == "guided"
		help := "Send a prompt to work directly. Use /discuss for read-only investigation."
		if m.guided {
			help = "Talk through your idea here. Use /plan to draft, /lock draft to approve, and /work to build."
		}
		m.addBlock("notice", "Working mode", help)
	default:
		m.addBlock("notice", "Working mode", "Use /mode guided or /mode developer.")
	}
	return m, nil
}

// handleProof handles /proof, /tasks, /fresh.
func (m *model) handleProof(command, text string) (*model, tea.Cmd) {
	if m.busy {
		m.status = "Stop or finish the current turn first"
		return m, nil
	}
	// The one evaluator: the same answer the header and the cards read.
	if !m.blueprintLocked {
		m.addBlock("notice", "Job", "Open · no blueprint is locked; use /plan and approve the card, or /lock to take a snapshot")
		return m, nil
	}
	board, err := m.evaluateSpec(context.Background(), m.readSpec())
	if err != nil {
		m.addBlock("notice", "Job", err.Error())
		return m, nil
	}
	m.board = board
	body := strings.TrimSpace(board.Summary() + "\n\n" + board.Details)
	if command != "fresh" {
		m.addBlock("notice", "Job", body)
		return m, nil
	}
	note := strings.TrimSpace(strings.TrimPrefix(text, "/fresh"))
	if note == "" {
		m.addBlock("notice", "Fresh context", "Use /fresh <what to carry forward>. The old session stays on disk.")
		return m, nil
	}
	fresh := []provider.Message{{Role: "user", Content: "Context carried forward by the owner:\n" + note + "\n\n" + body}}
	previous := m.sessionPath
	m.sessionPath = ""
	if err := m.saveSession(fresh); err != nil {
		m.sessionPath = previous
		m.addBlock("notice", "Session could not be saved", err.Error())
		return m, nil
	}
	m.messages = fresh
	m.restoreTranscript()
	m.addBlock("notice", "Fresh context", note+"\n\n"+body)
	return m, nil
}

// handleReview handles /review.
func (m *model) handleReview() (*model, tea.Cmd) {
	if m.busy || m.client == nil || m.checking || m.modelName == "" || (m.baseURL == openRouterURL && m.apiKey == "") {
		m.status = "Connect a provider and finish the current turn before review"
		return m, nil
	}
	m.busy = true
	m.reviewing = true
	m.status = "Reviewing"
	reviewModel := m.reviewModel
	if reviewModel == "" {
		reviewModel = m.modelName
	}
	m.status = "Waiting for review · " + reviewModel
	return m, m.runTurn("Review the current diff against the locked blueprint and project instructions. Report concrete findings with paths and line numbers. Cite recorded command outcomes as evidence. Distinguish what passed from what has not been verified.")
}

// handleLock handles /lock and /unlock.
func (m *model) handleLock(command, text string) (*model, tea.Cmd) {
	if m.busy {
		m.status = "Stop or finish the current turn first"
		return m, nil
	}
	var err error
	if command == "unlock" {
		guard, lockErr := m.lockWork()
		if lockErr != nil {
			m.addBlock("notice", "Blueprint", lockErr.Error())
			return m, nil
		}
		defer guard.Close()
		err = os.Remove(harnessFile(m.root))
		if err == nil || errors.Is(err, os.ErrNotExist) {
			err = os.Remove(filepath.Join(m.stateDir, "blueprint.md"))
			if err == nil || errors.Is(err, os.ErrNotExist) {
				m.blueprintLocked, m.sessionPlan = false, ""
				m.board = taskBoard{}
				m.addBlock("notice", "Blueprint unlocked", "Use /lock to take a new snapshot.")
				return m, nil
			}
		}
	} else {
		names := []string{"REQUIREMENTS.md", "DESIGN.md", "TASKS.md"}
		file := strings.TrimSpace(strings.TrimPrefix(text, "/lock"))
		var body []byte
		if file == "draft" {
			names = []string{"Reviewed draft"}
			if !m.planReviewReady() {
				err = errors.New("review this conversation's draft with /plan review first")
			} else {
				body = m.specCard.blueprint
			}
		} else {
			if file != "" {
				names = []string{file}
			}
			var root *os.Root
			root, err = os.OpenRoot(m.root)
			if err == nil {
				var source string
				source, err = projectText(root, names, false)
				root.Close()
				body = []byte(source)
			}
		}
		if err == nil {
			err = m.approveSpec(body)
		}
		if err == nil {
			m.addBlock("notice", "Blueprint locked", strings.Join(names, "\n"))
			return m, nil
		}
	}
	m.addBlock("notice", "Blueprint", err.Error())
	return m, nil
}

// handleProject handles /project.
func (m *model) handleProject(text string) (*model, tea.Cmd) {
	path := strings.TrimSpace(strings.TrimPrefix(text, "/project"))
	if path == "" {
		m.addBlock("notice", "Project", m.root+"\n/project <folder> opens a different workspace. /tab new starts another chat here.")
		return m, nil
	}
	if m.busy || m.workerRunning {
		m.status = "Stop or finish the current turn first"
		return m, nil
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, path[2:])
		}
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(m.root, path)
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil || path == m.root {
		m.addBlock("notice", "Project", "Choose an existing folder outside the current workspace, or use /tab new to keep this workspace.")
		return m, nil
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		m.addBlock("notice", "Project", "Choose an existing folder.")
		return m, nil
	}
	m.nextProject = path
	return m, tea.Quit
}

// handleConnect handles /connect.
func (m *model) handleConnect(parts []string) (*model, tea.Cmd) {
	if m.busy || m.checking {
		m.status = "Wait for the active request before changing the API connection"
		return m, nil
	}
	kind, browser := "custom", false
	if len(parts) > 1 {
		kind = strings.ToLower(parts[1])
	}
	if len(parts) == 3 && kind == "openrouter" && parts[2] == "browser" {
		browser = true
	} else if len(parts) > 2 {
		m.addBlock("notice", "Providers", "Use /providers to see supported shortcuts.")
		return m, nil
	}
	return m, m.startConnection(kind, browser)
}

// handleRemember handles /remember.
func (m *model) handleRemember() (*model, tea.Cmd) {
	if m.client == nil || m.checking {
		m.addBlock("notice", "Provider", "Connect a provider first.")
		return m, nil
	}
	if m.apiKey == "" {
		m.addBlock("notice", "Provider", "The endpoint and model are saved separately. There is no credential to remember.")
		return m, nil
	}
	_, err := providerKeychain(m.providerCredentialDir(m.baseURL), &providerProfile{BaseURL: m.baseURL, Model: m.modelName, Key: m.apiKey, Protocol: m.protocol})
	if err != nil {
		m.addBlock("notice", "Provider", err.Error())
	} else {
		m.addBlock("notice", "Provider saved", "This project will reload the credential from the system credential store. Environment credentials take precedence.")
	}
	return m, nil
}

// handleStatus handles /status and /usage.
func (m *model) handleStatus() (*model, tea.Cmd) {
	endpoint, _ := url.Parse(m.baseURL)
	host := ""
	if endpoint != nil {
		host = endpoint.Host
	}
	usage := fmt.Sprintf("%d input tokens · %d output tokens reported this run", m.promptTokens, m.outputTokens)
	if m.hasCost {
		usage += fmt.Sprintf(" · $%.4f reported cost", m.reportedCost)
	}
	if m.cachedPromptTokens > 0 || m.cacheWriteTokens > 0 {
		usage += fmt.Sprintf("\nPrompt cache: %d tokens read · %d written this run", m.cachedPromptTokens, m.cacheWriteTokens)
	}
	if m.lastCachedPromptTokens > 0 {
		usage += fmt.Sprintf("\nLatest reply reused %d cached input tokens", m.lastCachedPromptTokens)
	}
	if limit := m.contextLimits[m.modelName]; limit > 0 && m.lastPromptTokens > 0 {
		usage += fmt.Sprintf("\nLatest prompt: %d of %d context tokens before the reply", m.lastPromptTokens, limit)
	}
	release := version
	if m.updateVersion != "" {
		release += " · update " + m.updateVersion + " available · type /update"
	}
	reviewModel := m.reviewModel
	if reviewModel == "" {
		reviewModel = m.modelName
	}
	statusBlock := fmt.Sprintf("API %s\nProvider %s\nModel %s\nReview model %s\nMr. Code %s\n%s", m.apiStatus, host, m.modelName, reviewModel, release, usage)
	if len(m.modelCatalog) > 0 && !m.catalogUpdated.IsZero() {
		statusBlock += fmt.Sprintf("\n%d models · updated %s", len(m.modelCatalog), m.catalogUpdated.Local().Format("15:04"))
	}
	m.addBlock("notice", "API and version", statusBlock)
	return m, nil
}

// handleHelp handles /help.
func (m *model) handleHelp() (*model, tea.Cmd) {
	var lines []string
	for _, c := range slashCommands {
		lines = append(lines, fmt.Sprintf("/%-10s %s", c.Name, c.Description))
	}
	m.addBlock("notice", "Commands", strings.Join(lines, "\n")+"\n\nEnter sends · Ctrl+J adds a line · Ctrl+C cancels/quits · PgUp/PgDn scroll · Ctrl+L latest")
	return m, nil
}

// handleModel handles /model, /models, /providers.
func (m *model) handleModel(command string, parts []string) (*model, tea.Cmd) {
	if command == "providers" || len(parts) == 1 {
		if m.busy || m.checking {
			m.status = "Wait for the active request before choosing a model"
			return m, nil
		}
		return m, m.enterPicker(1)
	}
	if len(parts) >= 2 && parts[1] == "review" {
		if len(parts) != 3 || m.client == nil || m.busy || m.checking {
			m.addBlock("notice", "Review model", "With a provider connected and idle, use /model review <id> or /model review default.")
			return m, nil
		}
		previous := m.reviewModel
		m.reviewModel = parts[2]
		if m.reviewModel == "default" {
			m.reviewModel = ""
		}
		if err := m.saveProvider(); err != nil {
			m.reviewModel = previous
			m.addBlock("notice", "Provider settings", err.Error())
		} else {
			m.addBlock("notice", "Review model", parts[2])
		}
		return m, nil
	}
	if len(parts) == 2 && parts[1] != "list" {
		if m.busy || m.checking {
			m.status = "Wait for the active request before switching models"
			return m, nil
		}
		m.selectModel(parts[1])
	} else {
		filter := ""
		if len(parts) > 2 {
			filter = strings.ToLower(strings.Join(parts[2:], " "))
		}
		var matches []string
		for _, id := range m.models {
			if strings.Contains(strings.ToLower(id), filter) {
				matches = append(matches, id)
			}
		}
		m.addBlock("notice", "Models", fmt.Sprintf("Active: %s · %d matches. /model list [filter] searches. /model <id> selects.\n%s", m.modelName, len(matches), strings.Join(matches[:min(len(matches), 40)], "\n")))
	}
	return m, nil
}

// handleSkill handles /skill and /skills.
func (m *model) handleSkill(parts []string) (*model, tea.Cmd) {
	browse := len(parts) == 1 || parts[1] == "browse"
	if len(parts) == 1 {
		parts = append(parts, "browse")
	}
	body, err := m.skills(parts)
	if err != nil {
		body = err.Error()
	} else if browse {
		return m, m.enterPicker(3)
	}
	m.addBlock("notice", "Skills", body)
	return m, nil
}
