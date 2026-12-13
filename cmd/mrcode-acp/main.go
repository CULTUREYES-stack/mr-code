// Command mrcode-acp is the ACP (Agent-Client Protocol) server for Mr. Code.
// It exposes Mr. Code's tools (read, edit, run, worktree, etc.) so editors
// like VS Code, Cursor, and others can connect and drive Mr. Code remotely.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// acpServer serves Mr. Code's tools over the Agent-Client Protocol (ACP).
type acpServer struct {
	project *tools.Project
	tools   map[string]agent.Tool
}

func newACPServer(root string, approve func(context.Context, string, string) (bool, error)) (*acpServer, error) {
	project, err := tools.NewProject(root, approve)
	if err != nil {
		return nil, err
	}
	s := &acpServer{
		project: project,
		tools:   make(map[string]agent.Tool),
	}
	for _, t := range project.Tools() {
		s.tools[t.Spec().Name] = t
	}
	return s, nil
}

// acpRequest is a JSON-RPC 2.0 request.
type acpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// acpResponse is a JSON-RPC 2.0 response.
type acpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *acpError       `json:"error,omitempty"`
}

type acpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *acpError) Error() string {
	return e.Message
}

const (
	errParse     = -32700
	errInvalid   = -32600
	errMethod    = -32601
	errParams    = -32602
	errInternal  = -32603
)

func (s *acpServer) handle(req []byte) []byte {
	var in acpRequest
	if err := json.Unmarshal(req, &in); err != nil {
		return acpErrorResponse(nil, errParse, "Parse error")
	}
	if in.ID == nil {
		// Notification: no response expected.
		s.dispatch(in.Method, in.Params)
		return nil
	}
	result, err := s.dispatch(in.Method, in.Params)
	if err != nil {
		return acpErrorResponse(in.ID, errInternal, err.Error())
	}
	return acpSuccessResponse(in.ID, result)
}

func (s *acpServer) dispatch(method string, params json.RawMessage) (any, error) {
	switch method {
	case "initialize":
		return s.handleInitialize(params)
	case "tools/list":
		return s.handleToolsList(params)
	case "tools/call":
		return s.handleToolsCall(params)
	case "resources/list":
		return s.handleResourcesList(params)
	case "resources/read":
		return s.handleResourcesRead(params)
	case "shutdown":
		return nil, nil
	case "exit":
		os.Exit(0)
	default:
		return nil, &acpError{Code: errMethod, Message: "Method not found: " + method}
	}
	return nil, nil
}

func (s *acpServer) handleInitialize(params json.RawMessage) (any, error) {
	return map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities": map[string]any{
			"tools": map[string]any{},
			"resources": map[string]any{},
		},
		"serverInfo": map[string]any{
			"name":    "mrcode-acp",
			"version": "0.2.3",
		},
	}, nil
}

func (s *acpServer) handleToolsList(params json.RawMessage) (any, error) {
	tools := make([]map[string]any, 0, len(s.tools))
	for _, t := range s.tools {
		spec := t.Spec()
		tools = append(tools, map[string]any{
			"name":        spec.Name,
			"description": spec.Description,
			"inputSchema": spec.Parameters,
		})
	}
	return map[string]any{"tools": tools}, nil
}

func (s *acpServer) handleToolsCall(params json.RawMessage) (any, error) {
	var args struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &args); err != nil {
		return nil, &acpError{Code: errParams, Message: err.Error()}
	}
	t, ok := s.tools[args.Name]
	if !ok {
		return nil, &acpError{Code: errMethod, Message: "Unknown tool: " + args.Name}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	result, err := t.Call(ctx, args.Arguments)
	if err != nil {
		return nil, &acpError{Code: errInternal, Message: err.Error()}
	}
	return map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": result.Content},
		},
		"isError": result.IsError,
	}, nil
}

func (s *acpServer) handleResourcesList(params json.RawMessage) (any, error) {
	return map[string]any{"resources": []any{}}, nil
}

func (s *acpServer) handleResourcesRead(params json.RawMessage) (any, error) {
	return nil, &acpError{Code: errMethod, Message: "resources/read not implemented"}
}

func acpSuccessResponse(id json.RawMessage, result any) []byte {
	resp := acpResponse{JSONRPC: "2.0", ID: id, Result: result}
	out, _ := json.Marshal(resp)
	return out
}

func acpErrorResponse(id json.RawMessage, code int, message string) []byte {
	resp := acpResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &acpError{Code: code, Message: message},
	}
	out, _ := json.Marshal(resp)
	return out
}

func (s *acpServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	req := make([]byte, r.ContentLength)
	if _, err := r.Body.Read(req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	resp := s.handle(req)
	if resp == nil {
		// Notification, no response.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(resp)
}

func main() {
	root := os.Getenv("MRCODE_ROOT")
	if root == "" {
		root = "."
	}
	approve := func(ctx context.Context, action, detail string) (bool, error) {
		// ACP server runs in the editor's context; the editor handles approval.
		// For now, auto-approve read-only, require explicit approval for writes.
		if action == "read file" || action == "list files" || action == "search files" || action == "project map" {
			return true, nil
		}
		return false, errors.New("owner approval required for: " + action)
	}
	s, err := newACPServer(root, approve)
	if err != nil {
		log.Fatal(err)
	}
	http.HandleFunc("/", s.serveHTTP)
	addr := os.Getenv("MRCODE_ACP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8765"
	}
	server := &http.Server{Addr: addr, Handler: http.DefaultServeMux}
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
		server.Shutdown(context.Background())
	}()
	log.Printf("Mr. Code ACP server listening on %s (root: %s)", addr, root)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
