package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"
)

var version = "dev"
var (
	// Refined indigo + mint palette (hex, one cohesive identity).
	colAccent    = lipgloss.Color("#7A8BFF")
	colUser      = lipgloss.Color("#7BD88F")
	colAssistant = lipgloss.Color("#8EA2FF")
	colTool      = lipgloss.Color("#E6B673")
	colSuccess   = lipgloss.Color("#7BD88F")
	colWarning   = lipgloss.Color("#E6B673")
	colError     = lipgloss.Color("#FF7A85")
	colDim       = lipgloss.Color("#5C6370")
	colFaint     = lipgloss.Color("#3A3F4B")

	accent         = colAccent
	userStyle      = lipgloss.NewStyle().Bold(true).Foreground(colUser)
	assistantStyle = lipgloss.NewStyle().Bold(true).Foreground(colAssistant)
	toolStyle      = lipgloss.NewStyle().Foreground(colTool)
	mutedStyle     = lipgloss.NewStyle().Foreground(colDim)
	errorStyle     = lipgloss.NewStyle().Foreground(colError)
	borderStyle    = lipgloss.NewStyle().Foreground(colFaint)
	dimStyle       = lipgloss.NewStyle().Foreground(colDim)
	successStyle   = lipgloss.NewStyle().Foreground(colSuccess)
	warningStyle   = lipgloss.NewStyle().Foreground(colWarning)
	accentStyle    = lipgloss.NewStyle().Foreground(colAccent)
	accentBold     = lipgloss.NewStyle().Bold(true).Foreground(colAccent)
)

type uiEvent struct {
	kind, text string
	call       provider.ToolCall
}
type transcriptBlock struct {
	kind, title, body string
	toolID, toolState string
	open              bool
	at                time.Time
	started, ended    time.Time
	cacheBody         string
	cacheWidth        int
	cacheRender       string
	cacheOK           bool
}

func (b transcriptBlock) elapsed() string {
	if b.started.IsZero() || b.ended.IsZero() {
		return ""
	}
	d := b.ended.Sub(b.started).Truncate(100 * time.Millisecond)
	if d < time.Second {
		return d.String()
	}
	return d.Truncate(time.Second).String()
}

type streamMsg uiEvent
type turnDoneMsg struct {
	turn       agent.Turn
	err        error
	taskStatus string
	jobStep    string
	shell      bool
}

type judgeEventMsg struct{ event agent.JudgeEvent }
type approvalMsg struct {
	prompt string
	answer chan bool
	reply  chan string
}
type approvalDoneMsg struct{ approved bool }
type connectionMsg struct {
	config         openai.Config
	client         *openai.Client
	models         []openai.Model
	err            error
	switchProvider bool
}
type slashCommand struct{ Name, Description string }

var slashCommands = []slashCommand{
	{"help", "Show commands and keyboard shortcuts"},
	{"todo", "Show the current task list"},
	{"clear", "Start a new conversation"},
	{"sessions", "Browse saved conversations for this project"},
	{"resume", "Choose a saved conversation, or use /resume latest"},
	{"cancel", "Stop the current model turn"},
	{"connect", "Set up a model provider or custom endpoint"},
	{"providers", "Choose a model provider"},
	{"remember", "Save the current provider credential securely"},
	{"status", "Show the API connection and installed version"},
	{"usage", "Show model token use and reported cost"},
	{"context", "Show the current workspace and model context"},
	{"permissions", "Show approval rules for this session"},
	{"model", "Browse provider models or set a review model"},
	{"models", "Browse provider models"},
	{"update", "Check for an update and show how to install it"},
	{"lock", "Lock the project blueprint"},
	{"unlock", "Unlock the project blueprint"},
	{"diff", "Show the current tracked changes"},
	{"undo", "Preview or undo the latest recorded file edit"},
	{"redo", "Preview or redo the latest recorded file edit"},
	{"rewind", "Rewind chat to the last prompt or preview a file undo"},
	{"doctor", "Diagnose your environment"},
	{"proof", "Show recorded command outcomes for this workspace"},
	{"plan", "Draft a plan with acceptance checks before building"},
	{"work", "Start or resume a job against the locked blueprint"},
	{"judge", "Add a judge model to catch drift, or /judge off to disable"},
	{"team", "Show which models are active in the team"},
	{"helper", "Start a sub-agent with /helper <model-id> <task>"},
	{"tab", "Switch tabs: /tab new, /tab <n>, /tab close, or /tabs to list"},
	{"discuss", "Discuss or investigate without editing the project"},
	{"mode", "Choose Guided or Developer mode"},
	{"review", "Ask the model to review the diff with read-only tools"},
	{"fresh", "Start a fresh context with your note and recent command evidence"},
	{"handoff", "Export a portable session with its blueprint and command evidence"},
	{"import", "Open a Mr. Code handoff file in this project"},
	{"skills", "List, inspect, or activate project skills"},
	{"mcps", "List, connect, or disconnect MCP servers"},
	{"mcp", "Browse and manage MCP servers"},
	{"btw", "Ask a side question without changing the conversation"},
	{"goal", "Set a goal the team judges until it is met"},
	{"tui", "Toggle fullscreen or scrollback mode"},
	{"mouse", "Toggle mouse capture — off lets you select and copy text"},
	{"theme", "Switch color theme: dark, light, monokai, ocean"},
	{"rules", "Show approval rules for this project"},
	{"auto", "Autonomous approvals: /auto on|off (no prompts when on)"},
	{"fork", "Create a new session from the current conversation"},
	{"rename", "Rename the current session"},
	{"memory", "Show or add to project memory file"},
	{"settings", "Show current configuration"},
	{"quit", "Exit Mr. Code"},
	{"exit", "Exit Mr. Code"},
}

type model struct {
	activeSkill                string
	mcpContext                 context.Context
	mcpClients                 map[string]mcpConnection
	mcpDisabled                map[string]bool
	mcpLabels                  map[string]string
	mcpPending                 bool
	modelName, reviewModel     string
	baseURL, root, protocol    string
	apiKey                     string
	providerKeys               map[string]string
	stateDir, sessionPath      string
	blueprintLocked            bool
	client                     *openai.Client
	apiStatus, updateVersion   string
	updateInstalled            bool
	checking                   bool
	connectionStep             int
	connectionInput            textinput.Model
	questionInput              textinput.Model
	connectionDraft            openai.Config
	models                     []string
	modelCatalog               []openai.Model
	catalogUpdated             time.Time
	modelPickerStage           int
	modelPickerIndex           int
	extensionChoices           []extensionChoice
	extensionInput             textinput.Model
	extensionEditing           bool
	extensionDetail            string
	extensionOffset            int
	modelSearch                textinput.Model
	catalogAfterConnect        bool
	transcriptScrolled         bool
	contextLimits              map[string]int
	lastPromptTokens           int
	agent                      *agent.Agent
	project                    *tools.Project
	reviewTools                *agent.ToolRegistry
	reviewing                  bool
	guided                     bool
	inline                     bool
	jobStep                    string
	lastEsc                    time.Time
	projectTrusted             bool
	draftReady                 bool
	mouseOn                    bool
	autoMode                   bool
	judgeModels                []string
	tabs                       []tabContext
	tabIndex                   int
	queued                     []string
	history                    []string
	historyPos                 int
	inlinePrinted              int
	promptTokens, outputTokens int
	reportedCost               float64
	hasCost                    bool
	streamQueue                chan tea.Msg
	messages                   []provider.Message
	viewport                   viewport.Model
	transcript                 string
	toolRows                   map[int]int
	blocks                     []transcriptBlock
	commandMatches             []slashCommand
	fileMatches                []string
	commandIndex               int
	showCommands               bool
	streamBlock                int
	input                      textarea.Model
	width, height              int
	ready, busy                bool
	steer                      chan string
	cancelTurn                 context.CancelFunc
	cancelRequested            bool
	turnStarted                time.Time
	status                     string
	pending                    *approvalMsg
	approvalOffset             int
	approvalQueue              chan approvalMsg
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "mrcode:", err)
		os.Exit(1)
	}
}

func run() error {
	var resume, inline, trusted, gopls, jsonOut, sessionPicker, doctor bool
	if len(os.Args) > 1 && os.Args[1] == "uninstall" {
		var dryRun, purge bool
		for _, arg := range os.Args[2:] {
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
	var sandboxImage, execTask string
	// nextTask returns the first following argument that is not a flag, used as
	// the task for run/-p/exec regardless of where other flags sit.
	nextTask := func(from int) (string, int) {
		for j := from; j < len(os.Args); j++ {
			if !strings.HasPrefix(os.Args[j], "-") {
				return os.Args[j], j + 1
			}
		}
		return "", from
	}
	for i := 1; i < len(os.Args); i++ {
		arg := os.Args[i]
		switch {
		case arg == "version" || arg == "--version" || arg == "-v":
			fmt.Printf("mrcode %s\n", version)
			return nil
		case arg == "help" || arg == "--help" || arg == "-h":
			fmt.Print("Mr. Code — terminal coding agent\n\nUsage: mrcode [-c] [--inline] [--trusted] [--sandbox-image=IMAGE]\n       mrcode run \"task\" | mrcode -p \"task\" | mrcode --exec=\"task\"\n-c resumes. --inline keeps native terminal scrollback.\nrun / -p / --exec run a task headlessly and print the result.\n--json emits JSON event lines with a headless run.\n--sandbox-image runs commands in a local Docker image without network access.\n--trusted allows project edits and removes prompts for this launch.\nUse /connect or set MR_CODE_MODEL, MR_CODE_BASE_URL and MR_CODE_API_KEY.\n")
			return nil
		case arg == "update":
			return installUpdate()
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
	if execTask == "" && !resume && len(os.Args) > 1 {
		if info, err := os.Stat(os.Args[len(os.Args)-1]); err == nil && info.IsDir() {
			if err := os.Chdir(os.Args[len(os.Args)-1]); err == nil {
				resume = false
			}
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
	if doctor {
		fmt.Println(m.doctorReport())
		return nil
	}
	_, err = os.Stat(filepath.Join(m.stateDir, "blueprint.md"))
	m.blueprintLocked = err == nil
	var trustedNow, decided bool
	trustedNow, decided = m.trustProject()
	m.projectTrusted = trustedNow
	if !decided {
		m.blocks = append(m.blocks, transcriptBlock{kind: "notice", title: "Trust this project?", body: "Load this project's instruction files and hooks?\n  /trust yes    /trust no", open: true, at: time.Now()})
	} else if !trustedNow {
		m.blocks = append(m.blocks, transcriptBlock{kind: "notice", title: "Project not trusted", body: "Not loading project instructions or hooks.  /trust yes to enable.", open: true, at: time.Now()})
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
	m.input = textarea.New()
	m.input.Placeholder = "Ask Mr. Code to inspect, change, or explain this project…"
	m.input.Prompt = "› "
	m.input.ShowLineNumbers = false
	m.input.SetHeight(3)
	m.input.MaxHeight = 6
	m.input.CharLimit = 10000
	m.input.Focus()
	m.input.KeyMap.InsertNewline.SetEnabled(false)
	m.viewport = viewport.New(80, 20)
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
	m.agent = &agent.Agent{Model: m.modelName, Tools: registry, OnText: func(s string) { m.streamQueue <- streamMsg{kind: "text", text: s} }, OnReset: func() { m.streamQueue <- streamMsg{kind: "reset"} }, OnToolCall: func(c provider.ToolCall) {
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
			return true, nil
		}
		req := approvalMsg{
			prompt: action + "\n" + detail,
			answer: make(chan bool, 1),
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
		var refused bool
		if !trusted {
			project.ApproveCommand = func(ctx context.Context, action, detail string) (bool, error) {
				refused = true
				emit(map[string]interface{}{"type": "refused", "action": action})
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
		ctx := context.Background()
		instructions, j, _ := m.turnInstructions(ctx, "")
		work := *m.agent
		work.Instructions = instructions + "\n\nExecute this task directly: " + execTask
		if j != nil {
			work.PlanID = j.id
		}
		work.OnText = func(s string) { emit(map[string]interface{}{"type": "text", "text": s}) }
		work.OnToolCall = func(c provider.ToolCall) { emit(map[string]interface{}{"type": "tool_call", "name": c.Name}) }
		work.OnToolResult = func(c provider.ToolCall, r agent.ToolResult, e error) {
			ev := map[string]interface{}{"type": "tool_result", "name": c.Name}
			switch {
			case e != nil:
				ev["error"] = e.Error()
			case r.IsError:
				ev["error"] = r.Content
			default:
				ev["result"] = r.Content
			}
			emit(ev)
		}
		turn, err := work.RunTurn(ctx, nil, execTask)
		if refused {
			fmt.Fprintln(os.Stderr, "mrcode: a step required approval and was refused (not trusted)")
			os.Exit(2)
		}
		if err != nil {
			if errors.Is(err, context.Canceled) {
				fmt.Fprintln(os.Stderr, "mrcode: stopped")
				os.Exit(3)
			}
			fmt.Fprintf(os.Stderr, "mrcode: %v\n", err)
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
	if os.Getenv("MRCODE_NO_UPDATE") == "" {
		go func() {
			update := checkUpdate(false)
			if update.err == nil && update.tag != "" {
				m.streamQueue <- updateMsg{tag: update.tag}
			}
		}()
	}
	var opts []tea.ProgramOption
	if !inline {
		opts = append(opts, tea.WithAltScreen())
	}
	m.mouseOn = true
	opts = append(opts, tea.WithMouseCellMotion())
	p := tea.NewProgram(&m, opts...)
	_, err = p.Run()
	if m.cancelTurn != nil {
		m.cancelTurn()
	}
	return err
}
func firstEnv(names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(os.Getenv(n)); v != "" {
			return v
		}
	}
	return ""
}
func (m *model) waitStream() tea.Cmd {
	return func() tea.Msg { return <-m.streamQueue }
}
func waitApproval(ch <-chan approvalMsg) tea.Cmd { return func() tea.Msg { return <-ch } }
func (m *model) welcome() string {
	row := func(s string) string { return "  " + s }
	rows := []string{"", row(accentBold.Render("C✓ Mr. Code") + dimStyle.Render("   "+version))}
	if m.updateVersion != "" {
		rows = append(rows, row(warningStyle.Render("New version "+m.updateVersion)+dimStyle.Render(" · /update")))
	}
	rows = append(rows, "", row(dimStyle.Render("Workspace  ")+ansi.Strip(m.root)))
	if home, err := os.UserHomeDir(); err == nil && filepath.Clean(home) == m.root {
		rows = append(rows, row(dimStyle.Render("Open inside a project folder to narrow this workspace.")))
	}
	rows = append(rows, "")
	if m.modelName == "" {
		rows = append(rows, row(userStyle.Render("Connect a model to start")))
		rows = append(rows, row(accentStyle.Render("/connect openrouter")+dimStyle.Render("   OpenRouter (own key or browser)")))
		rows = append(rows, row(accentStyle.Render("/connect openai")+"       "+dimStyle.Render("OpenAI API key")))
		rows = append(rows, row(accentStyle.Render("/connect ollama")+"       "+dimStyle.Render("Local Ollama models")))
	} else {
		rows = append(rows, row(dimStyle.Render("Quick start")))
		rows = append(rows, row(accentStyle.Render("/model")+dimStyle.Render("      choose a model        ")+accentStyle.Render("/skills")+dimStyle.Render("   browse skills")))
		rows = append(rows, row(accentStyle.Render("/plan")+dimStyle.Render("       draft a plan          ")+accentStyle.Render("/mcp")+dimStyle.Render("      MCP servers")))
		rows = append(rows, row(accentStyle.Render("/sessions")+dimStyle.Render("   open a conversation   ")+accentStyle.Render("/mode")+dimStyle.Render("     guided / developer")))
	}
	rows = append(rows, "", row(dimStyle.Render("/ commands    /help shortcuts    /quit")))
	return strings.Join(rows, "\n")
}
func (m *model) Init() tea.Cmd {
	var check tea.Cmd
	if m.client != nil {
		check = m.checkConnection(openai.Config{}, false)
	}
	return tea.Batch(textarea.Blink, waitApproval(m.approvalQueue), m.waitStream(), check)
}

func (m *model) checkConnection(config openai.Config, switchProvider bool) tea.Cmd {
	m.checking = true
	client := m.client
	return func() tea.Msg {
		result := connectionMsg{config: config, client: client, switchProvider: switchProvider}
		if switchProvider {
			result.client, result.err = openai.New(result.config)
		}
		if result.err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			result.models, result.err = result.client.Models(ctx)
		}
		return result
	}
}

func (m *model) Update(msg tea.Msg) (_ tea.Model, cmd tea.Cmd) {
	defer func() {
		if !m.inline || m.busy || m.inlinePrinted >= len(m.blocks) {
			return
		}
		var output strings.Builder
		for _, block := range m.blocks[m.inlinePrinted:] {
			if block.kind == "tool" {
				fmt.Fprintf(&output, "\n%s · %s\n%s\n", block.title, block.toolState, block.body)
			} else {
				fmt.Fprintf(&output, "\n%s\n%s\n", block.title, ansi.Strip(block.body))
			}
		}
		m.inlinePrinted = len(m.blocks)
		if output.Len() != 0 {
			cmd = tea.Batch(cmd, tea.Println(output.String()))
		}
	}()
	switch msg := msg.(type) {
	case mcpResult:
		m.mcpPending = false
		if msg.err != nil {
			m.mcpNotice("MCP servers", msg.name+" · "+msg.err.Error())
			return m, nil
		}
		var candidates []agent.Tool
		for _, server := range m.mcpClients {
			candidates = append(candidates, server.tools...)
		}
		candidates = append(candidates, msg.connection.tools...)
		_, err := agent.NewToolRegistry(candidates...)
		if err == nil {
			var data []byte
			data, err = json.MarshalIndent(msg.connection.profile, "", "  ")
			if err == nil {
				err = writeState(filepath.Join(m.stateDir, "mcps", msg.name+".json"), data, false)
			}
		}
		if err != nil {
			m.mcpNotice("MCP servers", msg.name+" · "+err.Error())
			return m, func() tea.Msg { _ = msg.connection.session.Close(); return nil }
		}
		m.mcpClients[msg.name] = msg.connection
		if m.mcpLabels == nil {
			m.mcpLabels = make(map[string]string)
		}
		for qualified, label := range msg.connection.labels {
			m.mcpLabels[qualified] = label
		}
		m.mcpNotice("MCP servers", fmt.Sprintf("%s connected · %d tools", msg.name, len(msg.connection.tools)))
		if m.modelPickerStage == 4 {
			m.mcpCommand("/mcps browse")
		}
		return m, nil
	case provider.Usage:
		m.promptTokens += msg.PromptTokens
		m.outputTokens += msg.CompletionTokens
		m.lastPromptTokens = msg.PromptTokens
		if msg.Cost != nil {
			m.reportedCost += *msg.Cost
			m.hasCost = true
		}
		return m, m.waitStream()
	case updateMsg:
		if m.updateInstalled {
			return m, nil
		}
		if msg.err == nil {
			m.updateVersion = msg.tag
		}
		if msg.requested {
			body := "Mr. Code " + version + " is up to date."
			switch {
			case msg.err != nil:
				body = msg.err.Error()
			case msg.tag != "" && runtime.GOOS == "windows":
				body = msg.tag + " is available. Close Mr. Code and follow the Windows update instructions at " + installGuide
			case msg.tag != "":
				body = msg.tag + " is available. Run /update install, then restart Mr. Code."
			}
			m.addBlock("notice", "Update", body)
		} else if len(m.blocks) == 0 {
			m.refreshTranscript()
		}
		return m, nil
	case updateInstalledMsg:
		if msg.err != nil {
			m.addBlock("notice", "Update failed", msg.err.Error()+"\nTry mrcode update from your regular shell.")
		} else {
			m.updateInstalled = true
			m.updateVersion = ""
			m.addBlock("notice", "Update installed", "Type /quit and start mrcode again to use the new version.")
		}
		return m, nil
	case connectionMsg:
		m.checking = false
		if msg.err != nil {
			if !msg.switchProvider || m.client == nil {
				m.apiStatus = "Check failed · /connect"
			}
			m.addBlock("notice", "API connection", friendlyError(msg.err))
			if m.catalogAfterConnect {
				m.catalogAfterConnect = false
				return m, m.enterPicker(1)
			}
			return m, nil
		}
		if msg.switchProvider {
			if strings.TrimRight(msg.config.BaseURL, "/") != m.baseURL || msg.config.Protocol != m.protocol {
				m.reviewModel = ""
			}
			m.client, m.baseURL, m.modelName = msg.client, strings.TrimRight(msg.config.BaseURL, "/"), msg.config.Model
			m.apiKey, m.protocol = msg.config.APIKey, msg.config.Protocol
			if m.apiKey != "" {
				if m.providerKeys == nil {
					m.providerKeys = make(map[string]string)
				}
				m.providerKeys[m.baseURL] = m.apiKey
			}
			m.lastPromptTokens = 0
			m.agent.Provider, m.agent.Model = m.client, m.modelName
			m.status = "Ready"
			if err := m.saveProvider(); err != nil {
				m.addBlock("notice", "Provider settings", err.Error())
			}
			if m.modelName == "" {
				m.addBlock("notice", "Model catalog ready", "Use /model to browse and /remember to save an API key.")
			}
		}
		m.models = nil
		m.modelCatalog = msg.models
		m.catalogUpdated = time.Now()
		m.contextLimits = make(map[string]int, len(msg.models))
		for _, entry := range msg.models {
			m.models = append(m.models, entry.ID)
			m.contextLimits[entry.ID] = entry.ContextLength
		}
		m.apiStatus = "Connected"
		if m.baseURL == openRouterURL && m.apiKey == "" {
			m.apiStatus = "Catalog available · sign-in required"
		}
		if m.catalogAfterConnect {
			m.catalogAfterConnect = false
			return m, m.enterPicker(2)
		}
		return m, nil
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if !m.ready {
			m.viewport = viewport.New(msg.Width, max(3, msg.Height-12))
			m.viewport.SetContent(m.transcript)
			m.ready = true
		} else {
			m.viewport.Width = msg.Width
			m.viewport.Height = max(3, msg.Height-12)
		}
		m.input.SetWidth(max(1, msg.Width-6))
		m.connectionInput.Width = max(1, msg.Width-8)
		m.modelSearch.Width = max(1, msg.Width-8)
		m.extensionInput.Width = max(1, msg.Width-8)
		m.refreshTranscript()
		return m, nil
	case helperMsg:
		if msg.err != nil {
			m.addBlock("notice", "Helper "+msg.id, "Failed: "+msg.err.Error())
		} else {
			m.addBlock("notice", "Helper "+msg.model, msg.result)
		}
		return m, nil
	case judgeEventMsg:
		prefix := "■"
		if msg.event.Kind == "say" {
			prefix = "●"
		}
		title := fmt.Sprintf("%s %s (%s)", prefix, msg.event.Model, msg.event.Kind)
		m.addBlock("notice", title, msg.event.Text)
		if msg.event.Kind == "stop" {
			m.status = "Judge stopped the work"
		}
		return m, nil
	case streamMsg:
		event := uiEvent(msg)
		if event.kind == "text" {
			var chunks strings.Builder
			chunks.WriteString(event.text)
		drain:
			for range 63 {
				select {
				case next := <-m.streamQueue:
					part, ok := next.(streamMsg)
					if !ok || part.kind != "text" {
						event.text = chunks.String()
						m.handleEvent(event)
						return m, func() tea.Msg { return next }
					}
					chunks.WriteString(part.text)
				default:
					break drain
				}
			}
			event.text = chunks.String()
		}
		m.handleEvent(event)
		return m, m.waitStream()
	case tea.MouseMsg:
		if msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress {
			if m.pending == nil && m.modelPickerStage == 0 && !m.showCommands && m.connectionStep == 0 {
				m.clickTool(msg.Y)
			}
			return m, nil
		}
		if msg.Button != tea.MouseButtonWheelUp && msg.Button != tea.MouseButtonWheelDown {
			return m, nil
		}
		up := msg.Button == tea.MouseButtonWheelUp
		if m.pending != nil || m.modelPickerStage != 0 || m.showCommands {
			key := tea.KeyPgDown
			if up {
				key = tea.KeyPgUp
			}
			return m.Update(tea.KeyMsg{Type: key})
		}
		m.viewport = m.transcriptViewport(m.panel())
		if up {
			m.viewport.ScrollUp(3)
		} else {
			m.viewport.ScrollDown(3)
		}
		m.transcriptScrolled = !m.viewport.AtBottom()
		return m, nil
	case approvalMsg:
		m.pending = &msg
		m.approvalOffset = 0
		if msg.reply != nil {
			m.questionInput = textinput.New()
			m.questionInput.CharLimit = 4000
			m.questionInput.Width = max(1, m.width-10)
			m.status = "Waiting for your answer"
			return m, m.questionInput.Focus()
		}
		m.status = "Waiting for your approval"
		return m, nil
	case approvalDoneMsg:
		if !m.busy {
			return m, waitApproval(m.approvalQueue)
		}
		if msg.approved {
			m.status = "Running approved action"
		} else {
			m.status = "Action denied"
		}
		return m, waitApproval(m.approvalQueue)
	case turnDoneMsg:
		m.busy = false
		m.reviewing = false
		m.cancelTurn = nil
		m.cancelRequested = false
		m.turnStarted = time.Time{}
		m.streamBlock = 0
		m.pending = nil
		for i := range m.blocks {
			if m.blocks[i].toolState == "Running" {
				m.blocks[i].toolState = "Interrupted"
				m.blocks[i].ended = time.Now()
			}
		}
		if len(msg.turn.Messages) > 0 {
			m.messages = msg.turn.Messages
		}
		// If the model called fresh_start, honour it: carry the note and evidence
		// into a fresh context. The old session stays on disk.
		if note, ok := extractFreshStart(msg.turn.Messages); ok && msg.err == nil {
			stateDir := m.stateDir
			projectWorkspace := func(ctx context.Context) string {
				if m.project != nil {
					return m.project.Workspace(ctx)
				}
				return ""
			}
			var evidence string
			if j, err := m.loadJob(); err == nil && j != nil {
				if s, err := j.evaluate(context.Background(), stateDir, projectWorkspace, msg.turn.Messages); err == nil {
					evidence = s.summary
				}
			}
			fresh := []provider.Message{{Role: "user", Content: "Context carried forward by the model:\n" + note + "\n\n" + evidence}}
			previous := m.sessionPath
			m.sessionPath = ""
			if err := m.saveSession(fresh); err != nil {
				m.sessionPath = previous
			} else {
				m.messages = fresh
				m.blocks = nil
				m.inlinePrinted = 0
				m.addBlock("notice", "Fresh context", "Started fresh as the model requested.\n"+note)
			}
		}
		if msg.err != nil {
			if errors.Is(msg.err, context.Canceled) {
				m.addBlock("notice", "Mr. Code", "Cancelled.")
				m.status = "Cancelled"
			} else {
				m.addBlock("notice", "Mr. Code", errorStyle.Render("Stopped: "+friendlyError(msg.err)))
				m.status = "Error"
				if strings.Contains(msg.err.Error(), "model stream:") {
					m.apiStatus = "Request failed · /connect"
				}
			}
		} else {
			m.status = "Ready"
			if !msg.shell {
				m.apiStatus = "Connected"
			}
		}
		if msg.jobStep != "" {
			m.jobStep = msg.jobStep
		}
		if msg.taskStatus != "" {
			m.status = msg.taskStatus
			m.addBlock("notice", "Work", msg.taskStatus)
			if strings.Contains(msg.taskStatus, "Plan drafted") {
				m.draftReady = true
			}
		}
		if len(m.steer) > 0 {
			var drafts []string
			for len(m.steer) > 0 {
				drafts = append(drafts, <-m.steer)
			}
			if draft := m.input.Value(); draft != "" {
				drafts = append(drafts, draft)
			}
			m.input.SetValue(strings.Join(drafts, "\n"))
			m.input.CursorEnd()
			m.status = "Direction returned to draft · Enter sends"
		}
		m.flushTranscript()
		m.steer = nil
		if msg.err == nil {
			if cmd := m.sendQueued(); cmd != nil {
				return m, tea.Batch(m.waitStream(), cmd)
			}
		}
		return m, m.waitStream()

	case tea.KeyMsg:
		m.initTabs()
		if m.pending == nil && m.connectionStep == 0 && m.modelPickerStage == 0 {
			if msg.Type == tea.KeyCtrlO || (msg.Type == tea.KeyRunes && len(msg.Runes) == 1 && msg.Runes[0] == '\x0f') {
				for i := len(m.blocks) - 1; i >= 0; i-- {
					if m.blocks[i].kind == "tool" {
						m.blocks[i].open = !m.blocks[i].open
						m.refreshTranscript()
						break
					}
				}
				return m, nil
			}
			if msg.Type == tea.KeyF2 && !m.busy {
				return m, m.cycleModel(true)
			}
		}
		if msg.Type == tea.KeyCtrlP && m.pending == nil && m.connectionStep == 0 && m.modelPickerStage == 0 && m.input.Value() == "" {
			m.input.SetValue("/")
			m.input.CursorEnd()
			m.updateCommandPicker()
			return m, nil
		}
		if msg.Type == tea.KeyCtrlR {
			m.transcriptScrolled = false
			m.refreshTranscript()
			return m, nil
		}
		if (msg.Type == tea.KeyUp || msg.Type == tea.KeyDown) && !m.busy && m.connectionStep == 0 && m.modelPickerStage == 0 && m.pending == nil {
			if m.showCommands {
				if msg.Type == tea.KeyUp {
					m.commandIndex = max(0, m.commandIndex-1)
				} else {
					count := len(m.commandMatches)
					if len(m.fileMatches) > 0 {
						count = len(m.fileMatches)
					}
					m.commandIndex = min(count-1, m.commandIndex+1)
				}
			} else {
				m.promptHistory(msg.Type == tea.KeyUp)
			}
			return m, nil
		}
		if msg.Type == tea.KeyTab && m.busy && len(m.queued) > 0 {
			next := m.queued[0]
			m.queued = m.queued[1:]
			select {
			case m.steer <- next:
				m.status = "Steered: " + next
			default:
				m.queued = append([]string{next}, m.queued...)
				m.status = "Steer channel full"
			}
			return m, nil
		}
		if msg.Type == tea.KeyCtrlC && m.cancelRequested {
			return m, tea.Quit
		}
		if msg.Type == tea.KeyCtrlC && m.busy && m.cancelTurn != nil {
			m.cancelTurn()
			m.cancelRequested = true
			m.status = "Cancelling · Ctrl+C exits"
			if m.pending != nil {
				m.pending.answer <- false
				m.pending = nil
				return m, func() tea.Msg { return approvalDoneMsg{} }
			}
			return m, nil
		}
		if m.modelPickerStage != 0 && m.pending == nil {
			return m, m.updateModelPicker(msg)
		}
		if m.connectionStep > 0 {
			switch msg.String() {
			case "ctrl+b":
				if m.connectionStep == 3 && m.connectionDraft.BaseURL == openRouterURL {
					return m, m.startConnection("openrouter", true)
				}
				return m, nil
			case "esc", "ctrl+c":
				m.connectionStep = 0
				m.connectionDraft = openai.Config{}
				m.connectionInput.Reset()
				if m.catalogAfterConnect {
					m.catalogAfterConnect = false
					return m, m.enterPicker(1)
				}
				return m, m.input.Focus()
			case "enter":
				value := strings.TrimSpace(m.connectionInput.Value())
				switch m.connectionStep {
				case 1:
					if value == "" {
						value = m.connectionInput.Placeholder
					}
					m.connectionDraft.BaseURL = value
					m.connectionInput.Reset()
					m.connectionInput.Placeholder = ""
					if strings.TrimRight(value, "/") == m.baseURL {
						m.connectionInput.SetValue(m.modelName)
					}
					m.connectionInput.CursorEnd()
				case 2:
					m.connectionDraft.Model = value
					m.connectionInput.Reset()
					m.connectionInput.EchoMode = textinput.EchoPassword
				case 3:
					if value == "" {
						value = providerEnvKey(m.connectionDraft.BaseURL)
					}
					if value == "" && strings.TrimRight(m.connectionDraft.BaseURL, "/") == m.baseURL {
						value = m.apiKey
					}
					if value == "" {
						value = m.rememberedProvider(m.connectionDraft.BaseURL).Key
					}
					m.connectionDraft.APIKey = value
					check := m.checkConnection(m.connectionDraft, true)
					m.connectionDraft = openai.Config{}
					m.connectionStep = 0
					m.connectionInput.Reset()
					return m, tea.Batch(m.input.Focus(), check)
				}
				m.connectionStep++
				return m, nil
			}
		}
		if m.pending != nil {
			if m.pending.reply != nil && msg.Type != tea.KeyPgUp && msg.Type != tea.KeyPgDown {
				switch msg.Type {
				case tea.KeyEnter, tea.KeyEsc:
					answer := ""
					if msg.Type == tea.KeyEnter {
						answer = strings.TrimSpace(m.questionInput.Value())
					}
					m.pending.reply <- answer
					m.pending = nil
					m.status = "Continuing"
					return m, waitApproval(m.approvalQueue)
				default:
					var cmd tea.Cmd
					m.questionInput, cmd = m.questionInput.Update(msg)
					return m, cmd
				}
			}
			switch msg.String() {
			case "pgup":
				m.approvalOffset = max(0, m.approvalOffset-max(1, m.height/2-2))
				return m, nil
			case "pgdown":
				lines := strings.Split(wrapANSI(ansi.Strip(m.pending.prompt), max(1, m.width-10)), "\n")
				page := max(1, m.height/2-2)
				m.approvalOffset = min(max(0, len(lines)-page), m.approvalOffset+page)
				return m, nil
			case "y", "Y":
				m.pending.answer <- true
				m.pending = nil
				return m, func() tea.Msg { return approvalDoneMsg{approved: true} }
			case "a", "A":
				m.setAutoMode(true)
				m.addBlock("notice", "Auto mode", "On — Mr. Code will proceed without asking. Use /auto off to turn it back to approvals.")
				m.pending.answer <- true
				m.pending = nil
				return m, func() tea.Msg { return approvalDoneMsg{approved: true} }
			case "n", "N", "esc", "ctrl+c":
				if (msg.String() == "esc" || msg.String() == "ctrl+c") && m.cancelTurn != nil {
					m.cancelTurn()
					m.cancelRequested = true
				}
				m.pending.answer <- false
				m.pending = nil
				m.status = "Denied"
				return m, func() tea.Msg { return approvalDoneMsg{} }
			}
			return m, nil
		}
		if m.showCommands {
			switch msg.String() {
			case "up":
				if m.commandIndex > 0 {
					m.commandIndex--
				}
				return m, nil
			case "down":
				if m.commandIndex+1 < len(m.commandMatches) {
					m.commandIndex++
				}
				return m, nil
			case "pgup":
				m.commandIndex = max(0, m.commandIndex-max(1, (m.height-9)/2))
				return m, nil
			case "pgdown":
				m.commandIndex = min(len(m.commandMatches)-1, m.commandIndex+max(1, (m.height-9)/2))
				return m, nil
			case "esc":
				m.showCommands = false
				m.input.Reset()
				return m, nil
			case "tab":
				if len(m.commandMatches) > 0 {
					m.input.SetValue("/" + m.commandMatches[m.commandIndex].Name + " ")
					m.input.CursorEnd()
					m.showCommands = false
				}
				return m, nil
			}
		}
		switch msg.String() {
		case "esc", "ctrl+c":
			if m.busy {
				if m.cancelTurn != nil {
					m.cancelTurn()
				}
				m.cancelRequested = true
				m.status = "Cancelling · Ctrl+C exits"
				return m, nil
			}
			if msg.String() == "ctrl+c" {
				return m, tea.Quit
			}
			now := time.Now()
			if now.Sub(m.lastEsc) < 500*time.Millisecond {
				m.lastEsc = time.Time{}
				m.addBlock("notice", "Rewind", "Use /rewind chat or /rewind code. Files unchanged by Esc Esc.")
				return m, nil
			}
			m.lastEsc = now
			m.status = "Esc again to rewind"
			return m, nil
		case "ctrl+l":
			m.transcriptScrolled = false
			m.viewport.GotoBottom()
			if !m.inline {
				return m, tea.ClearScreen
			}
			return m, nil
		case "pgup", "pgdown":
			if m.showCommands && m.modelPickerStage == 0 && m.connectionStep == 0 {
				page := max(1, (m.height-9)/2)
				count := len(m.commandMatches)
				if len(m.fileMatches) > 0 {
					count = len(m.fileMatches)
				}
				if msg.String() == "pgup" {
					m.commandIndex = max(0, m.commandIndex-page)
				} else {
					m.commandIndex = min(count-1, m.commandIndex+page)
				}
				return m, nil
			}
			m.viewport = m.transcriptViewport(m.panel())
			var c tea.Cmd
			m.viewport, c = m.viewport.Update(msg)
			m.transcriptScrolled = !m.viewport.AtBottom()
			return m, c
		case "ctrl+j":
			var c tea.Cmd
			m.input, c = m.input.Update(tea.KeyMsg{Type: tea.KeyEnter})
			return m, c
		case "enter":
			for i := len(m.blocks) - 1; i >= 0 && strings.TrimSpace(m.input.Value()) == ""; i-- {
				if m.blocks[i].kind == "tool" && !m.blocks[i].open {
					m.blocks[i].open = true
					m.refreshTranscript()
					return m, nil
				}
			}
			if m.showCommands && len(m.fileMatches) > 0 {
				m.input.SetValue("@" + m.fileMatches[m.commandIndex] + " ")
			} else if m.showCommands && len(m.commandMatches) > 0 {
				m.input.SetValue("/" + m.commandMatches[m.commandIndex].Name)
			}
			text := strings.TrimSpace(m.input.Value())
			if text == "" {
				return m, nil
			}
			m.input.Reset()
			m.showCommands = false
			if text == "/quit" || text == "/exit" {
				if m.cancelTurn != nil {
					m.cancelTurn()
				}
				return m, tea.Quit
			}
			if text == "/clear" || text == "/new" || text == "/reset" {
				if m.busy {
					m.status = "Wait for the current turn to finish before clearing"
					return m, nil
				}
				m.messages = nil
				m.sessionPath = ""
				m.blocks = nil
				m.inlinePrinted = 0
				m.refreshTranscript()
				m.status = "Conversation cleared"
				return m, nil
			}
			if strings.HasPrefix(text, "/") {
				parts := strings.Fields(text)
				command := strings.TrimPrefix(parts[0], "/")
				switch command {
				case "cancel":
					if m.cancelTurn != nil {
						m.cancelTurn()
						m.cancelRequested = true
						m.status = "Cancelling · Ctrl+C exits"
					} else {
						m.addBlock("notice", "Cancel", "There is no active turn.")
					}
					return m, nil
				case "resume", "sessions":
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
				case "context":
					body := fmt.Sprintf("Workspace: %s\nModel: %s\nSaved messages in context: %d", m.root, m.modelName, len(m.messages))
					if m.blueprintLocked {
						body += "\nLocked blueprint is included."
					}
					if m.activeSkill != "" {
						body += "\nA selected skill is included."
					}
					if m.lastPromptTokens > 0 {
						body += fmt.Sprintf("\nLast reported prompt: %d tokens", m.lastPromptTokens)
					}
					m.addBlock("notice", "Context", body)
					return m, nil
				case "permissions":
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
						body += "\nShell commands ask for approval and run with your OS account’s permissions."
					}
					m.addBlock("notice", "Permissions", body)
					return m, nil
				case "update":
					if m.updateInstalled {
						m.addBlock("notice", "Update installed", "Type /quit and start mrcode again.")
						return m, nil
					}
					if len(parts) == 1 {
						m.addBlock("notice", "Update", "Checking for the latest release…")
						return m, func() tea.Msg { return checkUpdate(true) }
					}
					if len(parts) != 2 || parts[1] != "install" {
						m.addBlock("notice", "Update", "Use /update to check or /update install to install the latest release.")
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
					executable, err := os.Executable()
					if err != nil {
						m.addBlock("notice", "Update failed", err.Error())
						return m, nil
					}
					return m, tea.ExecProcess(exec.Command(executable, "update"), func(err error) tea.Msg { return updateInstalledMsg{err} })
				case "rewind":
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
				case "handoff", "import":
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
				case "trust":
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
				case "auto":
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
				case "rules":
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
				case "fork":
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
					m.addBlock("notice", "Session forked", "Original session preserved. This copy can diverge independently.")
					logEvent("session", fmt.Sprintf("forked from %s", oldPath), nil)
					return m, nil
				case "rename":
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
				case "todo":
					if data, err := os.ReadFile(filepath.Join(m.stateDir, "todo.md")); err == nil && len(data) > 0 {
						m.addBlock("notice", "Task list", string(data))
					} else {
						m.addBlock("notice", "Task list", "No task list yet. Ask Mr. Code to create one with the todo_list tool.")
					}
					return m, nil
				case "memory":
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
				case "settings":
					info := fmt.Sprintf("Version: %s\nModel: %s\nProvider: %s\nWorkspace: %s\nInline: %t\nGuided: %t", version, m.modelName, m.baseURL, m.root, m.inline, m.guided)
					if m.blueprintLocked {
						info += "\nBlueprint: locked"
					}
					info += "\nState: " + m.stateDir
					rules := m.loadRules()
					if len(rules) > 0 {
						info += fmt.Sprintf("\nRules: %d saved", len(rules))
					}
					m.addBlock("notice", "Settings", info)
					return m, nil
				case "theme":
					name := strings.TrimSpace(strings.TrimPrefix(text, "/theme"))
					if name == "" {
						name = "dark"
					}
					m.addBlock("notice", "Theme", m.applyTheme(name))
					return m, nil
				case "mouse":
					m.mouseOn = !m.mouseOn
					if m.mouseOn {
						m.addBlock("notice", "Mouse", "ON — wheel scrolls. To select text, use your terminal's select (Option/Shift+drag) or turn mouse off with /mouse.")
						return m, func() tea.Msg { return tea.EnableMouseCellMotion() }
					}
					m.addBlock("notice", "Mouse", "OFF — select and copy text natively. Scroll with PgUp/PgDn. /copy copies the last reply.")
					return m, func() tea.Msg { return tea.DisableMouse() }
				case "tui":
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
				case "doctor":
					m.addBlock("notice", "Diagnostics", m.doctorReport())
					return m, nil
				case "copy":
					m.copyLastResponse()
					return m, nil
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
				case "judge", "team":
					if command == "team" {
						msg := "Worker: " + m.modelName
						if len(m.judgeModels) == 0 {
							msg += "\nNo judges active. Use /judge <model-id> to add one."
						} else {
							for _, j := range m.judgeModels {
								msg += "\nJudge: " + j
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
						m.addBlock("notice", "Judge", "Use /judge <model-id> to add a judge, or /judge off to remove all judges.")
						return m, nil
					}
					if parts[1] == "off" {
						m.judgeModels = nil
						m.addBlock("notice", "Judge", "All judges removed.")
						return m, nil
					}
					modelID := strings.Join(parts[1:], " ")
					if m.modelName == "" {
						m.addBlock("notice", "Judge", "Set a worker model first with /model <id>.")
						return m, nil
					}
					if modelID == m.modelName {
						m.addBlock("notice", "Judge", "The judge model must be different from the worker.")
						return m, nil
					}
					for _, existing := range m.judgeModels {
						if existing == modelID {
							m.addBlock("notice", "Judge", modelID+" is already a judge.")
							return m, nil
						}
					}
					m.judgeModels = append(m.judgeModels, modelID)
					m.addBlock("notice", "Judge", "Added judge: "+modelID+"\n"+fmt.Sprintf("%d judge(s) active. The team will judge after each tool action.", len(m.judgeModels)))
					return m, nil
				case "mode":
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
				case "work", "goal", "discuss", "plan", "btw":
					if m.busy || m.client == nil || m.checking || m.modelName == "" || (m.baseURL == openRouterURL && m.apiKey == "") {
						m.status = "Connect a model and finish the current turn first"
						return m, nil
					}
					prompt := strings.TrimSpace(strings.TrimPrefix(text, "/"+command))
					if command == "goal" {
						command = "work"
						if !m.blueprintLocked {
							command = "plan"
						}
					}
					if command == "plan" && prompt == "" {
						m.addBlock("notice", "Planning", "Type /plan followed by what you want to build.\nMr. Code will draft requirements, design, and acceptance checks.\nEach check uses: - [ ] what to verify :: the exact shell command.\nWhen ready, use /lock draft to lock it and /work to build.")
						return m, nil
					}
					if command == "discuss" && prompt == "" {
						m.addBlock("notice", "Discuss", "Use /discuss followed by what you want to talk about.\nMr. Code will investigate using read-only tools and explain tradeoffs.")
						return m, nil
					}
					if command == "work" && prompt == "" && !m.blueprintLocked {
						m.addBlock("notice", "Work", "No blueprint is locked. Use /plan to draft one, review it, then /lock draft to approve it.\nThen use /work to build it.")
						return m, nil
					}
					if command != "work" && prompt == "" {
						m.addBlock("notice", "Command", "Use /"+command+" followed by your request.")
						return m, nil
					}
					if command == "plan" {
						m.addBlock("notice", "Planning", "Drafting your plan with requirements and acceptance checks…")
					}
					m.busy = true
					m.status = "Waiting for model · Esc cancels"
					m.addBlock("user", "You", text)
					return m, m.runTurn(prompt, command)
				case "proof", "tasks", "fresh":
					if m.busy {
						m.status = "Stop or finish the current turn first"
						return m, nil
					}
					j, err := m.loadJob()
					if err != nil {
						m.addBlock("notice", "Job", err.Error())
						return m, nil
					}
					stateDir := m.stateDir
					projectWorkspace := func(ctx context.Context) string {
						if m.project != nil {
							return m.project.Workspace(ctx)
						}
						return ""
					}
					var status jobStatus
					if j != nil {
						status, err = j.evaluate(context.Background(), stateDir, projectWorkspace, m.messages)
					} else {
						status.summary = "Open · no blueprint is locked; use /lock to take a snapshot"
						status.pending = true
					}
					if err != nil {
						m.addBlock("notice", "Job", err.Error())
						return m, nil
					}
					body := strings.TrimSpace(status.summary + "\n\n" + status.details)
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
					m.blocks = nil
					m.inlinePrinted = 0
					m.addBlock("notice", "Fresh context", note+"\n\n"+body)
					return m, nil
				case "review":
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
					if m.busy {
						m.status = "Stop or finish the current turn first"
						return m, nil
					}
					guard, err := m.lockWork()
					if err != nil {
						m.addBlock("notice", "Blueprint", err.Error())
						return m, nil
					}
					defer guard.Close()
					path := filepath.Join(m.stateDir, "blueprint.md")
					if command == "unlock" {
						err = os.Remove(path)
						if err == nil || errors.Is(err, os.ErrNotExist) {
							m.blueprintLocked = false
							m.addBlock("notice", "Blueprint unlocked", "Use /lock to take a new snapshot.")
							return m, nil
						}
					} else {
						names := []string{"REQUIREMENTS.md", "DESIGN.md", "TASKS.md"}
						file := strings.TrimSpace(strings.TrimPrefix(text, "/lock"))
						var body []byte
						if file == "draft" {
							names = []string{"Reviewed draft"}
							body, err = os.ReadFile(filepath.Join(m.stateDir, "blueprint-draft.md"))
							if errors.Is(err, os.ErrNotExist) {
								err = errors.New("use /plan to prepare a draft before locking it")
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
							err = writeState(path, body, true)
						}
						if err == nil {
							m.blueprintLocked = true
							m.draftReady = false
							j, _ := m.loadJob()
							if j != nil {
								m.jobStep = j.roadLabel()
							}
							m.addBlock("notice", "Blueprint locked", strings.Join(names, "\n"))
							return m, nil
						}
						if errors.Is(err, os.ErrExist) {
							m.blueprintLocked = true
							err = errors.New("a blueprint is already locked; use /unlock to replace it")
						}
					}
					m.addBlock("notice", "Blueprint", err.Error())
					return m, nil
				case "connect":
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
				case "remember":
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
				case "status", "usage":
					endpoint, _ := url.Parse(m.baseURL)
					host := ""
					if endpoint != nil {
						host = endpoint.Host
					}
					usage := fmt.Sprintf("%d input tokens · %d output tokens reported this run", m.promptTokens, m.outputTokens)
					if m.hasCost {
						usage += fmt.Sprintf(" · $%.4f reported cost", m.reportedCost)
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
				case "help":
					var lines []string
					for _, c := range slashCommands {
						lines = append(lines, fmt.Sprintf("/%-10s %s", c.Name, c.Description))
					}
					m.addBlock("notice", "Commands", strings.Join(lines, "\n")+"\n\nEnter sends · Ctrl+J adds a line · Ctrl+C cancels/quits · PgUp/PgDn scroll · Ctrl+L latest")
					return m, nil
				case "model", "models", "providers":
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
				case "skill", "skills":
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
				case "mcp", "mcps":
					return m, m.mcpCommand(text)
				default:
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
			}
			if strings.HasPrefix(text, "!") {
				m.saveHistory(text)
				return m, m.queueEnter(text)
			}
			if m.client == nil || m.checking || m.modelName == "" || (m.baseURL == openRouterURL && m.apiKey == "") {
				m.input.SetValue(text)
				m.input.CursorEnd()
				if m.baseURL == openRouterURL && m.apiKey == "" {
					m.status = "OpenRouter needs an API key before sending"
					return m, m.startConnection("openrouter", true)
				}
				m.status = "Use /connect and choose a model with /model"
				return m, nil
			}
			m.saveHistory(text)
			return m, m.queueEnter(text)
		}
	}
	var c tea.Cmd
	if m.connectionStep > 0 {
		m.connectionInput, c = m.connectionInput.Update(msg)
		return m, c
	}
	before := m.input.Value()
	m.input, c = m.input.Update(msg)
	if m.input.Value() != before {
		m.updateCommandPicker()
	}
	return m, c
}
func (m *model) runTurn(text string, action ...string) tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelTurn = cancel
	m.turnStarted = time.Now()
	act := ""
	if len(action) > 0 {
		act = action[0]
	}
	logEvent("turn", fmt.Sprintf("start model=%s action=%s", m.modelName, act), nil)
	m.steer = make(chan string, 16)
	history, steer, review := m.messages, m.steer, m.reviewing
	activeSkill := m.activeSkill
	draft, side, build := act == "plan", act == "btw", act == "work"
	discuss := draft || act == "discuss" || side
	var toolset []agent.Tool
	if !review && !discuss {
		toolset = m.mcpFilteredTools()
	}
	return func() tea.Msg {
		defer cancel()
		work := *m.agent
		work.Steer = steer
		work.OnUsage = func(usage provider.Usage) { m.streamQueue <- usage }
		work.Checkpoint = func(msgs []provider.Message) error { return m.saveSession(msgs) }
		if side {
			work.Checkpoint = nil
		}
		if discuss {
			work.Tools = m.reviewTools
		}
		if review {
			if m.reviewModel != "" {
				work.Model = m.reviewModel
			}
			work.Tools = m.reviewTools
			diff, err := m.projectDiff(ctx)
			if err != nil {
				m.streamQueue <- turnDoneMsg{err: err}
				return nil
			}
			text += "\n\nProject diff (including unignored new files):\n" + diff
		} else if len(toolset) > 0 {
			registry, err := agent.NewToolRegistry(toolset...)
			if err != nil {
				m.streamQueue <- turnDoneMsg{err: err}
				return nil
			}
			work.Tools = registry
		}
		if build {
			guard, err := m.lockWork()
			if err != nil {
				m.streamQueue <- turnDoneMsg{err: err}
				return nil
			}
			defer guard.Close()
		}
		var turn agent.Turn
		instructions, j, err := m.turnInstructions(ctx, activeSkill)
		var taskStatus, step string
		if err == nil && build && j != nil && len(j.obligations) == 0 {
			err = errors.New("add acceptance checks to the blueprint and use /lock before starting /work")
		}
		if err == nil && build && j == nil {
			err = errors.New("use /plan and /lock draft before building a job")
		}
		if err == nil && build && j != nil {
			path := filepath.Join(m.stateDir, "jobs", j.id, "objective")
			objective, readErr := os.ReadFile(path)
			if errors.Is(readErr, os.ErrNotExist) && text != "" {
				readErr = writeState(path, []byte(text), true)
				if readErr == nil || errors.Is(readErr, os.ErrExist) {
					objective, readErr = os.ReadFile(path)
				}
			}
			if errors.Is(readErr, os.ErrNotExist) {
				readErr = errors.New("use /work <objective> to start the job")
			}
			if readErr == nil && text != "" && text != string(objective) {
				readErr = errors.New("a job already has a locked objective; use /work to resume it or /unlock and /lock to agree a revised blueprint")
			}
			err = readErr
			if err == nil {
				session := filepath.Join(m.stateDir, "session-job-"+j.id+".json")
				if data, loadErr := os.ReadFile(session); loadErr == nil {
					err = json.Unmarshal(data, &history)
				} else if !errors.Is(loadErr, os.ErrNotExist) {
					err = loadErr
				}
				work.Checkpoint = func(messages []provider.Message) error { return m.saveSession(messages, session) }
				j.objective = string(objective)
				text = "Continue the locked objective from the next open acceptance check. Inspect current files before editing, especially after interruption.\n\nLocked objective: " + j.objective
			}
		}
		if err == nil {
			work.Instructions = instructions
			work.RecordExecution = m.recordExecution
			work.Drive = build
			if j != nil {
				work.PlanID = j.id
			}
			if discuss {
				work.Instructions += "\n\nDiscuss the owner's intent and investigate using read-only tools. Explain tradeoffs or ask a focused question if the answer would change what gets built."
			}
			if draft {
				work.Instructions += "\nPlan this together with the owner. Investigate the project with read-only tools. Draft the objective, design and acceptance checks in plain text. Each check: - [ ] Requirement :: exact shell command."
			}
			if (build || review) && j != nil {
				stateDir := m.stateDir
				projectWorkspace := func(ctx context.Context) string {
					if m.project != nil {
						return m.project.Workspace(ctx)
					}
					return ""
				}
				work.Progress = func(ctx context.Context, messages []provider.Message) (string, bool, error) {
					s, err := j.evaluate(ctx, stateDir, projectWorkspace, messages)
					return "\n\nProof from actual results:\n" + s.summary + "\n" + s.details, s.pending, err
				}
			}
			if build {
				work.ContextBytes = 96 << 10
				if limit := m.contextLimits[work.Model]; limit > 0 {
					work.ContextBytes = min(work.ContextBytes, limit*2)
				}
				work.Instructions += "\nChoose implementation steps within the original plan. Compare alternatives when a design choice matters. Run the exact locked checks through normal approval and verify the actual project. For a decision that changes the locked plan, start your reply with NEEDS_OWNER: and state the evidence and choice."
			}
			if build && len(m.judgeModels) > 0 && m.client != nil {
				team := &agent.Team{Worker: &work, Stop: cancel, OnJudgeEvent: func(e agent.JudgeEvent) {
					m.streamQueue <- judgeEventMsg{e}
				}}
				for _, judgeID := range m.judgeModels {
					judge := &agent.Agent{
						Provider:        m.client,
						Model:           judgeID,
						Tools:           m.reviewTools,
						Instructions:    instructions + "\nYou are a judge. Use list_files, read_file, search_files, and project_map to verify claims. NEVER edit or run commands.",
						PlanID:          work.PlanID,
						RecordExecution: m.recordExecution,
						ContextBytes:    48 << 10,
					}
					if limit := m.contextLimits[judgeID]; limit > 0 {
						judge.ContextBytes = min(judge.ContextBytes, limit*2)
					}
					team.Judges = append(team.Judges, judge)
				}
				turn, err = agent.RunTeam(ctx, team, history, text)
			} else {
				turn, err = work.RunTurn(ctx, history, text)
			}
			if draft && err == nil && len(turn.Messages) > 0 {
				body := turn.Messages[len(turn.Messages)-1].Content
				if _, obligations := parseObligations(body); len(obligations) != 0 {
					err = writeState(filepath.Join(m.stateDir, "blueprint-draft.md"), []byte(body), false)
					if err == nil {
						taskStatus = fmt.Sprintf("Plan drafted · %d acceptance check(s). Review above, then /lock draft to approve or /plan again to revise.", len(obligations))
					}
				}
			}
			if j != nil && (build || review) && !errors.Is(err, context.Canceled) {
				stateDir := m.stateDir
				projectWorkspace := func(ctx context.Context) string {
					if m.project != nil {
						return m.project.Workspace(ctx)
					}
					return ""
				}
				s, proofErr := j.evaluate(context.Background(), stateDir, projectWorkspace, turn.Messages)
				if proofErr == nil {
					taskStatus = s.summary
					if build {
						j.step = s.step
						step = j.roadLabel()
						if saveErr := m.saveJobStep(j); err == nil {
							err = saveErr
						}
					}
				} else if err == nil {
					err = proofErr
				}
			}
		}
		if draft && taskStatus != "" {
			logEvent("plan", taskStatus, nil)
		}
		if err != nil {
			logEvent("turn", "error", err)
		} else {
			logEvent("turn", fmt.Sprintf("done tools=%d status=%s", turn.ToolCalls, taskStatus), nil)
		}
		if side {
			turn.Messages = nil
		}
		m.streamQueue <- turnDoneMsg{turn: turn, err: err, taskStatus: taskStatus, jobStep: step}
		return nil
	}
}
func (m *model) handleEvent(e uiEvent) {
	switch e.kind {
	case "reset":
		if m.streamBlock > 0 && m.streamBlock <= len(m.blocks) {
			m.blocks = append(m.blocks[:m.streamBlock-1], m.blocks[m.streamBlock:]...)
		}
		m.streamBlock = 0
		m.status = "Stream stalled · retrying"
	case "text":
		if m.streamBlock == 0 {
			title := "Mr. Code"
			if m.reviewing {
				title = "Review"
				if m.reviewModel != "" {
					title += " · " + m.reviewModel
				}
			}
			m.blocks = append(m.blocks, transcriptBlock{kind: "assistant", title: title, open: true, at: time.Now()})
			m.streamBlock = len(m.blocks)
		}
		m.blocks[m.streamBlock-1].body += ansi.Strip(e.text)
		m.status = "Writing · Esc cancels"
	case "tool":
		m.streamBlock = 0
		toolTitle := m.mcpDisplay(e.call.Name)
		if _, isMCP := m.mcpLabels[e.call.Name]; !isMCP {
			if args := toolArgs(e.call.Arguments); args != "" {
				toolTitle += "  " + args
			}
		}
		m.blocks = append(m.blocks, transcriptBlock{kind: "tool", title: toolTitle, toolID: e.call.ID, toolState: "Running", at: time.Now(), started: time.Now()})
		m.status = "Running " + m.mcpDisplay(e.call.Name)
	case "output", "result":
		i := len(m.blocks) - 1
		for i >= 0 {
			block := m.blocks[i]
			if block.kind == "tool" && block.toolState == "Running" && (e.kind == "output" || block.toolID == e.call.ID) {
				break
			}
			i--
		}
		if i < 0 {
			if e.kind == "output" {
				return
			}
			i = len(m.blocks)
			m.blocks = append(m.blocks, transcriptBlock{kind: "tool", title: m.mcpDisplay(e.call.Name), toolID: e.call.ID})
		}
		block := &m.blocks[i]
		block.body = ansi.Strip(e.text)
		if e.kind == "result" {
			block.toolState = "Done"
			block.ended = time.Now()
			if strings.HasPrefix(e.text, "ERROR:") {
				block.toolState = "Failed"
				block.open = true
			}
			if strings.HasPrefix(e.text, "FRESH_START:") {
				note := strings.TrimPrefix(e.text, "FRESH_START:")
				m.addBlock("notice", "Fresh context requested", "Mr. Code wants to start fresh with this note:\n"+note+"\n\nUse /fresh <note> to confirm. The current session stays on disk.")
			}
			m.status = "Waiting for model · Esc cancels"
		}
	}
	m.refreshTranscript()
}

// costInfo returns the session cost string and whether it is an estimate.
// Uses the provider-reported cost when available, otherwise estimates from the
// model's published per-million-token prices.
func (m *model) costInfo() (string, bool) {
	if m.hasCost {
		return fmt.Sprintf("$%.4f", m.reportedCost), false
	}
	if m.promptTokens == 0 && m.outputTokens == 0 {
		return "", false
	}
	for _, entry := range m.modelCatalog {
		if entry.ID != m.modelName {
			continue
		}
		prompt, err1 := entry.Pricing.Prompt.Float64()
		completion, err2 := entry.Pricing.Completion.Float64()
		if err1 != nil || err2 != nil {
			return "", false
		}
		est := float64(m.promptTokens)/1e6*prompt + float64(m.outputTokens)/1e6*completion
		if est <= 0 {
			return "", false
		}
		return fmt.Sprintf("$%.4f", est), true
	}
	return "", false
}

// extractFreshStart finds a fresh_start tool result in the turn and returns its
// note. The tool returns "FRESH_START:<note>" as its result content.
func extractFreshStart(messages []provider.Message) (string, bool) {
	for _, msg := range messages {
		if msg.Role == "tool" && strings.HasPrefix(strings.TrimSpace(msg.Content), "FRESH_START:") {
			return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(msg.Content), "FRESH_START:")), true
		}
	}
	return "", false
}

func (m *model) addBlock(kind, title, body string) {
	m.blocks = append(m.blocks, transcriptBlock{kind: kind, title: title, body: body, open: true, at: time.Now()})
	m.refreshTranscript()
}

func (m *model) refreshTranscript() {
	w := max(1, m.width-2)
	if m.width == 0 {
		w = 76
	}
	var rows []string
	m.toolRows = make(map[int]int)
	row := 0
	if len(m.blocks) == 0 {
		rows = append(rows, wrapANSI(m.welcome(), w))
	}
	indent := func(s string, pad int) string {
		prefix := strings.Repeat(" ", pad)
		var out []string
		for _, line := range strings.Split(s, "\n") {
			out = append(out, prefix+line)
		}
		return strings.Join(out, "\n")
	}
	for i, b := range m.blocks {
		if b.kind == "tool" {
			m.toolRows[row] = i
			row++
			icon := "▸"
			if b.open {
				icon = "▾"
			}
			meta := "  · " + b.toolState
			if e := b.elapsed(); e != "" {
				meta += " · " + e
			} else if b.toolState == "Running" {
				meta += " · " + time.Since(b.started).Truncate(time.Second).String()
			}
			line := "    " + toolStyle.Render(icon+" "+b.title) + dimStyle.Render(meta)
			if !b.open && b.body != "" {
				preview := strings.TrimSpace(b.body)
				if b.toolState == "Running" {
					preview = preview[strings.LastIndex(preview, "\n")+1:]
				} else {
					preview, _, _ = strings.Cut(preview, "\n")
				}
				if preview != "" {
					line += "   " + dimStyle.Render(ansi.Truncate(preview, 60, "…"))
				}
			}
			rows = append(rows, ansi.Truncate(line, w, "…"))
			row++
			if b.open && b.body != "" {
				for _, bl := range strings.Split(wrapANSI(b.body, w-8), "\n") {
					rows = append(rows, dimStyle.Render("      "+bl))
					row++
				}
			}
			continue
		}
		if len(rows) > 0 {
			rows = append(rows, "")
			row++
		}
		if b.kind == "notice" {
			head := "  " + accentStyle.Render("· "+ansi.Strip(b.title))
			if !b.at.IsZero() {
				head += dimStyle.Render("   " + b.at.Local().Format("15:04"))
			}
			rows = append(rows, ansi.Truncate(head, w, "…"))
			row++
			if b.body != "" {
				body := b.body
				if b.title == "Project diff" {
					body = colorizeDiff(body)
				}
				rows = append(rows, indent(wrapANSI(body, w-6), 4))
				row += strings.Count(body, "\n") + 1
			}
			continue
		}
		style := assistantStyle
		label := "Mr. Code"
		if b.kind == "user" {
			style = userStyle
			label = "You"
		}
		head := "  " + style.Render(label)
		if !b.at.IsZero() {
			head += dimStyle.Render("   " + b.at.Local().Format("15:04"))
		}
		rows = append(rows, ansi.Truncate(head, w, "…"))
		row++
		if b.body != "" {
			bw := w - 2
			rendered := b.cacheRender
			if !b.cacheOK || b.cacheBody != b.body || b.cacheWidth != bw {
				rendered = renderMarkdown(b.body, bw)
				m.blocks[i].cacheBody, m.blocks[i].cacheWidth, m.blocks[i].cacheRender, m.blocks[i].cacheOK = b.body, bw, rendered, true
			}
			rows = append(rows, rendered)
			row += strings.Count(rendered, "\n") + 1
		}
	}
	m.transcript = strings.Join(rows, "\n")
	m.viewport.Width = w
	m.viewport.Height = m.transcriptHeight()
	m.viewport.SetContent(m.transcript)
	if m.transcriptScrolled {
		m.viewport.SetYOffset(m.viewport.YOffset)
	} else {
		m.viewport.GotoBottom()
	}
}

func wrapANSI(s string, width int) string {
	if width < 1 {
		width = 1
	}
	return ansi.Hardwrap(ansi.Wrap(strings.ReplaceAll(s, "\t", "    "), width, ""), width, true)
}
func (m *model) updateCommandPicker() {
	v := m.input.Value()
	m.showCommands = false
	m.commandMatches = nil
	m.fileMatches = nil
	if strings.Contains(v, " ") || strings.Contains(v, "\n") {
		return
	}
	if strings.HasPrefix(v, "/") {
		query := strings.ToLower(strings.TrimPrefix(v, "/"))
		for _, c := range slashCommands {
			if strings.HasPrefix(c.Name, query) {
				m.commandMatches = append(m.commandMatches, c)
			}
		}
		if len(m.commandMatches) == 0 {
			for _, command := range slashCommands {
				if strings.Contains(strings.ToLower(command.Description), query) {
					m.commandMatches = append(m.commandMatches, command)
				}
			}
		}
		m.showCommands = len(m.commandMatches) > 0
	} else if strings.HasPrefix(v, "@") {
		query := strings.ToLower(strings.TrimPrefix(v, "@"))
		entries, _ := os.ReadDir(m.root)
		for _, e := range entries {
			if len(m.fileMatches) >= 20 {
				break
			}
			if strings.Contains(strings.ToLower(e.Name()), query) {
				m.fileMatches = append(m.fileMatches, e.Name())
			}
		}
		m.showCommands = len(m.fileMatches) > 0
	}
	m.commandIndex = 0
}
func toolArgs(raw json.RawMessage) string {
	if raw == nil {
		return ""
	}
	var m map[string]interface{}
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	parts := make([]string, 0, len(m))
	for k, v := range m {
		s := fmt.Sprint(v)
		if len(s) > 40 {
			s = s[:37] + "..."
		}
		parts = append(parts, k+"="+s)
	}
	return strings.Join(parts, ", ")
}

func friendlyError(err error) string {
	s := err.Error()
	l := strings.ToLower(s)
	if strings.Contains(s, "HTTP 401") || strings.Contains(l, "unauthorized") {
		return "Authentication failed. Check provider endpoint and API key; the key is not shown."
	}
	if strings.Contains(s, "HTTP 404") {
		return "Model or endpoint not found. Check the provider's exact model ID and base URL."
	}
	if strings.Contains(s, "HTTP 429") {
		return "The provider's usage or rate limit was reached. Wait and retry, or choose another model with /model."
	}
	if strings.Contains(s, "HTTP 402") {
		return "The provider requires credits for this request. Check your balance or choose another model with /model."
	}
	return s
}

// clampLines guarantees no rendered line exceeds width (display cells),
// protecting against wide-glyph (CJK) overflow from wrapping.
func clampLines(s string, width int) string {
	if width < 1 {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if lipgloss.Width(l) > width {
			lines[i] = ansi.Truncate(l, width, "")
		}
	}
	return strings.Join(lines, "\n")
}

// spread places left and right at opposite ends of a width-wide line, then
// guarantees the result never exceeds width (safe with wide glyphs).
func spread(left, right string, width int) string {
	lw, rw := lipgloss.Width(left), lipgloss.Width(right)
	var line string
	if lw+rw+1 < width {
		line = left + strings.Repeat(" ", width-lw-rw) + right
	} else {
		line = left + "  " + right
	}
	return ansi.Truncate(line, width, "…")
}

func (m *model) View() string {
	if m.width == 0 {
		return "Starting Mr. Code…"
	}
	width := max(1, m.width)
	if width < 24 || m.height < 12 {
		return ansi.Truncate("Resize terminal to continue", width, "…")
	}
	// ---- Header: brand + workspace left, live status right ----
	brand := accentBold.Render("C✓ Mr. Code")
	headLeft := brand + dimStyle.Render("  "+filepath.Base(m.root))
	apiStatus := m.apiStatus
	if m.checking {
		apiStatus = "Checking"
	}
	var headRight []string
	lowerAPI := strings.ToLower(apiStatus)
	switch {
	case strings.Contains(lowerAPI, "fail") || strings.Contains(lowerAPI, "setup") || strings.Contains(lowerAPI, "error"):
		headRight = append(headRight, errorStyle.Render("● "+apiStatus))
	case m.busy:
		elapsed := ""
		if !m.turnStarted.IsZero() {
			elapsed = " " + time.Since(m.turnStarted).Truncate(time.Second).String()
		}
		label := "Working"
		if strings.HasPrefix(m.status, "Waiting for model") || strings.HasPrefix(m.status, "Waiting for review") {
			label = "Thinking…"
		}
		headRight = append(headRight, warningStyle.Render("● "+label+elapsed))
	case strings.Contains(lowerAPI, "connected"):
		headRight = append(headRight, successStyle.Render("● "+apiStatus))
	default:
		headRight = append(headRight, dimStyle.Render("● "+apiStatus))
	}
	if m.blueprintLocked {
		headRight = append(headRight, accentStyle.Render("locked"))
	}
	title := spread(headLeft, strings.Join(headRight, dimStyle.Render(" · ")), width)
	if len(m.tabs) > 1 {
		title += "\n" + m.tabBar(width)
	}
	sep := borderStyle.Render(strings.Repeat("─", width))

	// ---- Footer: update notice + keybinding hints ----
	hints := dimStyle.Render("/ commands") + dimStyle.Render("   F2 model   Ctrl+O tools   ? help")
	footer := hints
	if m.draftReady && !m.blueprintLocked {
		footer = accentBold.Render("Plan ready · /lock draft to approve") + dimStyle.Render("   │   ") + hints
	} else if m.updateInstalled {
		footer = successStyle.Render("Update installed · restart Mr. Code") + dimStyle.Render("   │   ") + hints
	} else if m.updateVersion != "" {
		footer = warningStyle.Render("Update "+m.updateVersion+" · type /update") + dimStyle.Render("   │   ") + hints
	}
	var tags []string
	mode, modeStyle := "ASK", dimStyle
	if m.autoMode {
		mode, modeStyle = "AUTO", warningStyle
	}
	tags = append(tags, dimStyle.Render("mode ")+modeStyle.Render(mode)+dimStyle.Render(" (/auto)"))
	if m.modelName != "" {
		tags = append(tags, accentStyle.Render(m.modelName))
	}
	if limit := m.contextLimits[m.modelName]; limit > 0 && m.lastPromptTokens > 0 {
		pct := int(float64(m.lastPromptTokens) / float64(limit) * 100)
		tags = append(tags, dimStyle.Render(fmt.Sprintf("ctx %d%%", pct)))
	}
	if cost, est := m.costInfo(); cost != "" {
		if est {
			cost += " est"
		}
		tags = append(tags, dimStyle.Render(cost))
	}
	if len(tags) > 0 {
		footer = strings.Join(tags, dimStyle.Render(" · ")) + dimStyle.Render("   │   ") + footer
	}
	footer = ansi.Truncate(footer, width, "…")
	panel := m.panel()
	room := max(0, m.height-m.headerRows()-1)
	if lines := strings.Split(panel, "\n"); len(lines) > room {
		panel = strings.Join(lines[:room], "\n")
	}
	if m.inline && !m.busy && len(m.blocks) > 0 {
		return clampLines(lipgloss.JoinVertical(lipgloss.Left, title, sep, panel, footer), width)
	}
	if m.modelPickerStage > 2 && m.pending == nil {
		var details string
		if m.extensionDetail != "" {
			count := max(0, room-lipgloss.Height(panel))
			lines := strings.Split(wrapANSI(ansi.Strip(m.extensionDetail), max(1, width-2)), "\n")
			start := min(m.extensionOffset, max(0, len(lines)-count))
			details = strings.Join(lines[start:min(len(lines), start+count)], "\n")
		}
		if details != "" {
			panel = lipgloss.JoinVertical(lipgloss.Left, panel, details)
		}
		return clampLines(lipgloss.JoinVertical(lipgloss.Left, title, sep, panel, footer), width)
	}
	if lipgloss.Height(panel) >= room {
		return clampLines(lipgloss.JoinVertical(lipgloss.Left, title, sep, panel, footer), width)
	}
	view := m.transcriptViewport(panel)
	return clampLines(lipgloss.JoinVertical(lipgloss.Left, title, sep, view.View(), panel, footer), width)
}

func screenBox(content string, width int, color lipgloss.Color) string {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, max(1, width-4), "…")
	}
	return lipgloss.NewStyle().Width(max(1, width-2)).Padding(0, 1).Border(lipgloss.RoundedBorder()).BorderForeground(color).Render(strings.Join(lines, "\n"))
}

func (m *model) transcriptViewport(panel string) viewport.Model {
	view := m.viewport
	view.Width = max(1, m.width-2)
	view.Height = m.transcriptHeight()
	if !m.transcriptScrolled {
		view.GotoBottom()
	} else {
		view.SetYOffset(view.YOffset)
	}
	return view
}

func (m *model) transcriptHeight() int {
	return max(1, m.height-lipgloss.Height(m.panel())-m.headerRows()-1)
}

func (m *model) panel() string {
	width := max(1, m.width)
	inner := max(1, width-4)
	var above []string
	if len(m.queued) > 0 {
		for _, q := range m.queued {
			above = append(above, mutedStyle.Render("▹ "+ansi.Truncate(q, inner-4, "…")))
		}
		if m.busy {
			above = append(above, mutedStyle.Render("Tab: steer now · Enter: send after turn"))
		}
	}
	if m.pending != nil {
		return m.approvalView(width)
	}
	if m.modelPickerStage != 0 {
		return m.modelPickerView(inner)
	}
	var body string
	switch {
	case m.connectionStep > 0:
		labels := [3]string{"API base URL (paste a URL or use the suggested one)", "Model ID (optional before browsing)", "API key (Enter uses an available key)"}
		body = accentStyle.Render(labels[m.connectionStep-1]) + "\n" + m.connectionInput.View() + "\n" + dimStyle.Render("Enter continues · Esc cancels")
		if m.connectionStep == 3 && m.connectionDraft.BaseURL == openRouterURL {
			body += "\n" + dimStyle.Render("Ctrl+B: where to create an OpenRouter key")
		}
		if m.connectionStep == 1 && len(m.messages) > 0 {
			body += "\n" + dimStyle.Render("Later turns send this conversation to the active provider.")
		}
	case m.showCommands:
		label := "Commands"
		if len(m.fileMatches) > 0 {
			label = "Files"
		}
		items := []string{m.input.View(), dimStyle.Render("  " + label)}
		if len(m.fileMatches) > 0 {
			maxItems := min(max(1, (m.height-9)/2), len(m.fileMatches))
			for i := 0; i < min(len(m.fileMatches), maxItems); i++ {
				cursor := "  "
				if i == m.commandIndex {
					cursor = accentStyle.Render("› ")
				}
				items = append(items, ansi.Truncate(cursor+m.fileMatches[i], inner, "…"))
			}
		} else {
			maxItems := min(max(1, (m.height-9)/2), len(m.commandMatches))
			start := 0
			if m.commandIndex >= maxItems {
				start = m.commandIndex - maxItems + 1
			}
			for i := start; i < min(len(m.commandMatches), start+maxItems); i++ {
				c := m.commandMatches[i]
				cursor := "  "
				if i == m.commandIndex {
					cursor = accentStyle.Render("› ")
				}
				items = append(items, ansi.Truncate(cursor+"/"+c.Name+"  "+dimStyle.Render(c.Description), inner, "…"))
			}
		}
		body = strings.Join(items, "\n")
	default:
		body = m.input.View()
	}
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colAccent).
		Padding(0, 1).
		Width(max(1, width-2)).
		Render(body)
	rows := above
	rows = append(rows, box)
	return strings.Join(rows, "\n")
}
