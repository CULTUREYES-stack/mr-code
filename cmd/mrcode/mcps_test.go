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
	const token = "mcp-test-token"
	t.Setenv("TEST_MCP_TOKEN", token)
	var calls atomic.Int32
	server := mcp.NewServer(&mcp.Implementation{Name: "fixture"}, nil)
	server.AddTool(&mcp.Tool{Name: "lookup", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		calls.Add(1)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "result " + token}}}, nil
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
		if name != "Send MCP tool arguments" || !strings.Contains(detail, "fixture · lookup") {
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
	if screen := m.View(); !strings.Contains(screen, "Browse MCP servers") || !m.mcpPending {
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
	m.mcpCommand("/mcps")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("fixture")})
	if screen := m.View(); !strings.Contains(screen, "Browse MCP servers") || !strings.Contains(screen, "/mcps disconnect fixture") {
		t.Fatalf("MCP picker lacks the connected server or action: %s", screen)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
	if m.extensionInput.Value() != "/mcps disconnect fixture" || m.input.Value() != "" || len(m.mcpClients) != 1 {
		t.Fatal("picker did not draft disconnect without running it")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.mcpClients) != 1 || !strings.Contains(m.extensionDetail, "current turn") {
		t.Fatal("disconnect should wait if a running turn may use the server")
	}
	result, err := active.tools[0].Call(context.Background(), json.RawMessage(`{}`))
	if err != nil || !result.IsError || calls.Load() != 0 {
		t.Fatalf("denied action reached server: %+v %v", result, err)
	}
	approved = true
	result, err = active.tools[0].Call(context.Background(), json.RawMessage(`{}`))
	if err != nil || calls.Load() != 1 || strings.Contains(result.Content, token) || !strings.Contains(result.Content, "result [redacted]") {
		t.Fatalf("unexpected tool result: %+v %v", result, err)
	}
}

func TestMCPStdio(t *testing.T) {
	t.Setenv("MR_CODE_TEST_STDIO", "1")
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
	result := m.connectMCP("local", mcpProfile{Command: []string{executable, "-test.run=^TestMCPStdioServer$"}})
	if result.err != nil {
		t.Fatal(result.err)
	}
	defer result.connection.session.Close()
	if len(result.connection.tools) != 1 {
		t.Fatal("stdio tool missing")
	}
	reply, err := result.connection.tools[0].Call(ctx, json.RawMessage(`{}`))
	if err != nil || strings.TrimSpace(reply.Content) != "stdio connected" {
		t.Fatalf("unexpected stdio result: %+v %v", reply, err)
	}
}

func TestMCPStdioRetriesLegacyInitialization(t *testing.T) {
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
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "stdio connected"}}}, nil
	})
	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}
