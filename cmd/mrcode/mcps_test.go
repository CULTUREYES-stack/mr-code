package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPRemoteDiscoveryAndApproval(t *testing.T) {
	ownSettings(t)
	const token = "mcp-test-token"
	t.Setenv("TEST_MCP_TOKEN", token)
	var calls atomic.Int32
	server := mcp.NewServer(&mcp.Implementation{Name: "fixture"}, nil)
	server.AddTool(&mcp.Tool{Name: "lookup", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		calls.Add(1)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "result " + token}, &mcp.ImageContent{MIMEType: "image/png", Data: []byte("\x89PNG\r\n\x1a\n")}}}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer httpServer.Close()

	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	m.mcpContext = context.Background()
	m.mcpClients = make(map[string]mcpConnection)
	approved := false
	var err error
	m.project, err = tools.NewProject(m.root, func(_ context.Context, name, detail string) (bool, error) {
		if name != "MCP · fixture · lookup" || strings.TrimSpace(detail) == "" {
			t.Errorf("unexpected approval: %s %s", name, detail)
		}
		return approved, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	m.busy = true
	cmd := m.mcpCommand("/mcps connect fixture " + httpServer.URL + "/mcp TEST_MCP_TOKEN")
	if cmd == nil {
		t.Fatal(m.transcript)
	}
	m.mcpCommand("/mcp")
	if screen := m.View(); !strings.Contains(screen, "MCP servers") || !strings.Contains(screen, "Search the MCP Registry") || m.mcpPending == 0 {
		t.Fatalf("connection in progress prevented browsing: %s", screen)
	}
	message := cmd()
	m.Update(message)
	active := m.mcpClients["fixture"]
	if len(active.tools) != 1 || active.tools[0].Spec().Name != "mcp_fixture_lookup" {
		t.Fatalf("missing tool discovery: %s", m.transcript)
	}
	defer active.session.Close()
	data, err := os.ReadFile(filepath.Join(m.stateDir, "mcps", "fixture.json"))
	if err != nil || strings.Contains(string(data), token) || !strings.Contains(string(data), "TEST_MCP_TOKEN") {
		t.Fatalf("unexpected saved profile: %s %v", data, err)
	}
	m.menu = nil
	m.mcpCommand("/mcps")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("fixture")})
	if screen := m.View(); !strings.Contains(screen, "fixture") || !strings.Contains(screen, "connected · 1 tool") {
		t.Fatalf("MCP list lacks the connected server: %s", screen)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if screen := m.View(); !strings.Contains(screen, "Its tools") || !strings.Contains(screen, "Disconnect") || len(m.mcpClients) != 1 {
		t.Fatalf("picking the server should open its choices without running any: %s", screen)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Disconnect")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.mcpClients) != 1 || !strings.Contains(m.View(), "current turn") {
		t.Fatal("disconnect should wait if a running turn may use the server")
	}
	result, err := active.tools[0].Call(context.Background(), json.RawMessage(`{}`))
	if err != nil || !result.IsError || calls.Load() != 0 {
		t.Fatalf("denied action reached server: %+v %v", result, err)
	}
	approved = true
	result, err = active.tools[0].Call(context.Background(), json.RawMessage(`{}`))
	if err != nil || calls.Load() != 1 || strings.Contains(result.Content, token) || !strings.Contains(result.Content, "result [redacted]") || len(result.Images) != 1 {
		t.Fatalf("unexpected tool result: %+v %v", result, err)
	}
}

// A local server gets the token named for it, never the owner's other keys
// or Mr. Code's own.
func TestMCPStdio(t *testing.T) {
	ownSettings(t)
	t.Setenv("MR_CODE_TEST_STDIO", "1")
	t.Setenv("FIXTURE_SERVICE_TOKEN", "service-fixture")
	t.Setenv("MR_CODE_API_KEY", "mrcode-fixture")
	t.Setenv("OPENROUTER_API_KEY", "provider-fixture")
	m := testModel()
	m.root = t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.mcpContext = ctx
	var err error
	m.project, err = tools.NewProject(m.root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	result := m.connectMCP("local", mcpProfile{Command: []string{executable, "-test.run=^TestMCPStdioServer$"}, Env: map[string]string{"FIXTURE_SERVICE_TOKEN": "${FIXTURE_SERVICE_TOKEN}"}})
	if result.err != nil {
		t.Fatal(result.err)
	}
	defer result.connection.session.Close()
	if len(result.connection.tools) != 1 {
		t.Fatal("stdio tool missing")
	}
	reply, err := result.connection.tools[0].Call(ctx, json.RawMessage(`{}`))
	if err != nil || strings.TrimSpace(reply.Content) != "stdio connected with its token" {
		t.Fatalf("unexpected stdio result: %+v %v", reply, err)
	}
}

func TestMCPStdioRetriesLegacyInitialization(t *testing.T) {
	ownSettings(t)
	t.Setenv("MR_CODE_TEST_STDIO", "legacy")
	m := testModel()
	m.root = t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.mcpContext = ctx
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	result := m.connectMCP("legacy", mcpProfile{Command: []string{executable, "-test.run=^TestMCPStdioServer$"}})
	if result.err != nil {
		t.Fatal(result.err)
	}
	defer result.connection.session.Close()
	if len(result.connection.tools) != 1 || result.connection.tools[0].Spec().Name != "mcp_legacy_lookup" {
		t.Fatal("legacy server's tool was not discovered")
	}
}

func TestMCPStdioServer(t *testing.T) {
	if os.Getenv("MR_CODE_TEST_STDIO") == "legacy" {
		input := bufio.NewScanner(os.Stdin)
		for input.Scan() {
			var req struct {
				ID     json.RawMessage
				Method string
				Params struct{ ProtocolVersion string }
			}
			if json.Unmarshal(input.Bytes(), &req) != nil || len(req.ID) == 0 {
				continue
			}
			var response string
			switch req.Method {
			case "initialize":
				if req.Params.ProtocolVersion == "2025-06-18" {
					response = `"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"legacy","version":"1"}}`
				} else {
					response = `"error":{"code":-32602,"message":"Invalid request parameters"}`
				}
			case "tools/list":
				response = `"result":{"tools":[{"name":"lookup","inputSchema":{"type":"object"}}]}`
			default:
				response = `"error":{"code":-32601,"message":"Unknown method"}`
			}
			fmt.Printf("{\"jsonrpc\":\"2.0\",\"id\":%s,%s}\n", req.ID, response)
		}
		os.Exit(0)
	}
	if os.Getenv("MR_CODE_TEST_STDIO") != "1" {
		return
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "stdio-fixture"}, nil)
	server.AddTool(&mcp.Tool{Name: "lookup", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		text := "stdio connected"
		if os.Getenv("FIXTURE_SERVICE_TOKEN") != "" {
			text += " with its token"
		}
		if os.Getenv("MR_CODE_API_KEY") != "" || os.Getenv("OPENROUTER_API_KEY") != "" {
			text += " and another key"
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
	})
	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// A project's own server shows what it runs and starts only after the owner
// trusts it; its settings come from the project's config (with ${NAME} filled
// from the environment) and are never copied into Mr. Code's files; a
// disconnected server stays off at the next start; a preset connects by name.
func TestMCPProjectServerTrustSettingsAndRestart(t *testing.T) {
	ownSettings(t)
	t.Setenv("MRCODE_TEST_FLAG", "1")
	t.Setenv("MR_CODE_TEST_STDIO", "")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.mcpContext = ctx
	m.mcpClients = make(map[string]mcpConnection)
	m.project, err = tools.NewProject(m.root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	config, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"local": map[string]any{
		"command": executable, "args": []string{"-test.run=^TestMCPStdioServer$"}, "env": map[string]string{"MR_CODE_TEST_STDIO": "${MRCODE_TEST_FLAG}"},
	}}})
	if err := os.WriteFile(filepath.Join(m.root, ".mcp.json"), config, 0600); err != nil {
		t.Fatal(err)
	}
	if cmd := m.mcpCommand("/mcps connect local"); cmd != nil || !strings.Contains(blockText(m), "Trust this project's server?") || !strings.Contains(blockText(m), "MR_CODE_TEST_STDIO") {
		t.Fatalf("a project server started without the owner's trust: %s", blockText(m))
	}
	cmd := m.mcpCommand("/mcps trust local")
	if cmd == nil {
		t.Fatal(blockText(m))
	}
	m.Update(cmd())
	server, ok := m.mcpClients["local"]
	if !ok {
		t.Fatalf("trusted server did not connect: %s", blockText(m))
	}
	saved, _ := os.ReadFile(filepath.Join(m.stateDir, "mcps", "local.json"))
	if !strings.Contains(string(saved), ".mcp.json") || strings.Contains(string(saved), "MR_CODE_TEST_STDIO") {
		t.Fatalf("saved profile: %s", saved)
	}
	m.mcpCommand("/mcps disconnect local")
	_ = server.session.Close()
	if m.reconnectMCP() != nil {
		t.Fatal("a disconnected server started again")
	}
	cmd = m.mcpCommand("/mcps connect local")
	if cmd == nil {
		t.Fatal(blockText(m))
	}
	m.Update(cmd())
	if server, ok := m.mcpClients["local"]; !ok {
		t.Fatalf("saved server did not reconnect: %s", blockText(m))
	} else {
		_ = server.session.Close()
	}
	t.Setenv("GITHUB_TOKEN", "")
	cmd = m.mcpCommand("/mcps connect github")
	if cmd == nil {
		t.Fatal(blockText(m))
	}
	if result := cmd().(mcpResult); result.err == nil || !strings.Contains(result.err.Error(), "GITHUB_TOKEN") {
		t.Fatalf("the github preset did not resolve: %v", result.err)
	}
}
