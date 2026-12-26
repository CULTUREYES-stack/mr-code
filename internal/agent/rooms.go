package agent

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// ClosedTool is a tool of another step of the same conversation. It stays in
// the list, so the list a provider keeps does not change from step to step, and
// has nothing to run: a call gets only Why.
type ClosedTool struct {
	Spec provider.ToolSpec
	Why  string
}

const (
	findServerTools = "find_server_tools"
	callServerTool  = "call_server_tool"
)

var serverRooms = []provider.ToolSpec{
	{Name: callServerTool, Description: "Use one tool of a connected server.", Parameters: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"The tool's full name, mcp_…"},"arguments":{"type":"object","description":"What that tool takes, as find_server_tools showed it"}},"required":["name","arguments"]}`)},
	{Name: findServerTools, Description: "Find tools of the connected servers by name or by what they do, with what each one takes.", Parameters: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"A server, a tool's full name, or words for what it should do"}},"required":["query"]}`)},
}

// toolsSent is the list a request carries. The connected servers' tools go in
// full while they are few; past ServerToolsKB they are searched and called
// through two tools that never change.
func (a *Agent) toolsSent() []provider.ToolSpec {
	now := a.toolsNow()
	if a.serversInRooms() {
		now = &ToolRegistry{tools: maps.Clone(a.Tools.tools)}
	}
	specs := now.Specs()
	if a.serversInRooms() {
		specs = append(specs, serverRooms...)
	}
	for name, closed := range a.Closed {
		if _, open := now.tools[name]; !open {
			specs = append(specs, closed.Spec)
		}
	}
	slices.SortFunc(specs, func(x, y provider.ToolSpec) int { return cmp.Compare(x.Name, y.Name) })
	return specs
}

func (a *Agent) serversInRooms() bool {
	return a.Connected != nil && InRooms(a.Connected())
}

// InRooms reports whether the connected servers' tools are too many to send
// whole: they are found with one search instead.
func InRooms(connected []Tool) bool {
	size := 0
	for _, tool := range connected {
		size += specSize(tool.Spec())
	}
	return size > Limits.ServerToolsKB<<10
}

func specSize(spec provider.ToolSpec) int {
	takes, _ := json.Marshal(spec.Parameters)
	return len(spec.Name) + len(spec.Description) + len(takes)
}

// serverCall turns a call through the fixed tool into the call it stands for,
// so the owner's permissions, the screen and the record see the real one.
func (a *Agent) serverCall(call provider.ToolCall) (provider.ToolCall, error) {
	var args struct {
		Name      string
		Arguments json.RawMessage
	}
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		return call, err
	}
	var found Tool
	if a.Connected != nil {
		for _, tool := range a.Connected() {
			if tool.Spec().Name == args.Name {
				found = tool
			}
		}
	}
	if found == nil {
		return call, fmt.Errorf("no connected server has %q\n- %s finds the names", args.Name, findServerTools)
	}
	// Some models write the object as text.
	var text string
	if json.Unmarshal(args.Arguments, &text) == nil && json.Valid([]byte(text)) {
		args.Arguments = json.RawMessage(text)
	}
	if len(args.Arguments) == 0 || string(args.Arguments) == "null" {
		args.Arguments = json.RawMessage(`{}`)
	}
	call.Name, call.Arguments = args.Name, asDeclared(found.Spec(), args.Arguments)
	return call, nil
}

// findInServers answers with the tools that hold the most of the words asked
// for: the best few with what they take, the rest by name.
func (a *Agent) findInServers(raw json.RawMessage) (ToolResult, error) {
	var args struct{ Query string }
	if err := json.Unmarshal(raw, &args); err != nil {
		return ToolResult{}, err
	}
	words := strings.Fields(strings.ToLower(args.Query))
	if len(words) == 0 {
		return ToolResult{}, errors.New("say what to look for")
	}
	type hit struct {
		spec  provider.ToolSpec
		score int
	}
	var hits []hit
	for _, tool := range a.Connected() {
		h := hit{spec: tool.Spec()}
		name, about := strings.ToLower(h.spec.Name), strings.ToLower(h.spec.Description)
		for _, word := range words {
			if name == word {
				h.score += 100
			}
			if strings.Contains(name, word) {
				h.score += 3
			}
			if strings.Contains(about, word) {
				h.score++
			}
		}
		if h.score > 0 {
			hits = append(hits, h)
		}
	}
	if len(hits) == 0 {
		return ToolResult{Content: "No connected tool matches. Try other words, or a server's name."}, nil
	}
	slices.SortStableFunc(hits, func(x, y hit) int {
		return cmp.Or(cmp.Compare(y.score, x.score), cmp.Compare(x.spec.Name, y.spec.Name))
	})
	var b strings.Builder
	for i, h := range hits {
		if i < 5 {
			takes, _ := json.Marshal(h.spec.Parameters)
			fmt.Fprintf(&b, "%s: %s\n  takes: %s\n", h.spec.Name, h.spec.Description, takes)
			continue
		}
		if i == 5 {
			b.WriteString("Also: ")
		}
		b.WriteString(h.spec.Name + " ")
	}
	return ToolResult{Content: strings.TrimSpace(b.String())}, nil
}
