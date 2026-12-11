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

// snip is how many bytes survive at each end of a trimmed tool result.
const snip = 2 << 10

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
	// Spill saves an oversized tool output to a file and returns the path to read
	// it from, so the request fits the model window without losing the output.
	Spill func(string) (string, error)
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
	// An empty instruction is not a message; adding one puts an empty turn in
	// front of the model and hides the real task during trimming.
	if strings.TrimSpace(userText) != "" {
		messages = append(messages, provider.Message{Role: "user", Content: userText})
	}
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
	var previousBatch string
	// A correction is a fact, not a nudge: the model is told what arrived and how
	// to send it. Two corrections are allowed; a third means it cannot follow the
	// protocol, and retrying would only spend the owner's money.
	const maxCorrections = 2
	corrections := 0
	correctionNote := ""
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
		// The correction travels with the next request, so the model sees what
		// arrived wrongly and how to send it correctly.
		instructions += correctionNote
		correctionNote = ""
		if a.ContextBytes > 0 {
			// Cut only at instruction boundaries, so a tool call keeps its result.
			// The newest instruction always stays: a request without the task asks
			// the model to work on nothing.
			size, start := 0, len(messages)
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
				if message.Role != "user" || (i > 0 && messages[i-1].Role == "user") {
					continue
				}
				if start == len(messages) {
					start = i // the newest instruction is never dropped
				}
				if size > a.ContextBytes {
					break
				}
				start = i
			}
			request = append([]provider.Message(nil), messages[start:]...)
			// One turn can still be too large. Shorten the longest results in
			// place, keeping the instruction and the call/result pairing.
			size = 0
			for _, message := range request {
				size += len(message.Content)
				for _, call := range message.ToolCalls {
					size += len(call.Name) + len(call.Arguments)
				}
				if message.Replay != nil {
					for _, item := range message.Replay.Items {
						size += len(item)
					}
				}
			}
			// Share what is left evenly across the results and hold each result to
			// its share. The instruction and the call/result pairing stay whole.
			for pass := 0; size > a.ContextBytes && pass < 8; pass++ {
				results, fixed := 0, 0
				for _, message := range request {
					if message.Role == "tool" {
						results++
						continue
					}
					fixed += len(message.Content)
					for _, call := range message.ToolCalls {
						fixed += len(call.Name) + len(call.Arguments)
					}
				}
				if results == 0 || fixed >= a.ContextBytes {
					break
				}
				share := (a.ContextBytes - fixed) / results
				if share > 2*snip {
					share = 2 * snip
				}
				size = fixed
				for i := range request {
					if request[i].Role != "tool" {
						continue
					}
					content := request[i].Content
					if len(content) > share {
						omitted := len(content) - share
						note := fmt.Sprintf("\n[%d bytes omitted; read a line range or narrow the search]\n", omitted)
						body := max(0, share-len(note))
						content = strings.TrimSpace(content[:body/2]) + note + strings.TrimSpace(content[len(content)-(body-body/2):])
					}
					request[i].Content = content
					size += len(content)
				}
			}
		} else {
			request = messages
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
			request = a.offloadOversized(request)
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

			// Context overflow recovery: halve the budget and retry once in-session.
			msg := strings.ToLower(readErr.Error())
			if strings.Contains(msg, "context_length_exceeded") && a.ContextBytes > 8192 {
				a.ContextBytes = a.ContextBytes / 2
				// Recompute the trimmed request with the new budget
				if a.ContextBytes > 0 {
					size, start := 0, len(messages)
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
						if message.Role != "user" || (i > 0 && messages[i-1].Role == "user") {
							continue
						}
						if start == len(messages) {
							start = i // the newest instruction is never dropped
						}
						if size > a.ContextBytes {
							break
						}
						start = i
					}
					request = append([]provider.Message(nil), messages[start:]...)
				}
				continue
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
		// The driver's job is not to declare a fault and stop. It knows the
		// protocol; the model got it wrong; it says what was wrong and the model
		// tries again. That is a correction with a fact in it, not a nudge: it
		// never says "please continue", it says exactly what arrived and how to
		// send it. A model that cannot follow it twice is stopped, because
		// retrying forever burns the owner's money.
		var fault string
		if len(order) == 0 {
			if name, ok := writtenToolCall(text); ok {
				fault = fmt.Sprintf("your reply contained the %q tool call as text, so Mr. Code could not run it. Send it as a real tool call, not as words.", name)
			} else if claim := claimedWork(text); claim != "" && result.ToolCalls == 0 {
				fault = fmt.Sprintf("you reported that you %s, but no tool ran, so nothing happened. Do the work with the tools; a file is only written when write_file is called.", claim)
			}
		}
		if fault != "" {
			messages = append(messages, provider.Message{Role: "assistant", Content: text, Replay: replay})
			if err := save(); err != nil {
				return result, err
			}
			// Checking the protocol is not a spec rule: it applies to every run,
			// locked or not. A fault is corrected wherever it happens.
			if corrections >= maxCorrections {
				result.Messages = messages
				return result, fmt.Errorf("%s Mr. Code corrected it twice and got the same fault, so the work stops here", fault)
			}
			corrections++
			correctionNote = "\n\n" + fault
			continue
		}
		needsOwner := a.Drive && strings.HasPrefix(strings.TrimSpace(text), "NEEDS_OWNER:")
		if len(order) == 0 || needsOwner {
			messages = append(messages, provider.Message{Role: "assistant", Content: text, Replay: replay})
			if err := save(); err != nil {
				return result, err
			}
			if needsOwner || !a.Drive || a.Progress == nil {
				return result, nil
			}
			gap, pending, err := a.Progress(ctx, messages)
			if err != nil {
				return result, err
			}
			if !pending {
				return result, nil
			}
			// The owner wants the driver to send the model back with the gap so it
			// can do the right thing, not just stop. Bound it so it can't burn money.
			if corrections >= maxCorrections {
				result.Messages = messages
				return result, fmt.Errorf("the job is still open after %d corrections; the unproven checks are shown above and /work resumes from them", maxCorrections)
			}
			corrections++
			correctionNote = "\n\nThe job is not complete. Still unproven:\n" + strings.TrimSpace(gap) + "\nTake the next concrete step that makes one unproven check pass and record its result. Act with tools; do not restate the plan."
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
				// The same actions again, with nothing changed between them, is a
				// loop. Stop and say so; do not hand the model a line telling it
				// to do better, which hides the loop from the owner.
				return result, errors.New("the model repeated the same actions without a change in between; the work is stopped here, nothing was undone")
			}
			previousBatch = batch.String()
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

// writtenToolCall reports whether a reply is really a tool call written as text,
// which some providers and every weak local model do. It returns the tool's name
// so the error can name it. The shapes it looks for are the ones actually seen:
// `!function_call:{"call": "name", ...}`, a fenced json block with a "name" and
// "arguments" pair, and the older `{"name": ..., "arguments": ...}` object.
func writtenToolCall(text string) (string, bool) {
	t := strings.TrimSpace(text)
	if t == "" {
		return "", false
	}
	for _, marker := range []string{"!function_call:", "function_call:", "<|tool_call|>"} {
		if at := strings.Index(t, marker); at >= 0 {
			rest := t[at+len(marker):]
			var probe struct {
				Call string `json:"call"`
				Name string `json:"name"`
			}
			if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), "```json"))), &probe) == nil {
				if probe.Call != "" {
					return probe.Call, true
				}
				if probe.Name != "" {
					return probe.Name, true
				}
			}
			return "unknown", true
		}
	}
	// A whole reply that is one JSON object naming a tool and its arguments,
	// possibly inside a json fence.
	var probe struct {
		Name      string          `json:"name"`
		Call      string          `json:"call"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal([]byte(t), &probe) == nil {
		switch {
		case probe.Call != "":
			return probe.Call, true
		case probe.Name != "":
			return probe.Name, true
		}
	}
	// The same object inside a fenced block.
	for _, fence := range []string{"```json", "```"} {
		at := strings.Index(t, fence)
		if at < 0 {
			continue
		}
		body := strings.TrimPrefix(t[at+len(fence):], "\n")
		if end := strings.Index(body, "```"); end >= 0 {
			body = body[:end]
		}
		if json.Unmarshal([]byte(strings.TrimSpace(body)), &probe) == nil {
			switch {
			case probe.Call != "":
				return probe.Call, true
			case probe.Name != "":
				return probe.Name, true
			}
		}
	}
	return "", false
}

// claimedWork returns what a reply claims to have done, when the claim is about
// work that would have needed a tool. It is deliberately narrow: a claim about
// creating, writing, editing, deleting or running something. An ordinary answer
// or an offer to help claims nothing and passes through.
func claimedWork(text string) string {
	lower := strings.ToLower(text)
	for _, claim := range []struct{ phrase, what string }{
		{"has been created", "created a file"},
		{"has been written", "wrote a file"},
		{"has been updated", "updated a file"},
		{"has been modified", "changed a file"},
		{"has been deleted", "deleted a file"},
		{"has been removed", "removed a file"},
		{"successfully created", "created a file"},
		{"successfully wrote", "wrote a file"},
		{"the build succeeded", "ran the build"},
		{"the tests passed", "ran the tests"},
	} {
		if strings.Contains(lower, claim.phrase) {
			return claim.what
		}
	}
	return ""
}

// requestBytes is the size of the message text actually sent to the model.
func requestBytes(messages []provider.Message) int {
	total := 0
	for _, m := range messages {
		total += len(m.Content)
		for _, call := range m.ToolCalls {
			total += len(call.Name) + len(call.Arguments)
		}
	}
	return total
}

// offloadOversized keeps a request inside the context budget by saving the
// largest tool outputs to files and replacing them with a short pointer. Only
// tool results are offloaded: the system instructions (the foundation) and the
// owner's messages are never touched, and the stored conversation is unchanged
// because this works on a copy. The session keeps going without switching models.
func (a *Agent) offloadOversized(request []provider.Message) []provider.Message {
	if a.Spill == nil || a.ContextBytes <= 0 || requestBytes(request) <= a.ContextBytes {
		return request
	}
	out := make([]provider.Message, len(request))
	copy(out, request)
	for requestBytes(out) > a.ContextBytes {
		idx, largest := -1, 0
		for i, m := range out {
			if m.Role != "tool" || strings.HasPrefix(m.Content, "[full output saved to ") {
				continue
			}
			if len(m.Content) > largest {
				largest, idx = len(m.Content), i
			}
		}
		if idx < 0 {
			break
		}
		path, err := a.Spill(out[idx].Content)
		if err != nil {
			break
		}
		out[idx].Content = "[full output saved to " + path + " — read it with read_file using offset/limit]"
	}
	return out
}
