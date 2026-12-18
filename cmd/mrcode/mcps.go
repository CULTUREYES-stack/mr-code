package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var mcpAlias = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)
var mcpToolChar = regexp.MustCompile(`[^a-zA-Z0-9_-]`)
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// mcpPreset is a known MCP server the owner can connect by name alone.
type mcpPreset struct {
	Name, Description string
	mcpProfile
}

var mcpPresets = []mcpPreset{
	{"github", "GitHub issues, pull requests and repositories; set GITHUB_TOKEN first", mcpProfile{URL: "https://api.githubcopilot.com/mcp/", TokenEnv: "GITHUB_TOKEN"}},
	{"context7", "Current documentation for libraries and frameworks", mcpProfile{URL: "https://mcp.context7.com/mcp"}},
	{"playwright", "Drive a real browser to open and test web pages", mcpProfile{Command: []string{"npx", "-y", "@playwright/mcp@latest"}}},
	{"memory", "A knowledge graph the model keeps notes in", mcpProfile{Command: []string{"npx", "-y", "@modelcontextprotocol/server-memory"}}},
	{"sequential-thinking", "Step-by-step problem solving", mcpProfile{Command: []string{"npx", "-y", "@modelcontextprotocol/server-sequential-thinking"}}},
}

func presetMCP(name string) (mcpPreset, bool) {
	for _, preset := range mcpPresets {
		if preset.Name == name {
			return preset, true
		}
	}
	return mcpPreset{}, false
}

// mcpMessageBytes is the largest message a connected server may send, a large
// picture or result included; what reaches the model is kept small after.
const mcpMessageBytes = 64 << 20

type mcpProfile struct {
	URL      string   `json:"url,omitempty"`
	TokenEnv string   `json:"token_env,omitempty"`
	Command  []string `json:"command,omitempty"`
	// Env is the server's own settings from the config it came from. Values
	// may name a variable as ${NAME}. It is read from that config at each
	// connect and never copied into Mr. Code's files.
	Env map[string]string `json:"-"`
	// Source is the config file a discovered server came from.
	Source string `json:"source,omitempty"`
	// Off marks a saved server the owner disconnected, so it does not start
	// with the project.
	Off bool `json:"off,omitempty"`
	// Everywhere, in the shared copy, starts the server in every project.
	Everywhere bool `json:"everywhere,omitempty"`
	// Transport is "sse" for a server on the older SSE protocol.
	Transport string `json:"transport,omitempty"`
	// Needs names settings the server reads from the owner's environment;
	// a name ending in "?" is optional.
	Needs []string `json:"needs,omitempty"`
	// browser lets a sign-in open the browser: true when the owner connects,
	// false when servers start with the project.
	browser bool
}

// where says plainly what a server is: the program it runs or the site it
// reaches.
func (p mcpProfile) where() string {
	if len(p.Command) != 0 {
		return "runs " + strings.Join(p.Command, " ")
	}
	if endpoint, err := url.Parse(p.URL); err == nil && endpoint.Hostname() != "" {
		return endpoint.Scheme + "://" + endpoint.Host
	}
	return p.URL
}

var mcpVariable = regexp.MustCompile(`\$\{(?:env:)?([A-Za-z_][A-Za-z0-9_]*)\}`)

// expandMCP fills ${NAME} from the environment. A name that is not set is
// reported, so a server never starts with a blank setting.
func expandMCP(value string) (string, error) {
	var missing string
	out := mcpVariable.ReplaceAllStringFunc(value, func(ref string) string {
		name := mcpVariable.FindStringSubmatch(ref)[1]
		v, ok := os.LookupEnv(name)
		if !ok && missing == "" {
			missing = name
		}
		return v
	})
	if missing != "" {
		return "", errors.New("set " + missing + " in your environment; this server's config uses it")
	}
	return out, nil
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
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MimeType    string `json:"mimeType,omitempty"`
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

// said is the last thing a local server wrote before it failed, which
// usually names the cause (a missing login, a bad setting).
func (d *mcpDiagnostics) said() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var lines []string
	for _, line := range strings.Split(ansi.Strip(d.tail), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	lines = lines[max(0, len(lines)-3):]
	text := strings.Join(lines, "\n")
	if len(text) > 600 {
		text = text[len(text)-600:]
	}
	return text
}

func (token mcpBearer) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+string(token))
	}
	response, err := http.DefaultTransport.RoundTrip(req)
	if err == nil {
		response.Body = http.MaxBytesReader(nil, response.Body, mcpMessageBytes)
	}
	return response, err
}

func (m *model) mcpNotice(title, body string) {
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
	defer m.shareConnected()
	if enable {
		delete(m.mcpDisabled, toolName)
		return "Enabled " + toolName
	}
	m.mcpDisabled[toolName] = true
	return "Disabled " + toolName
}

// withoutDenied leaves out the tools the owner's rules never allow.
func (m *model) withoutDenied(tools []agent.Tool) []agent.Tool {
	rules := m.loadRules()
	return slices.DeleteFunc(slices.Clone(tools), func(tool agent.Tool) bool {
		return slices.ContainsFunc(rules, func(r approvalRule) bool { return r.Action == "deny" && r.Tool == tool.Spec().Name })
	})
}

// shareConnected hands the connected servers' tools to every turn, the one
// that runs now too. The screen changes the servers, so a turn reads a copy.
func (m *model) shareConnected() {
	var tools []agent.Tool
	for _, server := range m.mcpClients {
		for _, tool := range server.tools {
			if !m.mcpDisabled[tool.Spec().Name] {
				tools = append(tools, tool)
			}
		}
	}
	if m.connected == nil {
		m.connected = new(atomic.Pointer[[]agent.Tool])
	}
	m.connected.Store(&tools)
}

func (m *model) connectedTools() []agent.Tool {
	if m.connected == nil || m.connected.Load() == nil {
		return nil
	}
	return m.withoutDenied(*m.connected.Load())
}

func (m *model) mcpCommand(text string) tea.Cmd {
	parts := strings.Fields(text)
	if len(parts) == 0 {
		return nil
	}
	if len(parts) > 1 {
		switch parts[1] {
		case "connect", "trust", "add", "auth", "stdio", "disconnect", "resources", "prompts", "read", "prompt":
			if m.mcpPending > 0 {
				m.mcpNotice("MCP servers", "A connection is still being set up. Browse or inspect servers while it finishes.")
				return nil
			}
			if m.busy && parts[1] == "disconnect" {
				m.mcpNotice("MCP servers", "Finish or cancel the current turn before disconnecting a server it may be using.")
				return nil
			}
		}
	}
	// The public MCP Registry: search it, and add a server from it.
	if len(parts) > 2 && parts[1] == "search" {
		query := strings.Join(parts[2:], " ")
		m.mcpNotice("MCP Registry", "Searching for "+query+"…")
		return func() tea.Msg {
			servers, err := searchRegistry(m.mcpContext, query)
			return registryMsg{query: query, servers: servers, err: err}
		}
	}
	if len(parts) == 3 && parts[1] == "add" {
		name := parts[2]
		return func() tea.Msg {
			servers, err := searchRegistry(m.mcpContext, name)
			return registryMsg{servers: servers, add: name, err: err}
		}
	}
	dir := filepath.Join(m.stateDir, "mcps")
	home, _ := os.UserHomeDir()
	configDir, _ := os.UserConfigDir()
	discovered := discoverMCP(m.root, home, configDir)
	if len(parts) == 1 || (len(parts) >= 2 && (parts[1] == "list" || parts[1] == "browse")) {
		if len(parts) == 1 || parts[1] == "browse" {
			m.mcpMenu()
			return nil
		}
		// /mcp list [words] prints the same servers the list shows.
		entries, err := m.mcpEntries()
		if err != nil {
			m.mcpNotice("MCP servers", err.Error())
			return nil
		}
		filter := strings.ToLower(strings.Join(parts[2:], " "))
		var lines []string
		group := ""
		for _, entry := range entries {
			if line := entry.name + " · " + entry.detail; strings.Contains(strings.ToLower(line), filter) {
				if entry.group != group {
					group = entry.group
					lines = append(lines, "", group)
				}
				lines = append(lines, "  "+line)
			}
		}
		lines = append(lines, "", "/mcp opens these as a list: pick one to connect it, see its tools, or disconnect it.")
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
		m.mcpNotice("MCP server · "+name, destination+"\nSource: "+source+"\nTo connect: it "+profile.toConnect())
		return nil
	case (parts[1] == "everywhere" || parts[1] == "here") && len(parts) == 3:
		shared, ok := sharedMCP()[name]
		if !ok {
			data, err := os.ReadFile(path)
			if err != nil || json.Unmarshal(data, &shared) != nil {
				m.mcpNotice("MCP servers", "Connect "+name+" once first; then it can start in every project.")
				return nil
			}
			if shared.Source != "" && !m.launch && inside(m.root, shared.Source) {
				m.mcpNotice("MCP servers", name+" is defined in this project's own settings, so it belongs to this project.")
				return nil
			}
		}
		shared.Off, shared.Everywhere = false, parts[1] == "everywhere"
		if err := saveSharedMCP(name, shared); err != nil {
			m.mcpNotice("MCP servers", err.Error())
		} else if shared.Everywhere {
			m.mcpNotice("MCP servers", name+" starts in every project from now on. Disconnecting it in one project keeps it off there.")
		} else {
			m.mcpNotice("MCP servers", name+" starts only in the projects where you connected it.")
		}
		return nil
	case parts[1] == "disconnect" && len(parts) == 3:
		server, ok := m.mcpClients[name]
		if !ok {
			m.mcpNotice("MCP servers", name+" is disconnected.")
			return nil
		}
		delete(m.mcpClients, name)
		m.shareConnected()
		for qualified := range server.labels {
			delete(m.mcpLabels, qualified)
		}
		// A disconnected server stays off when the project opens again.
		if saved, err := os.ReadFile(path); err == nil {
			var off mcpProfile
			if json.Unmarshal(saved, &off) == nil {
				off.Off = true
				if data, err := json.MarshalIndent(off, "", "  "); err == nil {
					_ = writeState(path, data, false)
				}
			}
		}
		m.mcpNotice("MCP servers", name+" disconnected. It stays off until you connect it again.")
		return func() tea.Msg { _ = server.session.Close(); return nil }
	case parts[1] == "connect" && len(parts) == 3, parts[1] == "trust" && len(parts) == 3, parts[1] == "auth" && len(parts) == 4:
		data, err := os.ReadFile(path)
		if known, ok := sharedMCP()[name]; ok && errors.Is(err, os.ErrNotExist) {
			data, err = json.Marshal(known)
		}
		if errors.Is(err, os.ErrNotExist) {
			server, ok := discovered[name]
			if preset, known := presetMCP(name); !ok && known {
				profile = preset.mcpProfile
				break
			}
			if !ok {
				m.mcpNotice("MCP servers", "No saved, installed or preset server named "+name+". /mcps lists them.")
				return nil
			}
			profile = server.mcpProfile
			// A project's own config can start any program, so the owner
			// sees what it runs and says yes once, as in other agents.
			if inside(m.root, server.source) && len(profile.Command) != 0 && parts[1] != "trust" {
				settings := ""
				if len(profile.Env) != 0 {
					var names []string
					for key := range profile.Env {
						names = append(names, key)
					}
					sort.Strings(names)
					settings = "\nWith settings: " + strings.Join(names, ", ")
				}
				m.mcpNotice("Trust this project's server?", name+" comes from this project's "+server.source+" and "+profile.where()+"."+settings+"\nStart only servers you trust. /mcps trust "+name+" starts it and remembers it for this project.")
				return nil
			}
			m.mcpNotice("MCP servers", "Using "+name+" from "+server.source+".")
		} else if err != nil || len(data) > 64<<10 || json.Unmarshal(data, &profile) != nil {
			m.mcpNotice("MCP servers", "Saved server configuration is unavailable. Specify its URL or stdio command.")
			return nil
		} else if profile, err = savedMCP(profile, name, discovered); err != nil {
			m.mcpNotice("MCP servers", name+" · "+err.Error())
			return nil
		}
		profile.Off, profile.Everywhere = false, false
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
		// A prompt is a message the owner sends, so it goes to the model.
		return m.queueEnter(strings.TrimSpace(text))
	case parts[1] == "presets" && len(parts) == 2:
		var lines []string
		for _, p := range mcpPresets {
			lines = append(lines, "- "+p.Name+": "+p.Description+" ("+p.where()+")")
		}
		m.mcpNotice("MCP presets", "Known servers; connect one with /mcps connect <name>:\n"+strings.Join(lines, "\n"))
		return nil
	default:
		m.mcpNotice("MCP servers", "Use /mcps to list commands.")
		return nil
	}
	if _, ok := m.mcpClients[name]; ok {
		m.mcpNotice("MCP servers", "Disconnect "+name+" before reconnecting it.")
		return nil
	}
	m.mcpPending++
	profile.browser = true
	message := "Connecting " + name + " (" + profile.where() + ")…"
	if m.busy {
		message += " Its tools are there from the next step."
	}
	m.mcpNotice("MCP servers", message)
	return func() tea.Msg { return m.connectMCP(name, profile) }
}

func (m *model) connectMCP(name string, profile mcpProfile) mcpResult {
	result := mcpResult{name: name}
	token := ""
	// ${NAME} is filled here only; the saved profile keeps the reference.
	address, err := expandMCP(profile.URL)
	if err != nil {
		result.err = err
		return result
	}
	if profile.URL != "" && len(profile.Command) == 0 {
		endpoint, err := url.Parse(address)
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
	command := make([]string, len(profile.Command))
	for i, arg := range profile.Command {
		if command[i], err = expandMCP(arg); err != nil {
			result.err = err
			return result
		}
	}
	var env []string
	for _, need := range profile.Needs {
		key, optional := strings.CutSuffix(need, "?")
		value, ok := os.LookupEnv(key)
		if !ok && !optional {
			result.err = errors.New("set " + key + " in your environment first; this server needs it")
			return result
		}
		if ok && envName.MatchString(key) {
			env = append(env, key+"="+value)
		}
	}
	for key, value := range profile.Env {
		if value, err = expandMCP(value); err != nil {
			result.err = err
			return result
		}
		if envName.MatchString(key) {
			env = append(env, key+"="+value)
		}
	}
	// A remote server without a token may ask the person to sign in.
	var signIn auth.OAuthHandler
	wait := time.Duration(mcpConnectSeconds) * time.Second
	if profile.URL != "" && profile.TokenEnv == "" {
		if signIn, err = m.mcpSignIn(name, address, profile.browser); err != nil {
			result.err = err
			return result
		}
		if profile.browser {
			wait = 6 * time.Minute
		}
	}
	ctx, cancel := within(m.mcpContext, int(wait/time.Second))
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "Mr. Code", Version: version}, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}})
	var session *mcp.ClientSession
	said := ""
	for _, protocol := range []string{"", "2025-06-18"} {
		var transport mcp.Transport
		var diagnostic mcpDiagnostics
		// No time cut of its own: mcp_tool_seconds limits a call, and the
		// connect waits as long as its own limit.
		httpClient := &http.Client{Transport: mcpBearer(token), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		if profile.URL != "" && profile.Transport == "sse" {
			transport = &mcp.SSEClientTransport{Endpoint: address, HTTPClient: &http.Client{Transport: mcpBearer(token)}}
		} else if profile.URL != "" {
			transport = &mcp.StreamableClientTransport{
				Endpoint: address, DisableStandaloneSSE: true, MaxEventSize: mcpMessageBytes,
				HTTPClient: httpClient, OAuthHandler: signIn,
			}
		} else {
			cmd := exec.CommandContext(m.mcpContext, command[0], command[1:]...)
			cmd.Dir = m.root
			// Keys and tokens reach a server only by name, through its needs
			// or env: a package it runs never reads the owner's other keys.
			cmd.Env = append(tools.CommandEnv(os.Environ()), env...)
			cmd.Stderr = &diagnostic
			transport = &mcp.CommandTransport{Command: cmd, TerminateDuration: time.Second, MaxLineLength: mcpMessageBytes}
		}
		session, err = client.Connect(ctx, transport, &mcp.ClientSessionOptions{ProtocolVersion: protocol})
		if err != nil {
			said = diagnostic.said()
		}
		var rpcErr *jsonrpc.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code != jsonrpc.CodeInvalidParams {
			break
		}
	}
	if err != nil {
		result.err = mcpError(err, token)
		if said != "" {
			result.err = errors.New(result.err.Error() + "\nThe server said: " + said)
		}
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
				ctx, cancel := within(ctx, mcpToolSeconds)
				defer cancel()
				call, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool.Name, Arguments: args})
				if err != nil {
					return agent.ToolResult{}, mcpError(err, token)
				}
				var body strings.Builder
				var pictures []string
				for _, content := range call.Content {
					if item, ok := content.(*mcp.TextContent); ok {
						fmt.Fprintln(&body, item.Text)
					}
					if item, ok := content.(*mcp.ImageContent); ok {
						if file, err := m.keepPicture(item.Data, name+".png"); err != nil {
							fmt.Fprintln(&body, "A picture came back but could not be kept: "+err.Error())
						} else {
							pictures = append(pictures, file)
							fmt.Fprintln(&body, "Picture: "+file)
						}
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
				if len(text) > mcpResultKB<<10 {
					text = text[:mcpResultKB<<10] + "\n[MCP result truncated; mcp_result_kb in /settings]"
				}
				if text == "" {
					text = "MCP tool returned no text or structured result."
				}
				return agent.ToolResult{Content: text, IsError: call.IsError, Images: pictures}, nil
			},
		})
	}
	if result.err != nil {
		_ = session.Close()
		return result
	}
	connection.resources, connection.prompts, _ = loadMCPExtras(session, ctx)
	if len(connection.resources) > 0 {
		connection.tools = append(connection.tools, m.mcpResourceTool(name, session, connection.resources))
		connection.labels["mcp_"+mcpToolChar.ReplaceAllString(name, "_")+"_read_resource"] = name + " · read resource"
	}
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
			URI:         res.URI,
			Name:        res.Name,
			Description: res.Description,
			MimeType:    res.MIMEType,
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
	ctx, cancel := within(m.mcpContext, mcpConnectSeconds)
	defer cancel()
	var out []mcpResource
	for res, err := range server.session.Resources(ctx, nil) {
		if err != nil {
			return out, mcpError(err, "")
		}
		out = append(out, mcpResource{
			URI:         res.URI,
			Name:        res.Name,
			Description: res.Description,
			MimeType:    res.MIMEType,
		})
	}
	return out, nil
}

// mcpResourceTool lets the model read the resources a server offers, such as
// documents or database tables, with the same approval as its tools.
func (m *model) mcpResourceTool(name string, session *mcp.ClientSession, resources []mcpResource) agent.Tool {
	var listed []string
	for _, r := range resources[:min(len(resources), 30)] {
		line := r.URI
		if r.Name != "" {
			line += " (" + r.Name + ")"
		}
		listed = append(listed, line)
	}
	description := "Read a resource from the " + name + " MCP server by its URI. Resources: " + strings.Join(listed, "; ")
	if len(resources) > 30 {
		description += fmt.Sprintf("; and %d more", len(resources)-30)
	}
	return agent.ToolFunc{
		ToolSpec: provider.ToolSpec{Name: "mcp_" + mcpToolChar.ReplaceAllString(name, "_") + "_read_resource", Description: description, Parameters: map[string]any{"type": "object", "properties": map[string]any{"uri": map[string]any{"type": "string"}}, "required": []string{"uri"}}},
		Run: func(ctx context.Context, args json.RawMessage) (agent.ToolResult, error) {
			var a struct{ URI string }
			if json.Unmarshal(args, &a) != nil || a.URI == "" {
				return agent.ToolResult{}, errors.New("uri is required")
			}
			if m.project.ApproveCommand == nil {
				return agent.ToolResult{}, errors.New("MCP reads require owner approval")
			}
			ok, err := m.project.ApproveCommand(ctx, "MCP · "+name+" · read resource", a.URI)
			if err != nil {
				return agent.ToolResult{}, err
			}
			if !ok {
				return agent.ToolResult{Content: "Owner denied the MCP read.", IsError: true}, nil
			}
			text, err := readResource(ctx, session, a.URI)
			if err != nil {
				return agent.ToolResult{Content: err.Error(), IsError: true}, nil
			}
			if len(text) > mcpResultKB<<10 {
				text = text[:mcpResultKB<<10] + "\n[MCP resource truncated; mcp_result_kb in /settings]"
			}
			return agent.ToolResult{Content: text}, nil
		},
	}
}

// readMCPResource reads a single MCP resource by URI.
func (m *model) readMCPResource(name, uri string) (string, error) {
	server, ok := m.mcpClients[name]
	if !ok || server.session == nil {
		return "", errors.New(name + " is not connected")
	}
	ctx, cancel := within(m.mcpContext, mcpConnectSeconds)
	defer cancel()
	return readResource(ctx, server.session, uri)
}

func readResource(ctx context.Context, session *mcp.ClientSession, uri string) (string, error) {
	ctx, cancel := within(ctx, mcpConnectSeconds)
	defer cancel()
	result, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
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
	ctx, cancel := within(m.mcpContext, mcpConnectSeconds)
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
	ctx, cancel := within(m.mcpContext, mcpConnectSeconds)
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

// savedMCP brings a saved server up to date: one found in another config is
// read from that config again, so its settings never live in Mr. Code's files.
// A changed command or address is not started.
func savedMCP(profile mcpProfile, name string, discovered map[string]discoveredMCP) (mcpProfile, error) {
	if profile.Source == "" {
		return profile, nil
	}
	server, ok := discovered[name]
	if !ok || server.source != profile.Source {
		return profile, errors.New("is no longer in " + profile.Source)
	}
	fresh := server.mcpProfile
	// The owner approved the command or address they connected; a config
	// edited since then starts nothing until they connect it again.
	if !slices.Equal(fresh.Command, profile.Command) || fresh.URL != profile.URL {
		return profile, errors.New("changed in " + profile.Source + " since you connected it, so it did not start; connect it again from /mcp to use it as it is now")
	}
	fresh.Source, fresh.Off = profile.Source, profile.Off
	if profile.TokenEnv != "" {
		fresh.TokenEnv = profile.TokenEnv
	}
	return fresh, nil
}

// inside reports whether path is in folder.
func inside(folder, path string) bool {
	rel, err := filepath.Rel(folder, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// reconnectMCP starts the project's saved servers when it opens, as other
// agents do; one the owner disconnected stays off.
func (m *model) reconnectMCP() tea.Cmd {
	if m.stateDir == "" || m.launch || m.mcpContext == nil {
		return nil
	}
	files, _ := os.ReadDir(filepath.Join(m.stateDir, "mcps"))
	saved := map[string]mcpProfile{}
	for name, profile := range sharedMCP() {
		if profile.Everywhere {
			saved[name] = profile
		}
	}
	for _, file := range files {
		name := strings.TrimSuffix(file.Name(), ".json")
		if !mcpAlias.MatchString(name) || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(m.stateDir, "mcps", file.Name()))
		var profile mcpProfile
		// What this project says wins: off here stays off here.
		delete(saved, name)
		if err == nil && len(data) <= 64<<10 && json.Unmarshal(data, &profile) == nil && !profile.Off {
			saved[name] = profile
		}
	}
	if len(saved) == 0 {
		return nil
	}
	home, _ := os.UserHomeDir()
	configDir, _ := os.UserConfigDir()
	discovered := discoverMCP(m.root, home, configDir)
	var starts []tea.Cmd
	var names []string
	for _, name := range slices.Sorted(maps.Keys(saved)) {
		profile, err := savedMCP(saved[name], name, discovered)
		profile.Everywhere = false
		if err != nil {
			m.mcpNotice("MCP servers", name+" · "+err.Error())
			continue
		}
		m.mcpPending++
		names = append(names, name)
		starts = append(starts, func() tea.Msg { return m.connectMCP(name, profile) })
	}
	if len(names) == 0 {
		return nil
	}
	m.mcpNotice("MCP servers", "Starting "+strings.Join(names, ", ")+"…")
	return tea.Batch(starts...)
}

// sharedMCPDir holds the servers connected in any project, so each can be
// connected in the others without being set up again.
func sharedMCPDir() string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "mcps")
}

func sharedMCP() map[string]mcpProfile {
	out := map[string]mcpProfile{}
	files, _ := os.ReadDir(sharedMCPDir())
	for _, file := range files {
		name, isJSON := strings.CutSuffix(file.Name(), ".json")
		if !isJSON || !mcpAlias.MatchString(name) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(sharedMCPDir(), file.Name()))
		var profile mcpProfile
		if err == nil && len(data) <= 64<<10 && json.Unmarshal(data, &profile) == nil {
			out[name] = profile
		}
	}
	return out
}

func saveSharedMCP(name string, profile mcpProfile) error {
	dir := sharedMCPDir()
	if dir == "" {
		return errors.New("no settings folder on this computer")
	}
	data, err := json.MarshalIndent(profile, "", "  ")
	if err != nil {
		return err
	}
	return writeState(filepath.Join(dir, name+".json"), data, false)
}

// shareMCP remembers a connected server for the other projects. One that a
// project's own settings define belongs to that project and stays there.
func (m *model) shareMCP(name string, profile mcpProfile) {
	if profile.Source != "" && !m.launch && inside(m.root, profile.Source) {
		return
	}
	profile.Off, profile.Everywhere = false, sharedMCP()[name].Everywhere
	if err := saveSharedMCP(name, profile); err != nil {
		logEvent("mcp", "not saved for other projects", err)
	}
}

// toConnect says in plain words what connecting a server needs and what is
// still missing on this computer. It reads only whether a setting is there,
// never its value.
func (p mcpProfile) toConnect() string {
	var missing []string
	need := func(key string) {
		if _, ok := os.LookupEnv(key); !ok && !slices.Contains(missing, key) {
			missing = append(missing, key)
		}
	}
	for _, key := range p.Needs {
		if key, optional := strings.CutSuffix(key, "?"); !optional {
			need(key)
		}
	}
	for _, value := range p.Env {
		for _, found := range envReference.FindAllStringSubmatch(value, -1) {
			need(found[1])
		}
	}
	var says string
	switch {
	case p.URL != "" && p.TokenEnv != "":
		need(p.TokenEnv)
		says = "needs your key for it in " + p.TokenEnv
	case p.URL != "":
		says = "signs in through your browser when you connect; no key"
	case len(p.Command) > 0:
		says = "runs " + filepath.Base(p.Command[0]) + " on this computer"
		if _, err := exec.LookPath(p.Command[0]); err != nil {
			return says + ", which is not installed here: install it first, then connect"
		}
	}
	if len(missing) > 0 {
		return says + "; set " + strings.Join(missing, ", ") + " in your environment first (not set yet), then connect"
	}
	return says
}

// envReference finds ${NAME} in a server's settings.
var envReference = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// mcpProfileOf finds how a server not yet connected would start: saved here,
// saved for every project, found on this computer, or a known one.
func (m *model) mcpProfileOf(name string, discovered map[string]discoveredMCP) (mcpProfile, bool) {
	var profile mcpProfile
	if data, err := os.ReadFile(filepath.Join(m.stateDir, "mcps", name+".json")); err == nil && len(data) <= 64<<10 && json.Unmarshal(data, &profile) == nil {
		return profile, true
	}
	if shared, ok := sharedMCP()[name]; ok {
		return shared, true
	}
	if server, ok := discovered[name]; ok {
		return server.mcpProfile, true
	}
	if preset, ok := presetMCP(name); ok {
		return preset.mcpProfile, true
	}
	return mcpProfile{}, false
}

// discoverMCPHere is every server found on this computer for this project.
func discoverMCPHere(m *model) map[string]discoveredMCP {
	home, _ := os.UserHomeDir()
	configDir, _ := os.UserConfigDir()
	return discoverMCP(m.root, home, configDir)
}
