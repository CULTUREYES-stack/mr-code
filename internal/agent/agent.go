package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// defaultMaxToolRounds caps a turn when no limit is set, so a model making
// novel tool calls each round cannot loop forever and burn tokens.
const defaultMaxToolRounds = 200

var ErrTurnLimit = errors.New("agent reached the maximum tool-call rounds")

// maxStreamRetries re-opens a stalled/dropped model stream before surfacing an error.
const maxStreamRetries = 2

func streamBackoff(attempt int) time.Duration {
	return time.Duration(600*(attempt+1)) * time.Millisecond
}

// retryableStreamErr reports whether a stream failure is a transient stall/drop
// (safe to retry) rather than an auth/usage/context error that should surface.
func retryableStreamErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, provider.ErrTransient) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{"connection reset", "broken pipe", "stopped responding", "unexpected eof", "timeout", "temporarily unavailable"} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

type ToolResult struct {
	Content   string
	IsError   bool
	Execution *provider.Execution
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
	Provider        provider.Provider
	Model           string
	Tools           *ToolRegistry
	MaxToolRounds   int
	Instructions    string
	PlanID          string
	Progress        func(context.Context, []provider.Message) (string, bool, error)
	RecordExecution func(provider.Execution) error
	Drive           bool
	ContextBytes    int
	Checkpoint      func([]provider.Message) error
	Steer           <-chan string
	OnText          func(string)
	OnReset         func()
	OnToolCall      func(provider.ToolCall)
	OnToolResult    func(provider.ToolCall, ToolResult, error)
	OnUsage         func(provider.Usage)
	OnRoundComplete func([]provider.Message)
}

// RunTurn allows the model to choose its next action. Runtime limits and tool policy
// remain enforced by the agent and each registered tool.
func (a *Agent) RunTurn(ctx context.Context, history []provider.Message, userText string) (Turn, error) {
	if a.Provider == nil {
		return Turn{}, errors.New("agent provider is nil")
	}
	if a.Tools == nil {
		return Turn{}, errors.New("agent tool registry is nil")
	}
	messages := append([]provider.Message(nil), history...)
	messages = append(messages, provider.Message{Role: "user", Content: userText})
	result := Turn{}
	save := func() error {
		result.Messages = messages
		if a.Checkpoint != nil {
			if err := a.Checkpoint(messages); err != nil {
				return fmt.Errorf("save session: %w", err)
			}
		}
		return nil
	}
	if err := save(); err != nil {
		return result, err
	}
	retried := false
	driverNote := ""
	var previousBatch string
	repeatedBatch := false
	maxRounds := a.MaxToolRounds
	if maxRounds <= 0 {
		maxRounds = defaultMaxToolRounds
	}
	for round := 0; round < maxRounds; round++ {
		if err := ctx.Err(); err != nil {
			result.Messages = messages
			return result, err
		}
		if len(a.Steer) > 0 {
			for len(a.Steer) > 0 {
				messages = append(messages, provider.Message{Role: "user", Content: <-a.Steer})
			}
			if err := save(); err != nil {
				return result, err
			}
		}
		request := messages
		instructions := a.Instructions
		if a.Progress != nil {
			progress, pending, err := a.Progress(ctx, messages)
			if err != nil {
				return result, err
			}
			if a.Drive && !pending {
				return result, nil
			}
			instructions += progress
		}
		instructions += driverNote
		driverNote = ""
		if a.ContextBytes > 0 {
			size, start := 0, 0
			for i := len(messages) - 1; i >= 0; i-- {
				message := messages[i]
				size += len(message.Content)
				for _, call := range message.ToolCalls {
					size += len(call.Name) + len(call.Arguments)
				}
				if message.Replay != nil {
					for _, item := range message.Replay.Items {
						size += len(item)
					}
				}
				if size > a.ContextBytes && start != 0 {
					break
				}
				if message.Role == "user" && (i == 0 || messages[i-1].Role != "user") {
					start = i
				}
			}
			request = messages[start:]
		}
		if instructions != "" {
			request = append([]provider.Message{{Role: "system", Content: instructions}}, request...)
		}
		calls := map[int]*provider.ToolCall{}
		var order []int
		var text, finish string
		var replay *provider.Replay
		var readErr error
		for attempt := 0; ; attempt++ {
			calls, order, text, finish, replay = map[int]*provider.ToolCall{}, nil, "", "", nil
			opened := false
			stream, serr := a.Provider.Stream(ctx, provider.Request{Model: a.Model, Messages: request, Tools: a.Tools.Specs()})
			if serr != nil {
				readErr = serr
			} else {
				opened = true
				for {
					event, nextErr := stream.Next(ctx)
					if errors.Is(nextErr, io.EOF) {
						readErr = nil
						break
					}
					if nextErr != nil {
						readErr = nextErr
						break
					}
					if event.TextDelta != "" {
						text += event.TextDelta
						if a.OnText != nil {
							a.OnText(event.TextDelta)
						}
					}
					if event.Usage != nil && a.OnUsage != nil {
						a.OnUsage(*event.Usage)
					}
					if event.FinishReason != "" {
						finish = event.FinishReason
					}
					if event.Replay != nil {
						replay = event.Replay
					}
					for _, f := range event.ToolCalls {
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
						// Names may arrive fragmented ("read_"+"file") or be re-sent whole.
						// Append a genuine continuation; ignore a fragment already suffixed.
						if f.Name != "" {
							if call.Name == "" {
								call.Name = f.Name
							} else if !strings.HasSuffix(call.Name, f.Name) {
								call.Name += f.Name
							}
						}
						call.Arguments = append(call.Arguments, f.Arguments...)
					}
				}
				_ = stream.Close()
			}
			if readErr == nil {
				break
			}
			if !retryableStreamErr(readErr) || attempt >= maxStreamRetries || ctx.Err() != nil {
				result.Messages = messages
				if !opened {
					return result, fmt.Errorf("start model stream: %w", readErr)
				}
				return result, fmt.Errorf("read model stream: %w", readErr)
			}
			if a.OnReset != nil {
				a.OnReset()
			}
			select {
			case <-time.After(streamBackoff(attempt)):
			case <-ctx.Done():
				result.Messages = messages
				return result, fmt.Errorf("read model stream: %w", readErr)
			}
		}
		result.AssistantText += text
		if finish == "length" || finish == "content_filter" {
			messages = append(messages, provider.Message{Role: "assistant", Content: text + "\n\n[Provider stopped before completing the response: " + finish + "]"})
			if err := save(); err != nil {
				return result, err
			}
			return result, fmt.Errorf("provider stopped before completing the response: %s", finish)
		}
		needsOwner := a.Drive && strings.HasPrefix(strings.TrimSpace(text), "NEEDS_OWNER:")
		if len(order) == 0 || needsOwner {
			messages = append(messages, provider.Message{Role: "assistant", Content: text, Replay: replay})
			if err := save(); err != nil {
				return result, err
			}
			if !a.Drive || a.Progress == nil || needsOwner {
				return result, nil
			}
			_, pending, err := a.Progress(ctx, messages)
			if err != nil || !pending {
				return result, err
			}
			if retried {
				return result, errors.New("job is still open; see /proof and use /work to resume")
			}
			retried = true
			driverNote = "\n\nThe last reply did not advance the open acceptance checks. Choose a different concrete step or state the exact blocker."
			continue
		}
		assistantCalls := make([]provider.ToolCall, 0, len(order))
		for _, idx := range order {
			c := calls[idx]
			// No-arg tools: some providers stream empty arguments. Normalize to
			// an empty object so the call is not rejected as malformed.
			if len(bytes.TrimSpace(c.Arguments)) == 0 {
				c.Arguments = json.RawMessage("{}")
			}
			if c.ID == "" || c.Name == "" || !json.Valid(c.Arguments) {
				result.Messages = messages
				return result, fmt.Errorf("provider returned incomplete tool call at index %d", idx)
			}
			assistantCalls = append(assistantCalls, *c)
		}
		var batch strings.Builder
		if a.Drive {
			for _, call := range assistantCalls {
				fmt.Fprintf(&batch, "%s:%s\n", call.Name, call.Arguments)
			}
			if previousBatch == batch.String() {
				if repeatedBatch {
					return result, errors.New("job is still open; model repeated the same tool action")
				}
				repeatedBatch = true
				driverNote = "\n\nThe same tool actions were already attempted without an intervening change. Inspect their recorded results and choose a different step."
				continue
			}
			repeatedBatch = false
		}
		messages = append(messages, provider.Message{Role: "assistant", Content: text, ToolCalls: assistantCalls, Replay: replay})
		resultsStart := len(messages)
		for _, call := range assistantCalls {
			messages = append(messages, provider.Message{Role: "tool", ToolCallID: call.ID, Content: "Interrupted before a result was recorded. Outcome unknown. Inspect current project state before trying again."})
		}
		if err := save(); err != nil {
			return result, err
		}
		previousBatch = batch.String()
		for i, call := range assistantCalls {
			if len(a.Steer) > 0 {
				for j := resultsStart + i; j < len(messages); j++ {
					messages[j].Content = "Skipped before execution after the owner sent new direction."
				}
				if err := save(); err != nil {
					return result, err
				}
				previousBatch = ""
				break
			}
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
			content := tr.Content
			if toolErr != nil {
				content = "Tool error: " + toolErr.Error() + "\n" + content
			} else if tr.IsError {
				content = "Tool error: " + content
			}
			messages[resultsStart+i].Content = content
			if tr.Execution != nil {
				execution := *tr.Execution
				execution.Plan = a.PlanID
				messages[resultsStart+i].Execution = &execution
				if execution.Plan != "" && a.RecordExecution != nil {
					if err := a.RecordExecution(execution); err != nil {
						return result, fmt.Errorf("record command evidence: %w", err)
					}
				}
			}
			result.ToolCalls++
			if err := save(); err != nil {
				return result, err
			}
			if a.OnToolResult != nil {
				a.OnToolResult(call, tr, toolErr)
			}
		}
		if a.OnRoundComplete != nil {
			a.OnRoundComplete(messages)
		}
	}
	result.Messages = messages
	return result, ErrTurnLimit
}
