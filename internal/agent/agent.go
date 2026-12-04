package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"

	"github.com/mohamedhajeri/mr-code/internal/provider"
)

var ErrTurnLimit = errors.New("agent reached the maximum tool-call rounds")

type ToolResult struct {
	Content string
	IsError bool
}
type Tool interface {
	Spec() provider.ToolSpec
	Call(context.Context, json.RawMessage) (ToolResult, error)
}
type ToolFunc struct {
	ToolSpec provider.ToolSpec
	Run      func(context.Context, json.RawMessage) (ToolResult, error)
}

func (t ToolFunc) Spec() provider.ToolSpec { return t.ToolSpec }
func (t ToolFunc) Call(ctx context.Context, args json.RawMessage) (ToolResult, error) {
	if t.Run == nil {
		return ToolResult{}, errors.New("tool has no implementation")
	}
	return t.Run(ctx, args)
}

type ToolRegistry struct{ tools map[string]Tool }

func NewToolRegistry(tools ...Tool) (*ToolRegistry, error) {
	r := &ToolRegistry{tools: make(map[string]Tool, len(tools))}
	for _, t := range tools {
		if t == nil {
			return nil, errors.New("nil tool")
		}
		s := t.Spec()
		if s.Name == "" {
			return nil, errors.New("tool name is empty")
		}
		if _, ok := r.tools[s.Name]; ok {
			return nil, fmt.Errorf("duplicate tool %q", s.Name)
		}
		r.tools[s.Name] = t
	}
	return r, nil
}
func (r *ToolRegistry) Specs() []provider.ToolSpec {
	names := make([]string, 0, len(r.tools))
	for n := range r.tools {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]provider.ToolSpec, 0, len(names))
	for _, n := range names {
		out = append(out, r.tools[n].Spec())
	}
	return out
}

type Turn struct {
	Messages      []provider.Message
	AssistantText string
	ToolCalls     int
}
type Agent struct {
	Provider      provider.Provider
	Model         string
	Tools         *ToolRegistry
	MaxToolRounds int
	OnText        func(string)
	OnToolCall    func(provider.ToolCall)
	OnToolResult  func(provider.ToolCall, ToolResult, error)
}

// RunTurn leaves task sequencing to the model; the runtime enforces resource limits,
// tool registration, and the authorization policy implemented by each tool.
func (a *Agent) RunTurn(ctx context.Context, history []provider.Message, userText string) (Turn, error) {
	if a.Provider == nil {
		return Turn{}, errors.New("agent provider is nil")
	}
	if a.Tools == nil {
		return Turn{}, errors.New("agent tool registry is nil")
	}
	messages := append([]provider.Message(nil), history...)
	messages = append(messages, provider.Message{Role: "user", Content: userText})
	limit := a.MaxToolRounds
	if limit <= 0 {
		limit = 12
	}
	result := Turn{}
	for round := 0; round < limit; round++ {
		if err := ctx.Err(); err != nil {
			result.Messages = messages
			return result, err
		}
		stream, err := a.Provider.Stream(ctx, provider.Request{Model: a.Model, Messages: messages, Tools: a.Tools.Specs()})
		if err != nil {
			result.Messages = messages
			return result, fmt.Errorf("start model stream: %w", err)
		}
		calls := map[int]*provider.ToolCall{}
		var order []int
		var text string
		for {
			event, nextErr := stream.Next(ctx)
			if errors.Is(nextErr, io.EOF) {
				break
			}
			if nextErr != nil {
				_ = stream.Close()
				result.Messages = messages
				return result, fmt.Errorf("read model stream: %w", nextErr)
			}
			if event.TextDelta != "" {
				text += event.TextDelta
				if a.OnText != nil {
					a.OnText(event.TextDelta)
				}
			}
			if event.ToolCall != nil {
				f := event.ToolCall
				idx := 0
				if f.Index != nil {
					idx = *f.Index
				}
				call, ok := calls[idx]
				if !ok {
					call = &provider.ToolCall{}
					calls[idx] = call
					order = append(order, idx)
				}
				if f.ID != "" {
					call.ID = f.ID
				}
				call.Name += f.Name
				call.Arguments = append(call.Arguments, f.Arguments...)
			}
		}
		_ = stream.Close()
		result.AssistantText += text
		if len(order) == 0 {
			messages = append(messages, provider.Message{Role: "assistant", Content: text})
			result.Messages = messages
			return result, nil
		}
		assistantCalls := make([]provider.ToolCall, 0, len(order))
		for _, idx := range order {
			c := calls[idx]
			if c.ID == "" || c.Name == "" || !json.Valid(c.Arguments) {
				result.Messages = messages
				return result, fmt.Errorf("provider returned incomplete tool call at index %d", idx)
			}
			assistantCalls = append(assistantCalls, *c)
		}
		messages = append(messages, provider.Message{Role: "assistant", Content: text, ToolCalls: assistantCalls})
		for _, call := range assistantCalls {
			if err := ctx.Err(); err != nil {
				result.Messages = messages
				return result, err
			}
			if a.OnToolCall != nil {
				a.OnToolCall(call)
			}
			tool, ok := a.Tools.tools[call.Name]
			var tr ToolResult
			var toolErr error
			if !ok {
				toolErr = fmt.Errorf("unknown tool %q", call.Name)
			} else {
				tr, toolErr = tool.Call(ctx, call.Arguments)
			}
			if a.OnToolResult != nil {
				a.OnToolResult(call, tr, toolErr)
			}
			content := tr.Content
			if toolErr != nil {
				content = "Tool error: " + toolErr.Error()
			} else if tr.IsError {
				content = "Tool error: " + content
			}
			messages = append(messages, provider.Message{Role: "tool", ToolCallID: call.ID, Content: content})
			result.ToolCalls++
		}
	}
	result.Messages = messages
	return result, ErrTurnLimit
}
