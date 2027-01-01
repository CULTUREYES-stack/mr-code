package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	legal "github.com/CULTUREYES-stack/mr-code"
	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"
)

// headlessRetries is how often a run tries a failing provider again when the
// network_retries setting is left at 0.
const headlessRetries = 10

// headlessSilence is how many minutes a run waits on a provider that sends
// nothing at all, when the silence_minutes setting is left at 0.
const headlessSilence = 10

type cliOption struct {
	names   []string
	value   string
	help    string
	id      string
	missing string
	hidden  bool
}

// cliOptions is the one list of command-line flags and commands: the parser
// matches args against it and --help prints its visible entries.
var cliOptions = []cliOption{
	{names: []string{"run", "-p", "exec"}, help: `runs a task headlessly and prints the result.`, id: "headless"},
	{names: []string{"--exec"}, value: "TASK", help: `runs the task after it headlessly.`, id: "exec"},
	{names: []string{"-C", "--project"}, value: "FOLDER", help: `opens a workspace folder.`, id: "project", missing: "requires a project folder"},
	{names: []string{"-c", "--continue"}, help: `resumes the folder's last conversation.`, id: "continue"},
	{names: []string{"-r", "--resume"}, help: `picks a conversation to resume.`, id: "resume"},
	{names: []string{"--chat"}, value: "CHAT", help: `reopens the chat with this id.`, id: "chat"},
	{names: []string{"--inline"}, help: `keeps native terminal scrollback.`, id: "inline"},
	{names: []string{"--json"}, help: `emits JSON event lines with a headless run.`, id: "json"},
	{names: []string{"--trusted"}, help: `lets every step go ahead for this launch; commands run outside the sandbox.`, id: "trusted"},
	{names: []string{"--sandbox-image"}, value: "IMAGE", help: `runs commands and a plan's checks in a local Docker image without network access.`, id: "sandbox"},
	{names: []string{"--scheduled"}, value: "ID", help: `runs the schedule with this id.`, id: "scheduled", missing: "needs a schedule's id"},
	{names: []string{"--self-check"}, value: "NAME", help: `runs one self-check by name.`, id: "self-check", missing: "needs the name of a check"},
	{names: []string{"--editor"}, value: "CHAT", help: `opens the editor chat link.`, id: "editor"},
	{names: []string{"--demo"}, help: `shows him with no model.`, id: "demo"},
	{names: []string{"--demo-plain"}, help: `prints the demo with no model.`, id: "demo-plain"},
	{names: []string{"acp"}, help: `is what a code editor starts to show Mr. Code inside it (Agent Client Protocol).`, id: "acp"},
	{names: []string{"version", "--version", "-v"}, help: `prints the version.`, id: "version"},
	{names: []string{"help", "--help", "-h"}, help: `prints this help.`, id: "help"},
	{names: []string{"doctor"}, help: `looks at your setup.`, id: "doctor"},
	{names: []string{"verify"}, help: `tries him on this computer.`, id: "verify"},
	{names: []string{"update"}, help: `installs the newest version.`, id: "update"},
	{names: []string{"licenses"}, help: `prints the licenses.`, id: "licenses"},
	{names: []string{"mcp"}, help: `add|list|remove manages MCP servers; with no word it shows how.`, id: "mcp"},
	{names: []string{"uninstall"}, help: `removes the program and its schedules (--dry-run shows it, --purge takes chats, plans and settings too).`, id: "uninstall"},
	{names: []string{"--"}, id: "stop", hidden: true},
	{names: []string{"nod-daemon"}, id: "nod-daemon", hidden: true},
}

func run(args []string) error {
	var resume, inline, trusted, jsonOut, sessionPicker, doctor bool
	var sandboxImage, execTask, directory, chatID, editorChat string
	acp := false
	// headless is run, -p or exec: the task is the first argument after it
	// that is not one of Mr. Code's flags; -- stops the flags so the next
	// argument is the task whatever it says.
	headless := ""
	stopFlags := false
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if stopFlags || headless != "" && !strings.HasPrefix(arg, "-") {
			if execTask != "" {
				return fmt.Errorf("mrcode %s takes one task; put all of it in quotes: mrcode %s \"task\"", headless, headless)
			}
			execTask = arg
			continue
		}
		opt, value := -1, ""
		for k := range cliOptions {
			o := &cliOptions[k]
			for _, name := range o.names {
				if arg == name {
					opt = k
					if o.value != "" {
						if i+1 == len(args) {
							if o.missing != "" {
								return fmt.Errorf("%s %s", arg, o.missing)
							}
							return fmt.Errorf("%s needs a value", arg)
						}
						i++
						value = args[i]
					}
					break
				}
				if o.value != "" && strings.HasPrefix(name, "--") && strings.HasPrefix(arg, name+"=") {
					opt, value = k, strings.TrimPrefix(arg, name+"=")
					break
				}
			}
			if opt >= 0 {
				break
			}
		}
		if opt < 0 {
			if headless != "" && execTask == "" {
				// A dash-word that is not one of Mr. Code's flags is the task.
				execTask = arg
				continue
			}
			return fmt.Errorf("unknown command %q (try mrcode --help)", arg)
		}
		switch cliOptions[opt].id {
		case "version":
			fmt.Printf("mrcode %s\n", version)
			if tools.HasCopyleft() {
				fmt.Println("Built without -tags gotreesitter_no_copyleft: it holds grammars with licenses that bind whoever hands it out.")
			}
			return nil
		case "help":
			fmt.Println("Mr. Code — terminal coding agent\n\nUsage: mrcode [options] [command]")
			for _, o := range cliOptions {
				if o.hidden {
					continue
				}
				use := strings.Join(o.names, ", ")
				if o.value != "" {
					use += " " + o.value
				}
				fmt.Printf("  %-34s %s\n", use, o.help)
			}
			fmt.Print("A headless run exits 0 when done, 1 on an error or when the work needs you, 2 when a step needed approval, 3 when stopped, 4 when a study, design or plan waits for your approval, and 5 when the plan is not finished.\nUse /connect or set MR_CODE_MODEL, MR_CODE_BASE_URL and MR_CODE_API_KEY.\n")
			return nil
		case "licenses":
			fmt.Print(legal.License, "\n\n", legal.Notices)
			return nil
		case "update", "verify":
			if i+1 < len(args) {
				return fmt.Errorf("mrcode %s takes nothing after it", arg)
			}
			if cliOptions[opt].id == "update" {
				output, err := installUpdate()
				fmt.Print(output)
				return err
			}
			if directory != "" {
				if err := os.Chdir(directory); err != nil {
					return err
				}
			}
			return verify()
		case "self-check":
			return selfCheck(value)
		case "demo":
			return runDemo()
		case "demo-plain":
			return printDemo()
		case "doctor":
			doctor = true
		case "continue":
			resume = true
		case "resume":
			resume, sessionPicker = true, true
		case "headless":
			headless = arg
		case "exec":
			execTask = value
		case "json":
			jsonOut = true
		case "chat":
			chatID = value
		case "project":
			if value == "" {
				return fmt.Errorf("%s requires a project folder", arg)
			}
			directory = value
		case "inline":
			inline = true
		case "trusted":
			trusted = true
		case "acp":
			acp = true
		case "editor":
			editorChat = value
		case "sandbox":
			if value == "" {
				return fmt.Errorf("unknown command %q (try mrcode --help)", arg)
			}
			sandboxImage = value
		case "scheduled":
			root, task, scheduleTrusted, err := scheduledRun(value)
			if err != nil {
				return err
			}
			trusted = trusted || scheduleTrusted
			// The run writes its own log, on every system, starting with when
			// and what.
			if err := os.MkdirAll(filepath.Dir(scheduleLog(value)), 0o700); err == nil {
				if info, err := os.Stat(scheduleLog(value)); err == nil && info.Size() > 1<<20 {
					_ = os.Rename(scheduleLog(value), scheduleLog(value)+".1")
				}
				if log, err := os.OpenFile(scheduleLog(value), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
					os.Stdout, os.Stderr = log, log
				}
			}
			fmt.Printf("\n=== %s · %s\n", time.Now().Format(time.RFC3339), task)
			directory, execTask, headless = root, task, "run"
		case "mcp":
			if i != 1 {
				return fmt.Errorf("unknown command %q (try mrcode --help)", arg)
			}
			moveToHome()
			var ask func(string) (string, error)
			if term.IsTerminal(int(os.Stdin.Fd())) {
				ask = func(prompt string) (string, error) {
					fmt.Fprint(os.Stderr, prompt)
					value, err := term.ReadPassword(int(os.Stdin.Fd()))
					fmt.Fprintln(os.Stderr)
					return string(value), err
				}
			}
			out, err := mcpCLI(args[i+1:], ask)
			if out != "" {
				fmt.Println(out)
			}
			return err
		case "uninstall":
			if i != 1 {
				return fmt.Errorf("unknown command %q (try mrcode --help)", arg)
			}
			var dryRun, purge bool
			for _, a := range args[i+1:] {
				switch a {
				case "--dry-run":
					dryRun = true
				case "--purge":
					purge = true
				default:
					return fmt.Errorf("unknown uninstall option %q", a)
				}
			}
			return uninstall(dryRun, purge)
		case "nod-daemon":
			if i != 1 {
				return fmt.Errorf("unknown command %q (try mrcode --help)", arg)
			}
			return runNodDaemon(args[i+1:])
		case "stop":
			if headless != "" && execTask == "" {
				stopFlags = true
				continue
			}
			return fmt.Errorf("unknown command %q (try mrcode --help)", arg)
		default:
			return fmt.Errorf("unknown command %q (try mrcode --help)", arg)
		}
	}
	if headless != "" && execTask == "" {
		return fmt.Errorf("usage: mrcode %s \"task\"", headless)
	}
	if acp {
		if term.IsTerminal(int(os.Stdin.Fd())) {
			return errors.New("mrcode acp is started by your code editor, not by hand; the guide says how to set it (docs/usage.md, In your code editor)")
		}
		serveACP(os.Stdin, os.Stdout, startACPChat)
		return nil
	}
	if editorChat != "" && editor == nil {
		// Only the editor's lines go out this way; whatever else is printed
		// goes to the log.
		editor = newEditorLink(editorChat, resume, os.Stdout)
		os.Stdout, alertOut = os.Stderr, io.Discard
		go editor.read(os.Stdin)
		if !resume {
			carriedName = editorChat
		}
	}
	moveToHome()
	if err := putOwnSkills(); err != nil {
		fmt.Fprintln(os.Stderr, "Mr. Code's own skills could not be written:", err)
	}
	if !doctor && execTask == "" && editorChat == "" && (!term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd()))) {
		return errors.New("mrcode needs an interactive terminal; run it directly in your terminal, or use --exec=\"task\" for headless mode")
	}
	if directory != "" {
		if err := os.Chdir(directory); err != nil {
			return fmt.Errorf("open project folder: %w", err)
		}
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	m := model{streamQueue: make(chan tea.Msg, 128), spend: newSpendMeter(), textOnly: &sync.Map{}, root: root, status: "Ready", apiStatus: "Setup required", approvalQueue: make(chan approvalMsg), inline: inline}
	m.newChat, carriedName = carriedName, ""
	var cancelMCP context.CancelFunc
	m.mcpContext, cancelMCP = context.WithCancel(context.Background())
	m.mcpClients = make(map[string]mcpConnection)
	m.mcpLabels = make(map[string]string)
	m.mcpFailed = make(map[string]string)
	m.mcpDisabled = loadDisabledTools()
	m.shareConnected()
	defer func() {
		cancelMCP()
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			for _, server := range m.mcpClients {
				_ = server.session.Close()
			}
		}()
		select {
		case <-closed:
		case <-time.After(500 * time.Millisecond):
		}
	}()
	m.stateDir, err = sessionDir(root)
	if err != nil {
		return err
	}
	markFolder(m.stateDir, root)
	// A separate copy keeps its own chats, plan and undo, and its project's
	// settings.
	m.copyBox, m.copyOf, _ = copyParent(root)
	m.launch = homeRoot(root)
	openLog(m.stateDir)
	m.resumeClosing()
	logEvent("session", "start "+root+" v"+version, nil)
	if mode, err := readSetting(m.settingsDir(), "mode"); err == nil {
		m.guided = string(mode) == "guided"
	}
	m.inline = startsInline(inline, m.settingsDir())
	// Auto mode lasts one session; a file left by an older version is removed.
	_ = os.Remove(filepath.Join(m.settingsDir(), "auto-mode"))
	_, ownErr := os.Stat(filepath.Join(m.settingsDir(), "provider.json"))
	profile, carried := startTeam(m.startupProvider(), ownErr == nil && !m.launch, carriedProvider)
	carriedProvider = nil
	m.rejoinPhone, carriedRemote = carriedRemote, false
	m.modelName, m.baseURL, m.apiKey, m.protocol = profile.Model, profile.BaseURL, profile.Key, profile.Protocol
	m.reviewModel = profile.ReviewModel
	m.judgeModels = strings.Fields(profile.Judges)
	m.coderModel, m.specialists, m.teamPlaces = profile.CoderModel, profile.Specialists, profile.Places
	if carried {
		_ = m.saveProvider()
	}
	_, _, _, m.blueprintLocked = m.openPlan()
	var trustedNow, decided bool
	trustedNow, decided = m.trustProject()
	m.projectTrusted = trustedNow
	level, set := m.savedLevel()
	m.permissionMode = launchLevel(level, trusted, execTask != "")
	if doctor {
		fmt.Println(m.doctorReport())
		return nil
	}
	if openedSession != "" {
		name := openedSession
		openedSession = ""
		// A project keeps its own level; a conversation carried into one that
		// has none keeps the level the owner set in it.
		if !set {
			m.permissionMode = openedLevel
		}
		if err := m.resume(name); err != nil {
			return err
		}
		m.continueOpened, m.openWaits = !openedWaits, openedWaits
	} else if chatID != "" {
		// A chat no longer there starts a new one; one that is there and cannot
		// be opened says why.
		if err := m.resume(chatID); err != nil {
			if _, there := os.Stat(filepath.Join(m.stateDir, strings.TrimSuffix(chatID, ".json")+".json")); there == nil {
				return err
			}
		}
	} else if resume {
		if sessionPicker {
			sessions, err := m.savedSessions()
			if err != nil || len(sessions) == 0 {
				if err != nil {
					return err
				}
				return errors.New("no saved sessions for this project")
			}
			m.resumeMenu(sessions)
		} else if editorChat != "" {
			if err := m.resume(editorChat); err != nil {
				return err
			}
		} else {
			if err := m.resume(); err != nil {
				// From home, -c continues where the last hand-over went.
				if last, readErr := os.ReadFile(lastProjectFile()); m.launch && readErr == nil {
					if info, statErr := os.Stat(string(last)); statErr == nil && info.IsDir() {
						return projectSwitch{path: string(last), resume: true}
					}
				}
				return err
			}
		}
	}
	// After any resume, which replaces the transcript, so the question stays.
	if m.launch {
		// Nothing is loaded from the home folder, so there is nothing to trust:
		// no instruction files, hooks or project servers from it, ever.
		m.projectTrusted = false
	} else if !trustedNow && decided {
		m.blocks = append(m.blocks, transcriptBlock{kind: "notice", title: "Project's own files not in use", body: "Its hooks, skills and rules files stay unread. /trust to change.", open: true, at: time.Now()})
	}
	askTrust := !m.launch && !decided
	if m.modelName != "" || m.apiKey != "" || m.baseURL != openAIURL {
		m.client, err = openai.New(openai.Config{BaseURL: m.baseURL, APIKey: m.apiKey, Model: m.modelName, Protocol: m.protocol})
		if err != nil {
			m.apiStatus = "Invalid configuration · /connect"
		}
	}
	m.loadBackups()
	m.input = newComposer()
	m.viewport = viewport.New(80, 20)
	if data, err := os.ReadFile(filepath.Join(m.stateDir, "activity")); err == nil {
		m.activityMode = strings.TrimSpace(string(data))
	}
	if data, err := os.ReadFile(themePath()); err == nil {
		m.applyTheme(strings.TrimSpace(string(data)))
	} else if !lipgloss.HasDarkBackground() {
		m.applyTheme("light")
	} else {
		m.applyTheme("dark")
	}
	if settingsNote != "" {
		m.addBlock("notice", "Settings", settingsNote)
	}
	if err := rulesFault(m.rulesPaths()...); err != nil {
		m.addBlock("notice", "Approval rules", err.Error())
	}
	if askTrust {
		// The first question in a new project, as other agents ask it.
		m.trustMenu()
	}
	m.refreshTranscript()
	project, err := tools.NewProject(root, nil)
	if err != nil {
		return err
	}
	m.project = project
	project.SetAdded(m.addedFolders())
	m.loadEffort()
	m.loadRoute()
	project.HideBrowser = execTask != ""
	project.KeepsApp = m.keepsApp
	defer project.CloseBrowser()
	defer project.CloseShells()
	project.OnShellEnd = func(v tools.ShellView) { m.streamQueue <- shellEndMsg{v} }
	project.OnShellQuiet = func(v tools.ShellView) {
		note := agent.NotePrefix + fmt.Sprintf("Shell %d (%s) is still running and has gone quiet. A server waits like that. When nothing needs it any more, stop_shell ends it.", v.ID, v.Command)
		if !m.lanes.tellCoder(v.Task, note) {
			m.lanes.say(note)
		}
	}
	// A long command frees the conversation by itself; he is told when it ends.
	project.AutoBackground = time.Duration(backgroundMinutes) * time.Minute
	project.CheckEdits = editErrors
	project.OnCheckStuck = func(command string, quiet time.Duration, cardSeen bool) {
		if quiet > 0 && m.notify != nil {
			m.notify(quietCheck(command, quiet, cardSeen))
		}
		m.checkStuck(quiet)
	}
	project.OnServerStart = func(program string) {
		m.step("Started " + program + ", the language server for this project.")
	}
	project.OnCommandOutput = func(output string) {
		select {
		case m.streamQueue <- streamMsg{kind: "output", text: output}:
		default:
		}
	}
	project.StateDir = m.stateDir
	project.KeepPicture = m.keepPicture
	project.ShowOwner = openBrowser
	project.Launch = m.launch
	project.SandboxImage = sandboxImage
	project.Trusted = func() bool { return m.permissionMode == "trusted" }
	project.KeepSandbox = m.keepsSandbox
	// An open plan's tasks show at once, on a fresh start as on a resume.
	m.refreshBoard(context.Background())
	if card, waiting := m.waitingDraft(); waiting && m.specCard != nil {
		m.specCard = &card // it says how much of the open plan is built
	}
	allTools := append(project.Tools(), conversationSearchTool(func() []provider.Message { return m.messages }, m.stateDir, func() string { return m.sessionPath }, m.askOwner), importedChatTool(m.stateDir), m.skillTool())
	project.SearchReady = func() error {
		if m.client == nil || !m.client.Searches() {
			return openai.ErrNoSearch
		}
		return nil
	}
	project.Search = func(ctx context.Context, query string) (string, error) {
		if m.client == nil {
			return "", openai.ErrNoSearch
		}
		return m.client.Search(ctx, m.modelName, query)
	}
	// Only the main conversation can open a project; advisors and the Coder
	// never get this tool.
	if home, err := os.UserHomeDir(); err == nil {
		m.openTool = openProjectTool(home, m.root, func(ctx context.Context, action, detail string) (bool, error) {
			return project.ApproveCommand(ctx, action, detail)
		}, func(path string, cont bool) { m.openAfterTurn, m.openContinue = path, cont })
	}
	m.serversTool = m.serversToolOf(func(ctx context.Context, action, detail string) (bool, error) {
		return project.ApproveCommand(ctx, action, detail)
	})
	registry, err := agent.NewToolRegistry(allTools...)
	if err != nil {
		return err
	}
	var talkTools []agent.Tool
	for _, tool := range allTools {
		if readTools[tool.Spec().Name] {
			talkTools = append(talkTools, tool)
		}
	}
	m.workTool = m.startWorkTool(func() { m.workAfterTurn = true }, func() { m.reviewAfterTurn = true })
	m.notify = func(text string) { m.streamQueue <- streamMsg{kind: "mrcode", text: text} }
	m.passing = func(text string) {
		// Decide now: the check may end before this is drawn.
		if said := (streamMsg{kind: "step", text: text, call: provider.ToolCall{Role: ownName}}); !m.beside(uiEvent(said)) {
			m.streamQueue <- said
		}
	}
	m.showBoard = func(board taskBoard) { m.streamQueue <- boardMsg{board} }
	m.reviewTools, err = agent.NewToolRegistry(talkTools...)
	if err != nil {
		return err
	}
	m.retryNow = make(chan struct{}, 1)
	m.seen = openModelRecords()
	m.rememberRooms()
	m.agent = &agent.Agent{RetryNow: m.retryNow, Connected: m.connectedTools, OnHeard: func() { atomic.StoreInt64(&m.heardAt, time.Now().UnixNano()) }, OnReply: m.heardReply, Model: m.modelName, TextOnly: m.textOnly, Tools: registry, Spill: m.spillArtifact, OnText: func(s string) { m.streamQueue <- streamMsg{kind: "text", text: s} }, OnThinking: func(s string) { m.streamQueue <- streamMsg{kind: "thinking", text: s} }, OnReset: func() { m.streamQueue <- streamMsg{kind: "reset"} }, OnSummary: func(covered int) {
		m.summaryHook(covered)
		m.streamQueue <- streamMsg{kind: "summary", text: strconv.Itoa(covered)}
	}, OnResponse: func() {
		m.streamQueue <- streamMsg{kind: "response"}
	}, OnRecovery: func(reason string) {
		m.streamQueue <- streamMsg{kind: "recovery", text: reason}
	}, OnRetry: func(reason string, attempt int) {
		text := modelRetryMessage(reason, attempt)
		if strings.HasPrefix(reason, "busy:") && backupsOn(m.backupList) == 0 {
			text += " · /backup lets another model go on"
		}
		m.streamQueue <- streamMsg{kind: "retry", text: text}
	}, OnToolCall: func(c provider.ToolCall) {
		logEvent("tool", "start "+c.Name, nil)
		m.streamQueue <- streamMsg{kind: "tool", call: c}
	}, OnToolResult: func(c provider.ToolCall, r agent.ToolResult, e error) {
		text := r.Content
		if e != nil {
			text = "Could not complete this step: " + friendlyError(e)
			logEvent("tool", fmt.Sprintf("fail %s", c.Name), e)
		} else if r.IsError {
			text = displayToolResult(text)
			logEvent("tool", "fail "+c.Name, failedRead(c.Name, r))
		} else {
			logEvent("tool", fmt.Sprintf("done %s", c.Name), nil)
		}
		// A command's after hook runs where it runs, with its output.
		if c.Name != "run_command" {
			m.runHook("after", strings.ReplaceAll(c.Name, "_", " "), string(c.Arguments), text)
		}
		m.streamQueue <- streamMsg{kind: "result", text: withChange(text, r.Change), call: c, failed: e != nil || r.IsError}
		if (c.Name == "edit_file" || c.Name == "write_file") && e == nil && !r.IsError {
			m.tipNow("edit")
		}
	}}
	if m.client != nil {
		m.agent.Provider = m.provider()
	}
	m.mustTry = true
	project.ApproveCommand = m.approver(m.askOnScreen, func(string, string) {})
	project.BeforeHook = func(ctx context.Context, command string) (bool, string) {
		return m.runHook("before", "run command", command, "")
	}
	logHide = project.Hide
	project.Never = func(command string) bool {
		verdict, _ := m.checkRule("run command", "Command: "+command)
		return verdict == "deny"
	}
	project.AfterHook = func(ctx context.Context, command, output string) {
		m.runHook("after", "run command", command, output)
	}
	if execTask != "" {
		if m.launch {
			return fmt.Errorf("%s is a launch folder, not a project. Run Mr. Code in the project's folder: mrcode -C <project folder> run \"task\"", root)
		}
		if m.modelName == "" {
			return fmt.Errorf("headless mode requires a configured provider: set MR_CODE_BASE_URL, MR_CODE_MODEL, and MR_CODE_API_KEY")
		}
		// ends says why the run stops short, to the person and to a program.
		var emit func(map[string]interface{})
		ends := func(code int, why string) error {
			emit(map[string]interface{}{"type": "stopped", "reason": why, "exit_code": code})
			fmt.Fprintln(os.Stderr, "mrcode: "+why)
			return exitCode(code)
		}
		emit = func(ev map[string]interface{}) {
			if jsonOut {
				if data, err := json.Marshal(ev); err == nil {
					fmt.Println(string(data))
				}
			}
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		var refused bool
		var refusedStep string
		m.headless = true
		m.laneInit()
		// The same decision as on screen; a step that would ask ends the
		// run, since no one is there to answer.
		project.ApproveCommand = m.approver(func(_ context.Context, action, detail string) (bool, error) {
			refused, refusedStep = true, action
			project.Unanswered.Store(true)
			if action == testWatchAction {
				m.notify(detail + "\nOnly you can accept this: open Mr. Code here with mrcode -c.")
			}
			emit(map[string]interface{}{"type": "refused", "action": action})
			stop()
			return false, nil
		}, func(action, rule string) {
			emit(map[string]interface{}{"type": "refused", "action": action, "rule": rule})
		})
		// Headless has no TUI consuming streamQueue, so bypass it: emit JSON
		// events directly (or drop them) instead of blocking on the channel.
		m.showBoard, m.passing = nil, nil
		project.OnCommandOutput = func(output string) { emit(map[string]interface{}{"type": "output", "text": output}) }
		project.AutoBackground = 0
		project.OnShellEnd = func(v tools.ShellView) {
			emit(map[string]interface{}{"type": "shell", "id": v.ID, "command": v.Command, "state": v.Ending()})
			m.lanes.tellCoder(v.Task, shellNews(v))
		}
		m.notify = func(text string) {
			if jsonOut {
				emit(map[string]interface{}{"type": "mrcode", "text": text})
			} else {
				fmt.Fprintln(os.Stderr, "Mr. Code · "+text)
			}
		}
		if agent.Limits.NetworkRetries == 0 {
			// Nobody presses Esc in a run: a provider that keeps failing
			// stops it after this many tries, unless the setting says more.
			agent.Limits.NetworkRetries = headlessRetries
		}
		if agent.Limits.SilenceMinutes == 0 {
			// Nobody sees a reply that hangs in a run either: after this long
			// with nothing at all from the provider it is tried again.
			agent.Limits.SilenceMinutes = headlessSilence
		}
		// The provider's list, as an open window has it: what each model holds,
		// costs and can do. A provider that does not answer changes nothing.
		if m.client != nil {
			asks := m.askPlaces()
			said := make(chan tea.Msg, len(asks))
			for _, ask := range asks {
				go func() { said <- ask() }()
			}
			listing, listed := context.WithTimeout(ctx, 8*time.Second)
			if models, err := m.client.Models(listing); err == nil {
				m.useCatalog(models)
			}
			listed()
			for range asks {
				if facts, ok := (<-said).(factsMsg); ok {
					m.useFacts(facts)
				}
			}
		}
		if hook := m.startHook(); hook != nil {
			if said := hook().(startSaidMsg).said; said != "" {
				m.startSaid = said[:min(len(said), 8<<10)]
			}
		}
		instructions, j, err := m.turnInstructions(ctx, nil, true)
		if err != nil {
			return err
		}
		// The same journey as the screen: the request is read first. Files
		// change only in work on an approved plan, and that work starts only
		// when the request asks for it, in any words.
		drafting := j == nil || len(j.Tasks) == 0
		var board taskBoard
		if !drafting {
			board, err = m.evaluateSpec(ctx, j.Spec)
			if err != nil {
				return err
			}
			// Every check may pass while the look at the whole is still to come.
			drafting = !board.Pending && len(board.Judged) > 0
		}
		// who names the member a step belongs to.
		who := func(a *agent.Agent, c provider.ToolCall) map[string]interface{} {
			if c.Role == "" {
				c.Role, c.Model = "Main", a.Model
			}
			return map[string]interface{}{"id": c.ID, "name": c.Name, "role": c.Role, "model": c.Model, "folder": m.root}
		}
		wire := func(a *agent.Agent) {
			a.Checkpoint = func(messages []provider.Message) error { return m.saveSession(messages) }
			a.ContextBytes = m.contextBytes(a.Model)
			a.SessionID = m.conversationID
			a.SpendOK, a.SpendTurn = m.spendOK, m.spend.turn
			m.spend.follow(m.sessionPath, "")
			offScreen(a)
			a.OnSummary = m.summaryHook
			a.OnRecovery = func(reason string) {
				if jsonOut {
					emit(map[string]interface{}{"type": "recovery", "reason": reason})
				} else {
					fmt.Fprintln(os.Stderr, "Mr. Code · "+reason)
				}
			}
			a.OnRetry = func(reason string, attempt int) {
				if jsonOut {
					emit(map[string]interface{}{"type": "retry", "reason": reason, "attempt": attempt})
				} else {
					fmt.Fprintln(os.Stderr, modelRetryMessage(reason, attempt))
				}
			}
			a.OnText = func(s string) { emit(map[string]interface{}{"type": "text", "text": s}) }
			a.OnToolCall = func(c provider.ToolCall) {
				// A headless run leaves the same record as a window.
				logEvent("tool", "start "+c.Name, nil)
				ev := who(a, c)
				ev["type"], ev["arguments"] = "tool_call", project.Hide(string(c.Arguments))
				emit(ev)
			}
			a.OnToolResult = func(c provider.ToolCall, r agent.ToolResult, e error) {
				ev := who(a, c)
				ev["type"] = "tool_result"
				switch {
				case e != nil:
					ev["error"] = e.Error()
					logEvent("tool", "fail "+c.Name, e)
				case r.IsError:
					ev["error"] = r.Content
					logEvent("tool", "fail "+c.Name, failedRead(c.Name, r))
				default:
					ev["result"] = r.Content
					logEvent("tool", "done "+c.Name, nil)
				}
				if c.Name != "run_command" {
					text := r.Content
					if e != nil {
						text = "Could not complete this step: " + friendlyError(e)
					}
					m.runHook("after", strings.ReplaceAll(c.Name, "_", " "), string(c.Arguments), text)
				}
				emit(ev)
			}
		}
		events := func(event agent.JudgeEvent) {
			if jsonOut {
				kind := "advisor"
				if event.Role != "" {
					kind = "role"
				}
				emit(map[string]interface{}{"type": kind, "role": event.Role, "model": event.Model, "folder": m.root, "state": event.Kind, "text": event.Text})
			} else if strings.TrimSpace(event.Text) != "" {
				role, text := cmp.Or(event.Role, "Advisor"), event.Text
				if event.Kind == "start" && !strings.HasPrefix(role, "Coder") {
					role = "Asked of " + strings.ToLower(role)
					text = text[max(0, strings.LastIndex(text, askedLine)):]
				}
				fmt.Fprintf(os.Stderr, "%s %s · %s\n", role, event.Model, text)
			}
		}
		work := *m.agent
		wire(&work)
		execTask = m.attachRefs(execTask)
		if ok, added := m.messageHook(execTask); !ok {
			return fmt.Errorf("the project's message hook stopped this task: %s", added)
		} else if added != "" {
			execTask += "\n\n[The project's message hook added]\n" + added
		}
		execTask = m.ownerText(execTask)
		if work.Images = m.imagesIn(execTask); len(work.Images) > 0 && !m.modelReadsImages() {
			return fmt.Errorf("%s cannot read images; set MR_CODE_MODEL to a model that can", m.modelName)
		}
		work.Instructions, work.Here = instructions+m.planShape(), m.setNow()+readingRule
		proposed, began, startWork, state := 0, "", false, "Plan drafted"
		tools := []agent.Tool{m.generalRuleTool(), m.proposePlanTool(func(tasks int) { proposed = tasks }), m.startWorkTool(func() { startWork = true }, func() {
			if card, waiting := m.waitingDraft(); waiting {
				proposed, began, state = len(card.Tasks), card.Kind, "Plan not started"
			}
		})}
		tools = append(tools, m.proposeBeginTools(false, func(kind string) { began = kind })...)
		var aside agreedAside
		tools = append(tools, m.setAsideTool(func(agreed agreedAside) { aside = agreed }))
		for _, spec := range m.reviewTools.Specs() {
			tool := m.reviewTools.Lookup(spec.Name)
			if spec.Name == "shell_output" {
				tool = talkShellOutput(tool)
			}
			tools = append(tools, tool)
		}
		if drafting {
			work.Here += "\n- No approved plan has open work. Files change only in work on one." +
				"\n- A question: read and answer. A change: study it; the owner closes the study; then choose_plan." +
				"\n- A card stops this run: the owner answers it later, and the work goes on from there." + m.lastWorkWords() + m.beginRule()
		} else {
			work.Here += "\n\nThe open plan: " + board.Count() + ". " + m.progressWords(j.Spec, board, false) + "\n" + board.Review +
				"\n- Files change only in its work. A question: read and answer." + m.openPlanWay()
		}
		if !strings.Contains(work.Here, "\n\nProject facts\n") {
			work.Here += m.projectLine()
		}
		m.sayNoTools(work.Model)
		if work.Tools, err = agent.NewToolRegistry(tools...); err != nil {
			return err
		}
		turn, err := m.runOrchestra(ctx, &work, m.messages, execTask, events)
		if err == nil && startWork {
			flow := *m.agent
			wire(&flow)
			m.working = true
			flow.Instructions, flow.Here = instructions+m.planShape(), m.setNow()+m.projectLine()
			// The same tools as work in an open window.
			if flow.Tools, err = agent.NewToolRegistry(m.workToolset()...); err != nil {
				return err
			}
			history, guard, flowErr := m.prepareProjectFlow(&flow, j, turn.Messages)
			if flowErr != nil {
				return ends(1, friendlyError(flowErr))
			}
			defer guard.Close()
			turn, err = m.runOrchestra(ctx, &flow, history, agent.NotePrefix+"The owner asked for the work on the approved plan. Continue from the proof board.", events)
			work, m.working = flow, false
		}
		if work.Drive {
			proof, _ := m.finishPlan(ctx, j, &turn, &err)
			if jsonOut {
				emit(map[string]interface{}{"type": "proof", "status": proof})
			} else if proof != "" {
				fmt.Fprintln(os.Stderr, proof)
			}
		}
		logEvent("turn", fmt.Sprintf("done tools=%d err=%v", turn.ToolCalls, err), err)
		ended := "Done"
		if err != nil {
			ended = friendlyError(err)
		}
		m.runHook("stop", "turn ended", ended, turn.AssistantText)
		if refused {
			how := "Run it with --trusted to let every step go ahead for this run, commands outside the sandbox, or open Mr. Code here to approve each step."
			if trusted {
				how = "It is one that always asks you. Open Mr. Code here with mrcode -c to decide."
			}
			return ends(2, fmt.Sprintf("a step (%s) needed your approval, and a headless run cannot ask. %s", refusedStep, how))
		}
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return ends(3, "stopped")
			}
			if errors.Is(err, errRevisedPlan) {
				what := "a revised plan"
				if card, waiting := m.waitingBegin(); waiting && card.Kind == "design" {
					what = "a corrected " + card.Kind
				} else if m.planOutdated() {
					return ends(4, "the design changed, and the plan does not follow it yet. mrcode -p \"continue\" writes the revised plan. What is built stays.")
				}
				return ends(4, what+" waits for your approval. Open Mr. Code here with mrcode -c and say continue: its card opens. What is built stays.")
			}
			if errors.Is(err, errNotLookedAt) || errors.Is(err, errOpenCheck) {
				// Not finished and nothing failed: the same run again goes on.
				return ends(5, friendlyError(err))
			}
			return ends(1, friendlyError(err))
		}
		if aside.what != "" {
			m.messages = turn.Messages
			fmt.Fprintln(os.Stderr, m.runAside(aside))
		}
		// The question which plan waits for the owner: the run stops for it as it does for a card.
		if q := m.chooseQuestionWaiting(); q != nil && !startWork {
			note := "Which plan waits for your answer: nothing is chosen yet. Open Mr. Code here with mrcode -c and answer its question, then run continue."
			emit(map[string]interface{}{"type": "question", "question": q.Question, "options": q.Options, "text": turn.AssistantText, "status": note})
			if !jsonOut && turn.AssistantText != "" {
				fmt.Println(turn.AssistantText)
			}
			fmt.Fprintln(os.Stderr, note)
			return exitCode(4)
		}
		// A card that waits says so below, with its own exit code.
		if turn.NeedsOwner && began == "" && proposed == 0 {
			code := 1
			if m.draftWaits() {
				code = 4
			}
			return ends(code, "the work stopped and needs you. Main's last words:\n"+strings.TrimSpace(strings.Replace(turn.Messages[len(turn.Messages)-1].Content, "NEEDS_OWNER:", "", 1)))
		}
		if began != "" {
			text := m.beginText(began + ".draft.md")
			note := fmt.Sprintf("%s ready. Nothing was changed. It waits for your approval: open Mr. Code here with mrcode -c and answer it in its card.", beginParts[began].title)
			if jsonOut {
				emit(map[string]interface{}{"type": began, "text": text, "status": note})
			} else {
				if turn.AssistantText != "" {
					fmt.Println(turn.AssistantText)
				}
				fmt.Println(text)
			}
			fmt.Fprintln(os.Stderr, note)
			return exitCode(4)
		}
		if proposed > 0 {
			body, _ := os.ReadFile(m.draftPath())
			note := fmt.Sprintf("%s · %s. Nothing was changed. The plan waits for your approval: open Mr. Code here with mrcode -c and approve it in the plan card, and the work starts. After that, mrcode -p \"continue\" runs the work headless.", state, tasksWord(proposed))
			if _, _, _, open := m.openPlan(); open {
				note = fmt.Sprintf("A revised plan · %s. It waits for your approval: open Mr. Code here with mrcode -c and answer it in its card. What is built stays. After that, mrcode -p \"continue\" goes on with the work headless.", tasksWord(proposed))
			}
			if jsonOut {
				emit(map[string]interface{}{"type": "plan", "plan": string(body), "tasks": proposed, "status": note})
			} else {
				if turn.AssistantText != "" {
					fmt.Println(turn.AssistantText)
				}
				fmt.Println(string(body))
			}
			fmt.Fprintln(os.Stderr, note)
			return exitCode(4)
		}
		if jsonOut {
			data, _ := json.Marshal(map[string]interface{}{
				"type":       "result",
				"result":     turn.AssistantText,
				"tool_calls": turn.ToolCalls,
			})
			fmt.Println(string(data))
		} else {
			fmt.Println(turn.AssistantText)
		}
		if m.draftWaits() {
			fmt.Fprintln(os.Stderr, "A card still waits for your approval: open Mr. Code here with mrcode -c and answer it.")
			return exitCode(4)
		}
		return nil
	}
	project.AskSecret = func(ctx context.Context, name, why string) (string, error) {
		reply := make(chan string, 1)
		select {
		case m.approvalQueue <- approvalMsg{ctx: ctx, prompt: why, reply: reply, secret: name}:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		select {
		case value := <-reply:
			return value, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	project.AskOwner = func(ctx context.Context, question string, options []string) (string, error) {
		reply := make(chan string, 1)
		select {
		case m.approvalQueue <- approvalMsg{ctx: ctx, prompt: question, reply: reply, options: answerOptions(options)}:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		select {
		case answer := <-reply:
			return answer, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	loadAlerts()
	loadFooter()
	m.refreshBranch()
	m.openWindow()
	defer m.closeWindow()
	applyNoColor()
	opts := []tea.ProgramOption{withTerminalInput(), tea.WithReportFocus()}
	if !m.inline {
		opts = append(opts, tea.WithAltScreen(), tea.WithOutput(&steadyOutput{File: os.Stdout}))
	}
	m.mouseOn = initialMouseOn(m.settingsDir())
	if m.mouseOn {
		opts = append(opts, tea.WithMouseCellMotion())
	}
	if editor != nil {
		opts = editorOptions(context.Background())
	}
	m.arrived = relay(m.streamQueue)
	p := tea.NewProgram(&m, opts...)
	m.setProgram(p)
	// Closing the window ends Mr. Code as leaving it does, with what it started.
	closed := make(chan os.Signal, 1)
	signal.Notify(closed, syscall.SIGHUP)
	defer signal.Stop(closed)
	go func() {
		<-closed
		p.Quit()
	}()
	if editor != nil {
		m.remote.editor = true
		m.remote.attach(editor.join(), "")
		m.remoteHello()
		go p.Send(tea.WindowSizeMsg{Width: 120, Height: 40})
	}
	loud := func() {}
	if term.IsTerminal(int(os.Stderr.Fd())) {
		loud = hushErrors()
	}
	_, err = p.Run()
	loud()
	if m.cancelTurn != nil {
		m.cancelTurn()
	}
	// The screen is gone: its phone session goes with it, so the phone never
	// keeps a window under a name it no longer has.
	phoneOn := m.remote != nil && m.remote.wanted
	if m.remote != nil {
		m.remote.wanted = false
		if phoneOn && !(err == nil && m.restart) && m.remote.connected() {
			m.remote.sendJSON(map[string]any{"type": "off"}) // the last window closes the address too
		}
		m.remote.close()
	}
	if err == nil && m.restart {
		chat := ""
		if m.sessionPath != "" {
			chat = strings.TrimSuffix(filepath.Base(m.sessionPath), ".json")
		}
		return restartRequest{root: m.root, chat: chat, remote: phoneOn}
	}
	if err == nil && m.nextProject != "" {
		if m.launch {
			_ = writeState(lastProjectFile(), []byte(m.nextProject), false)
		}
		return projectSwitch{path: m.nextProject, session: m.openSession, level: carriedLevel(m.launch, m.permissionMode), waits: !m.openGoesOn, remote: phoneOn, provider: providerProfile{BaseURL: m.baseURL, Model: m.modelName, Key: m.apiKey, Protocol: m.protocol,
			ReviewModel: m.reviewModel, Judges: strings.Join(m.judgeModels, "\n"), CoderModel: m.coderModel, Specialists: m.specialists, Places: m.memberPlaces()}}
	}
	return err
}

type askFunc func(ctx context.Context, action, detail string) (bool, error)

// approver is the one decision every gated step passes, on screen and in a
// run without one: the owner's before hook, then their rules and permission
// level, then ask. refused hears a step stopped without asking, and by what.
func (m *model) approver(ask askFunc, refused func(action, rule string)) askFunc {
	return func(ctx context.Context, action, detail string) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		// Every gated step but a command (edits, web pages, MCP) passes the
		// owner's before hook here; commands pass it where they run.
		if kind := normalizeTool(action); kind != normalizeTool("run command") && kind != outsideSandbox {
			if ok, said := m.runHook("before", action, detail, ""); !ok {
				if m.notify != nil {
					m.notify("Your before hook stopped " + action + ": " + strings.TrimSpace(said))
				}
				refused(action, "hook")
				return false, nil
			}
		}
		switch m.decide(action, detail) {
		case "deny":
			refused(action, "deny")
			return false, nil
		case "allow":
			if !tools.MustAsk(ctx) {
				return true, nil
			}
		}
		if advising, _ := ctx.Value(advisorRunKey{}).(bool); advising {
			return false, errAdvisorAsks
		}
		return ask(ctx, action, detail)
	}
}

// askOnScreen puts a step to the owner in the window and waits for the answer.
func (m *model) askOnScreen(ctx context.Context, action, detail string) (bool, error) {
	rules, ruleName := ruleScope(action, detail)
	req := approvalMsg{
		ctx:          ctx,
		rules:        rules,
		rule:         ruleName,
		prompt:       action + "\n" + detail,
		answer:       make(chan bool, 1),
		tool:         normalizeTool(action),
		scope:        approvalScope(action, detail),
		irreversible: isIrreversible(action, detail),
	}
	select {
	case m.approvalQueue <- req:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	select {
	case ok := <-req.answer:
		return ok, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// offScreen stops an agent reporting to the screen's queue, which nothing
// reads in a run without one.
func offScreen(a *agent.Agent) {
	a.OnThinking, a.OnSummary, a.OnReset, a.OnResponse = nil, nil, nil, nil
}

// startsInline reports whether a launch keeps the terminal's own scrollback:
// --inline, else what /tui saved.
func startsInline(flag bool, stateDir string) bool {
	saved, _ := readSetting(stateDir, "tui-mode")
	return flag || string(saved) == "Scrollback"
}

// initialMouseOn reports whether a launch will capture the mouse: on unless the
// owner turned it off.
func initialMouseOn(stateDir string) bool {
	if data, err := readSetting(stateDir, "mouse"); err == nil {
		return strings.TrimSpace(string(data)) == "on"
	}
	return true
}

// carriedLevel is the level that goes along to the project opened next: only
// a conversation started in the home folder takes its level with it; between
// projects, each keeps its own.
func carriedLevel(launch bool, level string) string {
	if launch {
		return level
	}
	return ""
}

// launchLevel is the permission level a launch runs at: trusted only when
// asked for, and an unattended run never rises above auto by a saved level.
func launchLevel(saved string, asked, unattended bool) string {
	if asked {
		return "trusted"
	}
	if unattended && saved == "trusted" {
		return "auto"
	}
	return saved
}

// quietCheck tells the owner about a check that shows no work.
func quietCheck(command string, quiet time.Duration, cardSeen bool) string {
	idle := "no output yet and no processor used"
	if cardSeen {
		idle = "no output yet, no processor and no graphics card used"
	}
	return fmt.Sprintf("Still checking: `%s` · %d min · %s.\nYour work is saved, and nothing is needed from you. To stop it: Esc; /work goes on later.", command, int(quiet.Minutes()), idle)
}
