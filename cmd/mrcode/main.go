package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mohamedhajeri/mr-code/internal/agent"
	"github.com/mohamedhajeri/mr-code/internal/provider"
	"github.com/mohamedhajeri/mr-code/internal/provider/openai"
	"github.com/mohamedhajeri/mr-code/internal/tools"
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
	borderStyle    = lipgloss.NewStyle().Foreground(accent)
)

type uiEvent struct {
	kind, text string
	call       provider.ToolCall
}
type streamMsg uiEvent
type turnDoneMsg struct {
	turn agent.Turn
	err  error
}
type cancelTurnMsg struct{}
type approvalMsg struct {
	prompt string
	answer chan bool
}
type approvalDoneMsg struct{ approved bool }
type errMsg struct{ err error }

type model struct {
	provider                 provider.Provider
	modelName, baseURL, root string
	agent                    *agent.Agent
	streamQueue              chan uiEvent
	messages                 []provider.Message
	viewport                 viewport.Model
	transcript               string
	input                    textarea.Model
	width, height            int
	ready                    bool
	busy                     bool
	cancelTurn               context.CancelFunc
	status                   string
	pending                  *approvalMsg
	approvalChoice           bool
	quit                     bool
	approvalQueue            chan approvalMsg
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "mrcode:", err)
		os.Exit(1)
	}
}
func run() error {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Printf("mrcode %s\n", version)
			return nil
		case "help", "--help", "-h":
			fmt.Print("Mr. Code — terminal coding agent\n\nUsage: mrcode [--help|--version]\nStart inside a project. Configure MR_CODE_MODEL, MR_CODE_BASE_URL, MR_CODE_API_KEY (or OPENAI_*). Ctrl+C cancels; /quit exits.\n")
			return nil
		default:
			return fmt.Errorf("unknown command %q (try mrcode --help)", os.Args[1])
		}
	}
	if !isTerminal(os.Stdin.Fd()) || !isTerminal(os.Stdout.Fd()) {
		return errors.New("mrcode needs an interactive terminal; run it directly in your terminal")
	}
	modelName := firstEnv("MR_CODE_MODEL", "OPENAI_MODEL")
	if modelName == "" {
		return errors.New("set MR_CODE_MODEL (or OPENAI_MODEL) to your provider model")
	}
	baseURL := firstEnv("MR_CODE_BASE_URL", "OPENAI_BASE_URL")
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	apiKey := firstEnv("MR_CODE_API_KEY", "OPENAI_API_KEY")
	pc, err := openai.New(openai.Config{BaseURL: baseURL, APIKey: apiKey, Model: modelName})
	if err != nil {
		return err
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	m := model{streamQueue: make(chan uiEvent, 128), provider: pc, modelName: modelName, baseURL: baseURL, root: root, status: "Ready"}
	m.input = textarea.New()
	m.input.Placeholder = "Ask Mr. Code to inspect, change, or explain this project…"
	m.input.Prompt = "› "
	m.input.ShowLineNumbers = false
	m.input.SetHeight(2)
	m.input.CharLimit = 10000
	m.input.Focus()
	m.transcript = m.welcome()
	m.viewport = viewport.New(80, 20)
	m.viewport.SetContent(m.transcript)
	project, err := tools.NewProject(root, nil)
	if err != nil {
		return err
	}
	registry, err := agent.NewToolRegistry(project.Tools()...)
	if err != nil {
		return err
	}
	m.agent = &agent.Agent{Provider: pc, Model: modelName, Tools: registry, MaxToolRounds: 12,
		OnText:     func(s string) { m.streamQueue <- uiEvent{kind: "text", text: s} },
		OnToolCall: func(c provider.ToolCall) { m.streamQueue <- uiEvent{kind: "tool", call: c} },
		OnToolResult: func(c provider.ToolCall, r agent.ToolResult, e error) {
			text := r.Content
			if e != nil {
				text = "ERROR: " + e.Error()
			}
			m.streamQueue <- uiEvent{kind: "result", text: text, call: c}
		},
	}
	// Approval requests enter the same Bubble Tea event loop as streamed updates.
	m.approvalQueue = make(chan approvalMsg)
	// Bridge the project callback without touching terminal I/O from the worker.
	project.ApproveCommand = func(ctx context.Context, action, detail string) (bool, error) {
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
	p := tea.NewProgram(&m, tea.WithMouseCellMotion())
	_, err = p.Run()
	return err
}

func (m *model) waitStream() tea.Cmd {
	return func() tea.Msg { e := <-m.streamQueue; return streamMsg(e) }
}
func isTerminal(fd uintptr) bool { return term.IsTerminal(int(fd)) }
func firstEnv(names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(os.Getenv(n)); v != "" {
			return v
		}
	}
	return ""
}
func (m *model) welcome() string {
	return assistantStyle.Render("Mr. Code") + "  " + mutedStyle.Render("coding agent") + "\n\n" + mutedStyle.Render("Project") + "  " + m.root + "\n" + mutedStyle.Render("Model") + "    " + m.modelName + "\n\nDescribe a task below. Mr. Code can inspect project files and propose changes. File writes and shell commands require your approval.\n\n" + mutedStyle.Render("/help for commands  ·  Enter to send · Ctrl+J for newline · Ctrl+C to cancel · /quit to exit")
}
func (m *model) Init() tea.Cmd {
	return tea.Batch(textarea.Blink, waitApproval(m.approvalQueue), m.waitStream())
}
func waitApproval(ch <-chan approvalMsg) tea.Cmd { return func() tea.Msg { req := <-ch; return req } }
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if !m.ready {
			m.viewport = viewport.New(msg.Width, msg.Height-7)
			m.viewport.SetContent(m.transcript)
			m.ready = true
		} else {
			m.viewport.Width = msg.Width
			m.viewport.Height = msg.Height - 7
		}
		m.input.SetWidth(msg.Width - 4)
		return m, nil
	case streamMsg:
		m.handleEvent(uiEvent(msg))
		return m, m.waitStream()
	case approvalMsg:
		m.pending = &msg
		m.approvalChoice = false
		m.status = "Approval required"
		return m, nil
	case approvalDoneMsg:
		m.pending = nil
		m.busy = true
		if msg.approved {
			m.status = "Running approved action…"
		} else {
			m.status = "Action denied"
		}
		return m, waitApproval(m.approvalQueue)
	case cancelTurnMsg:
		if m.cancelTurn != nil {
			m.cancelTurn()
			m.status = "Cancelling…"
		}
		return m, nil
	case turnDoneMsg:
		m.busy = false
		m.cancelTurn = nil
		if len(msg.turn.Messages) > 0 {
			m.messages = msg.turn.Messages
		}
		if msg.err != nil {
			if errors.Is(msg.err, context.Canceled) {
				m.appendLine(mutedStyle.Render("Cancelled."))
				m.status = "Cancelled"
			} else if !errors.Is(msg.err, io.EOF) {
				m.appendLine(lipgloss.NewStyle().Foreground(lipgloss.Color("196")).Render("Stopped: " + friendlyError(msg.err)))
				m.status = "Error"
			}
		} else {
			m.status = "Ready"
		}
		return m, nil
	case errMsg:
		m.status = msg.err.Error()
		return m, nil
	case tea.KeyMsg:
		if m.pending != nil {
			switch msg.String() {
			case "y", "Y", "enter":
				m.pending.answer <- true
				m.pending = nil
				m.status = "Approved"
				return m, func() tea.Msg { return approvalDoneMsg{approved: true} }
			case "n", "N", "esc":
				m.pending.answer <- false
				m.pending = nil
				m.status = "Denied"
				return m, func() tea.Msg { return approvalDoneMsg{approved: false} }
			}
			return m, nil
		}
		switch msg.String() {
		case "ctrl+c":
			if m.busy {
				return m, func() tea.Msg { return cancelTurnMsg{} }
			}
			return m, tea.Quit
		case "ctrl+l":
			m.viewport.GotoBottom()
			return m, nil
		case "pgup", "pgdown":
			var vpCmd tea.Cmd
			m.viewport, vpCmd = m.viewport.Update(msg)
			return m, vpCmd
		case "ctrl+j":
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(tea.KeyMsg{Type: tea.KeyEnter})
			return m, cmd
		case "enter":
			text := strings.TrimSpace(m.input.Value())
			if text == "" {
				return m, nil
			}
			m.input.Reset()
			if text == "/quit" || text == "/exit" {
				return m, tea.Quit
			}
			if text == "/clear" {
				m.messages = nil
				m.transcript = m.welcome()
				m.viewport.SetContent(m.transcript)
				return m, nil
			}
			if text == "/help" {
				m.appendLine(mutedStyle.Render("Commands: /help  /clear  /quit. Ctrl+C cancels a running turn."))
				return m, nil
			}
			if m.busy {
				return m, nil
			}
			m.busy = true
			m.status = "Thinking…"
			m.appendLine(userStyle.Render("You") + "\n" + text + "\n\n" + assistantStyle.Render("Mr. Code") + "\n")
			return m, m.runTurn(text)
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}
func (m *model) runTurn(text string) tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelTurn = cancel
	return func() tea.Msg {
		defer cancel()
		turn, err := m.agent.RunTurn(ctx, m.messages, text)
		return turnDoneMsg{turn: turn, err: err}
	}
}
func (m *model) handleEvent(e uiEvent) {
	switch e.kind {
	case "text":
		m.appendLine(e.text)
	case "tool":
		args := string(e.call.Arguments)
		if len(args) > 240 {
			args = args[:240] + "…"
		}
		m.appendLine("\n" + toolStyle.Render("↳ "+e.call.Name) + "  " + mutedStyle.Render(args) + "\n")
	case "result":
		label := "Done"
		if strings.HasPrefix(e.text, "ERROR:") {
			label = "Failed"
		}
		text := e.text
		if len(text) > 1800 {
			text = text[:1800] + "…[truncated]"
		}
		m.appendLine(mutedStyle.Render(label+" · "+e.call.Name) + "\n" + text + "\n\n")
	}
}
func (m *model) appendLine(s string) {
	m.transcript += s
	m.viewport.SetContent(m.transcript)
	m.viewport.GotoBottom()
}
func (m *model) View() string {
	if m.width == 0 {
		return "Starting Mr. Code…"
	}
	title := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("255")).Background(accent).Padding(0, 1).Render("MR.CODE") + " " + mutedStyle.Render(filepath.Base(m.root)) + "  " + mutedStyle.Render(m.modelName)
	sep := borderStyle.Render(strings.Repeat("─", max(1, m.width)))
	status := mutedStyle.Render(" " + m.status + "  ·  Ctrl+C cancel  ·  /help  ·  /quit ")
	body := m.viewport.View()
	inputTitle := mutedStyle.Render(" MESSAGE · Enter send · Ctrl+J newline ")
	if m.pending != nil {
		approval := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214")).Render("APPROVAL REQUIRED") + "\n" + m.pending.prompt + "\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("255")).Render("[Y] approve    [N] deny")
		return lipgloss.JoinVertical(lipgloss.Left, title, sep, body, sep, approval, sep, status)
	}
	return lipgloss.JoinVertical(lipgloss.Left, title, sep, body, sep, inputTitle, m.input.View(), sep, status)
}
func friendlyError(err error) string {
	s := err.Error()
	if strings.Contains(s, "HTTP 401") || strings.Contains(strings.ToLower(s), "unauthorized") {
		return "Authentication failed. Check the provider endpoint and API key; no key is shown here."
	}
	if strings.Contains(s, "HTTP 404") {
		return "Model or endpoint not found. Check the provider's exact model ID and base URL."
	}
	return s
}
func (m *model) approvalLoop(ch chan approvalMsg) tea.Cmd { return waitApproval(ch) }
func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
