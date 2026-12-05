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
	accent         = lipgloss.Color("69")
	muted          = lipgloss.Color("245")
	userStyle      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("86"))
	assistantStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("111"))
	toolStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	mutedStyle     = lipgloss.NewStyle().Foreground(muted)
	errorStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	borderStyle    = lipgloss.NewStyle().Foreground(accent)
)

type uiEvent struct {
	kind, text string
	call       provider.ToolCall
}
type transcriptBlock struct {
	kind, title, body string
	toolID, toolState string
	open              bool
}
type streamMsg uiEvent
type turnDoneMsg struct {
	turn agent.Turn
	err  error
}
type approvalMsg struct {
	prompt string
	answer chan bool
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
	{"new", "Start a new conversation and keep earlier sessions"},
	{"clear", "Start a new conversation"},
	{"sessions", "Browse saved conversations for this project"},
	{"resume", "Resume the latest conversation or open one by ID"},
	{"cancel", "Stop the current model turn"},
	{"connect", "Connect OpenRouter, OpenAI, Ollama, or a custom provider"},
	{"providers", "Show provider shortcuts and sign-in options"},
	{"remember", "Save the current provider credential securely"},
	{"status", "Show the API connection and installed version"},
	{"usage", "Show model token use and reported cost"},
	{"model", "Browse provider models or set a review model"},
	{"models", "Browse provider models"},
	{"update", "Check for an update and show how to install it"},
	{"lock", "Lock the project blueprint"},
	{"unlock", "Unlock the project blueprint"},
	{"diff", "Show the current tracked changes"},
	{"undo", "Preview or undo the latest recorded file edit"},
	{"redo", "Preview or redo the latest recorded file edit"},
	{"rewind", "Rewind chat to the last prompt or preview a file undo"},
	{"proof", "Show recorded command outcomes for this workspace"},
	{"review", "Ask the model to review the diff with read-only tools"},
	{"fresh", "Start a fresh context with your note and recent command evidence"},
	{"handoff", "Export a portable session with its blueprint and command evidence"},
	{"import", "Open a Mr. Code handoff file in this project"},
	{"skills", "List, inspect, or activate project skills"},
	{"mcps", "List, connect, or disconnect MCP servers"},
	{"mcp", "Browse and manage MCP servers"},
	{"quit", "Exit Mr. Code"},
	{"exit", "Exit Mr. Code"},
}

type model struct {
	activeSkill                string
	mcpContext                 context.Context
	mcpClients                 map[string]mcpConnection
	mcpPending                 bool
	modelName, reviewModel     string
	baseURL, root              string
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
	connectionDraft            openai.Config
	models                     []string
	modelCatalog               []openai.Model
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
	inline                     bool
	inlinePrinted              int
	promptTokens, outputTokens int
	reportedCost               float64
	hasCost                    bool
	streamQueue                chan tea.Msg
	messages                   []provider.Message
	viewport                   viewport.Model
	transcript                 string
	blocks                     []transcriptBlock
	commandMatches             []slashCommand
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
	var resume, inline, trusted, gopls bool
	var sandboxImage string
	for _, arg := range os.Args[1:] {
		switch arg {
		case "version", "--version", "-v":
			fmt.Printf("mrcode %s\n", version)
			return nil
		case "help", "--help", "-h":
			fmt.Print("Mr. Code — terminal coding agent\n\nUsage: mrcode [-c] [--inline] [--trusted] [--sandbox-image=IMAGE]\n-c resumes. --inline keeps native terminal scrollback.\n--sandbox-image runs commands in a local Docker image without network access.\n--trusted allows project edits and, with a sandbox image, container commands without prompts for this launch.\nUse /connect or set MR_CODE_MODEL, MR_CODE_BASE_URL and MR_CODE_API_KEY.\n")
			return nil
		case "update":
			return installUpdate()
		case "-c", "--continue":
			resume = true
		case "--inline":
			inline = true
		case "--trusted":
			trusted = true
		case "--gopls":
			gopls = true
		default:
			if image, ok := strings.CutPrefix(arg, "--sandbox-image="); ok && image != "" {
				sandboxImage = image
				continue
			}
			return fmt.Errorf("unknown command %q (try mrcode --help)", arg)
		}
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("mrcode needs an interactive terminal; run it directly in your terminal")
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
	profile := m.startupProvider()
	m.modelName, m.baseURL, m.apiKey = profile.Model, profile.BaseURL, profile.Key
	m.reviewModel = profile.ReviewModel
	_, err = os.Stat(filepath.Join(m.stateDir, "blueprint.md"))
	m.blueprintLocked = err == nil
	if resume {
		if err := m.resume(); err != nil {
			return err
		}
	}
	if m.modelName != "" || m.apiKey != "" || m.baseURL != openAIURL {
		m.client, err = openai.New(openai.Config{BaseURL: m.baseURL, APIKey: m.apiKey, Model: m.modelName})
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
	m.agent = &agent.Agent{Model: m.modelName, Tools: registry, OnText: func(s string) { m.streamQueue <- streamMsg{kind: "text", text: s} }, OnToolCall: func(c provider.ToolCall) { m.streamQueue <- streamMsg{kind: "tool", call: c} }, OnToolResult: func(c provider.ToolCall, r agent.ToolResult, e error) {
		text := r.Content
		if e != nil {
			text = "ERROR: " + e.Error() + "\n" + text
		} else if r.IsError {
			text = "ERROR: " + text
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
		req := approvalMsg{prompt: action + "\n" + detail, answer: make(chan bool, 1)}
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
	var opts []tea.ProgramOption
	if !inline {
		opts = append(opts, tea.WithAltScreen())
	}
	p := tea.NewProgram(&m, opts...)
	_, err = p.Run()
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
	return mutedStyle.Render(m.root) + "\n\n/connect   Set up the API connection\n/model     List provider models\n/help      Show shortcuts and commands including /quit"
}
func (m *model) Init() tea.Cmd {
	var check tea.Cmd
	if m.client != nil {
		check = m.checkConnection(openai.Config{}, false)
	}
	return tea.Batch(textarea.Blink, waitApproval(m.approvalQueue), m.waitStream(), check, func() tea.Msg { return checkUpdate(false) })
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
		return m, nil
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
			if strings.TrimRight(msg.config.BaseURL, "/") != m.baseURL {
				m.reviewModel = ""
			}
			m.client, m.baseURL, m.modelName = msg.client, strings.TrimRight(msg.config.BaseURL, "/"), msg.config.Model
			m.apiKey = msg.config.APIKey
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
	case streamMsg:
		m.handleEvent(uiEvent(msg))
		return m, m.waitStream()
	case approvalMsg:
		m.pending = &msg
		m.approvalOffset = 0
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
			}
		}
		if len(msg.turn.Messages) > 0 {
			m.messages = msg.turn.Messages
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
			m.apiStatus = "Connected"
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
		m.steer = nil
		return m, m.waitStream()
	case tea.KeyMsg:
		if msg.Type == tea.KeyCtrlC && m.cancelRequested {
			return m, tea.Quit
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
				m.status = "Approved"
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
			return m, nil
		case "ctrl+l":
			m.transcriptScrolled = false
			m.viewport.GotoBottom()
			if !m.inline {
				return m, tea.ClearScreen
			}
			return m, nil
		case "ctrl+o":
			for i := len(m.blocks) - 1; i >= 0; i-- {
				if m.blocks[i].kind == "tool" {
					m.blocks[i].open = !m.blocks[i].open
					m.refreshTranscript()
					break
				}
			}
			return m, nil
		case "pgup", "pgdown":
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
			if m.showCommands && len(m.commandMatches) > 0 {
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
				case "sessions":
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
						if filepath.Base(m.sessionPath) == session.id+".json" {
							detail += " · current"
						}
						m.extensionChoices = append(m.extensionChoices, extensionChoice{name: session.id, detail: detail})
					}
					return m, m.enterPicker(5)
				case "resume":
					if m.busy {
						m.addBlock("notice", "Resume", "Finish or cancel the current turn before switching conversations.")
						return m, nil
					}
					if err := m.resume(parts[1:]...); err != nil {
						m.addBlock("notice", "Resume", err.Error())
					}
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
					var body string
					var err error
					if command == "handoff" {
						body, err = m.exportHandoff()
					} else {
						body, err = m.importHandoff(strings.TrimSpace(strings.TrimPrefix(text, "/import")))
					}
					if err != nil {
						body = err.Error()
					}
					m.addBlock("notice", "Project handoff", body)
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
				case "proof", "fresh":
					if m.busy {
						m.status = "Stop or finish the current turn first"
						return m, nil
					}
					proof := m.commandEvidence()
					if command == "proof" {
						m.addBlock("notice", "Command evidence", proof)
						return m, nil
					}
					note := strings.TrimSpace(strings.TrimPrefix(text, "/fresh"))
					if note == "" {
						m.addBlock("notice", "Fresh context", "Use /fresh <what to carry forward>. The old session stays on disk.")
						return m, nil
					}
					fresh := []provider.Message{{Role: "user", Content: "Context carried forward by the owner:\n" + note + "\n\n" + proof}}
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
					m.addBlock("notice", "Fresh context", note+"\n\n"+proof)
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
					path := filepath.Join(m.stateDir, "blueprint.md")
					var err error
					if command == "unlock" {
						err = os.Remove(path)
						if err == nil || errors.Is(err, os.ErrNotExist) {
							m.blueprintLocked = false
							m.addBlock("notice", "Blueprint unlocked", "Use /lock to take a new snapshot.")
							return m, nil
						}
					} else {
						names := []string{"REQUIREMENTS.md", "DESIGN.md", "TASKS.md"}
						if file := strings.TrimSpace(strings.TrimPrefix(text, "/lock")); file != "" {
							names = []string{file}
						}
						var root *os.Root
						root, err = os.OpenRoot(m.root)
						if err == nil {
							var body string
							body, err = projectText(root, names, false)
							root.Close()
							if err == nil {
								err = writeState(path, []byte(body), true)
							}
						}
						if err == nil {
							m.blueprintLocked = true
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
				case "providers":
					m.addBlock("notice", "Providers", "/connect openrouter · existing key or catalog without sign-in\n/connect openrouter browser · show the OpenRouter API key page\n/connect openai · OpenAI API key\n/connect ollama · local catalog\n/connect · custom OpenAI-compatible URL\nGitHub Models was retired. GitHub Copilot requires its own adapter.")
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
					_, err := providerKeychain(m.providerCredentialDir(m.baseURL), &providerProfile{BaseURL: m.baseURL, Model: m.modelName, Key: m.apiKey})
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
					m.addBlock("notice", "API and version", fmt.Sprintf("API %s\nProvider %s\nModel %s\nReview model %s\nMr. Code %s\n%s", m.apiStatus, host, m.modelName, reviewModel, release, usage))
					return m, nil
				case "help":
					var lines []string
					for _, c := range slashCommands {
						lines = append(lines, fmt.Sprintf("/%-10s %s", c.Name, c.Description))
					}
					m.addBlock("notice", "Commands", strings.Join(lines, "\n")+"\n\nEnter sends · Ctrl+J adds a line · Ctrl+C cancels/quits · PgUp/PgDn scroll · Ctrl+L latest")
					return m, nil
				case "model", "models":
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
					if len(parts) == 1 {
						if m.busy || m.checking {
							m.status = "Wait for the active request before choosing a model"
							return m, nil
						}
						return m, m.enterPicker(1)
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
			if m.busy {
				select {
				case m.steer <- text:
					m.addBlock("user", "You · Direction", text)
					m.status = "Direction queued for the next step"
				default:
					m.input.SetValue(text)
					m.input.CursorEnd()
					m.status = "Direction queue is full"
				}
				return m, nil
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
			m.busy = true
			m.status = "Waiting for model · Esc cancels"
			m.addBlock("user", "You", text)
			return m, m.runTurn(text)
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
func (m *model) runTurn(text string) tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelTurn = cancel
	m.turnStarted = time.Now()
	m.steer = make(chan string, 16)
	history, steer, review := m.messages, m.steer, m.reviewing
	activeSkill := m.activeSkill
	var toolset []agent.Tool
	if !review && len(m.mcpClients) > 0 {
		toolset = m.project.Tools()
		for _, server := range m.mcpClients {
			toolset = append(toolset, server.tools...)
		}
	}
	return func() tea.Msg {
		defer cancel()
		work := *m.agent
		work.Steer = steer
		work.OnUsage = func(usage provider.Usage) { m.streamQueue <- usage }
		work.Checkpoint = m.saveSession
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
			text += "\n\nProject diff (including unignored new files):\n" + diff + "\n\n" + m.commandEvidence()
		} else if len(toolset) > 0 {
			registry, err := agent.NewToolRegistry(toolset...)
			if err != nil {
				m.streamQueue <- turnDoneMsg{err: err}
				return nil
			}
			work.Tools = registry
		}
		var turn agent.Turn
		instructions, err := m.turnInstructions(ctx, activeSkill)
		if err == nil {
			work.Instructions = instructions
			turn, err = work.RunTurn(ctx, history, text)
		}
		m.streamQueue <- turnDoneMsg{turn: turn, err: err}
		return nil
	}
}
func (m *model) handleEvent(e uiEvent) {
	switch e.kind {
	case "text":
		if m.streamBlock == 0 {
			title := "Mr. Code"
			if m.reviewing {
				title = "Review"
				if m.reviewModel != "" {
					title += " · " + m.reviewModel
				}
			}
			m.blocks = append(m.blocks, transcriptBlock{kind: "assistant", title: title, open: true})
			m.streamBlock = len(m.blocks)
		}
		m.blocks[m.streamBlock-1].body += ansi.Strip(e.text)
		m.status = "Writing · Esc cancels"
	case "tool":
		m.streamBlock = 0
		m.blocks = append(m.blocks, transcriptBlock{kind: "tool", title: e.call.Name, toolID: e.call.ID, toolState: "Running"})
		m.status = "Running " + e.call.Name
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
			m.blocks = append(m.blocks, transcriptBlock{kind: "tool", title: e.call.Name, toolID: e.call.ID})
		}
		block := &m.blocks[i]
		block.body = ansi.Strip(e.text)
		if e.kind == "result" {
			block.toolState = "Done"
			if strings.HasPrefix(e.text, "ERROR:") {
				block.toolState = "Failed"
			}
			m.status = "Waiting for model · Esc cancels"
		}
	}
	m.refreshTranscript()
}

func (m *model) addBlock(kind, title, body string) {
	m.blocks = append(m.blocks, transcriptBlock{kind: kind, title: title, body: body, open: true})
	m.refreshTranscript()
}

func (m *model) refreshTranscript() {
	w := max(1, m.width-2)
	if m.width == 0 {
		w = 76
	}
	var rows []string
	if len(m.blocks) == 0 {
		rows = append(rows, wrapANSI(m.welcome(), w))
	}
	for _, b := range m.blocks {
		if b.kind == "tool" {
			icon := "▸"
			if b.open {
				icon = "▾"
			}
			title := icon + " " + b.title + " · " + b.toolState
			if !b.open && b.body != "" {
				preview := strings.TrimSpace(b.body)
				if b.toolState == "Running" {
					preview = preview[strings.LastIndex(preview, "\n")+1:]
				} else {
					preview, _, _ = strings.Cut(preview, "\n")
				}
				title += "   " + preview
			}
			rows = append(rows, toolStyle.Render(ansi.Truncate(title, w, "…")))
			if b.open && b.body != "" {
				rows = append(rows, indentWrapped(b.body, w, 2))
			}
			continue
		}
		style := assistantStyle
		switch b.kind {
		case "user":
			style = userStyle
		case "notice":
			style = mutedStyle
		}
		rows = append(rows, "", style.Render(ansi.Truncate(ansi.Strip(b.title), w, "…")))
		if b.body != "" {
			rows = append(rows, wrapANSI(b.body, w))
		}
	}
	m.transcript = strings.Join(rows, "\n")
	m.viewport.Width = w
	m.viewport.SetContent(m.transcript)
	if !m.transcriptScrolled {
		m.viewport.GotoBottom()
	}
}

func indentWrapped(s string, width, indent int) string {
	wrapped := wrapANSI(s, max(1, width-indent))
	prefix := strings.Repeat(" ", indent)
	lines := strings.Split(wrapped, "\n")
	for i := range lines {
		lines[i] = prefix + lines[i]
	}
	return strings.Join(lines, "\n")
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
	if !strings.HasPrefix(v, "/") || strings.ContainsAny(v, " \n") {
		return
	}
	query := strings.ToLower(strings.TrimPrefix(v, "/"))
	for _, c := range slashCommands {
		if strings.HasPrefix(c.Name, query) || strings.Contains(strings.ToLower(c.Description), query) {
			m.commandMatches = append(m.commandMatches, c)
		}
	}
	for i, command := range m.commandMatches {
		if command.Name == query {
			copy(m.commandMatches[1:i+1], m.commandMatches[:i])
			m.commandMatches[0] = command
			break
		}
	}
	m.showCommands = len(m.commandMatches) > 0
	m.commandIndex = 0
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
func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
func (m *model) View() string {
	if m.width == 0 {
		return "Starting Mr. Code…"
	}
	width := max(1, m.width)
	if width < 24 || m.height < 12 {
		return ansi.Truncate("Resize terminal to continue", width, "…")
	}
	brand := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("255")).Background(accent).Padding(0, 1).Render("MR.CODE")
	title := brand + "  " + lipgloss.NewStyle().Bold(true).Render(filepath.Base(m.root)) + "  " + mutedStyle.Render("· "+m.modelName)
	title = lipgloss.NewStyle().Width(width).Render(ansi.Truncate(title, width, "…"))
	sep := borderStyle.Render(strings.Repeat("─", width))
	apiStatus := m.apiStatus
	if m.checking {
		apiStatus = "Checking…"
	}
	host := ""
	if endpoint, err := url.Parse(m.baseURL); err == nil && endpoint.Hostname() != "" {
		host = " · " + endpoint.Host
	}
	status := "API " + apiStatus + host + "   ·   " + m.status
	if m.busy && !m.turnStarted.IsZero() {
		status += " · " + time.Since(m.turnStarted).Truncate(time.Second).String()
	}
	if m.blueprintLocked {
		status += " · Blueprint locked"
	}
	if m.updateInstalled {
		status = "Update installed · restart Mr. Code   │   " + status
	} else if m.updateVersion != "" {
		status = "Update " + m.updateVersion + " · type /update   │   " + status
	}
	footer := mutedStyle.Render(ansi.Truncate(status, width, "…"))
	panel := m.panel()
	room := max(0, m.height-3)
	if lines := strings.Split(panel, "\n"); len(lines) > room {
		panel = strings.Join(lines[:room], "\n")
	}
	if m.inline && !m.busy && len(m.blocks) > 0 {
		return lipgloss.JoinVertical(lipgloss.Left, title, sep, panel, footer)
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
		return lipgloss.JoinVertical(lipgloss.Left, title, sep, panel, footer)
	}
	if lipgloss.Height(panel) >= room {
		return lipgloss.JoinVertical(lipgloss.Left, title, sep, panel, footer)
	}
	view := m.transcriptViewport(panel)
	return lipgloss.JoinVertical(lipgloss.Left, title, sep, view.View(), panel, footer)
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
	view.Height = max(1, m.height-lipgloss.Height(panel)-3)
	if !m.transcriptScrolled {
		view.GotoBottom()
	} else {
		view.SetYOffset(view.YOffset)
	}
	return view
}

func (m *model) panel() string {
	width := max(1, m.width)
	inner := max(1, width-4)
	composerText := mutedStyle.Render("MESSAGE · / commands · /quit · Ctrl+O tool output") + "\n" + m.input.View()
	if m.connectionStep > 0 {
		labels := [3]string{"API base URL (paste a URL or use the suggested one)", "Model ID (optional before browsing)", "API key (Enter uses an available key)"}
		composerText = labels[m.connectionStep-1] + "\n" + m.connectionInput.View() + "\nEnter continues · Esc cancels"
		if m.connectionStep == 3 && m.connectionDraft.BaseURL == openRouterURL {
			composerText += "\nCtrl+B shows where to create an OpenRouter key"
		}
		if m.connectionStep == 1 && len(m.messages) > 0 {
			composerText += "\nLater turns send this conversation to the active provider."
		}
	}
	if m.modelPickerStage != 0 {
		composerText = m.modelPickerView(inner)
	}
	if m.pending != nil {
		lines := strings.Split(wrapANSI(ansi.Strip(m.pending.prompt), max(1, width-10)), "\n")
		page := max(1, m.height/2-2)
		start := min(m.approvalOffset, max(0, len(lines)-page))
		keys := "[Y] Approve  [N] Deny"
		if len(lines) > page {
			keys += "  PgUp/PgDn to read preview"
		}
		approval := lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true).Render("APPROVAL REQUIRED") + "\n" + strings.Join(lines[start:min(len(lines), start+page)], "\n") + "\n" + keys
		return screenBox(approval, width, lipgloss.Color("214"))
	}
	if m.showCommands && m.modelPickerStage == 0 && m.connectionStep == 0 {
		items := []string{assistantStyle.Render("Commands"), m.input.View()}
		maxItems := min(max(1, (m.height-9)/2), len(m.commandMatches))
		start := 0
		if m.commandIndex >= maxItems {
			start = m.commandIndex - maxItems + 1
		}
		for i := start; i < min(len(m.commandMatches), start+maxItems); i++ {
			c := m.commandMatches[i]
			cursor := "  "
			if i == m.commandIndex {
				cursor = "› "
			}
			items = append(items, ansi.Truncate(fmt.Sprintf("%s/%-10s %s", cursor, c.Name, c.Description), inner, "…"))
		}
		composerText = strings.Join(append(items, "↑↓ / PgUp PgDn · Enter runs · Tab adds arguments · Esc closes"), "\n")
	}
	lines := strings.Split(composerText, "\n")
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], width, "…")
	}
	return mutedStyle.Render(strings.Repeat("─", width)) + "\n" + strings.Join(lines, "\n")
}
