package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

var ErrModelContext = errors.New("the model cannot fit the remaining request")
var ErrEmptyModelReply = errors.New("the model ended its reply without sending any text or tool calls")

// Limits are the agent's settings (/settings): ToolResultKB is the most of
// one tool result kept in the conversation (the rest is saved to a file);
// NetworkRetries is how often a dropped connection is tried again before the
// turn stops, 0 keeps trying until Esc; SameStepPause is how often the same
// failing step or the same problem may come back in a row, with nothing
// changing, before the turn pauses for the owner, 0 never pauses.
var Limits = struct{ ToolResultKB, NetworkRetries, SameStepPause int }{ToolResultKB: 64, NetworkRetries: 0, SameStepPause: 3}

// pausedTurn ends a turn that keeps meeting the same thing, for the owner:
// the reason is said on screen and kept in the conversation.
func (a *Agent) pausedTurn(result Turn, messages []provider.Message, save func([]provider.Message) error, times int, what string) (Turn, error) {
	what, _, _ = strings.Cut(strings.TrimSpace(what), "\n")
	return a.pauseFor(result, messages, save, fmt.Sprintf("Paused: the same thing came back %d times in a row with nothing changing (%s). Tell Mr. Code how to go on, or say continue. The count is same_step_pause in /settings.", times, what))
}

// pauseFor ends the turn for the owner, saying why on screen and in the
// conversation.
func (a *Agent) pauseFor(result Turn, messages []provider.Message, save func([]provider.Message) error, text string) (Turn, error) {
	if a.OnText != nil {
		a.OnText(text)
	}
	messages = append(messages, provider.Message{Role: "assistant", Content: text})
	result.Messages, result.NeedsOwner, result.AssistantText = messages, true, text
	return result, save(messages)
}

func (a *Agent) textOnly() bool {
	if a.TextOnly == nil {
		return false
	}
	_, found := a.TextOnly.Load(a.Model)
	return found
}

// refusesImages reports a provider error about the image itself, as a
// model without image input gives.
func refusesImages(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, provider.ErrTransient) {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "image") || strings.Contains(text, "vision") || strings.Contains(text, "multimodal") || strings.Contains(text, "modalit")
}

// withoutImages says in words that an image was attached.
func withoutImages(messages []provider.Message) []provider.Message {
	out := append([]provider.Message(nil), messages...)
	for i := range out {
		if len(out[i].Images) > 0 {
			out[i].Images = nil
			out[i].Content += "\n[An image is attached here that you cannot see: this model reads no images. Say so if it matters.]"
		}
	}
	return out
}

var backoff = streamBackoff

func streamBackoff(attempt int) time.Duration {
	return time.Duration(600*min(attempt+1, 25)) * time.Millisecond
}

// retryableStreamErr reports whether a stream failure is a transient stall/drop
// (safe to retry) rather than an auth/usage/context error that should surface.
func retryableStreamErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, provider.ErrTransient) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, ErrEmptyModelReply) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, needle := range []string{"connection reset", "broken pipe", "stopped responding", "unexpected eof", "timeout", "temporarily unavailable", "http 502", "http 503", "http 504"} {
		if strings.Contains(msg, needle) {
			return true
		}
	}
	return false
}

func modelContextError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, reason := range []string{"context_length_exceeded", "context_window_exceeded", "maximum context length", "context length exceeded", "context window exceeded", "prompt is too long", "input is too long", "input too long"} {
		if strings.Contains(message, reason) {
			return true
		}
	}
	return false
}

type ToolResult struct {
	Content   string
	IsError   bool
	Execution *provider.Execution
	// EndTurn ends the turn once this round's results are recorded, for a step
	// after which the model must not keep going in the same place (opening a
	// project hands the conversation to that project).
	EndTurn bool
	// NotRun says Mr. Code refused the step before it ran (it waits for
	// something first), so trying it again later is not a repeat.
	NotRun bool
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

func (r *ToolRegistry) Lookup(name string) Tool {
	if r == nil {
		return nil
	}
	return r.tools[name]
}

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
	NeedsOwner    bool
}
type Agent struct {
	Provider        provider.Provider
	Model           string
	Tools           *ToolRegistry
	Instructions    string
	PlanID          string
	Progress        func(context.Context, []provider.Message) (string, bool, error)
	RecordExecution func(provider.Execution) error
	Drive           bool
	ContextBytes    int
	SessionID       func() string
	Checkpoint      func([]provider.Message) error
	Steer           <-chan string
	OnText          func(string)
	// OnThinking receives the model's reasoning text, where the provider
	// shares it. It is shown folded and never becomes part of the answer.
	OnThinking func(string)
	OnReset    func()
	// OnSummary is told when Mr. Code summarized the earlier conversation to
	// fit the model, with how many messages the summary covers.
	OnSummary  func(covered int)
	OnResponse func()
	// OnRecovery tells the owner, in plain words, why Mr. Code is asking the
	// model again. The reply it answers stays where the owner saw it.
	OnRecovery      func(reason string)
	OnRetry         func(string, int)
	AllowEmptyReply bool
	// Ready runs when the model replies in words while work is open: Mr. Code
	// checks the current task itself. moved reports that the board moved.
	Ready         func(ctx context.Context) (report string, moved bool, err error)
	ToolContext   func(context.Context, provider.ToolCall) context.Context
	BeforeTool    func(context.Context, provider.ToolCall) error
	AfterTool     func(context.Context, provider.ToolCall, *ToolResult) error
	CheckResponse func(string) error
	OnToolCall    func(provider.ToolCall)
	OnToolResult  func(provider.ToolCall, ToolResult, error)
	OnUsage       func(provider.Usage)
	// Images are attached to the owner's message this turn.
	Images []string
	// TextOnly holds the models that read no images, by ID; a conversation
	// with images goes to them without the images.
	TextOnly *sync.Map
	// SpendOK runs before each model call; an error pauses the work with it.
	SpendOK         func() error
	OnRoundComplete func([]provider.Message)
	// Spill saves an oversized tool output to a file and returns the path to read
	// it from, so the request fits the model window without losing the output.
	Spill func(string) (string, error)
}

// streamResult collects one streamed model reply: its text, tool calls, finish
// reason, and any replay payload.
type streamResult struct {
	text    string
	calls   map[int]*provider.ToolCall
	order   []int
	finish  string
	replay  *provider.Replay
	readErr error
	// images reports that the request carried an image.
	images bool
}

// streamRound builds the request, trims to budget, streams one reply, and
// collects text, tool calls, and finish reason.
func (a *Agent) streamRound(ctx context.Context, messages []provider.Message, instructions string, budgetBytes int, board string) (streamResult, error) {
	res := streamResult{}
	var request []provider.Message
	// What came before the newest summary is in the summary.
	messages = messages[lastSummary(messages):]
	if budgetBytes > 0 {
		budget := max(1, budgetBytes-len(instructions))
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
				start = i
			}
			if size > budget {
				break
			}
			start = i
		}
		request = append([]provider.Message(nil), messages[start:]...)
		if start > 0 {
			var earlier strings.Builder
			for i := start - 1; i >= 0; i-- {
				message := messages[i]
				if message.Role != "user" || message.Note || strings.TrimSpace(message.Content) == "" {
					continue
				}
				text := strings.Join(strings.Fields(message.Content), " ")
				if earlier.Len() > 0 {
					earlier.WriteString("\n- ")
				} else {
					earlier.WriteString("Earlier requests in this conversation, for continuity; follow the newest request if they differ:\n- ")
				}
				room := 1024 - earlier.Len()
				if room <= 0 {
					break
				}
				if len(text) > room {
					text = strings.ToValidUTF8(text[:room], "")
				}
				earlier.WriteString(text)
				if earlier.Len() >= 1024 {
					break
				}
			}
			if earlier.Len() > 0 {
				available := max(0, budgetBytes-len(instructions)-requestBytes(request)-64)
				if earlier.Len() > available {
					text := strings.ToValidUTF8(earlier.String()[:available], "")
					earlier.Reset()
					earlier.WriteString(text)
				}
				if earlier.Len() > 0 {
					request = append([]provider.Message{{Role: "user", Content: earlier.String()}}, request...)
				}
			}
		}
	} else {
		request = messages
	}
	// Every request carries the current board. When the note that sent it
	// was trimmed away, it rides at the start, like the earlier requests.
	if board = strings.TrimSpace(board); board != "" {
		carried := false
		for _, message := range request {
			carried = carried || message.Note && strings.Contains(message.Content, board)
		}
		if !carried {
			request = append([]provider.Message{{Role: "user", Content: NotePrefix + board, Note: true}}, request...)
		}
	}
	if instructions != "" {
		request = append([]provider.Message{{Role: "system", Content: instructions}}, request...)
	}
	requestAgent := *a
	requestAgent.ContextBytes = budgetBytes
	request = requestAgent.offloadOversized(request)
	if budgetBytes > 0 && requestBytes(request) > budgetBytes {
		request = append([]provider.Message(nil), request...)
		fixed, outputs := 0, 0
		for _, message := range request {
			if message.Role == "tool" && !strings.HasPrefix(message.Content, "[full output saved to ") {
				outputs++
			} else {
				fixed += requestBytes([]provider.Message{message})
			}
		}
		if outputs > 0 {
			share := max(0, budgetBytes-fixed) / outputs
			for i, message := range request {
				if message.Role == "tool" && len(message.Content) > share && !strings.HasPrefix(message.Content, "[full output saved to ") {
					note := "[output shortened; full result remains in the session]"
					n := min(share, len(note))
					keep := share - n
					request[i].Content = message.Content[:keep/2] + note[:n] + message.Content[len(message.Content)-(keep-keep/2):]
				}
			}
		}
	}
	var sessionID string
	if a.SessionID != nil {
		sessionID = a.SessionID()
	}
	if a.textOnly() {
		request = withoutImages(request)
	}
	res.images = slices.ContainsFunc(request, func(m provider.Message) bool { return len(m.Images) > 0 })
	stream, serr := a.Provider.Stream(ctx, provider.Request{Model: a.Model, SessionID: sessionID, Messages: request, Tools: a.Tools.Specs()})
	if serr != nil {
		res.readErr = serr
		return res, nil
	}
	var tail string
	hideTrailer := false
	emitText := func(delta string) {
		if delta != "" {
			res.text += delta
			if a.OnText != nil {
				a.OnText(delta)
			}
		}
	}
	calls := map[int]*provider.ToolCall{}
	var order []int
	for {
		event, nextErr := stream.Next(ctx)
		if errors.Is(nextErr, io.EOF) {
			emitText(tail)
			res.readErr = nil
			break
		}
		if nextErr != nil {
			res.readErr = nextErr
			break
		}
		if event.ThinkingDelta != "" && a.OnThinking != nil {
			a.OnThinking(event.ThinkingDelta)
		}
		if event.TextDelta != "" && !hideTrailer {
			delta := tail + event.TextDelta
			tail = ""
			// A provider's internal trailer is never shown, whatever the
			// model's name.
			{
				delta, _, hideTrailer = strings.Cut(delta, provider.DeepSeekTrailer)
				if !hideTrailer {
					n := min(len(delta), len(provider.DeepSeekTrailer)-1)
					for ; n > 0; n-- {
						if strings.HasSuffix(delta, provider.DeepSeekTrailer[:n]) {
							tail, delta = delta[len(delta)-n:], delta[:len(delta)-n]
							break
						}
					}
				}
			}
			emitText(delta)
		}
		if event.Usage != nil && a.OnUsage != nil {
			a.OnUsage(*event.Usage)
		}
		if event.FinishReason != "" {
			res.finish = event.FinishReason
		}
		if event.Replay != nil {
			res.replay = event.Replay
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
	res.calls = calls
	res.order = order
	return res, nil
}

// handleContextLimit recovers when the provider hit a context limit by halving
// the budget. It returns the new budget and whether to retry.
func (a *Agent) handleContextLimit(budgetBytes int, finish string, readErr error) (int, bool) {
	if finish != "context_limit" && !modelContextError(readErr) {
		return budgetBytes, false
	}
	if budgetBytes <= 8192 {
		return budgetBytes, false
	}
	budgetBytes = max(8192, budgetBytes/2)
	if a.OnReset != nil {
		a.OnReset()
	}
	if a.OnRetry != nil {
		a.OnRetry("context", 0)
	}
	return budgetBytes, true
}

// detectFault inspects a stream result and returns a fault message when the
// reply is not usable: empty, a tool call written as text, or claimed work with
// no tool call. An empty fault means no fault.
func (a *Agent) detectFault(text string, order []int) string {
	if len(order) == 0 {
		if name, ok := writtenToolCall(text); ok {
			return fmt.Sprintf("your reply contained the %q tool call as text, so Mr. Code could not run it. Send it as a real tool call, not as words.", name)
		}
	}
	if len(order) == 0 && a.CheckResponse != nil {
		if err := a.CheckResponse(text); err != nil {
			return err.Error()
		}
	}
	return ""
}

// recoverWork builds the recovery note appended after a fault or context cut.
func (a *Agent) recoverWork(owner, problem string, lastProblem *string, recoveryAttempt *int) string {
	if a.OnRecovery != nil {
		a.OnRecovery(owner)
	}
	if problem != *lastProblem {
		*lastProblem, *recoveryAttempt = problem, 0
	}
	*recoveryAttempt++
	if *recoveryAttempt == 1 {
		return fmt.Sprintf("\n\nRecovery attempt 1. What happened: %s\nAddress that specific result using the current proof and actual tool output. Keep work already recorded. If an owner decision is required, state the exact decision as NEEDS_OWNER:.", problem)
	}
	// The same gap again: say so, and ask for a different step rather than
	// repeating the first correction word for word.
	return fmt.Sprintf("\n\nRecovery attempt %d. The same gap is still open after %d tries: %s\nWhat was tried did not close it. Read the latest tool output again and take a different step; if the plan itself is wrong or the owner must choose, say so with NEEDS_OWNER:.", *recoveryAttempt, *recoveryAttempt-1, problem)
}

// executeCalls runs every tool call, recording results into messages. It returns
// the number of calls actually executed and a stop error if a judge stop arrived.
func (a *Agent) executeCalls(ctx context.Context, messages []provider.Message, resultsStart int, assistantCalls []provider.ToolCall, attempted map[[sha256.Size]byte]string, signature [sha256.Size]byte, steer <-chan string, save func([]provider.Message) error) (int, bool, error) {
	var executed int
	ended := false
	ran := false
	var outcomes strings.Builder
	for i, call := range assistantCalls {
		if len(steer) > 0 {
			for j := resultsStart + i; j < len(messages); j++ {
				messages[j].Content = "Skipped before execution after the owner sent new direction."
			}
			if err := save(messages); err != nil {
				return executed, ended, err
			}
			attempted = nil
			break
		}
		if err := ctx.Err(); err != nil {
			return executed, ended, ctx.Err()
		}
		tr, toolErr, stopErr := a.executeTool(ctx, call)
		content := tr.Content
		if toolErr != nil {
			content = "Tool error: " + toolErr.Error() + "\n" + content
		} else if tr.IsError {
			content = "Tool error: " + content
		}
		messages[resultsStart+i].Content = a.capResult(content)
		fmt.Fprintf(&outcomes, "%s: %s\n", call.Name, strings.TrimSpace(content[:min(len(content), 360)]))
		messages[resultsStart+i].Execution = tr.Execution
		ended = ended || tr.EndTurn
		ran = ran || !tr.NotRun
		if err := save(messages); err != nil {
			return executed, ended, err
		}
		executed++
		if stopErr != nil {
			return executed, ended, stopErr
		}
		if ended {
			// Steps sent along with it were meant for after the move: run
			// here, they would land in the wrong place.
			for j := resultsStart + i + 1; j < len(messages); j++ {
				messages[j].Content = "Not run: the step before it ended this turn. Send it again if it is still needed."
			}
			return executed, ended, save(messages)
		}
	}
	if attempted != nil && ran {
		summary := outcomes.String()
		attempted[signature] = summary[:min(len(summary), 1600)]
	}
	return executed, ended, nil
}

// lastSummary is the index of the newest running summary, or 0.
func lastSummary(messages []provider.Message) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Summary {
			return i
		}
	}
	return 0
}

const summaryPrompt = "Write the running summary of this conversation between the owner and Mr. Code, a coding agent, so the work can continue without the original messages. Keep: every request and decision of the owner, in their own words where the wording matters; what was read and found (files, facts, numbers); what was done and its results (files changed, checks run, passed or failed); open questions; and what comes next. Write in the owner's language, as plain text with no preamble. Invent nothing."

// summarize writes a running summary when the conversation since the last
// one has outgrown three quarters of the model's room. The newest part stays
// word for word; the rest is folded into a summary message placed before it.
// Nothing is deleted: the saved conversation keeps every message. It returns
// nil when nothing needed summarizing or the summary could not be written,
// and the request then falls back to the newest messages that fit.
func (a *Agent) summarize(ctx context.Context, messages []provider.Message) []provider.Message {
	if a.ContextBytes <= 0 || a.Provider == nil {
		return nil
	}
	from := lastSummary(messages)
	conversation := requestBytes(messages[from:])
	if len(a.Instructions)+conversation <= a.ContextBytes*3/4 || conversation < a.ContextBytes/2 {
		return nil
	}
	// Keep about a third of the room verbatim, cut where no tool result is
	// separated from its call.
	cut, size := -1, 0
	for i := len(messages) - 1; i > from+1; i-- {
		size += requestBytes(messages[i : i+1])
		if size > a.ContextBytes/3 && messages[i].Role != "tool" {
			cut = i
			break
		}
	}
	if cut < 0 {
		return nil
	}
	out, _ := a.fold(ctx, messages, from, cut, "", a.ContextBytes/2)
	return out
}

// Compact summarizes the whole conversation now, following the owner's
// words. Every message stays saved.
func (a *Agent) Compact(ctx context.Context, messages []provider.Message, words string) ([]provider.Message, int, error) {
	from, cut := lastSummary(messages), len(messages)
	start := from
	if len(messages) > from && messages[from].Summary {
		start++
	}
	if cut-start < 2 {
		return nil, 0, errors.New("there is nothing new to summarize yet")
	}
	room := a.ContextBytes / 2
	if room <= 0 {
		room = 400 << 10
	}
	out, err := a.fold(ctx, messages, from, cut, words, room)
	if err != nil {
		return nil, 0, err
	}
	return out, cut - start, nil
}

// fold writes the summary of messages[from:cut] and places it before cut.
func (a *Agent) fold(ctx context.Context, messages []provider.Message, from, cut int, words string, room int) ([]provider.Message, error) {
	// The part to fold in, each item shortened until the whole fits the
	// room; the summary model needs the gist, and the files hold the rest.
	var text string
	for item := 4096; item >= 128; item /= 2 {
		var b strings.Builder
		for _, m := range messages[from:cut] {
			who := m.Role
			switch {
			case m.Summary:
				who = "earlier summary"
			case m.Note:
				who = "Mr. Code"
			case m.Role == "user":
				who = "owner"
			}
			content := m.Content
			if len(content) > item && !m.Summary {
				content = content[:item/2] + " … " + content[len(content)-item/2:]
			}
			fmt.Fprintf(&b, "[%s] %s\n", who, strings.ToValidUTF8(content, ""))
			for _, call := range m.ToolCalls {
				args := string(call.Arguments)
				if len(args) > 300 {
					args = args[:300] + "…"
				}
				fmt.Fprintf(&b, "[called %s] %s\n", call.Name, strings.ToValidUTF8(args, ""))
			}
		}
		text = b.String()
		if len(text) <= room {
			break
		}
	}
	if len(text) > room {
		return nil, errors.New("the conversation is too long to summarize at once")
	}
	prompt := summaryPrompt
	if words = strings.TrimSpace(words); words != "" {
		prompt += "\nThe owner asks for this summary: " + words
	}
	if a.SpendOK != nil {
		if err := a.SpendOK(); err != nil {
			return nil, err
		}
	}
	stream, err := a.Provider.Stream(ctx, provider.Request{Model: a.Model, Messages: []provider.Message{{Role: "system", Content: prompt}, {Role: "user", Content: text}}})
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	var summary strings.Builder
	for {
		event, err := stream.Next(ctx)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return nil, err
			}
			break
		}
		summary.WriteString(event.TextDelta)
	}
	if strings.TrimSpace(summary.String()) == "" {
		return nil, errors.New("the model sent no summary")
	}
	note := provider.Message{Role: "user", Note: true, Summary: true, Content: NotePrefix + "Summary of the conversation before this point. Every earlier message is saved; search_conversation finds the exact words.\n\n" + strings.TrimSpace(summary.String())}
	out := append(append(append([]provider.Message(nil), messages[:cut]...), note), messages[cut:]...)
	if a.OnSummary != nil {
		a.OnSummary(cut - from)
	}
	return out, nil
}

// capResult keeps a tool result small when it is made: a longer one is saved
// whole to a file, and the conversation keeps its start, its end and where the
// rest is. Reading that file is paged, so it can never loop.
func (a *Agent) capResult(content string) string {
	resultBytes := Limits.ToolResultKB << 10
	if len(content) <= resultBytes {
		return content
	}
	head, tail := content[:resultBytes*3/4], content[len(content)-resultBytes/4:]
	where := "it was not saved"
	if a.Spill != nil {
		if path, err := a.Spill(content); err == nil {
			where = "the full text is in " + path + "; read it in parts with read_file offset/limit"
		}
	}
	return strings.ToValidUTF8(head, "") + fmt.Sprintf("\n[… %d bytes left out here; %s …]\n", len(content)-len(head)-len(tail), where) + strings.ToValidUTF8(tail, "")
}

// NotePrefix opens every message Mr. Code itself sends the model.
const NotePrefix = "[Mr. Code] "

// withNote adds Mr. Code's message for this round. A note that is still the
// last message (nothing answered it) is replaced, so notes never pile up.
func withNote(messages []provider.Message, note, board string) []provider.Message {
	if last := len(messages) - 1; last >= 0 && messages[last].Note {
		// Replacing the last note must never drop the board it carried.
		if board = strings.TrimSpace(board); board != "" && !strings.Contains(note, board) {
			note = board + "\n\n" + note
		}
		messages[last].Content = NotePrefix + note
		return messages
	}
	// The model must never take Mr. Code's message for the owner's words.
	return append(messages, provider.Message{Role: "user", Content: NotePrefix + note, Note: true})
}

// withRejected keeps a reply Mr. Code did not accept, as plain text, so the
// model sees what it said and why it was turned back. A reply with no text
// leaves nothing.
func withRejected(messages []provider.Message, text string) []provider.Message {
	if strings.TrimSpace(text) == "" {
		return messages
	}
	return append(messages, provider.Message{Role: "assistant", Content: text, Rejected: true})
}

// prepareMessages copies history, appends the user text, and saves the initial
// checkpoint.
func (a *Agent) prepareMessages(ctx context.Context, history []provider.Message, userText string, save func([]provider.Message) error) ([]provider.Message, error) {
	messages := append([]provider.Message(nil), history...)
	if strings.TrimSpace(userText) != "" {
		message := provider.Message{Role: "user", Content: userText, Note: strings.HasPrefix(userText, NotePrefix)}
		if !message.Note {
			message.Images = a.Images
		}
		messages = append(messages, message)
	}
	if err := save(messages); err != nil {
		return nil, err
	}
	return messages, nil
}

// RunTurn allows the model to choose its next action. Runtime limits and tool
// policy remain enforced by the agent and each registered tool.
func (a *Agent) RunTurn(ctx context.Context, history []provider.Message, userText string) (Turn, error) {
	if a.Provider == nil {
		return Turn{}, errors.New("agent provider is nil")
	}
	if a.Tools == nil {
		return Turn{}, errors.New("agent tool registry is nil")
	}
	if a.TextOnly == nil {
		a.TextOnly = &sync.Map{}
	}
	result := Turn{}
	save := func(messages []provider.Message) error {
		result.Messages = messages
		if a.Checkpoint != nil {
			if err := a.Checkpoint(messages); err != nil {
				return fmt.Errorf("save session: %w", err)
			}
		}
		return nil
	}
	messages, err := a.prepareMessages(ctx, history, userText, save)
	if err != nil {
		return result, err
	}
	var previousProgress, progressSent string
	var attempted map[[sha256.Size]byte]string
	managed := a.Drive || a.CheckResponse != nil
	var lastProblem string
	recoveryAttempt := 0
	budgetBytes := a.ContextBytes
	correctionNote := ""
	var networkRetries int
	var lastRound string
	sameRounds := 0
	known := make(map[[sha256.Size]byte]bool)
	// begun is the answer so far, when its last reply was cut at the model's
	// output limit and the next one goes on from there.
	begun := ""
	for {
		if err := ctx.Err(); err != nil {
			result.Messages = messages
			return result, err
		}
		if Limits.SameStepPause > 0 && recoveryAttempt >= Limits.SameStepPause {
			return a.pausedTurn(result, messages, save, recoveryAttempt, lastProblem)
		}
		if len(a.Steer) > 0 {
			attempted, begun = nil, ""
			for len(a.Steer) > 0 {
				messages = append(messages, provider.Message{Role: "user", Content: <-a.Steer})
			}
			if err := save(messages); err != nil {
				result.Messages = messages
				return result, err
			}
		}
		progress := ""
		if a.Progress != nil {
			var pending bool
			progress, pending, err = a.Progress(ctx, messages)
			if err != nil {
				result.Messages = messages
				return result, err
			}
			if a.Drive && !pending {
				result.Messages = messages
				return result, nil
			}
		}
		// The instructions never change between rounds. What Mr. Code has to
		// tell the model this round (the board when it changed, a correction)
		// is one message that stays in the conversation, so the model keeps
		// what it was told and the provider can reuse its cache.
		note := ""
		if progress != "" && progress != progressSent {
			note, progressSent = strings.TrimSpace(progress), progress
		}
		if correction := strings.TrimSpace(correctionNote); correction != "" {
			note = strings.TrimSpace(note + "\n\n" + correction)
		}
		correctionNote = ""
		if note != "" {
			messages = withNote(messages, note, progressSent)
			if err := save(messages); err != nil {
				result.Messages = messages
				return result, err
			}
		}
		if summarized := a.summarize(ctx, messages); summarized != nil {
			messages = summarized
			if err := save(messages); err != nil {
				result.Messages = messages
				return result, err
			}
		}
		if a.OnResponse != nil {
			a.OnResponse()
		}

		if a.SpendOK != nil {
			if err := a.SpendOK(); err != nil {
				return a.pauseFor(result, messages, save, err.Error())
			}
		}
		res, serr := a.streamRound(ctx, messages, a.Instructions, budgetBytes, progressSent)
		if serr != nil {
			result.Messages = messages
			return result, serr
		}
		text, calls, order := res.text, res.calls, res.order
		finish, replay, readErr := res.finish, res.replay, res.readErr
		if res.images && refusesImages(readErr) {
			a.TextOnly.Store(a.Model, true)
			if a.OnRecovery != nil {
				reason, _, _ := strings.Cut(readErr.Error(), "\n")
				a.OnRecovery(a.Model + " did not take the image (" + reason + "); asking again without it. Choose a model that reads images with /model.")
			}
			continue
		}
		if readErr == nil {
			// Retries count one stretch of trouble, not the whole turn.
			networkRetries = 0
		}

		if readErr == nil && !a.AllowEmptyReply && strings.TrimSpace(text) == "" && len(order) == 0 &&
			(finish == "" || finish == "stop" || finish == "tool_calls") {
			readErr = ErrEmptyModelReply
		}
		if readErr == nil && finish != "context_limit" {
			// normal path: no context overflow
		} else {
			newBudget, retry := a.handleContextLimit(budgetBytes, finish, readErr)
			if retry {
				budgetBytes = newBudget
				if a.OnReset != nil {
					a.OnReset()
				}
				continue
			}
			if finish == "context_limit" || modelContextError(readErr) {
				result.Messages = messages
				return result, ErrModelContext
			}
			if readErr != nil {
				emptyReply := errors.Is(readErr, ErrEmptyModelReply)
				var busy *provider.Busy
				isBusy := errors.As(readErr, &busy)
				if emptyReply && managed && ctx.Err() == nil {
					// During work an empty reply is a step to ask for again,
					// in every role, never the end of the work.
					correctionNote = a.recoverWork("The model sent an empty reply; asking again.", "Your last reply was empty. Continue with the next step: a tool call, or a short message to the owner.", &lastProblem, &recoveryAttempt)
					continue
				}
				// A busy provider or a dropped connection is waited for and
				// picked up again, in chat and in work alike, until the owner
				// presses Esc or the network_retries setting runs out.
				if !retryableStreamErr(readErr) || !isBusy && Limits.NetworkRetries > 0 && networkRetries >= Limits.NetworkRetries || ctx.Err() != nil {
					result.Messages = messages
					return result, fmt.Errorf("read model stream: %w", readErr)
				}
				if a.OnReset != nil && strings.TrimSpace(text) != "" {
					a.OnReset()
				}
				reason := "connection"
				delay := backoff(networkRetries)
				switch {
				case emptyReply:
					reason = "empty"
				case isBusy:
					if busy.Wait > 0 {
						delay = min(busy.Wait, 5*time.Minute)
					}
					reason = fmt.Sprintf("busy:%s", delay.Round(time.Second))
				}
				if a.OnRetry != nil {
					a.OnRetry(reason, networkRetries+1)
				}
				networkRetries++
				select {
				case <-time.After(delay):
				case <-ctx.Done():
					result.Messages = messages
					return result, fmt.Errorf("read model stream: %w", readErr)
				}
				continue
			}
		}

		// A reply cut at the model's output limit goes on from where it
		// stopped, in chat and in work alike: the words that came are kept
		// and the model continues them; a step cut in half is asked again.
		if finish == "length" {
			if len(order) == 0 && strings.TrimSpace(text) != "" {
				messages = append(messages, provider.Message{Role: "assistant", Content: text})
				if err := save(messages); err != nil {
					result.Messages = messages
					return result, err
				}
				begun += text
				correctionNote = "Your reply was cut off at your output limit. Continue exactly where it stopped, without repeating what you already wrote."
			} else {
				messages = withRejected(messages, text)
				correctionNote = a.recoverWork("The reply was cut off at the model's output limit; asking for a shorter step.", "The provider cut off the response at its output limit. Send a single short tool call or a brief owner question.", &lastProblem, &recoveryAttempt)
			}
			continue
		}
		if finish == "content_filter" {
			messages = append(messages, provider.Message{Role: "assistant", Content: text + "\n\n[Provider stopped before completing the response: " + finish + "]"})
			if err := save(messages); err != nil {
				result.Messages = messages
				return result, err
			}
			return result, fmt.Errorf("provider stopped before completing the response: %s", finish)
		}

		fault := a.detectFault(text, order)
		if fault != "" {
			messages = withRejected(messages, text)
			correctionNote = a.recoverWork("That reply could not be used as a step; asking again.", fault, &lastProblem, &recoveryAttempt)
			continue
		}
		needsOwner := a.Drive && strings.HasPrefix(strings.TrimSpace(text), "NEEDS_OWNER:")
		if len(order) == 0 || needsOwner {
			if a.Drive && !needsOwner && a.Progress != nil {
				gap, pending, err := a.Progress(ctx, messages)
				if err != nil {
					result.Messages = messages
					return result, err
				}
				if pending {
					// What the model said mid-work is part of the conversation:
					// it stays, and Mr. Code continues the plan after it.
					messages = append(messages, provider.Message{Role: "assistant", Content: text, Replay: replay})
					if err := save(messages); err != nil {
						result.Messages = messages
						return result, err
					}
					answer := begun + text
					begun = ""
					report := ""
					if a.Ready != nil {
						var moved bool
						report, moved, err = a.Ready(ctx)
						if err != nil {
							result.Messages = messages
							return result, err
						}
						// The board after what Mr. Code ran: it may be proven
						// now (the final proof runs inside Progress).
						if gap, pending, err = a.Progress(ctx, messages); err != nil {
							result.Messages = messages
							return result, err
						}
						if !pending {
							result.AssistantText = answer
							return result, nil
						}
						if moved {
							// The check passed: the next round carries what
							// Mr. Code ran and the task now in hand.
							correctionNote = report + "\n" + strings.TrimSpace(gap)
							continue
						}
					}
					if a.Ready == nil {
						report = "Use a standalone run_command with its exact check once the work is ready."
					}
					correctionNote = a.recoverWork("The plan is not proven yet; continuing.", "The response ended before the current task was proven. "+report+"\nFix the cause of a failing check; never change what counts as proof.\n"+strings.TrimSpace(gap), &lastProblem, &recoveryAttempt)
					continue
				}
			}
			messages = append(messages, provider.Message{Role: "assistant", Content: text, Replay: replay})
			if err := save(messages); err != nil {
				result.Messages = messages
				return result, err
			}
			result.NeedsOwner, result.AssistantText = needsOwner, begun+text
			return result, nil
		}
		assistantCalls := make([]provider.ToolCall, 0, len(order))
		for _, idx := range order {
			c := calls[idx]
			if len(bytes.TrimSpace(c.Arguments)) == 0 {
				c.Arguments = json.RawMessage("{}")
			}
			c.Arguments = wholeNumbers(c.Arguments)
			if c.ID == "" || c.Name == "" || !json.Valid(c.Arguments) {
				// Asked again, in chat as in work.
				correctionNote = a.recoverWork("A step arrived incomplete; asking again.", fmt.Sprintf("The call at position %d was incomplete. Use a declared tool and send a complete JSON object.", idx+1), &lastProblem, &recoveryAttempt)
				break
			}
			assistantCalls = append(assistantCalls, *c)
		}
		if correctionNote != "" {
			messages = withRejected(messages, text)
			continue
		}
		var batch strings.Builder
		var signature [sha256.Size]byte
		if a.Drive {
			for _, call := range assistantCalls {
				var arguments any
				decoder := json.NewDecoder(bytes.NewReader(call.Arguments))
				decoder.UseNumber()
				_ = decoder.Decode(&arguments)
				normalized, _ := json.Marshal(arguments)
				fmt.Fprintf(&batch, "%s:%s\n", call.Name, normalized)
			}
			if attempted == nil || previousProgress != progress {
				attempted = make(map[[sha256.Size]byte]string)
				previousProgress = progress
			}
			signature = sha256.Sum256([]byte(batch.String()))
			if lastOutcome, seen := attempted[signature]; seen {
				messages = withRejected(messages, text)
				correctionNote = a.recoverWork("The same steps were repeated with no change; asking for a different step.", "The same tool actions were already run and nothing has changed since.", &lastProblem, &recoveryAttempt)
				correctionNote += "\nTheir last results: " + lastOutcome + "\nChoose a different action before retrying."
				continue
			}
		}
		begun = ""
		messages = append(messages, provider.Message{Role: "assistant", Content: text, ToolCalls: assistantCalls, Replay: replay})
		resultsStart := len(messages)
		for _, call := range assistantCalls {
			messages = append(messages, provider.Message{Role: "tool", ToolCallID: call.ID, Content: "Interrupted before a result was recorded. Outcome unknown. Inspect current project state before trying again."})
		}
		if err := save(messages); err != nil {
			result.Messages = messages
			return result, err
		}
		executed, ended, err := a.executeCalls(ctx, messages, resultsStart, assistantCalls, attempted, signature, a.Steer, save)
		if err != nil {
			result.Messages = messages
			return result, err
		}
		result.ToolCalls += executed
		if ended {
			result.Messages = messages
			return result, nil
		}
		// The same steps with the same results, round after round, in chat
		// as in work.
		var round strings.Builder
		for _, call := range assistantCalls {
			fmt.Fprintf(&round, "%s %s\n", call.Name, call.Arguments)
		}
		for _, message := range messages[resultsStart:] {
			round.WriteString(message.Content + "\n")
		}
		// A step with a new result breaks the row: an earlier step may be
		// taken again after it, such as a check after a fix or a read after
		// a change, and the problems before it are no longer in a row.
		if mark := sha256.Sum256([]byte(round.String())); !known[mark] {
			known[mark] = true
			outcome, ran := attempted[signature]
			clear(attempted)
			if ran {
				attempted[signature] = outcome
			}
			lastProblem, recoveryAttempt = "", 0
		}
		if round.String() == lastRound {
			sameRounds++
		} else {
			lastRound, sameRounds = round.String(), 1
		}
		if Limits.SameStepPause > 0 && sameRounds >= Limits.SameStepPause {
			return a.pausedTurn(result, messages, save, sameRounds, assistantCalls[0].Name+": "+messages[resultsStart].Content)
		}
		if a.OnRoundComplete != nil {
			a.OnRoundComplete(messages)
		}
	}
}

// RunTool executes an owner-selected action through the same guard and receipt
// path as a model tool call. The caller chooses how to display the result.
func (a *Agent) RunTool(ctx context.Context, call provider.ToolCall) (ToolResult, error) {
	result, toolErr, stopErr := a.executeTool(ctx, call)
	if stopErr != nil {
		return result, stopErr
	}
	return result, toolErr
}

func (a *Agent) executeTool(ctx context.Context, call provider.ToolCall) (ToolResult, error, error) {
	if a.OnToolCall != nil {
		a.OnToolCall(call)
	}
	var result ToolResult
	var toolErr, stopErr error
	tool, ok := a.Tools.tools[call.Name]
	if !ok {
		var names []string
		for _, spec := range a.Tools.Specs() {
			names = append(names, spec.Name)
		}
		toolErr = fmt.Errorf("unknown tool %q; the tools here are %s", call.Name, strings.Join(names, ", "))
	} else {
		if a.BeforeTool != nil {
			toolErr = a.BeforeTool(ctx, call)
		}
		if toolErr == nil {
			if a.ToolContext != nil {
				ctx = a.ToolContext(ctx, call)
			}
			result, toolErr = tool.Call(ctx, call.Arguments)
			if a.AfterTool != nil {
				stopErr = a.AfterTool(ctx, call, &result)
				if stopErr != nil {
					toolErr = errors.Join(toolErr, stopErr)
					if result.Execution != nil && result.Execution.Status == "passed" {
						result.Execution.Status = "unverified"
					}
				}
			}
		}
	}
	if result.Execution != nil {
		execution := *result.Execution
		execution.Plan = a.PlanID
		result.Execution = &execution
		// A command the owner stopped is not a result: nothing is recorded.
		if execution.Plan != "" && a.RecordExecution != nil && ctx.Err() == nil {
			if err := a.RecordExecution(execution); err != nil {
				stopErr = errors.Join(stopErr, fmt.Errorf("record command evidence: %w", err))
				toolErr = errors.Join(toolErr, stopErr)
			}
		}
	}
	if a.OnToolResult != nil {
		a.OnToolResult(call, result, toolErr)
	}
	return result, toolErr, stopErr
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

// requestBytes is the size of the message text actually sent to the model.
func requestBytes(messages []provider.Message) int {
	total := 0
	for _, m := range messages {
		// An image costs about as much as a few pages of text.
		total += len(m.Content) + 6000*len(m.Images)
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
			if len(m.Content) > largest && len(m.Content) > 160 {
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
		pointer := "[full output saved to " + path + " — read it with read_file using offset/limit]"
		if len(pointer) >= largest {
			break
		}
		out[idx].Content = pointer
	}
	return out
}
