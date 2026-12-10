package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	_ "github.com/CULTUREYES-stack/mr-code/internal/term"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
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
	// detail is what the step actually did, shown when it is opened: the exact
	// command, its exit code and the files it touched.
	detail         string
	at             time.Time
	started, ended time.Time
	cacheBody      string
	cacheWidth     int
	cacheRender    string
	cacheOK        bool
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
	// rule is the [A] scope: a directory for file work, a command for the
	// shell. Empty when the step has no scope worth saving, so [A] falls back
	// to auto mode.
	rule string
	tool string
	// scope names what this step may touch, so the card can say what will
	// change and what will not.
	scope string
	// irreversible marks a step that cannot be undone, so the card says so.
	irreversible bool
}
type approvalDoneMsg struct{ approved bool }

// commandFromArgs reads the command out of a run_command call.
func commandFromArgs(raw json.RawMessage) (string, bool) {
	var a struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(raw, &a) != nil || strings.TrimSpace(a.Command) == "" {
		return "", false
	}
	return a.Command, true
}

// exitNote names how the step ended in the words the owner needs.
func exitNote(output string) string {
	if strings.HasPrefix(output, "ERROR:") {
		return "failed"
	}
	return "exit 0"
}

type editorDoneMsg struct {
	text string
	err  error
}
type connectionMsg struct {
	config         openai.Config
	client         *openai.Client
	models         []openai.Model
	err            error
	switchProvider bool
}
type slashCommand struct{ Name, Description string }

var slashCommands = []slashCommand{
	{"state", "Where this project stands: commit, pushed, changes, progress"},
	{"start", "Set up a first session: connect, then lock a spec"},
	{"stop", "Stop the worker and the turn it is running"},
	{"open", "Show a paste that was folded, by its number"},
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
	board                      taskBoard
	frame                      int
	sel                        selection
	workerRunning              bool
	workerStopped              bool
	workerTask                 string
	workerStalled              int
	workerStarted              time.Time
	reading                    string
	readingBuffer              string
	pasteSeq                   int
	foldedPastes               []string
	lastEsc                    time.Time
	projectTrusted             bool
	draftReady                 bool
	specCard                   *specCard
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
		rows = append(rows, "")
		rows = append(rows, row(dimStyle.Render("Then type what you want, in your own words. For example:")))
		rows = append(rows, row(mutedStyle.Render("  “the total on the receipt is wrong when a discount is applied”")))
		rows = append(rows, "")
		rows = append(rows, row(accentStyle.Render("/state")+dimStyle.Render("        where this project stands: commit, pushed, changes")))
		rows = append(rows, row(accentStyle.Render("/help")+"         "+dimStyle.Render("every command and key")))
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
	return tea.Batch(textarea.Blink, waitApproval(m.approvalQueue), m.waitStream(), check, m.started())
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
	case editorDoneMsg:
		if msg.err != nil {
			m.addBlock("notice", "Editor", msg.err.Error())
			return m, nil
		}
		m.input.SetValue(msg.text)
		m.input.CursorEnd()
		m.status = "Draft returned from your editor · Enter sends"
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
	case tickMsg:
		return m, m.handleTick()
	case tea.MouseMsg:
		// Dragging over the transcript selects text, the way it does in every
		// other terminal app; releasing copies it. A plain click still opens a
		// step, because that is what a click means on a row with a fold arrow.
		if msg.Button == tea.MouseButtonLeft {
			switch msg.Action {
			case tea.MouseActionPress:
				if m.pending == nil && m.modelPickerStage == 0 && !m.showCommands && m.connectionStep == 0 {
					m.beginSelection(msg.Y)
				}
				return m, nil
			case tea.MouseActionMotion:
				m.extendSelection(msg.Y)
				return m, nil
			case tea.MouseActionRelease:
				if m.sel.active && m.sel.anchor != m.sel.focus {
					m.copySelection()
				} else {
					m.sel = selection{}
					if m.pending == nil && m.modelPickerStage == 0 && !m.showCommands && m.connectionStep == 0 {
						m.clickTool(msg.Y)
					}
					m.refreshTranscript()
				}
				return m, nil
			}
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
			// The one evaluator, so what is carried forward is what the owner saw.
			var evidence string
			if board, err := m.evaluateSpec(context.Background(), m.readSpec()); err == nil {
				evidence = board.Summary()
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
				if m.workerRunning {
					m.workerRunning = false
					m.addBlock("notice", "Worker", "Stopped with the turn. What was proven stays proven.")
				}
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
				if card, err := m.buildSpecCard(); err == nil {
					m.specCard = &card
				}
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
		// The worker keeps going on its own. It reads the board after every step,
		// so a step that did not move the proof forward does not become an
		// endless loop: after two steps with no progress it stops and says so.
		if msg.err == nil {
			before := m.board.Proven
			if board, err := m.evaluateSpec(context.Background(), m.readSpec()); err == nil {
				m.board = board
			}
			switch {
			case !m.board.Pending:
				m.workerRunning = false
				m.addBlock("notice", "Worker finished", fmt.Sprintf("Every locked task is proven: %d of %d. Nothing is claimed beyond what ran.", m.board.Proven, m.board.Total))
			case m.board.Proven > before:
				m.workerStalled = 0
			default:
				m.workerStalled++
			}
			if m.workerRunning && m.workerStalled < 2 {
				if cmd := m.workerStepCmd(); cmd != nil {
					return m, tea.Batch(m.waitStream(), cmd)
				}
			}
			if m.workerRunning {
				m.workerRunning = false
				m.addBlock("notice", "Worker paused", fmt.Sprintf("Two steps without a new proof. Next open task: %s.\nNothing was lost. /work starts again from here.", m.board.Next))
			}
		} else if m.workerRunning && !errors.Is(msg.err, context.Canceled) {
			// A failed turn must not leave the worker marked as running: it would
			// look busy forever while nothing was happening.
			m.workerRunning = false
			m.addBlock("notice", "Worker paused", "The step failed: "+friendlyError(msg.err)+"\nNothing is lost. /work starts again from the next open task once the cause is fixed.")
		}
		if msg.err == nil {
			if cmd := m.sendQueued(); cmd != nil {
				return m, tea.Batch(m.waitStream(), cmd)
			}
		}
		return m, m.waitStream()

	case tea.KeyMsg:
		m.initTabs()
		// A ready spec card answers before anything else, so a stray key cannot
		// slip past the one decision the owner has to make.
		if m.specCard != nil && m.draftReady && !m.blueprintLocked && m.pending == nil {
			switch msg.String() {
			case "y", "Y", "enter":
				if err := m.approveSpec(); err != nil {
					m.addBlock("notice", "Spec", err.Error())
					return m, nil
				}
				m.specCard = nil
				m.addBlock("notice", "Spec approved", "Saved and locked. Nothing has started yet: use /work to begin the first task.")
				return m, nil
			case "n", "N", "esc":
				m.specCard = nil
				m.addBlock("notice", "Spec kept as a draft", "Nothing was locked. Use /plan to revise it, or /lock draft to approve it later.")
				return m, nil
			}
			return m, nil
		}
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
		// Ctrl+G hands the draft to the owner's own editor, the habit from every
		// other terminal tool.
		// Copy without the mouse: Option+C takes the dragged lines, or the last
		// reply when nothing is selected.
		if msg.Alt && msg.Type == tea.KeyRunes && len(msg.Runes) == 1 && msg.Runes[0] == 'c' {
			if m.sel.active {
				m.copySelection()
			} else {
				m.copyLastResponse()
			}
			return m, nil
		}
		if msg.Type == tea.KeyCtrlG && m.pending == nil && m.connectionStep == 0 && m.modelPickerStage == 0 {
			return m, func() tea.Msg {
				text, err := m.openInEditor()
				if err != nil {
					return editorDoneMsg{err: err}
				}
				return editorDoneMsg{text: text}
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
				if m.pending.rule != "" {
					m.addRule(m.pending.tool, m.pending.rule, "allow")
					m.addBlock("notice", "Approval saved", m.pending.rule+" — further steps here will not ask. Use /rules to change it.")
				} else {
					m.setAutoMode(true)
					m.addBlock("notice", "Auto mode", "On — Mr. Code will proceed without asking. Use /auto off to turn it back to approvals.")
				}
				m.pending.answer <- true
				m.pending = nil
				return m, func() tea.Msg { return approvalDoneMsg{approved: true} }
			case "enter":
				// The safe answer is the default: Enter does the reversible
				// thing. An owner who does not read the card still cannot lose
				// anything by pressing it.
				m.pending.answer <- false
				m.pending = nil
				m.status = "Kept it safe · nothing changed"
				return m, func() tea.Msg { return approvalDoneMsg{} }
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
			if next, cmd := m.runCommand(text); next != nil {
				return next, cmd
			}
			if strings.HasPrefix(text, "!") {
				m.saveHistory(text)
				return m, m.queueEnter(text)
			}
			if m.client == nil || m.checking || m.modelName == "" || (m.baseURL == openRouterURL && m.apiKey == "") {
				m.input.SetValue(text)
				m.input.CursorEnd()
				// Say it where the owner is looking. A status line alone leaves a
				// first-time user staring at nothing when a request does not send.
				if m.baseURL == openRouterURL && m.apiKey == "" {
					m.status = "OpenRouter needs an API key before sending"
					m.addBlock("notice", "Connect first", "Your message is ready and waiting in the box.\n\nOpenRouter needs a key before it can answer. Press Ctrl+B to open the OpenRouter key page, paste the key with /connect openrouter, then press Enter to send.")
					return m, m.startConnection("openrouter", true)
				}
				m.status = "Use /connect and choose a model with /model"
				m.addBlock("notice", "No model connected", "Your message is ready and waiting in the box.\n\nMr. Code needs a model before it can answer:\n  /connect openrouter   a key, or sign in through the browser\n  /connect openai       an OpenAI API key\n  /connect ollama       models already on this machine\n\nThen choose one with /model and press Enter to send.")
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
func (m *model) handleEvent(e uiEvent) {
	switch e.kind {
	case "reset":
		if m.streamBlock > 0 && m.streamBlock <= len(m.blocks) {
			m.blocks = append(m.blocks[:m.streamBlock-1], m.blocks[m.streamBlock:]...)
		}
		m.streamBlock = 0
		m.status = "Stream stalled · retrying"
	case "text":
		// The first words of a reply are how the model understood the request.
		// Pin them in the header, so the owner can correct a wrong reading before
		// any file is touched.
		if m.reading == "" {
			m.readingBuffer += e.text
			if at := strings.IndexAny(m.readingBuffer, ".\n"); at > 0 {
				m.reading = strings.TrimSpace(m.readingBuffer[:at])
			}
		}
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
		m.apiStatus = "Connected"
		m.status = "Writing · Esc cancels"
	case "tool":
		m.streamBlock = 0
		toolTitle := m.mcpDisplay(e.call.Name)
		if _, isMCP := m.mcpLabels[e.call.Name]; !isMCP {
			// Readable: the command or the file, never the raw arguments.
			toolTitle = stepTitle(e.call.Name, e.call.Arguments)
		}
		m.blocks = append(m.blocks, transcriptBlock{kind: "tool", title: toolTitle, toolID: e.call.ID, toolState: "Running", at: time.Now(), started: time.Now()})
		m.apiStatus = "Connected"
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
			// The exact command and its exit code, kept so the step can be
			// opened later and checked rather than trusted.
			if e.call.Name == "run_command" {
				if cmd, ok := commandFromArgs(e.call.Arguments); ok {
					block.detail = "$ " + cmd + "  " + exitNote(e.text)
				}
			}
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
	// When the two sides cannot both fit, shorten the right side to its own
	// budget first, so the line ends on a whole word rather than mid-glyph.
	if lw+rw+1 >= width {
		room := max(1, width-lw-3)
		right = ansi.Truncate(right, room, "…")
		rw = lipgloss.Width(right)
	}
	var line string
	if lw+rw+1 < width {
		line = left + strings.Repeat(" ", width-lw-rw) + right
	} else {
		line = left + "  " + right
	}
	return ansi.Truncate(line, width, "…")
}
