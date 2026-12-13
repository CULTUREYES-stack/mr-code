package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"
)

func run(args []string) error {
	var resume, inline, trusted, gopls, jsonOut, sessionPicker, doctor bool
	if len(args) > 1 && args[1] == "uninstall" {
		var dryRun, purge bool
		for _, arg := range args[2:] {
			switch arg {
			case "--dry-run":
				dryRun = true
			case "--purge":
				purge = true
			default:
				return fmt.Errorf("unknown uninstall option %q", arg)
			}
		}
		return uninstall(dryRun, purge)
	}
	var sandboxImage, execTask, directory string
	// nextTask returns the first following argument that is not a flag, used as
	// the task for run/-p/exec regardless of where other flags sit.
	nextTask := func(from int) (string, int) {
		for j := from; j < len(args); j++ {
			if !strings.HasPrefix(args[j], "-") {
				return args[j], j + 1
			}
		}
		return "", from
	}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "version" || arg == "--version" || arg == "-v":
			fmt.Printf("mrcode %s\n", version)
			return nil
		case arg == "help" || arg == "--help" || arg == "-h":
			fmt.Print("Mr. Code — terminal coding agent\n\nUsage: mrcode [-C FOLDER] [-c] [--inline] [--trusted] [--sandbox-image=IMAGE]\n       mrcode run \"task\" | mrcode -p \"task\" | mrcode --exec=\"task\"\n       mrcode --demo   shows the interface with a realistic job, no model needed\n-C opens a workspace folder. -c resumes its last conversation.\n--inline keeps native terminal scrollback.\nrun / -p / --exec run a task headlessly and print the result.\n--json emits JSON event lines with a headless run.\n--sandbox-image runs commands in a local Docker image without network access.\n--trusted allows project edits and removes prompts for this launch.\nUse /connect or set MR_CODE_MODEL, MR_CODE_BASE_URL and MR_CODE_API_KEY.\n")
			return nil
		case arg == "update":
			output, err := installUpdate()
			fmt.Print(output)
			return err
		case strings.HasPrefix(arg, "--self-check="):
			return selfCheck(strings.TrimPrefix(arg, "--self-check="))
		case arg == "verify":
			return verify()
		case arg == "--demo":
			return runDemo()
		case arg == "--demo-plain":
			return printDemo()
		case arg == "doctor":
			doctor = true
		case arg == "-r", arg == "--resume":
			resume = true
			sessionPicker = true
		case arg == "exec", arg == "run", arg == "-p":
			task, next := nextTask(i + 1)
			if task == "" {
				return fmt.Errorf("usage: mrcode %s \"task\"", arg)
			}
			execTask = task
			i = next - 1
		case strings.HasPrefix(arg, "--exec="):
			execTask = arg[7:]
		case arg == "--json":
			jsonOut = true
		case arg == "-c" || arg == "--continue":
			resume = true
		case arg == "-C" || arg == "--project":
			i++
			if i == len(args) || args[i] == "" {
				return fmt.Errorf("%s requires a project folder", arg)
			}
			directory = args[i]
		case arg == "--inline":
			inline = true
		case arg == "--trusted":
			trusted = true
		case arg == "--sandbox":
			os.Setenv("MRCODE_SANDBOX", "1")
		case arg == "--gopls":
			gopls = true
		default:
			if image, ok := strings.CutPrefix(arg, "--sandbox-image="); ok && image != "" {
				sandboxImage = image
				continue
			}
			return fmt.Errorf("unknown command %q (try mrcode --help)", arg)
		}
	}
	if !doctor && execTask == "" && (!term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd()))) {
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
	m := model{streamQueue: make(chan tea.Msg, 128), root: root, status: "Ready", apiStatus: "Setup required", approvalQueue: make(chan approvalMsg), inline: inline}
	var cancelMCP context.CancelFunc
	m.mcpContext, cancelMCP = context.WithCancel(context.Background())
	m.mcpClients = make(map[string]mcpConnection)
	m.mcpLabels = make(map[string]string)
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
	openLog(m.stateDir)
	logEvent("session", "start "+root+" v"+version, nil)
	if mode, err := os.ReadFile(filepath.Join(m.stateDir, "mode")); err == nil {
		m.guided = string(mode) == "guided"
	}
	if tuiMode, err := os.ReadFile(filepath.Join(m.stateDir, "tui-mode")); err == nil {
		m.inline = string(tuiMode) == "Scrollback"
	}
	if v, err := os.ReadFile(filepath.Join(m.stateDir, "auto-mode")); err == nil {
		m.autoMode = strings.TrimSpace(string(v)) == "on"
	}
	profile := m.startupProvider()
	m.modelName, m.baseURL, m.apiKey, m.protocol = profile.Model, profile.BaseURL, profile.Key, profile.Protocol
	m.reviewModel = profile.ReviewModel
	m.judgeModels = strings.Fields(profile.Judges)
	m.coderModel, m.specialists = profile.CoderModel, profile.Specialists
	if doctor {
		fmt.Println(m.doctorReport())
		return nil
	}
	_, err = os.Stat(filepath.Join(m.stateDir, "blueprint.md"))
	m.blueprintLocked = err == nil
	// A draft that was never approved shows its card again on the next start, so
	// the owner can approve it later without asking for a new plan.
	if !m.blueprintLocked {
		if card, cardErr := m.buildSpecCard(); cardErr == nil && len(card.Tasks) > 0 {
			m.specCard = &card
			m.draftReady = true
		}
	}
	var trustedNow, decided bool
	trustedNow, decided = m.trustProject()
	m.projectTrusted = trustedNow
	if !decided {
		m.blocks = append(m.blocks, transcriptBlock{kind: "notice", title: "Trust this project?", body: "Load this project's instruction files and hooks?\n  /trust yes    /trust no", open: true, at: time.Now()})
	} else if !trustedNow {
		m.blocks = append(m.blocks, transcriptBlock{kind: "notice", title: "Project not trusted", body: "Not loading project instructions or hooks.  /trust yes to enable.", open: true, at: time.Now()})
	}
	if notice := m.hydrateHarness(); notice != "" {
		m.blocks = append(m.blocks, transcriptBlock{kind: "notice", title: "Harness", body: notice, open: true, at: time.Now()})
	}
	if resume {
		if sessionPicker {
			sessions, err := m.savedSessions()
			if err != nil || len(sessions) == 0 {
				if err != nil {
					return err
				}
				return errors.New("no saved sessions for this project")
			}
			m.enterPicker(5)
		} else {
			if err := m.resume(); err != nil {
				return err
			}
		}
	}
	if m.modelName != "" || m.apiKey != "" || m.baseURL != openAIURL {
		m.client, err = openai.New(openai.Config{BaseURL: m.baseURL, APIKey: m.apiKey, Model: m.modelName, Protocol: m.protocol})
		if err != nil {
			m.apiStatus = "Invalid configuration · /connect"
		}
	}
	m.input = newComposer()
	m.viewport = viewport.New(80, 20)
	if data, err := os.ReadFile(filepath.Join(m.stateDir, "activity")); err == nil {
		m.activityMode = strings.TrimSpace(string(data))
	}
	if data, err := os.ReadFile(filepath.Join(m.stateDir, "theme")); err == nil {
		m.applyTheme(strings.TrimSpace(string(data)))
	} else if !lipgloss.HasDarkBackground() {
		m.applyTheme("light")
	} else {
		m.applyTheme("dark")
	}
	m.refreshTranscript()
	project, err := tools.NewProject(root, nil)
	if err != nil {
		return err
	}
	m.project = project
	project.OnCommandOutput = func(output string) {
		select {
		case m.streamQueue <- streamMsg{kind: "output", text: output}:
		default:
		}
	}
	project.StateDir = m.stateDir
	project.TrustedEdits = trusted
	project.SandboxImage = sandboxImage
	project.GoNavigation = gopls
	allTools := project.Tools()
	registry, err := agent.NewToolRegistry(allTools...)
	if err != nil {
		return err
	}
	var readTools []agent.Tool
	for _, tool := range allTools {
		switch tool.Spec().Name {
		case "read_file", "search_files", "list_files", "project_map", "go_navigation":
			readTools = append(readTools, tool)
		}
	}
	m.reviewTools, err = agent.NewToolRegistry(readTools...)
	if err != nil {
		return err
	}
	m.agent = &agent.Agent{Model: m.modelName, Tools: registry, Spill: m.spillArtifact, OnText: func(s string) { m.streamQueue <- streamMsg{kind: "text", text: s} }, OnReset: func() { m.streamQueue <- streamMsg{kind: "reset"} }, OnResponse: func() {
		m.streamQueue <- streamMsg{kind: "response"}
	}, OnRecovery: func() {
		m.streamQueue <- streamMsg{kind: "recovery"}
	}, OnRetry: func(reason string, attempt int) {
		m.streamQueue <- streamMsg{kind: "retry", text: modelRetryMessage(reason, attempt)}
	}, OnToolCall: func(c provider.ToolCall) {
		logEvent("tool", "start "+c.Name, nil)
		m.streamQueue <- streamMsg{kind: "tool", call: c}
	}, OnToolResult: func(c provider.ToolCall, r agent.ToolResult, e error) {
		text := r.Content
		if e != nil {
			text = "ERROR: " + e.Error() + "\n" + text
			logEvent("tool", fmt.Sprintf("fail %s", c.Name), e)
		} else if r.IsError {
			text = "ERROR: " + text
			logEvent("tool", fmt.Sprintf("fail %s", c.Name), nil)
		} else {
			logEvent("tool", fmt.Sprintf("done %s", c.Name), nil)
		}
		m.streamQueue <- streamMsg{kind: "result", text: text, call: c}
	}}
	if m.client != nil {
		m.agent.Provider = m.client
	}
	project.ApproveCommand = func(ctx context.Context, action, detail string) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
	if allowed, found := m.checkRule(action, detail); found {
		if allowed == "deny" {
			return false, nil
		}
		return true, nil
	}
	if m.autoMode {
		// Auto mode takes over approvals: the agent may start anything without
		// asking. The owner sees the action in the transcript and can turn auto
		// mode off with /auto off at any time.
		logEvent("approval", "auto-approved "+action, nil)
		return true, nil
	}
		req := approvalMsg{
			prompt:       action + "\n" + detail,
			answer:       make(chan bool, 1),
			rule:         rulePattern(action, detail),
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
	project.BeforeHook = func(ctx context.Context, command string) (bool, string) {
		return m.runHook("before")
	}
	project.AfterHook = func(ctx context.Context, command, output string) {
		m.runHook("after")
	}
	if execTask != "" {
		if m.modelName == "" {
			return fmt.Errorf("headless mode requires a configured provider: set MR_CODE_BASE_URL, MR_CODE_MODEL, and MR_CODE_API_KEY")
		}
		emit := func(ev map[string]interface{}) {
			if jsonOut {
				if data, err := json.Marshal(ev); err == nil {
					fmt.Println(string(data))
				}
			}
		}
		project.TrustedEdits = trusted
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		var refused bool
		if !trusted {
			project.ApproveCommand = func(ctx context.Context, action, detail string) (bool, error) {
				refused = true
				emit(map[string]interface{}{"type": "refused", "action": action})
				stop()
				return false, nil
			}
		} else {
			project.ApproveCommand = func(ctx context.Context, action, detail string) (bool, error) {
				return true, nil
			}
		}
		// Headless has no TUI consuming streamQueue, so bypass it: emit JSON
		// events directly (or drop them) instead of blocking on the channel.
		project.OnCommandOutput = func(output string) { emit(map[string]interface{}{"type": "output", "text": output}) }
		instructions, j, err := m.turnInstructions(ctx, nil)
		if err != nil {
			return err
		}
		work := *m.agent
		work.Checkpoint = func(messages []provider.Message) error { return m.saveSession(messages) }
		work.ContextBytes = contextBudgetBytes
		work.Instructions = instructions + "\n\nExecute this task directly: " + execTask
		work.OnReset, work.OnResponse = nil, nil
		work.OnRecovery = func() { emit(map[string]interface{}{"type": "recovery"}) }
		work.OnRetry = func(reason string, attempt int) {
			if jsonOut {
				emit(map[string]interface{}{"type": "retry", "reason": reason, "attempt": attempt})
			} else {
				fmt.Fprintln(os.Stderr, modelRetryMessage(reason, attempt))
			}
		}
		history, guard, err := m.prepareProjectFlow(&work, j, m.messages, false)
		if err != nil {
			return err
		}
		defer guard.Close()
		activeRole, activeModel := "Main", work.Model
		work.OnText = func(s string) { emit(map[string]interface{}{"type": "text", "text": s}) }
		work.OnToolCall = func(c provider.ToolCall) {
			// A headless run must leave the same record as an interactive one,
			// or nobody can say afterwards what actually ran.
			logEvent("tool", "start "+c.Name, nil)
			emit(map[string]interface{}{"type": "tool_call", "name": c.Name, "role": activeRole, "model": activeModel, "folder": m.root})
		}
		work.OnToolResult = func(c provider.ToolCall, r agent.ToolResult, e error) {
			ev := map[string]interface{}{"type": "tool_result", "name": c.Name, "role": activeRole, "model": activeModel, "folder": m.root}
			switch {
			case e != nil:
				ev["error"] = e.Error()
				logEvent("tool", "fail "+c.Name, e)
			case r.IsError:
				ev["error"] = r.Content
				logEvent("tool", "fail "+c.Name, nil)
			default:
				ev["result"] = r.Content
				logEvent("tool", "done "+c.Name, nil)
			}
			emit(ev)
		}
		turn, err := m.runWithTeam(ctx, &work, history, execTask, func(event agent.JudgeEvent) {
			activeRole, activeModel = "Main", work.Model
			if event.Role != "" && (event.Kind == "start" || event.Kind == "verify") {
				activeRole, activeModel = event.Role, event.Model
			}
			if jsonOut {
				kind := "advisor"
				if event.Role != "" {
					kind = "role"
				}
				emit(map[string]interface{}{"type": kind, "role": event.Role, "model": event.Model, "folder": m.root, "state": event.Kind, "text": event.Text})
			} else {
				role := event.Role
				if role == "" {
					role = "Advisor"
				}
				fmt.Fprintf(os.Stderr, "%s %s · %s\n", role, event.Model, event.Text)
			}
		})
		if work.Drive {
			proof, _ := m.finishPlan(ctx, j, &turn, &err)
			if jsonOut {
				emit(map[string]interface{}{"type": "proof", "status": proof})
			} else if proof != "" {
				fmt.Fprintln(os.Stderr, proof)
			}
		}
		logEvent("turn", fmt.Sprintf("done tools=%d err=%v", turn.ToolCalls, err), err)
		if refused {
			fmt.Fprintln(os.Stderr, "mrcode: a step required approval and was refused (not trusted)")
			os.Exit(2)
		}
		if err != nil {
			if errors.Is(err, context.Canceled) {
				fmt.Fprintln(os.Stderr, "mrcode: stopped")
				os.Exit(3)
			}
			fmt.Fprintf(os.Stderr, "mrcode: %s\n", friendlyError(err))
			os.Exit(1)
		}
		if turn.NeedsOwner {
			fmt.Fprintln(os.Stderr, turn.Messages[len(turn.Messages)-1].Content)
			os.Exit(1)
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
		return nil
	}
	project.AskOwner = func(ctx context.Context, question string) (string, error) {
		reply := make(chan string, 1)
		select {
		case m.approvalQueue <- approvalMsg{prompt: question, reply: reply}:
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
	opts := []tea.ProgramOption{withTerminalInput()}
	if !inline {
		opts = append(opts, tea.WithAltScreen())
	}
	m.mouseOn = initialMouseOn(m.stateDir)
	if m.mouseOn {
		opts = append(opts, tea.WithMouseCellMotion())
	}
	p := tea.NewProgram(&m, opts...)
	_, err = p.Run()
	if m.cancelTurn != nil {
		m.cancelTurn()
	}
	if err == nil && m.nextProject != "" {
		return projectSwitch{m.nextProject}
	}
	return err
}

// initialMouseOn reports whether a launch will capture the mouse: on unless the
// owner turned it off for this project.
func initialMouseOn(stateDir string) bool {
	if data, err := os.ReadFile(filepath.Join(stateDir, "mouse")); err == nil {
		return strings.TrimSpace(string(data)) == "on"
	}
	return true
}
