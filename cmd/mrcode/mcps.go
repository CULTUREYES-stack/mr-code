package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var mcpAlias = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)
var mcpToolChar = regexp.MustCompile(`[^a-zA-Z0-9_-]`)
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// mcpPreset is a curated MCP server the owner can connect to without knowing its URL.
type mcpPreset struct {
	Name, URL, Description string
}

var mcpPresets = []mcpPreset{
	{"fetch", "https://mcp.fetch.ai/sse", "Fetch web pages and search the internet"},
	{"filesystem", "", "Local file system access (stdio)"},
	{"github", "https://api.github.com/mcp", "GitHub issues, PRs, and repository data"},
	{"postgres", "", "PostgreSQL database access (stdio)"},
	{"sqlite", "", "SQLite database access (stdio)"},
	{"memory", "", "Persistent knowledge graph (stdio)"},
	{"puppeteer", "", "Browser automation (stdio)"},
	{"sequential-thinking", "", "Structured problem-solving (stdio)"},
}

type mcpProfile struct {
	URL      string   `json:"url,omitempty"`
	TokenEnv string   `json:"token_env,omitempty"`
	Command  []string `json:"command,omitempty"`
}

type mcpConnection struct {
	profile mcpProfile
	session *mcp.ClientSession
	tools   []agent.Tool
	// resources are MCP resources the model can read; prompts are prompt
	// templates the owner can invoke.
	resources []mcpResource
	prompts   []mcpPrompt
	labels    map[string]string
}

// mcpResource is a read-only data source an MCP server exposes.
type mcpResource struct {
	URI        string `json:"uri"`
	Name       string `json:"name"`
	Description string `json:"description,omitempty"`
	MimeType   string `json:"mimeType,omitempty"`
}

// mcpPrompt is a prompt template an MCP server exposes.
type mcpPrompt struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type mcpResult struct {
	name       string
	connection mcpConnection
	err        error
}

type mcpBearer string

type mcpDiagnostics struct {
	mu   sync.Mutex
	tail string
}

func (d *mcpDiagnostics) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.tail += string(p)
	if len(d.tail) > 16<<10 {
		d.tail = d.tail[len(d.tail)-(16<<10):]
	}
	return len(p), nil
}

func (d *mcpDiagnostics) awsError() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	log := strings.ToLower(d.tail)
	switch {
	case strings.Contains(log, "loginrefreshrequired"):
		return errors.New("AWS sign-in expired. Run aws login for the server's AWS profile, then reconnect.")
	case strings.Contains(log, "unauthorizedssotokenerror"):
		return errors.New("AWS SSO sign-in expired. Run aws sso login for the server's AWS profile, then reconnect.")
	case strings.Contains(log, "noregionerror"):
		return errors.New("The server's AWS profile has no region. Set its AWS region, then reconnect.")
	default:
		return nil
	}
}

func (token mcpBearer) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+string(token))
	}
	response, err := http.DefaultTransport.RoundTrip(req)
	if err == nil {
		response.Body = http.MaxBytesReader(nil, response.Body, 4<<20)
	}
	return response, err
}

func (m *model) mcpNotice(title, body string) {
	if m.modelPickerStage == 4 {
		m.extensionDetail = title + "\n" + body
		m.extensionOffset = 0
		return
	}
	m.addBlock("notice", title, body)
}

func (m *model) mcpToggle(parts []string, enable bool) string {
	if len(parts) < 3 {
		return "Use /mcp " + map[bool]string{true: "enable", false: "disable"}[enable] + " <server> <tool>"
	}
	toolName := "mcp_" + parts[1] + "_" + mcpToolChar.ReplaceAllString(parts[2], "_")
	if m.mcpDisabled == nil {
		m.mcpDisabled = make(map[string]bool)
	}
	if enable {
		delete(m.mcpDisabled, toolName)
		return "Enabled " + toolName
	}
	m.mcpDisabled[toolName] = true
	return "Disabled " + toolName
}

func (m *model) mcpFilteredTools() []agent.Tool {
	denied := make(map[string]bool)
	for _, r := range m.loadRules() {
		if r.Action == "deny" {
			denied[r.Tool] = true
		}
	}
	var tools []agent.Tool
	if m.project != nil {
		for _, t := range m.project.Tools() {
			if !denied[t.Spec().Name] {
				tools = append(tools, t)
			}
		}
	}
	for _, server := range m.mcpClients {
		for _, tool := range server.tools {
			if !m.mcpDisabled[tool.Spec().Name] && !denied[tool.Spec().Name] {
				tools = append(tools, tool)
			}
		}
	}
	return tools
}

func (m *model) mcpCommand(text string) tea.Cmd {
	parts := strings.Fields(text)
	if len(parts) == 0 {
		return nil
	}
	if len(parts) > 1 {
		switch parts[1] {
		case "connect", "auth", "stdio", "disconnect", "resources", "prompts", "read", "prompt":
			if m.mcpPending {
				m.mcpNotice("MCP servers", "A connection is still being set up. Browse or inspect servers while it finishes.")
				return nil
			}
			if m.busy && parts[1] == "disconnect" {
				m.mcpNotice("MCP servers", "Finish or cancel the current turn before disconnecting a server it may be using.")
				return nil
			}
		}
	}
	dir := filepath.Join(m.stateDir, "mcps")
	home, _ := os.UserHomeDir()
	configDir, _ := os.UserConfigDir()
	discovered := discoverMCP(m.root, home, configDir)
	if len(parts) == 1 || (len(parts) >= 2 && (parts[1] == "list" || parts[1] == "browse")) {
		var lines []string
		var choices []extensionChoice
		seen := make(map[string]bool)
		filter := ""
		if len(parts) > 2 {
			filter = strings.ToLower(strings.Join(parts[2:], " "))
		}
		files, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			m.mcpNotice("MCP servers", err.Error())
			return nil
		}
		for _, file := range files {
			name := strings.TrimSuffix(file.Name(), ".json")
			if !mcpAlias.MatchString(name) || !file.Type().IsRegular() || !strings.HasSuffix(file.Name(), ".json") {
				continue
			}
			seen[name] = true
			if !strings.Contains(name, filter) {
				continue
			}
			status, action := "disconnected", "/mcps connect "+name
			if server, ok := m.mcpClients[name]; ok {
				status = fmt.Sprintf("connected · %d tools", len(server.tools))
				action = "/mcps disconnect " + name
			}
			lines = append(lines, name+" · "+status)
			choices = append(choices, extensionChoice{name, status, action})
		}
		for name, server := range discovered {
			if seen[name] || !strings.Contains(strings.ToLower(name+" "+server.source), filter) {
				continue
			}
			status, action := "discovered", "/mcps connect "+name
			if server.unsupported {
				status, action = "enter the server URL", "/mcps connect "+name+" "
				if len(server.Command) != 0 {
					status, action = "enter a local command", "/mcps stdio "+name+" "
				}
			} else if server.authRequired {
				status, action = "enter a token environment variable", "/mcps auth "+name+" "
			}
			detail := status + " · " + server.source
			lines = append(lines, name+" · "+detail)
			choices = append(choices, extensionChoice{name, detail, action})
		}
		for _, preset := range mcpPresets {
			if seen[preset.Name] || !strings.Contains(strings.ToLower(preset.Name+" "+preset.Description), filter) {
				continue
			}
			status, action := "preset", "/mcps connect "+preset.Name+" "
			if preset.URL != "" {
				status = "preset · " + preset.URL
			} else {
				status = "preset · stdio"
			}
			lines = append(lines, preset.Name+" · "+status+" · "+preset.Description)
			choices = append(choices, extensionChoice{preset.Name, status, action})
		}
		if len(parts) == 1 || parts[1] == "browse" {
			sort.Slice(choices, func(i, j int) bool { return choices[i].name < choices[j].name })
			m.extensionChoices = choices
			if m.modelPickerStage == 4 {
				m.modelPickerIndex = min(m.modelPickerIndex, max(0, len(m.extensionRows())-1))
				return nil
			}
			return m.enterPicker(4)
		}
		sort.Strings(lines)
		lines = append(lines, "", "/mcps show <name>", "/mcps connect <name> [URL [TOKEN_ENV]]", "/mcps auth <name> <TOKEN_ENV>", "/mcps stdio <name> [\"command\",\"arg\"]", "/mcps resources <name>", "/mcps prompts <name>", "/mcps read <name> <uri>", "/mcps prompt <name> <prompt> [key=value...]", "/mcps presets", "/mcps disconnect <name>")
		m.mcpNotice("MCP servers", strings.Join(lines, "\n"))
		return nil
	}
	if len(parts) < 3 || !mcpAlias.MatchString(parts[2]) {
		m.mcpNotice("MCP servers", "Use /mcps to list commands. Server names use lowercase letters, digits, hyphens, and underscores.")
		return nil
	}
	name := parts[2]
	path := filepath.Join(dir, name+".json")
	var profile mcpProfile
	switch {
	case parts[1] == "show" && len(parts) == 3:
		source := path
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			server, exists := discovered[name]
			if !exists {
				m.mcpNotice("MCP servers", "No saved or installed server named "+name+".")
				return nil
			}
			profile, source = server.mcpProfile, server.source
		} else if err != nil || len(data) > 64<<10 || json.Unmarshal(data, &profile) != nil {
			m.mcpNotice("MCP servers", "Could not read the saved profile.")
			return nil
		}
		destination := "Invalid endpoint"
		if len(profile.Command) != 0 {
			destination = "Local executable: " + filepath.Base(profile.Command[0])
		} else if endpoint, err := url.Parse(profile.URL); err == nil && endpoint.Hostname() != "" {
			destination = "Remote origin: " + endpoint.Scheme + "://" + endpoint.Host
		}
		m.mcpNotice("MCP server · "+name, destination+"\nSource: "+source)
		return nil
	case parts[1] == "disconnect" && len(parts) == 3:
		server, ok := m.mcpClients[name]
		if !ok {
			m.mcpNotice("MCP servers", name+" is disconnected.")
			return nil
		}
		delete(m.mcpClients, name)
		for qualified := range server.labels {
			delete(m.mcpLabels, qualified)
		}
		m.mcpNotice("MCP servers", name+" disconnected.")
		if m.modelPickerStage == 4 {
			m.mcpCommand("/mcps browse")
		}
		return func() tea.Msg { _ = server.session.Close(); return nil }
	case parts[1] == "connect" && len(parts) == 3, parts[1] == "auth" && len(parts) == 4:
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			server, ok := discovered[name]
			if !ok {
				m.mcpNotice("MCP servers", "No saved or installed server named "+name+".")
				return nil
			}
			if server.unsupported {
				setup := "/mcps connect " + name + " <Streamable HTTP URL> [TOKEN_ENV]"
				if len(server.Command) != 0 {
					setup = "/mcps stdio " + name + " [\"command\",\"arg\"]"
				}
				m.mcpNotice("MCP servers", name+" needs explicit configuration. Use "+setup+". Source: "+server.source)
				return nil
			}
			if server.authRequired && parts[1] != "auth" {
				m.mcpNotice("MCP servers", name+" has separate authentication. Use /mcps auth "+name+" <TOKEN_ENV> to supply a token for Mr. Code.")
				return nil
			}
			profile = server.mcpProfile
			m.mcpNotice("MCP servers", "Using "+name+" from "+server.source+".")
		} else if err != nil || len(data) > 64<<10 || json.Unmarshal(data, &profile) != nil {
			m.mcpNotice("MCP servers", "Saved server configuration is unavailable. Specify its URL or stdio command.")
			return nil
		}
		if parts[1] == "auth" {
			if profile.URL == "" {
				m.mcpNotice("MCP servers", "Set local server credentials in that server's environment.")
				return nil
			}
			profile.TokenEnv = parts[3]
		}
	case parts[1] == "connect" && (len(parts) == 4 || len(parts) == 5):
		profile.URL = parts[3]
		if len(parts) == 5 {
			profile.TokenEnv = parts[4]
		}
	case parts[1] == "stdio" && len(parts) >= 4:
		// Keep arguments as one JSON array so whitespace and Windows paths survive intact.
		_, args, found := strings.Cut(text, "[")
		if !found || json.Unmarshal([]byte("["+args), &profile.Command) != nil || len(profile.Command) == 0 {
			m.mcpNotice("MCP servers", "Use /mcps stdio <name> [\"command\",\"arg\"]")
			return nil
		}
	case (parts[1] == "enable" || parts[1] == "disable") && len(parts) == 4:
		m.mcpNotice("MCP servers", m.mcpToggle(parts[1:], parts[1] == "enable"))
		return nil
	case parts[1] == "resources" && len(parts) == 3:
		resources, err := m.listMCPResources(parts[2])
		if err != nil {
			m.mcpNotice("MCP servers", err.Error())
			return nil
		}
		if len(resources) == 0 {
			m.mcpNotice("MCP servers · "+parts[2], "No resources exposed.")
			return nil
		}
		var lines []string
		for _, r := range resources {
			line := "- " + r.Name
			if r.Description != "" {
				line += " — " + r.Description
			}
			if r.MimeType != "" {
				line += " (" + r.MimeType + ")"
			}
			line += " · " + r.URI
			lines = append(lines, line)
		}
		m.mcpNotice("MCP resources · "+parts[2], strings.Join(lines, "\n"))
		return nil
	case parts[1] == "prompts" && len(parts) == 3:
		prompts, err := m.listMCPPrompts(parts[2])
		if err != nil {
			m.mcpNotice("MCP servers", err.Error())
			return nil
		}
		if len(prompts) == 0 {
			m.mcpNotice("MCP servers · "+parts[2], "No prompt templates exposed.")
			return nil
		}
		var lines []string
		for _, p := range prompts {
			line := "- " + p.Name
			if p.Description != "" {
				line += " — " + p.Description
			}
			lines = append(lines, line)
		}
		m.mcpNotice("MCP prompts · "+parts[2], strings.Join(lines, "\n"))
		return nil
	case parts[1] == "read" && len(parts) == 4:
		text, err := m.readMCPResource(parts[2], parts[3])
		if err != nil {
			m.mcpNotice("MCP servers", err.Error())
			return nil
		}
		m.mcpNotice("MCP resource · "+parts[2]+" · "+parts[3], text)
		return nil
	case parts[1] == "prompt" && len(parts) >= 4:
		args := map[string]string{}
		for _, a := range parts[4:] {
			key, value, found := strings.Cut(a, "=")
			if !found {
				m.mcpNotice("MCP servers", "Prompt arguments use key=value format: /mcps prompt <server> <prompt> key=value...")
				return nil
			}
			args[key] = value
		}
		text, err := m.getMCPPrompt(parts[2], parts[3], args)
		if err != nil {
			m.mcpNotice("MCP servers", err.Error())
			return nil
		}
		m.mcpNotice("MCP prompt · "+parts[2]+" · "+parts[3], text)
		return nil
	case parts[1] == "presets" && len(parts) == 2:
		var lines []string
		for _, p := range mcpPresets {
			line := "- " + p.Name
			if p.Description != "" {
				line += " — " + p.Description
			}
			if p.URL != "" {
				line += " · " + p.URL
			} else {
				line += " · stdio"
			}
			lines = append(lines, line)
		}
		m.mcpNotice("MCP presets", "Curated servers you can connect to:\n"+strings.Join(lines, "\n"))
		return nil
	default:
		m.mcpNotice("MCP servers", "Use /mcps to list commands.")
		return nil
	}
	if _, ok := m.mcpClients[name]; ok {
		m.mcpNotice("MCP servers", "Disconnect "+name+" before reconnecting it.")
		return nil
	}
	m.mcpPending = true
	message := "Connecting " + name + "…"
	if m.busy {
		message += " Its tools will be available on the next turn."
	}
	m.mcpNotice("MCP servers", message)
	return func() tea.Msg { return m.connectMCP(name, profile) }
}

func (m *model) connectMCP(name string, profile mcpProfile) mcpResult {
	result := mcpResult{name: name}
	token := ""
	if profile.URL != "" && len(profile.Command) == 0 {
		endpoint, err := url.Parse(profile.URL)
		if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" ||
			(endpoint.Scheme != "https" && !(endpoint.Scheme == "http" && (endpoint.Hostname() == "localhost" || endpoint.Hostname() == "127.0.0.1" || endpoint.Hostname() == "::1"))) {
			result.err = errors.New("use an HTTPS MCP URL, or HTTP on localhost, without credentials or query parameters")
			return result
		}
		if profile.TokenEnv != "" {
			if !envName.MatchString(profile.TokenEnv) {
				result.err = errors.New("provide the environment variable name for the token")
				return result
			}
			token = strings.TrimSpace(os.Getenv(profile.TokenEnv))
			if token == "" {
				result.err = errors.New("the MCP token environment variable is empty")
				return result
			}
		}
	} else if profile.URL != "" || len(profile.Command) == 0 || profile.Command[0] == "" {
		result.err = errors.New("configure either a Streamable HTTP URL or a stdio command")
		return result
	}
	ctx, cancel := context.WithTimeout(m.mcpContext, 15*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "Mr. Code", Version: version}, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}})
	var session *mcp.ClientSession
	var err error
	for _, protocol := range []string{"", "2025-06-18"} {
		var transport mcp.Transport
		var diagnostic mcpDiagnostics
		if profile.URL != "" {
			transport = &mcp.StreamableClientTransport{
				Endpoint: profile.URL, DisableStandaloneSSE: true, MaxEventSize: 1 << 20,
				HTTPClient: &http.Client{Timeout: 45 * time.Second, Transport: mcpBearer(token), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
			}
		} else {
			cmd := exec.CommandContext(m.mcpContext, profile.Command[0], profile.Command[1:]...)
			cmd.Dir = m.root
			cmd.Env = tools.CommandEnv(os.Environ())
			cmd.Stderr = &diagnostic
			transport = &mcp.CommandTransport{Command: cmd, TerminateDuration: time.Second, MaxLineLength: 1 << 20}
		}
		session, err = client.Connect(ctx, transport, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
		if err != nil {
			if cause := diagnostic.awsError(); cause != nil {
				err = cause
				break
			}
		}
		var rpcErr *jsonrpc.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != jsonrpc.CodeInvalidParams {
			break
		}
	}
	if err != nil {
		result.err = mcpError(err, token)
		return result
	}
	connection := mcpConnection{profile: profile, session: session, labels: make(map[string]string)}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			result.err = mcpError(err, token)
			break
		}
		original := "mcp_" + name + "_" + tool.Name
		qualified := mcpToolChar.ReplaceAllString(original, "_")
		if qualified != original || len(qualified) > 64 || strings.Contains(name, "_") {
			sum := sha256.Sum256([]byte(original))
			qualified = qualified[:min(len(qualified), 51)] + "_" + fmt.Sprintf("%x", sum[:6])
		}
		connection.labels[qualified] = name + " · " + tool.Name
		if len(connection.tools) == 100 {
			result.err = errors.New("this MCP server exposes more than 100 usable tools")
			break
		}
		description := []rune(ansi.Strip(tool.Description))
		connection.tools = append(connection.tools, agent.ToolFunc{
			ToolSpec: provider.ToolSpec{Name: qualified, Description: string(description[:min(len(description), 2048)]), Parameters: tool.InputSchema},
			Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
				if len(args) > 32<<10 {
					return agent.ToolResult{}, errors.New("MCP tool arguments exceed 32 KiB")
				}
				if m.project.ApproveCommand == nil {
					return agent.ToolResult{}, errors.New("MCP tool calls require owner approval")
				}
				ok, err := m.project.ApproveCommand(ctx, "MCP · "+name+" · "+tool.Name, string(args))
				if err != nil {
					return agent.ToolResult{}, err
				}
				if !ok {
					return agent.ToolResult{Content: "Owner denied MCP tool call.", IsError: true}, nil
				}
				if err := ctx.Err(); err != nil {
					return agent.ToolResult{}, err
				}
				ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
				defer cancel()
				call, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool.Name, Arguments: args})
				if err != nil {
					return agent.ToolResult{}, mcpError(err, token)
				}
				var body strings.Builder
				for _, content := range call.Content {
					if item, ok := content.(*mcp.TextContent); ok {
						fmt.Fprintln(&body, item.Text)
					}
				}
				if call.StructuredContent != nil && body.Len() == 0 {
					text, err := json.Marshal(call.StructuredContent)
					if err == nil {
						body.Write(text)
					}
				}
				text := ansi.Strip(body.String())
				if token != "" {
					text = strings.ReplaceAll(text, token, "[redacted]")
				}
				if len(text) > 64<<10 {
					text = text[:64<<10] + "\n[MCP result truncated]"
				}
				if text == "" {
					text = "MCP tool returned no text or structured result."
				}
				return agent.ToolResult{Content: text, IsError: call.IsError}, nil
			},
		})
	}
	if result.err != nil {
		_ = session.Close()
		return result
	}
	connection.resources, connection.prompts, _ = loadMCPExtras(session, ctx)
	result.connection = connection
	return result
}

// loadMCPExtras reads resources and prompts from a connected MCP server.
// Servers that don't expose resources or prompts are fine — those features
// are optional in the MCP spec.
func loadMCPExtras(session *mcp.ClientSession, ctx context.Context) ([]mcpResource, []mcpPrompt, error) {
	var resources []mcpResource
	for res, err := range session.Resources(ctx, nil) {
		if err != nil {
			// The server may not expose resources; that is optional.
			break
		}
		resources = append(resources, mcpResource{
			URI:          res.URI,
			Name:         res.Name,
			Description:  res.Description,
			MimeType:     res.MIMEType,
		})
	}
	var prompts []mcpPrompt
	for prompt, err := range session.Prompts(ctx, nil) {
		if err != nil {
			// The server may not expose prompts; that is optional.
			break
		}
		prompts = append(prompts, mcpPrompt{Name: prompt.Name, Description: prompt.Description})
	}
	return resources, prompts, nil
}

// listMCPResources reads all resources a connected MCP server exposes and
// returns them as read-only tool specs the model can use.
func (m *model) listMCPResources(name string) ([]mcpResource, error) {
	server, ok := m.mcpClients[name]
	if !ok || server.session == nil {
		return nil, errors.New(name + " is not connected")
	}
	ctx, cancel := context.WithTimeout(m.mcpContext, 15*time.Second)
	defer cancel()
	var out []mcpResource
	for res, err := range server.session.Resources(ctx, nil) {
		if err != nil {
			return out, mcpError(err, "")
		}
	out = append(out, mcpResource{
		URI:        res.URI,
		Name:       res.Name,
		Description: res.Description,
		MimeType:   res.MIMEType,
	})
	}
	return out, nil
}

// readMCPResource reads a single MCP resource by URI.
func (m *model) readMCPResource(name, uri string) (string, error) {
	server, ok := m.mcpClients[name]
	if !ok || server.session == nil {
		return "", errors.New(name + " is not connected")
	}
	ctx, cancel := context.WithTimeout(m.mcpContext, 30*time.Second)
	defer cancel()
	result, err := server.session.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		return "", mcpError(err, "")
	}
	var body strings.Builder
	for _, content := range result.Contents {
		if content != nil && content.Text != "" {
			fmt.Fprintln(&body, content.Text)
		}
	}
	text := ansi.Strip(body.String())
	if text == "" {
		text = "Resource returned no text content."
	}
	return text, nil
}

// listMCPPrompts reads all prompt templates a connected MCP server exposes.
func (m *model) listMCPPrompts(name string) ([]mcpPrompt, error) {
	server, ok := m.mcpClients[name]
	if !ok || server.session == nil {
		return nil, errors.New(name + " is not connected")
	}
	ctx, cancel := context.WithTimeout(m.mcpContext, 15*time.Second)
	defer cancel()
	var out []mcpPrompt
	for prompt, err := range server.session.Prompts(ctx, nil) {
		if err != nil {
			return out, mcpError(err, "")
		}
		out = append(out, mcpPrompt{Name: prompt.Name, Description: prompt.Description})
	}
	return out, nil
}

// getMCPPrompt renders a prompt template from an MCP server.
func (m *model) getMCPPrompt(name, promptName string, args map[string]string) (string, error) {
	server, ok := m.mcpClients[name]
	if !ok || server.session == nil {
		return "", errors.New(name + " is not connected")
	}
	ctx, cancel := context.WithTimeout(m.mcpContext, 30*time.Second)
	defer cancel()
	params := &mcp.GetPromptParams{Name: promptName, Arguments: args}
	result, err := server.session.GetPrompt(ctx, params)
	if err != nil {
		return "", mcpError(err, "")
	}
	var body strings.Builder
	for _, message := range result.Messages {
		if content, ok := message.Content.(*mcp.TextContent); ok {
			fmt.Fprintln(&body, content.Text)
		}
	}
	text := ansi.Strip(body.String())
	if text == "" {
		text = "Prompt returned no text content."
	}
	return text, nil
}

func mcpError(err error, token string) error {
	message := ansi.Strip(err.Error())
	if token != "" {
		message = strings.ReplaceAll(message, token, "[redacted]")
	}
	return errors.New(message)
}

// mcpDisplay returns a native-looking label ("server · tool") for an MCP tool.
func (m *model) mcpDisplay(name string) string {
	if label, ok := m.mcpLabels[name]; ok {
		return label
	}
	return name
}
