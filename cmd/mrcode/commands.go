package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// runCommand handles a line that starts with a slash and returns the next
// command, or nil when the line was not a command. It is separate from Update so
// the event loop and the commands are not one function doing two jobs.
func (m *model) runCommandNow(text string) (*model, tea.Cmd) {
	parts := strings.Fields(text)
	command := strings.TrimPrefix(parts[0], "/")
	if m.commandsUsed == nil {
		m.commandsUsed = map[string]int{}
	}
	if m.commandsUsed[text]++; m.commandsUsed[text] == 3 && len(shortcuts) == 0 {
		m.tipNow("repeat")
	}
	switch command {
	case "quit", "exit":
		if m.cancelTurn != nil {
			m.cancelTurn()
		}
		return m, tea.Quit
	case "new":
		return m.handleNew(text)
	case "clear", "reset":
		if m.busy || m.working {
			m.waitsForWork(command)
			return m, nil
		}
		m.newConversation()
		m.status = "New conversation; the last one is saved (/sessions)"
		return m, nil
	case "compact":
		if m.busy || m.working {
			m.waitsForWork(command)
			return m, nil
		}
		return m, m.compact(strings.TrimSpace(strings.TrimPrefix(text, parts[0])))
	case "resume", "sessions":
		return m.handleResume(command, parts)
	case "instructions":
		return m.handleInstructions(parts)
	case "context":
		return m.handleContext()
	case "update":
		return m.handleUpdate(parts)
	case "restart":
		return m.handleRestart()
	case "rewind":
		return m.handleRewind(parts)
	case "handoff", "import":
		return m.handleHandoffImport(command, text)
	case "trust":
		return m.handleTrust(text)
	case "permissions", "auto":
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
	case "settings", "config":
		return m.handleSettings(parts)
	case "activity":
		return m.handleActivity(text)
	case "theme":
		return m.handleTheme(text)
	case "alerts":
		for _, mode := range alertModes {
			if len(parts) == 2 && parts[1] == mode.name {
				m.setAlerts(mode.name)
				return m, nil
			}
		}
		m.alertsMenu()
		return m, nil
	case "mouse":
		return m.handleMouse(text)
	case "tui":
		return m.handleTUI()
	case "doctor":
		if len(parts) == 2 && parts[1] == "organize" {
			return m, m.doctorOrganize()
		}
		if len(parts) == 2 && parts[1] == "clean" {
			m.addBlock("notice", "Clean up", m.cleanLeftovers())
			return m, nil
		}
		return m.handleDoctor()
	case "copy":
		return m.handleCopy()
	case "undo", "redo":
		if m.busy || m.working {
			m.waitsForWork(command)
			return m, nil
		}
		if len(parts) == 1 {
			m.rewindMenu(command == "redo")
			return m, nil
		}
		confirm := parts[1]
		guard, err := m.lockWork()
		if err != nil {
			m.addBlock("notice", "File history", err.Error())
			return m, nil
		}
		defer guard.Close()
		body, err := m.project.Rewind(command == "redo", confirm)
		if err != nil {
			body = err.Error()
		} else if confirm != "" {
			m.messages = append(m.messages, provider.Message{Role: "user", Note: true, Content: agent.NotePrefix + "Workspace change made by the owner: " + body + ". Inspect the current file before further edits."})
			if err := m.saveSession(m.messages); err != nil {
				body += "\nSession note could not be saved: " + err.Error()
			}
		}
		m.addBlock("notice", "File history", body)
		return m, nil
	case "tab", "tabs":
		m.initTabs()
		if command == "tabs" || len(parts) == 1 {
			m.tabMenu()
			return m, nil
		}
		if m.busy || m.working {
			m.waitsForWork("tab")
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
	case "backup":
		return m.handleBackup(parts)
	case "advisor", "judge", "team":
		return m.handleAdvisor(command, text, parts)
	case "mode":
		return m.handleMode(parts)
	case "work", "goal", "discuss", "plan":
		return m.runTaskCommand(command, text)
	case "btw":
		if m.client == nil || m.modelName == "" {
			m.addBlock("notice", "Connect a model first", "/btw needs a model: /connect, then /model.")
			return m, nil
		}
		return m, m.askSide(strings.TrimSpace(strings.TrimPrefix(text, "/btw")))
	case "proof", "fresh":
		return m.handleProof(command, text)
	case "review":
		return m.handleReview()
	case "security-review":
		return m.handleSecurityReview(strings.TrimSpace(strings.TrimPrefix(text, "/security-review")))
	case "hooks":
		m.addBlock("notice", "Hooks", m.hooksText())
		return m, nil
	case "recap":
		if m.client == nil || m.modelName == "" {
			m.addBlock("notice", "Connect a model first", "/recap needs a model: /connect, then /model.")
			return m, nil
		}
		return m, m.askSide(recapBrief)
	case "init":
		return m.handleInit()
	case "effort":
		m.addBlock("notice", "Effort", m.setEffort(strings.TrimSpace(strings.TrimPrefix(text, "/effort"))))
		return m, nil
	case "route":
		return m, m.handleRoute(strings.ToLower(strings.TrimSpace(strings.TrimPrefix(text, "/route"))))
	case "loop":
		return m, m.handleLoop(strings.TrimSpace(strings.TrimPrefix(text, "/loop")))
	case "add-dir":
		m.addBlock("notice", "Folders", m.handleAddDir(strings.TrimSpace(strings.TrimPrefix(text, "/add-dir"))))
		return m, nil
	case "changelog":
		m.status = "Reading the releases…"
		return m, fetchChangelog
	case "remote-control":
		return m, m.handleRemote(text)
	case "export":
		m.addBlock("notice", "Export", m.exportChat(strings.TrimSpace(strings.TrimPrefix(text, "/export"))))
		return m, nil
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
	case "close":
		return m.handleClose()
	case "open":
		return m.handleOpen(parts)
	case "stop", "cancel":
		return m.handleStop()
	case "project":
		return m.handleProject(text)
	case "start":
		return m.handleStart()
	case "connect":
		return m.handleConnect(parts)
	case "remember":
		return m.handleRemember()
	case "status", "usage", "state":
		m.openInfo(slices.Index(infoTabs, strings.ToUpper(command[:1])+command[1:]))
		return m, nil
	case "help":
		return m.handleHelp()
	case "model", "models", "providers":
		return m.handleModel(command, parts)
	case "skill", "skills":
		return m.handleSkill(parts)
	case "plugins", "plugin":
		return m, m.pluginsCommand(parts)
	case "mcp", "mcps":
		return m, m.mcpCommand(text)
	case "worktree", "worktrees":
		return m, m.handleWorktree(text)
	case "schedule", "schedules":
		m.handleSchedule(text)
		return m, nil
	case "shortcut", "shortcuts":
		m.handleShortcut(text)
		return m, nil
	case "windows":
		m.showWindows()
		return m, nil
	case "shells", "shell":
		if len(parts) > 2 {
			_, rest, _ := strings.Cut(text, parts[0])
			_, words, _ := strings.Cut(rest, parts[1])
			m.typeIntoShell(parts[1], strings.TrimSpace(words))
			return m, nil
		}
		m.shellsMenu()
		return m, nil
	default:
		return m.handleUnknown(command)
	}
}

// handleContext handles /context.
func (m *model) handleContext() (*model, tea.Cmd) {
	body := fmt.Sprintf("Workspace: %s\nModel: %s\nSaved messages in context: %d", m.root, m.modelName, len(m.messages))
	if m.sessionPlan != "" {
		body += "\nLocked blueprint is included."
	}
	if m.lastPromptTokens > 0 {
		body += fmt.Sprintf("\nLast reported prompt: %d tokens", m.lastPromptTokens)
	}
	body += "\n\nWhat is sent with every request (about, at 4 characters a token):\n" + strings.Join(m.contextCosts(), "\n")
	m.addBlock("notice", "Context", body)
	return m, nil
}

// contextCosts says how much of every request Mr. Code's own tools, each
// connected MCP server, the skills list and each skill turned on take.
func (m *model) contextCosts() []string {
	size := func(tools []agent.Tool) int {
		n := 0
		for _, t := range tools {
			if t == nil {
				continue
			}
			spec, _ := json.Marshal(t.Spec())
			n += len(spec)
		}
		return n
	}
	line := func(label string, bytes int) string {
		return fmt.Sprintf("  %-34s %7d tokens", label, (bytes+3)/4)
	}
	var lines []string
	if m.agent != nil && m.agent.Tools != nil {
		var own []agent.Tool
		for _, spec := range m.agent.Tools.Specs() {
			own = append(own, m.agent.Tools.Lookup(spec.Name))
		}
		lines = append(lines, line(fmt.Sprintf("Mr. Code's own tools (%d)", len(own)), size(own)))
	}
	for _, name := range slices.Sorted(maps.Keys(m.mcpClients)) {
		tools := m.mcpClients[name].tools
		lines = append(lines, line(fmt.Sprintf("MCP %s (%d %s)", name, len(tools), plural(len(tools), "tool")), size(tools)))
	}
	if catalog := m.skillCatalog(); catalog != "" {
		lines = append(lines, line("The list of skills", len(catalog)))
	}
	for _, skill := range m.activeSkills {
		name, _, _ := strings.Cut(strings.TrimSpace(skill), "\n")
		lines = append(lines, line("Skill on: "+ansi.Truncate(name, 24, "…"), len(skill)))
	}
	if len(m.mcpClients) == 0 {
		lines = append(lines, "  No MCP server is connected now.")
	}
	return lines
}

// permissionFacts says where reads reach and how commands run.
func (m *model) permissionFacts() (*model, tea.Cmd) {
	body := "The open project is " + m.root + ". Another folder is read or changed only by your permission level or your yes, and undo covers the open project only.\nMCP tool calls ask below trusted."
	body += "\nWebsites open in Mr. Code's own browser window. Your own browser, your screen, mouse and keyboard, and a command outside the sandbox wait for your yes below trusted; \"this session\" or \"always\" in the card covers the next ones. At trusted every step goes ahead, and commands run outside the sandbox."
	body += "\nPermission level: " + permissionLabel(m.permissionMode) + "."
	if m.project != nil && m.project.SandboxImage != "" {
		body += "\nShell commands and a plan's checks run in the Docker image " + m.project.SandboxImage + ", without network access."
	} else {
		body += "\nShell commands run with your OS account's permissions, inside the sandbox where this system has one, and outside it at trusted."
	}
	if hidden := tools.IgnoredPaths(m.root); len(hidden) > 0 && !m.launch {
		body += "\nKept private by " + tools.IgnoreFile + " (never read, listed or searched"
		if tools.HeldHere() == tools.SandboxNone {
			body += "; with no sandbox on this system, a command could still read them"
		} else {
			body += ", and commands cannot read them"
		}
		body += "): " + strings.Join(hidden, ", ")
	} else if !m.launch {
		body += "\nAdd a " + tools.IgnoreFile + " (gitignore syntax) to keep files private from the model and its commands."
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
	if len(parts) == 1 {
		m.pasteMenu()
		return m, nil
	}
	index := 0
	fmt.Sscanf(parts[1], "%d", &index)
	m.addBlock("notice", "Pasted text", m.openPaste(index-1))
	return m, nil
}

// handleStop handles /stop.
func (m *model) handleStop() (*model, tea.Cmd) {
	if m.cancelTurn != nil {
		m.cancelTurn()
		m.cancelRequested = true
		m.status = "Cancelling · Ctrl+C exits"
	} else {
		m.addBlock("notice", "Stop", "Nothing is running.")
	}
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
		m.addBlock("notice", "Update installed", "/restart opens the new version, on this same chat.")
		return m, nil
	}
	if m.updateInstalling {
		m.addBlock("notice", "Update", "An update is already installing.")
		return m, nil
	}
	if len(parts) == 2 && parts[1] == "later" {
		if m.updateVersion == "" {
			m.addBlock("notice", "Update", "No newer version is waiting. /update looks for one.")
			return m, nil
		}
		m.addBlock("notice", "Update put off", m.updateVersion+" is not shown again; the next version is. /update brings it back."+notKept(writeSetting("update-later", []byte(m.updateVersion))))
		m.updatePutOff, m.updateVersion = m.updateVersion, ""
		return m, nil
	}
	if len(parts) == 1 && m.updateVersion != "" {
		m.installMenu()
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
	if executable, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(executable); err == nil {
			executable = resolved
		}
		if manager := packageManager(executable); manager != "" {
			m.addBlock("notice", "Update", "Mr. Code was installed with "+manager+". Quit Mr. Code and run that, so it keeps track of the new version.")
			return m, nil
		}
	}
	m.updateInstalling = true
	return m, func() tea.Msg {
		output, err := installUpdate()
		return updateInstalledMsg{err: err, output: output}
	}
}

// handleResume handles /sessions, and /resume, its older name.
func (m *model) handleResume(command string, parts []string) (*model, tea.Cmd) {
	if len(parts) > 1 && parts[1] == "delete" {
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
	if len(parts) > 1 {
		if len(parts) != 2 {
			m.addBlock("notice", "Resume", "Use /sessions, /sessions latest, or /sessions <session ID>.")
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
		return m, tea.Batch(m.refreshLimits(), m.askToGoOn())
	}
	sessions, err := m.savedSessions()
	if err != nil || len(sessions) == 0 && len(everyProject()) == 0 {
		body := "Your conversations will appear here after you send a message."
		if err != nil {
			body = err.Error()
		}
		m.addBlock("notice", "Sessions", body)
		return m, nil
	}
	m.resumeMenu(sessions)
	return m, nil
}

// handleRewind handles /rewind.
func (m *model) handleRewind(parts []string) (*model, tea.Cmd) {
	if m.busy || m.working {
		m.waitsForWork("rewind")
		return m, nil
	}
	switch {
	case len(parts) == 2 && parts[1] == "chat":
		for i := len(m.messages) - 1; i >= 0; i-- {
			if m.messages[i].Role != "user" || m.messages[i].Note {
				continue
			}
			if i == 0 {
				m.addBlock("notice", "Rewind chat", "Use /clear to start over. The saved session remains on disk.")
				return m, nil
			}
			draft := m.messages[i].Content
			path := m.sessionPath
			m.newChatTalks(path)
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
		m.rewindMenu(false)
	default:
		m.rewindChoices()
	}
	return m, nil
}

// handleHandoffImport handles /handoff and /import.
func (m *model) handleHandoffImport(command, text string) (*model, tea.Cmd) {
	if command != "handoff" && (m.busy || m.working) {
		m.waitsForWork(command)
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
	if arg == "chats" {
		m.importChatsMenu()
		return m, nil
	}
	if from, ok := strings.CutPrefix(arg, "chats "); ok {
		m.addBlock("notice", "Import chats", m.importExported(strings.Trim(strings.TrimSpace(from), `"'`)))
		return m, nil
	}
	if arg == "" {
		// Mr. Code's own setup, and what other agents have that he can bring in.
		home, _ := os.UserHomeDir()
		configDir, _ := os.UserConfigDir()
		var found []string
		if !m.launch {
			for _, rel := range tools.OtherRules(m.root) {
				found = append(found, rel+": another agent's file, read as notes; each plan quotes the rules you agree to")
			}
		}
		shared := sharedMCP()
		if len(shared) > 0 {
			found = append(found, "MCP servers · "+tasksWordAs(len(shared), "server")+" in "+mcpFile()+", connected in every project unless you set one apart")
		}
		if servers := discoverMCP(m.root, home, configDir); len(servers) > 0 {
			from := map[string]int{}
			for name, server := range servers {
				if _, own := shared[name]; own {
					continue
				}
				switch {
				case server.plugin != "":
					from["from the plugins you installed"]++
				case server.foreign:
					from["in "+agentOf(server.source)+"'s settings"]++
				default:
					from["in this project's .mrcode/mcp.json"]++
				}
			}
			if len(from) > 0 {
				found = append(found, "More MCP servers · "+countsLine(from)+". Other agents' come in when you pick them: /mcp, then Bring in from other agents")
			}
		}
		if paths, done, err := m.findSkills(); err == nil {
			if len(paths) > 0 {
				from := map[string]int{}
				for _, location := range paths {
					switch where, _ := strings.CutPrefix(location.source, "device "); {
					case location.plugin != "":
						from["from the plugins you installed"]++
					case location.source == ownSource:
						from["that come with Mr. Code"]++
					case where == "device":
						from["you added"]++
					case strings.HasPrefix(where, "project"):
						from["in this project"]++
					default:
						from["from "+where]++
					}
				}
				found = append(found, "Skills · "+countsLine(from)+". The model loads one when a task calls for it")
			}
			done()
		}
		if others := m.otherAgentsSkills(); len(others) > 0 {
			from := map[string]int{}
			for _, s := range others {
				from["in "+s.agent+"'s folders"]++
			}
			found = append(found, "Other agents' skills · "+countsLine(from)+". Mr. Code reads them there; /skills can copy them into his own folder")
		}
		if !m.launch {
			from := map[string]int{}
			for _, c := range findForeignChats(m.root, home) {
				from[c.Agent]++
			}
			if len(from) > 0 {
				found = append(found, "Chats from other agents in this folder · "+countsLine(from)+". /import chats brings them in whole, and recaps them in one")
			} else {
				found = append(found, "Chats from other agents · none kept for this folder by Claude Code, Codex or OpenCode. A chat exported from any agent comes in with /import chats <file>; /import chats shows how to export one")
			}
		}
		if len(found) == 0 {
			found = append(found, "Nothing found here yet.")
		}
		m.addBlock("notice", "What Mr. Code can already use here", strings.Join(found, "\n")+"\n\nMr. Code's own servers, skills and plugins are in "+mrcodeHome()+". /import <file> opens a Mr. Code handoff file.")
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
			m.addBlock("notice", "Project's own files", err.Error())
			return m, nil
		}
		m.projectTrusted = true
		m.addBlock("notice", "Project's own files", "This project's own files are in use: its hooks and skills now, its rules files from the next turn. Each plan quotes the rules you agree to.")
	case "no":
		if err := m.setTrust(false); err != nil {
			m.addBlock("notice", "Project's own files", err.Error())
			return m, nil
		}
		m.projectTrusted = false
		m.addBlock("notice", "Project's own files", "This project's own rules files and hooks are not used, and its skills are not offered to the models; /skills use still turns one on. /trust to change.")
	default:
		m.trustMenu()
	}
	return m, nil
}

// handleAuto handles /auto.
func (m *model) handleAuto(parts []string) (*model, tea.Cmd) {
	arg, said := "", ""
	if len(parts) > 1 {
		arg = strings.ToLower(parts[1])
	}
	switch arg {
	case "auto", "on", "yes", "true":
		m.permissionMode = "auto"
		said = "Mr. Code goes ahead without asking. These still ask: " + autoStillAsks + ". What you never allow stays so."
	case "edits":
		m.permissionMode = "edits"
		said = "File changes go ahead without asking; commands and everything else still ask. What you never allow stays so."
	case "trusted":
		m.permissionMode = "trusted"
		said = "Trusted: steps go ahead without asking, and commands run with your whole account, outside the sandbox. What you never allow, your restrictions, weaker tests and a key left behind still stop or ask."
	case "ask", "off", "no", "false":
		m.permissionMode = ""
		said = "Every change and command asks you again."
	default:
		m.permissionsMenu()
		return m, nil
	}
	m.addBlock("notice", "Permissions", said+m.saveLevel())
	return m, nil
}

// handleRules handles /rules.
func (m *model) handleRules(parts []string) (*model, tea.Cmd) {
	if len(parts) == 1 {
		m.rulesMenu()
		return m, nil
	}
	// "run command" and the like are one name in two words.
	if len(parts) >= 5 && normalizeTool(parts[2]+" "+parts[3]) != strings.ToLower(parts[2]+" "+parts[3]) || len(parts) >= 5 && slices.Contains([]string{"run command", "edit file", "read folder"}, strings.ToLower(parts[2]+" "+parts[3])) {
		parts = append([]string{parts[0], parts[1], parts[2] + " " + parts[3]}, parts[4:]...)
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
		action, pattern := "allow", parts[3:]
		if last := pattern[len(pattern)-1]; len(pattern) > 1 && (last == "allow" || last == "deny") {
			action, pattern = last, pattern[:len(pattern)-1]
		}
		if err := m.addRule(normalizeTool(parts[2]), strings.Join(pattern, " "), action); err != nil {
			m.addBlock("notice", "Rule not saved", err.Error())
		} else {
			m.addBlock("notice", "Rule added", normalizeTool(parts[2])+" · "+strings.Join(pattern, " ")+" → "+action)
		}
		return m, nil
	}
	m.addBlock("notice", "Approval rules", "Use /rules to view, /rules add <tool> <pattern> <allow|deny>, /rules remove <tool> <pattern>.")
	return m, nil
}

// handleFork handles /fork.
func (m *model) handleFork() (*model, tea.Cmd) {
	if m.busy || m.working {
		m.waitsForWork("fork")
		return m, nil
	}
	if err := m.saveSession(m.messages); err != nil {
		m.addBlock("notice", "Fork failed", err.Error())
		return m, nil
	}
	oldPath := m.sessionPath
	m.newChatTalks(oldPath)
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
	if m.sessionPath == "" && len(m.messages) > 0 && !m.busy {
		// A copy just made by /fork is kept first, so the name has a place.
		if err := m.saveSession(m.messages); err != nil {
			m.addBlock("notice", "Rename", "Not saved: "+err.Error())
			return m, nil
		}
	}
	if m.sessionPath == "" {
		m.addBlock("notice", "Rename", "This chat is not saved yet. Send a message first, then name it.")
		return m, nil
	}
	if err := writeState(strings.TrimSuffix(m.sessionPath, ".json")+".name", []byte(name+"\nowner"), false); err != nil {
		m.addBlock("notice", "Rename", "Not saved: "+err.Error())
		return m, nil
	}
	m.addBlock("notice", "Session renamed", name)
	return m, nil
}

// handleTodo handles /todo.
func (m *model) handleTodo() (*model, tea.Cmd) {
	// With a plan open, its tasks are the task list.
	if m.blueprintLocked {
		m.refreshBoard(context.Background())
		if m.board.Total > 0 {
			m.addBlock("notice", "Task list", strings.Join(m.boardView(m.board, max(40, m.width-4)), "\n"))
			return m, nil
		}
	}
	m.addBlock("notice", "Task list", "No task list yet. Say what you want. Once you approve a plan, its tasks are the list.")
	return m, nil
}

// handleMemory handles /memory.
func (m *model) handleMemory(text string) (*model, tea.Cmd) {
	action := strings.TrimSpace(strings.TrimPrefix(text, "/memory"))
	if action == "" {
		m.memoryMenu()
		return m, nil
	}
	if action == "show" {
		notes := m.projectNotes()
		if notes == "" {
			m.addBlock("notice", "Memory", "No notes for this project yet. /memory add <note> saves one in the project's MRCODE.md; the model reads your notes every turn.")
			return m, nil
		}
		m.addBlock("notice", "Memory", notes)
		return m, nil
	}
	if strings.HasPrefix(action, "add ") {
		entry := strings.TrimPrefix(action, "add ")
		if m.launch {
			m.addBlock("notice", "Memory", "No project is open; notes belong to a project. Open it first, or put guidance for every project in your instructions (/instructions).")
			return m, nil
		}
		if err := m.saveRecord("", fmt.Sprintf("%s (%s)", entry, time.Now().Local().Format("2006-01-02 15:04"))); err != nil {
			m.addBlock("notice", "Memory", "MRCODE.md could not be written: "+err.Error())
			return m, nil
		}
		m.addBlock("notice", "Memory saved", entry+"\nKept in the project's MRCODE.md, in Mr. Code's record. The model reads it from the next message on.")
		return m, nil
	}
	m.addBlock("notice", "Memory", "/memory shows your notes for this project; /memory add <note> saves one in its MRCODE.md. The model reads them every turn.")
	return m, nil
}

// handleSettings handles /settings.
// takeSettings takes in what another window saved.
func (m *model) takeSettings() {
	if settingsTime().Equal(settingsRead) {
		return
	}
	if said := loadSettings(); said != "" {
		m.addBlock("notice", "Settings", said)
	}
	if m.project != nil {
		m.project.AutoBackground = time.Duration(backgroundMinutes) * time.Minute
	}
}

func (m *model) handleSettings(parts []string) (*model, tea.Cmd) {
	if !m.busy && !m.working {
		m.takeSettings()
	}
	if len(parts) == 1 {
		m.settingsMenu()
		return m, nil
	}
	if len(parts) == 3 {
		if m.busy || m.working {
			m.waitsForWork("settings")
			return m, nil
		}
		value, err := strconv.Atoi(parts[2])
		if parts[2] == "default" {
			if s := findSetting(parts[1]); s != nil {
				value, err = s.start, nil
			} else {
				err = errors.New("There is no setting named " + parts[1] + ". /settings lists them.")
			}
		} else if err != nil {
			err = errors.New("A setting takes a whole number, or the word default.")
		}
		if err == nil {
			err = setSetting(parts[1], value)
		}
		if err == nil && parts[2] == "default" {
			delete(chosen, parts[1])
		}
		if err == nil {
			err = saveSettings()
			if m.project != nil {
				m.project.AutoBackground = time.Duration(backgroundMinutes) * time.Minute
			}
		}
		if err != nil {
			m.addBlock("notice", "Settings", err.Error())
		} else {
			m.addBlock("notice", "Settings", fmt.Sprintf("%s = %d, kept for every project.", parts[1], value))
		}
		return m, nil
	}
	m.addBlock("notice", "Settings", "Use /settings to see them all, /settings <name> <value> to change one, /settings <name> default to go back.")
	return m, nil
}

// handleActivity handles /activity.
func (m *model) handleActivity(text string) (*model, tea.Cmd) {
	mode := strings.TrimSpace(strings.TrimPrefix(text, "/activity"))
	if mode == "" {
		m.activityMenu()
		return m, nil
	}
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
	m.addBlock("notice", "Tool activity", "Mode: "+current+" · /activity to change\nClick a row to expand it. Ctrl+Up/Down selects a row; Ctrl+O expands it.")
	return m, nil
}

// handleTheme handles /theme.
func (m *model) handleTheme(text string) (*model, tea.Cmd) {
	name := strings.TrimSpace(strings.TrimPrefix(text, "/theme"))
	if name == "" {
		m.themeMenu()
		return m, nil
	}
	message := m.applyTheme(name)
	if path := themePath(); name == m.themeName && path != "" {
		if err := writeState(path, []byte(name), false); err != nil {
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
		m.mouseMenu()
		return m, nil
	case "on":
		m.mouseOn = true
	case "off":
		m.mouseOn = false
	default:
		m.mouseMenu()
		return m, nil
	}
	value := "off"
	if m.mouseOn {
		value = "on"
	}
	kept := notKept(writeSetting("mouse", []byte(value)))
	if m.mouseOn {
		m.addBlock("notice", "Mouse", "On. Drag across visible text and release to copy. Click a tool to open it or click in the draft to move the cursor."+kept)
		return m, func() tea.Msg { return tea.EnableMouseCellMotion() }
	}
	m.addBlock("notice", "Mouse", "OFF — select and copy text natively. Scroll with PgUp/PgDn. /copy copies the last reply."+kept)
	return m, func() tea.Msg { return tea.DisableMouse() }
}

// handleTUI handles /tui.
func (m *model) handleTUI() (*model, tea.Cmd) {
	mode := "Scrollback"
	if startsInline(false, m.settingsDir()) {
		mode = "Fullscreen"
	}
	if err := writeSetting("tui-mode", []byte(mode)); err != nil {
		m.addBlock("notice", "Display mode", "Not changed: "+err.Error())
		return m, nil
	}
	m.addBlock("notice", "Display mode", mode+"\nApplied on next launch.")
	return m, nil
}

// handleHelper handles /helper.
func (m *model) handleHelper(parts []string) (*model, tea.Cmd) {
	if len(parts) < 3 {
		m.addBlock("notice", "Helper", "Use /helper <model-id> <task> to run one request with another model as Main. It works with the same team, plan and proof.")
		return m, nil
	}
	if m.busy || m.working {
		m.waitsForWork("helper")
		return m, nil
	}
	if m.noModel() {
		m.addBlock("notice", "Helper", "Connect a model first: /connect, then /model.")
		return m, nil
	}
	modelID := parts[1]
	task := strings.Join(parts[2:], " ")
	m.addBlock("notice", "Helper started", modelID+" · "+task)
	return m, m.startHelper(modelID, task)
}

// handleOrchestra handles /orchestra and /specialist.
func (m *model) handleOrchestra(command, text string, parts []string) (*model, tea.Cmd) {
	if m.busy || m.working || m.client == nil {
		m.addBlock("notice", "Team", "Finish the current turn and connect a provider before changing roles.")
		return m, nil
	}
	if command == "orchestra" && len(parts) == 1 || command == "specialist" && len(parts) == 2 {
		return m, m.pickModelFor(text)
	}
	previousCoder, previousSpecialists := m.coderModel, m.specialists
	var status string
	if command == "orchestra" {
		if len(parts) != 2 {
			m.addBlock("notice", "Team", "Use /orchestra <model-id> to set the Coder, /orchestra off to let Main make the edits, and /team to see the roles.")
			return m, nil
		}
		m.coderModel = parts[1]
		status = "Main: " + m.modelName + "\nCoder: " + m.coderModel + "\nMain plans with you; once you approve a plan, the Coder makes the edits and Mr. Code checks them." + m.memberGives(m.coderModel)
		if parts[1] == "off" {
			m.coderModel = ""
			status = "Main makes the edits again; no Coder."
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
			status = "Specialist " + parts[1] + " uses " + parts[2] + "." + m.memberGives(parts[2])
		}
	}
	if err := m.saveProvider(); err != nil {
		m.coderModel, m.specialists = previousCoder, previousSpecialists
		status = err.Error()
	}
	m.addBlock("notice", "Team", status)
	m.sayMissingMembers()
	return m, nil
}

// handleAdvisor handles /advisor, /judge, /team.
func (m *model) handleAdvisor(command, text string, parts []string) (*model, tea.Cmd) {
	if command == "team" && len(parts) == 2 && parts[1] == "solo" {
		if m.busy || m.working {
			m.waitsForWork("team solo")
			return m, nil
		}
		previousCoder, previousJudges, previousSpecialists := m.coderModel, m.judgeModels, m.specialists
		m.coderModel, m.judgeModels, m.specialists = "", nil, nil
		if err := m.saveProvider(); err != nil {
			m.coderModel, m.judgeModels, m.specialists = previousCoder, previousJudges, previousSpecialists
			m.addBlock("notice", "Team", err.Error())
		} else {
			m.addBlock("notice", "Team", m.modelName+" works alone: it plans, edits and runs the checks. /team builds a team again.")
		}
		return m, nil
	}
	if command == "team" {
		if len(parts) == 1 && m.client != nil {
			m.teamMenu()
			return m, nil
		}
		msg := "Main: " + m.modelName
		if m.coderModel != "" {
			msg = "Folder: " + m.root + "\nMain: " + m.modelName + "\nCoder: " + m.coderModel
		}
		for _, name := range slices.Sorted(maps.Keys(m.specialists)) {
			msg += "\nSpecialist " + name + ": " + m.specialists[name]
		}
		if len(m.judgeModels) == 0 {
			msg += "\nNo advisors. Add one with /advisor <model-id>: it reads the whole study, design and plan before you do, and the finished work before it is called finished."
		} else {
			for _, j := range m.judgeModels {
				msg += "\nAdvisor: " + j
			}
		}
		m.addBlock("notice", "Team", msg)
		return m, nil
	}
	// Advisors can change while the team works; Main asks whoever is set.
	if m.client == nil {
		m.addBlock("notice", "Connect a model first", "The team needs a model: /connect, then /model.")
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
	if (parts[1] == "remove" || parts[1] == "swap") && len(parts) == 2 {
		m.addBlock("notice", "Advisor", "Say which one: /advisor "+parts[1]+" <model>. "+map[bool]string{true: "There are no advisors now.", false: "Now: " + strings.Join(m.judgeModels, ", ") + "."}[len(m.judgeModels) == 0])
		return m, nil
	}
	if (parts[1] == "remove" || parts[1] == "swap") && len(parts) > 2 {
		at := slices.Index(m.judgeModels, parts[2])
		if at < 0 {
			m.addBlock("notice", "Advisor", parts[2]+" is not an advisor.")
			return m, nil
		}
		if parts[1] == "swap" && len(parts) == 3 {
			return m, m.pickModelFor("/advisor swap " + parts[2])
		}
		// A new list each time: the team may be reading the old one.
		previous, next := m.judgeModels, slices.Delete(slices.Clone(m.judgeModels), at, at+1)
		said, gives := "Removed "+parts[2]+".", ""
		if parts[1] == "swap" {
			if parts[3] == m.modelName || slices.Contains(next, parts[3]) {
				m.addBlock("notice", "Advisor", parts[3]+" is already on the team.")
				return m, nil
			}
			next = slices.Insert(next, at, parts[3])
			said = parts[3] + " takes the place of " + parts[2] + "."
			gives = m.memberGives(parts[3])
		}
		m.judgeModels = next
		if err := m.saveProvider(); err != nil {
			m.judgeModels = previous
			m.addBlock("notice", "Advisor", err.Error())
			return m, nil
		}
		m.addBlock("notice", "Advisor", said+" It holds from the next question to the advisors."+gives)
		return m, nil
	}
	if len(parts) > 2 {
		m.addBlock("notice", "Advisor", "One model at a time, by its ID: /advisor <model-id>. /team shows them to pick from.")
		return m, nil
	}
	modelID := parts[1]
	if m.modelName == "" {
		m.addBlock("notice", "Advisor", "Choose the main model first with /model <id>.")
		return m, nil
	}
	if modelID == m.modelName {
		m.addBlock("notice", "Advisor", "The advisor model must be different from the main model.")
		return m, nil
	}
	for _, existing := range m.judgeModels {
		if existing == modelID {
			m.addBlock("notice", "Advisor", modelID+" is already an advisor.")
			return m, nil
		}
	}
	previous := m.judgeModels
	m.judgeModels = append(slices.Clone(m.judgeModels), modelID)
	if err := m.saveProvider(); err != nil {
		m.judgeModels = previous
		m.addBlock("notice", "Advisor", err.Error())
		return m, nil
	}
	m.addBlock("notice", "Advisor", "Added advisor: "+modelID+m.memberGives(modelID))
	m.sayMissingMembers()
	return m, nil
}

// handleMode handles /mode.
func (m *model) handleMode(parts []string) (*model, tea.Cmd) {
	switch {
	case len(parts) == 1:
		m.modeMenu()
	case len(parts) == 2 && (parts[1] == "guided" || parts[1] == "developer"):
		if m.busy || m.working {
			m.waitsForWork("mode")
			return m, nil
		}
		if err := writeSetting("mode", []byte(parts[1])); err != nil {
			m.addBlock("notice", "Working mode", err.Error())
			return m, nil
		}
		m.guided = parts[1] == "guided"
		help := "Small orders are done right away; something to build gets a plan first. Use /discuss for read-only investigation."
		if m.guided {
			help = "Talk your idea through; no file changes. /mode developer opens small orders again. A plan you approve in its card is built in either mode."
		}
		m.addBlock("notice", "Working mode", help)
	default:
		m.modeMenu()
	}
	return m, nil
}

// handleProof handles /proof and /fresh.
func (m *model) handleProof(command, text string) (*model, tea.Cmd) {
	if command == "fresh" && (m.busy || m.working) {
		m.waitsForWork("fresh")
		return m, nil
	}
	// The one evaluator: the same answer the header and the cards read.
	if !m.blueprintLocked && command != "fresh" {
		m.addBlock("notice", "Proof", "No plan is approved yet. Describe what you want and approve the plan, or /lock to take a snapshot.")
		return m, nil
	}
	body := ""
	if m.blueprintLocked {
		board, err := m.evaluateSpec(context.Background(), m.readSpec())
		if err != nil {
			m.addBlock("notice", "Proof", err.Error())
			return m, nil
		}
		m.board = board
		body = strings.TrimSpace(board.Summary() + "\n\n" + board.Details)
	}
	if notes, _ := os.ReadFile(filepath.Join(m.stateDir, "jobs", m.sessionPlan, "notes")); len(notes) > 0 {
		body += "\n\nKept for the end:\n" + strings.TrimSpace(string(notes))
	}
	if command != "fresh" {
		if facts := m.learnedFacts(); len(facts) > 0 {
			body += "\n\nKept for next time:"
			for _, fact := range facts[max(0, len(facts)-5):] {
				body += "\n- " + fact.words()
			}
		}
		m.addBlock("notice", "Proof", body)
		return m, nil
	}
	note := strings.TrimSpace(strings.TrimPrefix(text, "/fresh"))
	if note == "" {
		note = m.freshNote()
	}
	if note == "" {
		m.addBlock("notice", "Fresh context", "Use /fresh <what to carry forward>. The old session stays on disk.")
		return m, nil
	}
	carried := strings.TrimSpace(note + "\n\n" + body)
	fresh := []provider.Message{{Role: "user", Content: "Context carried forward by the owner:\n" + carried}}
	previous := m.sessionPath
	m.newChatTalks("")
	m.sessionPath = ""
	if err := m.saveSession(fresh); err != nil {
		m.sessionPath = previous
		m.addBlock("notice", "Session could not be saved", err.Error())
		return m, nil
	}
	m.messages = fresh
	m.restoreTranscript()
	m.addBlock("notice", "Fresh context", carried)
	return m, nil
}

// freshNote is the note Mr. Code last asked for a fresh context with, in this chat.
func (m *model) freshNote() string {
	for _, message := range slices.Backward(m.messages) {
		for _, call := range slices.Backward(message.ToolCalls) {
			var a struct{ Note string }
			if call.Name == "fresh_start" && json.Unmarshal(call.Arguments, &a) == nil && strings.TrimSpace(a.Note) != "" {
				return strings.TrimSpace(a.Note)
			}
		}
	}
	return ""
}

// handleReview handles /review.
func (m *model) handleReview() (*model, tea.Cmd) {
	if m.busy || m.working {
		m.waitsForWork("review")
		return m, nil
	}
	if m.noModel() {
		m.addBlock("notice", "Review", "Connect a model first: /connect, then /model.")
		return m, nil
	}
	m.busy = true
	m.reviewing = true
	reviewModel := m.reviewModel
	if reviewModel == "" {
		reviewModel = m.modelName
	}
	m.status = "Waiting for review · " + reviewModel
	return m, m.runTurn("Review the current changes against " + m.reviewedAgainst() + ".\n- Each finding: the path and line, and what goes wrong.\n- What passed, from the recorded results. What nobody checked, said as that.")
}

// reviewedAgainst is what a review holds the changes to.
func (m *model) reviewedAgainst() string {
	if m.blueprintLocked {
		return "the approved plan and the project's instructions"
	}
	return "the owner's words here and the project's instructions"
}

// handleLock handles /lock and /unlock.
func (m *model) handleLock(command, text string) (*model, tea.Cmd) {
	if m.busy || m.working {
		m.waitsForWork(command)
		return m, nil
	}
	var err error
	if command == "unlock" {
		if _, _, _, open := m.openPlan(); !open {
			m.addBlock("notice", "Plan", "No plan is open.")
			return m, nil
		}
		guard, lockErr := m.lockWork()
		if lockErr != nil {
			m.addBlock("notice", "Blueprint", lockErr.Error())
			return m, nil
		}
		defer guard.Close()
		waited := m.changeFiled()
		if err = m.closePlan("unlocked by the owner"); err == nil {
			m.dropAnsweredCard()
			m.addBlock("notice", "Plan unlocked", "It is filed with its proof."+waited+" Describe the next work, or use /lock to lock a new plan.")
			return m, nil
		}
	} else {
		names := []string{"REQUIREMENTS.md", "DESIGN.md", "TASKS.md"}
		file := strings.TrimSpace(strings.TrimPrefix(text, "/lock"))
		var body []byte
		if file == "draft" {
			names = []string{"Reviewed draft"}
			if m.planReviewReady() && m.cardOutdated() {
				return m, nil
			}
			if m.planReviewReady() && m.specCard.Kind != "" {
				return m, m.approvePlanCard(false)
			}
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
		if err == nil && file == "draft" {
			err = m.approveSpec(body)
			if err == nil {
				m.addBlock("notice", "Blueprint locked", fmt.Sprintf("%s\n%s. /work (or just ask) starts the work; each task is ticked when its check passes, and the plan is proven when all pass together.", strings.Join(names, ", "), tasksWord(len(m.readSpec().Tasks))))
				return m, nil
			}
		} else if err == nil {
			// Files written by hand take the same road as a drafted plan:
			// the same checks, then the plan card.
			var draft string
			if draft, _, err = m.proposedBlueprint(string(body), true); onlyNoted(err) {
				err = nil // the owner wrote it
				if m.sessionPath == "" {
					err = m.saveSession(m.messages)
				}
				if err == nil {
					m.keepSent("plan", sentPiece{}) // the owner's own words are the latest
					err = m.keepDraft(draft)
				}
				if err == nil {
					return m, m.judgePlanFile(draft)
				}
			}
		}
	}
	m.addBlock("notice", "Blueprint", err.Error())
	return m, nil
}

// handleNew starts a fresh session here, or with a folder a new project:
// one command for both, as the owner asked.
func (m *model) handleNew(text string) (*model, tea.Cmd) {
	if m.busy || m.working {
		m.waitsForWork("new")
		return m, nil
	}
	folder := strings.TrimSpace(strings.TrimPrefix(text, "/new"))
	if folder == "" {
		m.newConversation()
		m.status = "New session; the last one is saved (/sessions)"
		m.addBlock("notice", "New session", "A fresh conversation in "+filepath.Base(m.root)+". The last one is saved: /sessions opens it. /new <folder> starts a new project instead.")
		m.updateTold = "" // a new session says it again
		if m.updateNews() == "" && m.stateDir != "" && os.Getenv("MRCODE_NO_UPDATE") == "" {
			return m, func() tea.Msg {
				news := checkUpdate(false)
				news.once = true // the window's own clock goes on
				return news
			}
		}
		return m, nil
	}
	home, _ := os.UserHomeDir()
	// A name alone is a folder beside the open project, or in the home folder.
	base := filepath.Dir(m.root)
	if m.launch {
		base = m.root
	}
	if strings.HasPrefix(folder, "~") {
		base = home
	}
	target := folderPath(base, folder)
	if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) && !homeRoot(target) {
		if err := os.MkdirAll(target, 0o755); err != nil {
			m.addBlock("notice", "New project", "Could not make "+target+": "+err.Error())
			return m, nil
		}
	}
	path, err := projectFolder(home, base, target)
	if err != nil {
		m.addBlock("notice", "New project", err.Error())
		return m, nil
	}
	if path == m.root {
		m.newConversation()
		m.addBlock("notice", "New session", "That is the project already open: a fresh conversation starts here.")
		return m, nil
	}
	m.nextProject, m.openSession = path, ""
	return m, tea.Quit
}

// handleProject handles /project.
func (m *model) handleProject(text string) (*model, tea.Cmd) {
	path := strings.TrimSpace(strings.TrimPrefix(text, "/project"))
	if path == "" {
		m.projectMenu()
		return m, nil
	}
	if m.busy || m.working {
		m.waitsForWork("project")
		return m, nil
	}
	home, _ := os.UserHomeDir()
	path, err := projectFolder(home, m.root, path)
	if err != nil {
		m.addBlock("notice", "Project", err.Error())
		return m, nil
	}
	if path == m.root {
		m.addBlock("notice", "Project", "That is the project already open. /tab new starts another chat here.")
		return m, nil
	}
	if !hasOwnerWords(m.messages) {
		m.nextProject = path
		return m, tea.Quit
	}
	carry := func(m *model) tea.Cmd {
		// The model is told whose choice this was, so it never moves back.
		messages := m.messages
		m.messages = append(slices.Clip(m.messages), provider.Message{Role: "user", Note: true, Content: agent.NotePrefix + "The owner opened " + path + " and brought this conversation there from " + m.root + ". The work goes on in " + path + ", whatever folder was agreed before. Open another project only when the owner asks from now on."})
		m.openGoesOn = m.launch // what was asked at home goes on there
		name, err := m.carryToProject(path, false)
		if err != nil {
			m.messages, m.openGoesOn = messages, false // it did not happen
			m.addBlock("notice", "Project", "Could not open "+path+": "+err.Error())
			return nil
		}
		m.openSession, m.nextProject = name, path
		return tea.Quit
	}
	// From the home folder the conversation moves with you, the same as when
	// Mr. Code opens the project itself. Between projects the owner says.
	if m.launch {
		return m, carry(m)
	}
	m.openMenu("Open "+path, []menuItem{
		{label: "Bring this chat along", detail: "with a plan still waiting for you", pick: carry},
		{label: "Leave this chat here", detail: "it stays saved in " + filepath.Base(m.root), pick: func(m *model) tea.Cmd {
			m.nextProject = path
			return tea.Quit
		}},
	})
	return m, nil
}

// handleConnect handles /connect.
func (m *model) handleConnect(parts []string) (*model, tea.Cmd) {
	if m.busy || m.working || m.switching {
		m.waitsForWork("connect")
		return m, nil
	}
	kind := "custom"
	if len(parts) > 1 {
		kind = strings.ToLower(parts[1])
	}
	if len(parts) == 3 && kind == "openrouter" && parts[2] == "browser" {
		openPage(openRouterKeys)
	} else if len(parts) > 2 {
		m.addBlock("notice", "Providers", "Use /providers to see supported shortcuts.")
		return m, nil
	}
	return m, m.startConnection(kind, true)
}

// handleRemember handles /remember.
func (m *model) handleRemember() (*model, tea.Cmd) {
	if m.client == nil || m.switching {
		m.addBlock("notice", "Provider", "Connect a provider first.")
		return m, nil
	}
	if m.apiKey == "" {
		m.addBlock("notice", "Provider", "The endpoint and model are saved separately. There is no credential to remember.")
		return m, nil
	}
	return m, m.keepKey()
}

type keySavedMsg struct{ err error }

// keepKey saves the connected key in the system credential store for every
// project: under its endpoint, and as the default for a new project.
func (m *model) keepKey() tea.Cmd {
	return keepProviderKey(providerProfile{BaseURL: m.baseURL, Model: m.modelName, Key: m.apiKey, Protocol: m.protocol}, true)
}

// keepProviderKey saves a key under its endpoint, and with first as the one a
// new project starts with.
func keepProviderKey(saved providerProfile, first bool) tea.Cmd {
	return func() tea.Msg {
		_, err := providerKeychain(sharedProviderDir(endpointName(saved.BaseURL)), &saved)
		if err == nil && first {
			_, err = providerKeychain(sharedProviderDir("default"), &saved)
		}
		return keySavedMsg{err}
	}
}

// statusRows is the Status tab: what Mr. Code talks to and which release;
// the terminal and the phone draw it.
func (m *model) statusRows() [][2]string {
	endpoint, _ := url.Parse(m.baseURL)
	host := ""
	if endpoint != nil {
		host = endpoint.Host
	}
	release := version
	reviewModel := m.reviewModel
	if reviewModel == "" {
		reviewModel = m.modelName
	}
	api := errorStyle.Render("● " + m.apiStatus)
	if m.apiStatus == "Connected" {
		api = successStyle.Render("● Connected")
	} else if m.apiStatus == "" || strings.HasPrefix(m.apiStatus, "Checking") {
		api = warningStyle.Render("● Checking")
	}
	if m.updateVersion != "" {
		release = version + "  " + warningStyle.Render("update "+m.updateVersion+" available · /update")
	}
	rows := [][2]string{{"Mr. Code", release}, {"API", api}, {"Provider", host}, {"Model", accentBold.Render(m.modelName)}}
	if serving := m.servingModel(m.modelName); serving != m.modelName {
		rows = append(rows, [2]string{"Answering now", accentStyle.Render(serving)})
	}
	rows = append(rows, [2]string{"Review model", reviewModel})
	for i, entry := range m.backupList {
		line := entry.name() + " · " + hostOf(entry.BaseURL)
		if len(entry.members()) == 0 {
			line += " · off"
		}
		rows = append(rows, [2]string{fmt.Sprintf("Backup %d", i+1), line})
	}
	if len(m.modelCatalog) > 0 && !m.catalogUpdated.IsZero() {
		rows = append(rows, [2]string{"Models", fmt.Sprintf("%d · updated %s", len(m.modelCatalog), m.catalogUpdated.Local().Format("15:04"))})
	}
	return rows
}

// usageRows is the Usage tab: what this chat spent and used, with a meter
// where there is a limit to measure against; the terminal and the phone draw it.
func (m *model) usageRows() [][2]string {
	var rows [][2]string
	if cost, est := m.spendLine(); cost != "" {
		if est {
			cost += dimStyle.Render("  estimated from the price list")
		}
		rows = append(rows, [2]string{"Spent", level(m.spendShare()).Bold(true).Render(cost)})
		if m.spend != nil {
			m.spend.mu.Lock()
			spent, limit := m.spend.chatSpent, float64(spendLimitChat)
			if spendLimitPlan > 0 && m.spend.plan != "" {
				spent, limit = m.spend.planSpent, float64(spendLimitPlan)
			}
			total, models := m.spend.chatSpent, maps.Clone(m.spend.models)
			m.spend.mu.Unlock()
			if limit > 0 {
				rows = append(rows, [2]string{"Of the limit", meter(spent / limit)})
			}
			var lines []string
			for _, name := range m.spend.ranked() {
				lines = append(lines, bar(models[name]/max(total, 1e-9), toolStyle)+"  "+money(models[name])+"  "+dimStyle.Render(name))
			}
			rows = append(rows, [2]string{"Each model", strings.Join(lines, "\n")})
		}
	}
	if limit := m.contextLimits[m.modelName]; limit > 0 && m.lastPromptTokens > 0 {
		rows = append(rows, [2]string{"Context", meter(float64(m.lastPromptTokens)/float64(limit)) + "  " + thousands(m.lastPromptTokens) + " of " + thousands(limit) + dimStyle.Render(" tokens")})
	}
	rows = append(rows, [2]string{"Tokens", thousands(m.promptTokens) + " in · " + thousands(m.outputTokens) + " out" + dimStyle.Render(" this run")})
	if m.cachedPromptTokens > 0 || m.cacheWriteTokens > 0 {
		rows = append(rows, [2]string{"Prompt cache", thousands(m.cachedPromptTokens) + " read · " + thousands(m.cacheWriteTokens) + " written" + dimStyle.Render(" this run")})
	}
	if m.lastCachedPromptTokens > 0 {
		rows = append(rows, [2]string{"Latest reply", "reused " + thousands(m.lastCachedPromptTokens) + " cached input tokens"})
	}
	return rows
}

// handleHelp handles /help.
func (m *model) handleHelp() (*model, tea.Cmd) {
	var lines []string
	for _, c := range slashCommands {
		lines = append(lines, fmt.Sprintf("/%-10s %s", c.Name, c.Description))
	}
	m.addBlock("notice", "Commands", howItWorks+"\n\n"+strings.Join(lines, "\n")+"\n\nEnter sends · Ctrl+J adds a line · Ctrl+C cancels/quits · PgUp/PgDn scroll · Ctrl+L latest · Ctrl+B a running command to the background · Ctrl+R try a busy provider again now")
	return m, nil
}

// handleModel handles /model, /models, /providers.
func (m *model) handleModel(command string, parts []string) (*model, tea.Cmd) {
	if command == "providers" || len(parts) == 1 {
		if m.busy || m.working || m.switching {
			m.waitsForWork(command)
			return m, nil
		}
		return m, m.enterPicker(1)
	}
	if len(parts) >= 2 && parts[1] == "review" {
		if len(parts) != 3 || m.client == nil || m.busy || m.switching {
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
		if m.busy || m.working || m.switching {
			m.waitsForWork(command)
			return m, nil
		}
		m.selectModel(parts[1])
	} else {
		filter := ""
		if len(parts) > 2 {
			if parts = parts[1:]; parts[0] == "list" {
				parts = parts[1:]
			}
			filter = strings.ToLower(strings.Join(parts, " "))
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
	if len(parts) == 1 || parts[1] == "browse" {
		m.skillsMenu()
		return m, nil
	}
	body, err := m.skills(parts)
	if err != nil {
		body = err.Error()
	}
	m.addBlock("notice", "Skills", body)
	return m, nil
}

// changeFiled says that a change still waiting is filed with the plan it was for.
func (m *model) changeFiled() string {
	if draft, _ := m.ownDraft(); draft == "" || !fileReadable(draft) {
		return ""
	}
	return " The change that waited for your answer is filed with it."
}

// dropAnsweredCard takes a card off the screen once nothing waits behind it.
func (m *model) dropAnsweredCard() {
	if !m.draftWaits() {
		m.draftReady, m.specReview, m.specCard = false, false, nil
	}
}

// handleClose files the plan when the owner has judged the tasks no command
// can check. Checked tasks must have passed the final proof first.
func (m *model) handleClose() (*model, tea.Cmd) {
	if m.busy || m.working {
		m.waitsForWork("close")
		return m, nil
	}
	plan := m.readSpec()
	if plan.ID == "" {
		m.addBlock("notice", "Plan", "No plan is open.")
		return m, nil
	}
	board, err := m.evaluateSpec(context.Background(), plan)
	if err != nil {
		m.addBlock("notice", "Plan", err.Error())
		return m, nil
	}
	if board.Pending {
		m.addBlock("notice", "Plan", "Not every check has passed yet: "+board.Summary()+"\nUse /work to continue, or /unlock to file the plan unfinished.")
		return m, nil
	}
	if board.Open != "" {
		m.addBlock("notice", "Plan", "Still unverified: "+board.Open+". Use /work to continue, or /unlock to file unfinished.")
		return m, nil
	}
	guard, err := m.lockWork()
	if err != nil {
		m.addBlock("notice", "Plan", err.Error())
		return m, nil
	}
	defer guard.Close()
	waited := m.changeFiled()
	if err := m.closePlan("closed by the owner after judging"); err != nil {
		m.addBlock("notice", "Plan", err.Error())
		return m, nil
	}
	m.dropAnsweredCard()
	m.addBlock("notice", "Plan closed", "Filed with its proof and your judgment."+waited+" Describe the next work whenever you like.")
	return m, nil
}

// howItWorks is the journey in short, for someone using Mr. Code for the
// first time.
const howItWorks = `How it works
  1. Talk in your own words. Mr. Code reads the project and answers.
  2. Ask for something small (move, delete, fix a line, look something up) and it is done. Ask for something to build and Mr. Code says back what he understood, studies it and talks it through with you, draws the map and design, and only then writes a plan with tasks and a check for each.
  3. The study, the design and the plan each open in a card: approve it, or say what to change. The study ends with what he recommends. Then, apart from it, he proposes which plan it needs and you choose: a full plan (requirements, design, tasks), a fix (what was found, where it is, only those lines), or open, going on together with no plan. /plan skip goes straight to the plan; /plan cancel drops what waits and the way to a plan; a study you closed stays. After the plan, the work starts; tasks tick off as their checks pass.
  4. When every check passes together, the plan is proven and closed.
  Type while it works: your message reaches it at the next step.
  Esc stops at any time. /work continues; -c (or /sessions) picks up where you left off.

Subagents
  Mr. Code works as one team on the same plan: Main talks with you and leads;
  advisors (/advisor) read the whole study, design and plan before you do, and
  the finished work before it is called finished;
  a Coder (/orchestra) writes the code Main briefs; specialists (/specialist)
  answer what Main asks them. /team shows who is set. With none set, Main does it all.`

// countsLine writes counts by where things come from, the largest first.
func countsLine(from map[string]int) string {
	names := slices.SortedFunc(maps.Keys(from), func(a, b string) int { return cmp.Or(from[b]-from[a], strings.Compare(a, b)) })
	for i, name := range names {
		names[i] = fmt.Sprintf("%d %s", from[name], strings.TrimPrefix(name, "· "))
	}
	return strings.Join(names, ", ")
}
