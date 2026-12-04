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
	errorStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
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
type approvalMsg struct {
	prompt string
	answer chan bool
}
type approvalDoneMsg struct{ approved bool }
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
	ready, busy              bool
	cancelTurn               context.CancelFunc
	status                   string
	pending                  *approvalMsg
	approvalQueue            chan approvalMsg
	turns                    int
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
			fmt.Print("Mr. Code — terminal coding agent\n\nUsage: mrcode [--help|--version]\nRun inside a project. Configure MR_CODE_MODEL, MR_CODE_BASE_URL, MR_CODE_API_KEY (or OPENAI_*).\n\nKeyboard: Enter send · Ctrl+J newline · Ctrl+C cancel/quit · PgUp/PgDn scroll · Ctrl+L latest\nCommands: /help /clear /quit\n")
			return nil
		default:
			return fmt.Errorf("unknown command %q (try mrcode --help)", os.Args[1])
		}
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("mrcode needs an interactive terminal; run it directly in your terminal")
	}
	modelName := firstEnv("MR_CODE_MODEL", "OPENAI_MODEL")
	modelName = strings.TrimSpace(modelName)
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
	m := model{streamQueue: make(chan uiEvent, 128), provider: pc, modelName: modelName, baseURL: baseURL, root: root, status: "Ready", approvalQueue: make(chan approvalMsg)}
	m.input = textarea.New()
	m.input.Placeholder = "Ask Mr. Code to inspect, change, or explain this project…"
	m.input.Prompt = "› "
	m.input.ShowLineNumbers = false
	m.input.SetHeight(3)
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
	m.agent = &agent.Agent{Provider: pc, Model: modelName, Tools: registry, MaxToolRounds: 12, OnText: func(s string) { m.streamQueue <- uiEvent{kind: "text", text: s} }, OnToolCall: func(c provider.ToolCall) { m.streamQueue <- uiEvent{kind: "tool", call: c} }, OnToolResult: func(c provider.ToolCall, r agent.ToolResult, e error) {
		text := r.Content
		if e != nil {
			text = "ERROR: " + e.Error()
		}
		m.streamQueue <- uiEvent{kind: "result", text: text, call: c}
	}}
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
	p := tea.NewProgram(&m, tea.WithMouseCellMotion())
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
	return func() tea.Msg { e := <-m.streamQueue; return streamMsg(e) }
}
func waitApproval(ch <-chan approvalMsg) tea.Cmd { return func() tea.Msg { return <-ch } }
func (m *model) welcome() string {
	return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("255")).Render("Mr. Code") + "  " + mutedStyle.Render("AI coding agent") + "\n" + mutedStyle.Render("Project  ") + m.root + "\n" + mutedStyle.Render("Model    ") + m.modelName + "\n\n" + assistantStyle.Render("Ready when you are.") + "\n" + mutedStyle.Render("Describe a change, ask a question, or ask me to inspect this project.") + "\n\n" + mutedStyle.Render("Writes and shell commands always ask first. Start with /help for keys and commands.")
}
func (m *model) Init() tea.Cmd {
	return tea.Batch(textarea.Blink, waitApproval(m.approvalQueue), m.waitStream())
}
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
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
		m.input.SetWidth(max(10, msg.Width-6))
		return m, nil
	case streamMsg:
		m.handleEvent(uiEvent(msg))
		return m, m.waitStream()
	case approvalMsg:
		m.pending = &msg
		m.status = "Waiting for your approval"
		return m, nil
	case approvalDoneMsg:
		if msg.approved {
			m.status = "Running approved action"
		} else {
			m.status = "Action denied"
		}
		return m, waitApproval(m.approvalQueue)
	case turnDoneMsg:
		m.busy = false
		m.cancelTurn = nil
		if len(msg.turn.Messages) > 0 {
			m.messages = msg.turn.Messages
		}
		m.turns++
		if msg.err != nil {
			if errors.Is(msg.err, context.Canceled) {
				m.appendLine(mutedStyle.Render("\nCancelled."))
				m.status = "Cancelled"
			} else if !errors.Is(msg.err, io.EOF) {
				m.appendLine(errorStyle.Render("\nStopped: " + friendlyError(msg.err)))
				m.status = "Error"
			}
		} else {
			m.status = "Ready"
		}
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
				return m, func() tea.Msg { return approvalDoneMsg{} }
			}
			return m, nil
		}
		switch msg.String() {
		case "ctrl+c":
			if m.busy {
				if m.cancelTurn != nil {
					m.cancelTurn()
				}
				m.status = "Cancelling turn…"
				return m, nil
			}
			return m, tea.Quit
		case "ctrl+l":
			m.viewport.GotoBottom()
			return m, nil
		case "pgup", "pgdown":
			var c tea.Cmd
			m.viewport, c = m.viewport.Update(msg)
			return m, c
		case "ctrl+j":
			var c tea.Cmd
			m.input, c = m.input.Update(tea.KeyMsg{Type: tea.KeyEnter})
			return m, c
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
				if m.busy {
					m.status = "Wait for the current turn to finish before clearing"
					return m, nil
				}
				m.messages = nil
				m.transcript = m.welcome()
				m.viewport.SetContent(m.transcript)
				m.turns = 0
				m.status = "Conversation cleared"
				return m, nil
			}
			if text == "/help" {
				m.appendLine(mutedStyle.Render("\nCommands: /help  /clear  /quit\nEnter sends · Ctrl+J adds a line · Ctrl+C cancels (or quits when idle) · PgUp/PgDn scroll · Ctrl+L jumps to latest"))
				return m, nil
			}
			if m.busy {
				m.status = "One turn at a time — wait or press Ctrl+C to cancel"
				return m, nil
			}
			m.busy = true
			m.status = "Thinking"
			m.appendLine(userStyle.Render("\nYou") + "\n" + text + "\n\n" + assistantStyle.Render("Mr. Code") + "\n")
			return m, m.runTurn(text)
		}
	}
	var c tea.Cmd
	m.input, c = m.input.Update(msg)
	return m, c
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
		if len(args) > 180 {
			args = args[:180] + "…"
		}
		m.appendLine("\n" + toolStyle.Render("  • "+e.call.Name) + "  " + mutedStyle.Render(args) + "\n")
		m.status = "Using " + e.call.Name
	case "result":
		label := "✓ Completed"
		if strings.HasPrefix(e.text, "ERROR:") {
			label = "✗ Failed"
		}
		text := e.text
		if len(text) > 1200 {
			text = text[:1200] + "…[truncated]"
		}
		m.appendLine(mutedStyle.Render("\n"+label+" · "+e.call.Name) + "\n" + text + "\n")
		m.status = "Thinking"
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
	width := max(1, m.width)
	brand := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("255")).Background(accent).Padding(0, 1).Render("MR.CODE")
	title := brand + "  " + lipgloss.NewStyle().Bold(true).Render(filepath.Base(m.root)) + "  " + mutedStyle.Render("· "+m.modelName)
	title = lipgloss.NewStyle().Width(width).MaxWidth(width).Render(title)
	sep := borderStyle.Render(strings.Repeat("─", width))
	left := lipgloss.NewStyle().Foreground(accent).Bold(true).Render("● " + m.status)
	right := mutedStyle.Render(fmt.Sprintf("%d turns  ·  /help /quit", m.turns))
	gap := max(1, width-lipgloss.Width(left)-lipgloss.Width(right))
	if width < lipgloss.Width(left)+lipgloss.Width(right)+1 {
		right = mutedStyle.Render("/help")
		gap = max(1, width-lipgloss.Width(left)-lipgloss.Width(right))
	}
	status := lipgloss.JoinHorizontal(lipgloss.Top, left, strings.Repeat(" ", gap), right)
	composerLabel := mutedStyle.Render(" MESSAGE " + strings.Repeat("─", max(1, width-18)))
	m.viewport.Height = max(3, m.height-12)
	body := m.viewport.View()
	if m.pending != nil {
		approval := lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true).Render("APPROVAL REQUIRED") + "\n" + m.pending.prompt + "\n" + lipgloss.NewStyle().Bold(true).Render("[Y] Approve   [N] Deny")
		approval = lipgloss.NewStyle().Width(max(1, width-4)).MaxWidth(max(1, width-4)).Padding(0, 1).Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("214")).Render(approval)
		return lipgloss.JoinVertical(lipgloss.Left, title, sep, body, approval, sep, status)
	}
	composer := lipgloss.NewStyle().Width(max(1, width-2)).Padding(0, 1).Border(lipgloss.RoundedBorder()).BorderForeground(accent).Render(m.input.View())
	return lipgloss.JoinVertical(lipgloss.Left, title, sep, body, composerLabel, composer, sep, status)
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
	return s
}
func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
