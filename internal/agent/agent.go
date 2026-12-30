package agent

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

var ErrModelContext = errors.New("the model cannot fit the remaining request")
var ErrEmptyModelReply = errors.New("the model ended its reply without sending any text or tool calls")

// Limits are the agent's settings (/settings): ToolResultKB is the most of
// one tool result kept in the conversation (the rest is saved to a file), 0
// as much as the model has room for;
// NetworkRetries is how often a dropped connection is tried again before the
// turn stops, 0 keeps trying until Esc; SameStepPause is how often the same
// failing step or the same problem may come back in a row, with nothing
// changing, before the turn pauses for the owner, 0 never pauses;
// SilenceMinutes is how long a provider may send nothing before it is asked
// again, 0 waits; ServerToolsKB is the most of the connected servers' tools
// sent in full.
var Limits = struct{ ToolResultKB, NetworkRetries, SameStepPause, SilenceMinutes, ServerToolsKB int }{NetworkRetries: 0, SameStepPause: 3, ServerToolsKB: 16}

// silenceUnit is a minute; tests make it short.
var silenceUnit = time.Minute

// pausedTurn ends a turn that keeps meeting the same thing, for the owner:
// the reason is said on screen and kept in the conversation.
func (a *Agent) pausedTurn(result Turn, messages []provider.Message, save func([]provider.Message) error, times int, what string) (Turn, error) {
	what, _, _ = strings.Cut(strings.TrimSpace(what), "\n")
	return a.pauseFor(result, messages, save, fmt.Sprintf("Paused: the same thing came back %d times in a row with nothing changing (%s).", times, what), " Tell Mr. Code how to go on, or say continue. The count is same_step_pause in /settings.")
}

const sameStepNote = "The same step came back %d times with nothing changing.\n- Another way: take it now.\n- None left: end your reply with what stands in the way and what would settle it."

// pauseFor ends the turn for the owner, saying why on screen and in the
// conversation. help is for the owner alone: the screen has it, the
// conversation does not.
func (a *Agent) pauseFor(result Turn, messages []provider.Message, save func([]provider.Message) error, text, help string) (Turn, error) {
	if a.OnText != nil {
		a.OnText(text + help)
	}
	messages = append(messages, provider.Message{Role: "assistant", Content: text})
	result.Messages, result.NeedsOwner, result.Paused, result.AssistantText = messages, true, true, text+help
	return result, save(messages)
}

func (a *Agent) textOnly() bool {
	if a.TextOnly == nil {
		return false
	}
	_, found := a.TextOnly.Load(a.Model)
	return found
}

// imageFault is a picture refused for its own size, kind or data; that says
// nothing about whether the model reads pictures.
var imageFault = regexp.MustCompile(`too (large|big|small|many)|exceed|maximum|resolution|dimension|pixels|corrupt|could not (process|decode|download)|failed to (process|decode|download)|invalid (image|base64)|media.?type|image format`)

// refusesImages reports a provider error about the image itself, as a
// model without image input gives.
func refusesImages(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, provider.ErrTransient) {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "image") || strings.Contains(text, "vision") || strings.Contains(text, "multimodal") || strings.Contains(text, "modalit")
}

// withoutLastImage takes out the newest picture, the one just refused.
func withoutLastImage(messages []provider.Message, why string) []provider.Message {
	out := slices.Clone(messages)
	for i := len(out) - 1; i >= 0; i-- {
		if len(out[i].Images) > 0 {
			out[i].Images = nil
			out[i].Content += "\n[The picture attached here was refused by the provider (" + why + "), so you have not seen it. Never say or guess what it shows.]"
			break
		}
	}
	return out
}

// withoutImages says in words that an image was attached.
func withoutImages(messages []provider.Message) []provider.Message {
	out := append([]provider.Message(nil), messages...)
	for i := range out {
		if len(out[i].Images) > 0 {
			out[i].Images = nil
			out[i].Content += "\n[An image is attached here that you cannot see: this model reads no images. Never say or guess what it shows: say that you cannot see it, and where the file is, so the owner can look.]"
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

// A room is given in bytes, at tokenBytes a token, until the provider's own
// count of a request says what a token of that model weighs.
const tokenBytes = 3

var weights sync.Map // model: bytes a token, float64

// Weigh keeps what a token of a model weighs, as its provider counted it.
func Weigh(model string, bytes float64) {
	if bytes >= 1 && bytes <= 8 {
		weights.Store(model, bytes)
	}
}

// weighed is a declared room by the provider's count.
func weighed(model string, room int) int {
	if weight, ok := weights.Load(model); ok {
		return int(float64(room) / tokenBytes * weight.(float64))
	}
	return room
}

// learnedRoom is the room a model showed by saying the conversation was too
// long. It counts for a model whose provider declares no limit.
var learnedRoom sync.Map

// LearnRoom sets a model's learned room in bytes; 0 forgets it.
func LearnRoom(model string, bytes int) {
	if bytes <= 0 {
		learnedRoom.Delete(model)
		return
	}
	learnedRoom.Store(model, bytes)
}

// OnLearned, when set, is told of a newly learned room so it can be saved.
var OnLearned func(model string, bytes int)

// roomSaid is the room a refusal names, in tokens, or 0.
func roomSaid(err error) int {
	if err == nil {
		return 0
	}
	for _, form := range roomForms {
		if found := form.FindStringSubmatch(err.Error()); found != nil {
			n, _ := strconv.Atoi(strings.ReplaceAll(found[1], ",", ""))
			return n
		}
	}
	return 0
}

var roomForms = []*regexp.Regexp{
	regexp.MustCompile(`(?i)>\s*([\d,]{4,})\s*(?:tokens?\s*)?maximum`),
	regexp.MustCompile(`(?i)maximum (?:context length|number of tokens(?: allowed)?|prompt length)[^\d]{0,40}([\d,]{4,})`),
	regexp.MustCompile(`(?i)(?:context (?:length|window|size)|n_ctx)[^\d]{0,30}([\d,]{4,})`),
}

// LearnedRoom is that room, or 0 when the model never said so.
func LearnedRoom(model string) int {
	room, _ := learnedRoom.Load(model)
	size, _ := room.(int)
	return size
}

func modelContextError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, reason := range []string{"context_length_exceeded", "context_window_exceeded", "maximum context length", "context length exceeded", "context window exceeded", "prompt is too long", "input is too long", "input too long",
		// Gemini, llama.cpp, Groq and Bedrock's other models say it so.
		"exceeds the maximum number of tokens", "exceed_context_size", "exceeds the available context size", "reduce the length of the messages", "too many input tokens"} {
		if strings.Contains(message, reason) {
			return true
		}
	}
	return false
}

type ToolResult struct {
	ReadFile  bool // a real file was opened, not a missing-path suggestion or a directory listing
	Content   string
	IsError   bool
	Execution *provider.Execution
	// Change is the lines a step changed in a file, for the owner's screen
	// only: the model never gets them.
	Change string
	// Images are pictures the step brought back, as files. The model sees
	// them right after the results of its round.
	Images []string
	// EndTurn ends the turn once this round's results are recorded, for a step
	// after which the model must not keep going in the same place (opening a
	// project hands the conversation to that project).
	EndTurn bool
	// NotRun says Mr. Code refused the step before it ran (it waits for
	// something first), so trying it again later is not a repeat.
	NotRun bool
	// Owner says the result carries the owner's own words, which stay with
	// the model whatever task comes next.
	Owner bool
	// About names the tasks the result is about, see provider.Message.
	About []string
	// AwaitOwner says the owner was asked and has not answered. The model
	// says what it needs, and nothing runs until the owner writes.
	AwaitOwner bool
}
type Tool interface {
	Spec() provider.ToolSpec
	Call(context.Context, json.RawMessage) (ToolResult, error)
}
type ToolFunc struct {
	ToolSpec provider.ToolSpec
	Run      func(context.Context, json.RawMessage) (ToolResult, error)
	// Off leaves it out of the list while it cannot run.
	Off func() bool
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
		if f, ok := r.tools[n].(ToolFunc); ok && f.Off != nil && f.Off() {
			continue
		}
		out = append(out, r.tools[n].Spec())
	}
	return out
}

// toolsNow is every tool for this step: the turn's own and those connected at
// this moment.
func (a *Agent) toolsNow() *ToolRegistry {
	if a.Connected == nil || a.Tools == nil {
		return a.Tools
	}
	now := &ToolRegistry{tools: maps.Clone(a.Tools.tools)}
	for _, tool := range a.Connected() {
		now.tools[tool.Spec().Name] = tool
	}
	return now
}

type Turn struct {
	// Yielded: the turn ended early, between two steps, for the owner's message.
	Yielded       bool
	Messages      []provider.Message
	AssistantText string
	ToolCalls     int
	NeedsOwner    bool
	// Paused: Mr. Code stopped the turn; its text is why, not an answer.
	Paused bool
	// Reported: the closing report on the whole was given.
	Reported bool
}
type Agent struct {
	Provider provider.Provider
	Model    string
	Tools    *ToolRegistry
	// Connected returns the tools of the servers connected now. Each step reads
	// it again, so one connected during a turn is there for the next step.
	Connected func() []Tool
	// Closed holds the tools of the conversation's other steps, by name.
	Closed       map[string]ClosedTool
	Instructions string
	// Here is where things stand as the turn begins. Each request of the turn
	// holds it once, right before the turn's words; it is never saved.
	Here   string
	PlanID string
	// Lock is the approved plan's text. A request goes out only when the
	// instructions hold it whole and the model has room for it.
	Lock string
	// Part names the task the work is on. With it set, a request leaves out
	// the steps taken for other tasks; the saved conversation keeps them.
	Part func() string
	// earlier counts the messages from before this turn.
	earlier int
	// alone counts the steps in a row that asked for one thing.
	alone int
	// Effort is how hard the model is asked to think in the next request.
	Effort   func() string
	Progress func(context.Context, []provider.Message) (string, bool, error)
	// Shorter leaves out of a progress note what the messages already say.
	Shorter func(note string, messages []provider.Message) string
	// Closing runs once, when nothing is open: its note asks the model to look at
	// the whole and report, and the model's next words end the turn. An empty note
	// ends it at once. interrupted: the owner wrote meanwhile and is answered first.
	Closing func(context.Context) (note string, interrupted bool)
	// Reopened reports, once, that a repair opened work again after Closing.
	Reopened func() bool
	// Report is asked when the model reports on the whole: what it returns
	// still has to be done first, "" takes the report.
	Report          func(context.Context) string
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
	OnRecovery func(reason string)
	OnRetry    func(string, int)
	// RetryNow ends a wait before trying again, when the owner asks.
	RetryNow <-chan struct{}
	// Ready runs when the model replies in words while work is open: Mr. Code
	// checks the current task itself. moved reports that the board moved.
	Ready       func(ctx context.Context) (report string, moved bool, err error)
	ToolContext func(context.Context, provider.ToolCall) context.Context
	// About names the tasks a note that came in is about.
	About      func(note string) []string
	BeforeTool func(context.Context, provider.ToolCall) error
	AfterTool  func(context.Context, provider.ToolCall, *ToolResult) error
	// Fits is what the program has for a file a step was on: a skill for such
	// files, its folder's rules. said reports words the model still has.
	Fits          func(path string, said func(string) bool) []string
	CheckResponse func(string) error
	OnToolCall    func(provider.ToolCall)
	OnToolResult  func(provider.ToolCall, ToolResult, error)
	OnUsage       func(provider.Usage)
	// OnSteer is told when a message the owner sent during the turn is read.
	OnSteer func(text string)
	// Yield, when it reports true, ends the turn between two steps: the
	// owner's message is read first, and nothing that runs is cut off.
	Yield func() bool
	// OnHeard is told whenever anything at all arrives from the model, also
	// the parts that are not shown, so a wait is never called silence.
	OnHeard func()
	// OnReply is told how each reply ended, for the log.
	OnReply func(ReplyEnd)
	// Images are attached to the owner's message this turn.
	Images []string
	// TextOnly holds the models that read no images, by ID; a conversation
	// with images goes to them without the images.
	TextOnly *sync.Map
	// SpendOK runs before each model call; an error pauses the work with it.
	SpendOK func() error
	// SpendTurn comes before SpendOK and may wait for other agents' calls to
	// end; what it returns is called when this call has ended.
	SpendTurn       func(context.Context) func()
	OnRoundComplete func([]provider.Message)
	// Spill saves an oversized tool output to a file and returns the path to read
	// it from, so the request fits the model window without losing the output.
	Spill func(string) (string, error)
}

// ReplyEnd is how one reply of a model ended.
type ReplyEnd struct {
	Model, ServedBy, Finish string
	Thinking, Text, Calls   int
	Usage                   provider.Usage
	Took                    time.Duration
	// First is the wait from sending the request to the reply's first part.
	First time.Duration
	Err   error
	// Role is the member of the team that answered; empty for Main.
	Role string
	// Reported is the model the reply itself names, and StoodIn the owner's
	// backup that answered in place of Model.
	Reported string
	StoodIn  *provider.Backup
	// Lost: the reply's step could not be used, as it came broken, as words,
	// or not at all.
	Lost bool
	// TokenBytes is what a token of the request weighed by the provider's
	// count, 0 when it did not say.
	TokenBytes float64
}

// repeatWindow is how much of the newest thinking is looked at for a loop.
const repeatWindow = 12 << 10

// repeating reports that the newest thinking goes round in a circle: the same
// line, or the same stretch of text, twenty times in the last stretch of it.
func repeating(recent string) bool {
	if len(recent) < repeatWindow/2 {
		return false
	}
	seen := map[string]int{}
	for _, line := range strings.Split(recent, "\n") {
		if line = strings.TrimSpace(line); len(line) >= 8 && strings.ContainsFunc(line, unicode.IsLetter) {
			if seen[line]++; seen[line] >= 20 {
				return true
			}
		}
	}
	end := recent[len(recent)-64:]
	return strings.TrimSpace(end) != "" && strings.Count(recent, end) >= 20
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
	// thinkingFault says what is wrong when the model got lost in its own
	// thinking: it went in circles, or wrote its step there.
	thinkingFault string
	// servedBy is the provider that served the reply, when it says.
	servedBy string
	stoodIn  *provider.Backup
}

// streamRound builds the request, trims to budget, streams one reply, and
// collects text, tool calls, and finish reason.
func (a *Agent) streamRound(ctx context.Context, messages []provider.Message, instructions string, budgetBytes int, board string) (streamResult, error) {
	res := streamResult{}
	var request []provider.Message
	messages = a.sentOf(messages)
	if budgetBytes > 0 {
		budget := max(1, a.room(budgetBytes)-len(instructions))
		size, start := 0, len(messages)
		for i := len(messages) - 1; i >= 0; i-- {
			message := messages[i]
			size += requestBytes(messages[i : i+1])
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
				available := max(0, a.room(budgetBytes)-len(instructions)-requestBytes(request)-64)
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
		whole := board
		if a.Shorter != nil {
			board = a.Shorter(board, append(slices.Clone(request), provider.Message{}))
		}
		carried := false
		for _, message := range request {
			carried = carried || message.Note && (strings.Contains(message.Content, whole) || strings.Contains(message.Content, board))
		}
		if !carried {
			request = append([]provider.Message{{Role: "user", Content: NotePrefix + board, Note: true}}, request...)
		}
	}
	if instructions != "" {
		request = append([]provider.Message{{Role: "system", Content: instructions}}, request...)
	}
	requestAgent := *a
	if budgetBytes > 0 {
		budgetBytes = a.room(budgetBytes)
	}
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
					request[i].Content = strings.ToValidUTF8(message.Content[:keep/2]+note[:n]+message.Content[len(message.Content)-(keep-keep/2):], "")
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
	// The owner's silence_minutes: a provider that sends nothing at all, not
	// even a keep-alive, for that long is asked again, as a dropped line.
	streamCtx := ctx
	var silent atomic.Bool
	silence := time.Duration(Limits.SilenceMinutes) * silenceUnit
	if silence > 0 {
		var cancel context.CancelFunc
		streamCtx, cancel = context.WithCancel(ctx)
		defer cancel()
		watch := time.AfterFunc(silence, func() { silent.Store(true); cancel() })
		defer watch.Stop()
		streamCtx = provider.WithHeard(streamCtx, func() {
			if !silent.Load() {
				watch.Reset(silence)
			}
		})
	}
	quiet := func(err error) error {
		if err != nil && silent.Load() && ctx.Err() == nil {
			return fmt.Errorf("the provider stopped responding: nothing came for %s", silence)
		}
		return err
	}
	asked := provider.Request{Model: a.Model, SessionID: sessionID, Messages: request, Tools: a.toolsSent()}
	if a.Effort != nil {
		asked.Effort = a.Effort()
	}
	sent := time.Now()
	stream, serr := a.Provider.Stream(streamCtx, asked)
	if serr != nil {
		res.readErr = quiet(serr)
		if a.OnReply != nil {
			a.OnReply(ReplyEnd{Model: a.Model, Took: time.Since(sent), Err: res.readErr})
		}
		return res, nil
	}
	end, began := ReplyEnd{Model: a.Model}, time.Now()
	recent, checked := "", 0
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
	// latest is where each index the server sends goes now.
	latest := map[int]int{}
	var order []int
	for {
		event, nextErr := stream.Next(streamCtx)
		nextErr = quiet(nextErr)
		if errors.Is(nextErr, io.EOF) {
			emitText(tail)
			res.readErr = nil
			break
		}
		if nextErr != nil {
			res.readErr = nextErr
			break
		}
		if a.OnHeard != nil {
			a.OnHeard()
		}
		if end.First == 0 && (event.ThinkingDelta != "" || event.TextDelta != "" || len(event.ToolCalls) != 0) {
			end.First = time.Since(sent)
		}
		if event.ServedBy != "" {
			end.ServedBy = event.ServedBy
		}
		if event.Model != "" {
			end.Reported = event.Model
		}
		if event.StoodIn != nil {
			end.StoodIn = event.StoodIn
		}
		if event.ThinkingDelta != "" {
			if a.OnThinking != nil {
				a.OnThinking(event.ThinkingDelta)
			}
			end.Thinking += len(event.ThinkingDelta)
			recent += event.ThinkingDelta
			if end.Thinking-checked >= 2048 {
				checked = end.Thinking
				recent = recent[max(0, len(recent)-repeatWindow):]
				if repeating(recent) {
					res.thinkingFault = "your thinking repeated itself and was stopped. Send the next step as one tool call, or answer in a few words."
					end.Finish = "stopped: repeating"
					break
				}
			}
		}
		if event.TextDelta != "" && !hideTrailer {
			delta := tail + event.TextDelta
			tail = ""
			// A provider's internal trailer is never shown, whatever the
			// model's name.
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
			emitText(delta)
		}
		if event.Usage != nil {
			end.Usage = *event.Usage
			if tokens := event.Usage.PromptTokens; tokens >= 2000 && !res.images {
				end.TokenBytes = float64(requestBytes(request)+a.toolBytes()) / float64(tokens)
			}
			if a.OnUsage != nil {
				a.OnUsage(*event.Usage)
			}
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
			if key, seen := latest[idx]; seen {
				idx = key
			}
			// Some servers send every call with index 0: a new id there is a
			// new call, not more of the last one.
			if call, ok := calls[idx]; ok && f.ID != "" && call.ID != "" && f.ID != call.ID {
				fresh := 1<<20 + len(order)
				if f.Index != nil {
					latest[*f.Index] = fresh
				} else {
					latest[0] = fresh
				}
				idx = fresh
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
	res.servedBy, res.stoodIn = end.ServedBy, end.StoodIn
	answered := a.Model
	if end.StoodIn != nil {
		answered = end.StoodIn.Model
	}
	Weigh(answered, end.TokenBytes)
	if res.thinkingFault == "" && len(order) == 0 && strings.TrimSpace(res.text) == "" {
		if name, ok := writtenToolCall(recent); ok {
			res.thinkingFault = fmt.Sprintf("you wrote the %q tool call inside your thinking, where Mr. Code cannot run it. Send it as a real tool call.", name)
		}
	}
	if a.OnReply != nil {
		end.Text, end.Calls, end.Took, end.Err = len(res.text), len(order), time.Since(began), res.readErr
		if end.Finish == "" {
			end.Finish = res.finish
		}
		end.Lost = end.Err == nil && (res.thinkingFault != "" || a.lostStep(res.text, order, calls))
		a.OnReply(end)
	}
	return res, nil
}

// handleContextLimit recovers when the provider hit a context limit by halving
// the budget. It returns the new budget and whether to retry.
func (a *Agent) handleContextLimit(model string, budgetBytes, sent int, finish string, readErr error) (int, bool) {
	if finish != "context_limit" && !modelContextError(readErr) {
		return budgetBytes, false
	}
	if budgetBytes <= 0 {
		// The model said what was sent is too much: less than that goes next.
		budgetBytes = sent
	}
	// It often says how much it holds: that much goes next, less a tenth.
	if said := weighed(model, roomSaid(readErr)/10*9*tokenBytes); said > 8192 && said < budgetBytes {
		budgetBytes = said * 2 // halved below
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
// reply is not usable: a tool call written as text, or a report the caller's
// check turns back. An empty fault means no fault.
func (a *Agent) detectFault(text string, order []int, servedBy string) (owner, fault string) {
	if len(order) == 0 {
		own := a.toolsNow()
		name, ok := writtenToolCall(text)
		if !ok {
			name, ok = markedToolCall(text, own)
		}
		if ok {
			who := a.Model
			if servedBy != "" {
				who += " (served by " + servedBy + ")"
			}
			owner = strings.TrimSpace(who) + ": the step came as text, not as a call."
			if own != nil && own.Lookup(name) == nil {
				var names []string
				for _, tool := range own.Specs() {
					names = append(names, tool.Name)
				}
				return owner, fmt.Sprintf("your reply ended with a call to %q written as text, and that is not a tool of yours in this work. Yours are: %s.", name, strings.Join(names, ", "))
			}
			return owner,
				fmt.Sprintf("your reply contained the %q tool call as text, so Mr. Code could not run it. Send it as a real tool call, not as words.", name)
		}
	}
	if len(order) == 0 && a.CheckResponse != nil {
		if err := a.CheckResponse(text); err != nil {
			return a.Model + ": its reply went back once more, for what it lacks.", err.Error()
		}
	}
	return "", ""
}

// lostStep reports a reply whose step cannot be used: empty, a call written
// as words, or a call whose input is not whole.
func (a *Agent) lostStep(text string, order []int, calls map[int]*provider.ToolCall) bool {
	if len(order) == 0 {
		_, written := writtenToolCall(text)
		_, marked := markedToolCall(text, a.toolsNow())
		return written || marked || strings.TrimSpace(text) == ""
	}
	return slices.ContainsFunc(order, func(i int) bool {
		input := strings.TrimSpace(string(calls[i].Arguments))
		return calls[i].Name == "" || input != "" && !json.Valid([]byte(input))
	})
}

// callMarkup finds the tool name in the call formats models write when a
// provider fails to turn them into a real call: DeepSeek's DSML and its older
// tokens, <invoke name=…>, Qwen's <tool_call> and <function=…>, Kimi's
// functions.name, gpt-oss's to=functions.name and Mistral's [TOOL_CALLS].
var callMarkup = regexp.MustCompile(`(?:<[^<>\n]{0,40}?invoke\s+name\s*=\s*["']?|<function\s*=\s*["']?|\bfunctions\.|<tool_call>\s*(?:\{\s*"name"\s*:\s*")?|\[TOOL_CALLS\]\s*\[?\s*\{?\s*(?:"name"\s*:\s*")?|tool▁sep｜>)([A-Za-z_][\w.-]*)`)

// callEnd is a reply whose last words close a call.
var callEnd = regexp.MustCompile(`</[^<>\n]{0,40}?(?:invoke|function|tool_call|tool_calls|function_calls)>\s*$`)

var inlineCode = regexp.MustCompile("`[^`\n]+`")
var fencedCode = regexp.MustCompile("(?s)```.*?(```|$)|`[^`\n]*`")

// markedToolCall says whether a reply holds one of this turn's own tools
// written in a model's call format, outside code shown as an example.
func markedToolCall(text string, tools *ToolRegistry) (string, bool) {
	if tools == nil {
		return "", false
	}
	text = fencedCode.ReplaceAllString(text, "")
	called := callMarkup.FindAllStringSubmatch(text, -1)
	for _, m := range called {
		if tools.Lookup(m[1]) != nil {
			return m[1], true
		}
	}
	// A reply that ends with a whole call is a step, not an answer, whoever's
	// tool it names.
	if len(called) > 0 && callEnd.MatchString(text) {
		return called[len(called)-1][1], true
	}
	return "", false
}

// notRunYet stands for a step that waited for something new. It is no repeat.
const notRunYet = "Not run: something new came in first. Take the step again if it is still needed."

// recoverWork builds the recovery note appended after a fault or context cut.
func (a *Agent) recoverWork(owner, problem string, lastProblem *string, recoveryAttempt *int) string {
	if a.OnRecovery != nil {
		a.OnRecovery(owner)
	}
	if problem != *lastProblem {
		*lastProblem, *recoveryAttempt = problem, 0
	}
	*recoveryAttempt++
	if *recoveryAttempt == 1 && !a.Drive {
		return "\n\n" + problem
	}
	if *recoveryAttempt == 1 {
		return fmt.Sprintf("\n\nNot done yet: %s%s", problem, a.whenStuck())
	}
	// The same gap again: how often is the fact that helps.
	return fmt.Sprintf("\n\nTry %d. Still open after your last step: %s%s", *recoveryAttempt, problem, a.whenStuck())
}

// whenStuck is what a role that does not lead does when a step cannot be mended.
func (a *Agent) whenStuck() string {
	if a.Drive {
		return "" // Its instructions say how the owner is asked.
	}
	return "\n- It cannot be done here: say what stops you."
}

// executeCalls runs every tool call, recording results into messages. It returns
// the number of calls actually executed and a stop error if a judge stop arrived.
func (a *Agent) executeCalls(ctx context.Context, messages []provider.Message, resultsStart int, assistantCalls []provider.ToolCall, attempted map[[sha256.Size]byte]string, signature [sha256.Size]byte, steer <-chan string, save func([]provider.Message) error, pictures *[]string, rejectedFile *string) (int, bool, bool, error) {
	var executed int
	ended, waits := false, false
	ran := false
	var outcomes strings.Builder
	var steps []*toolStep // begun and not ended
	defer func() {
		for _, step := range steps {
			step.wait()
		}
	}()
	next := 0 // the first call not begun
	single := a.oneThing(assistantCalls)
	for i, call := range assistantCalls {
		if i == next && (len(steer) > 0 || a.Yield != nil && a.Yield()) {
			for j := resultsStart + i; j < len(messages); j++ {
				messages[j].Content = notRunYet
			}
			if err := save(messages); err != nil {
				return executed, ended, waits, err
			}
			attempted = nil
			break
		}
		if err := ctx.Err(); err != nil {
			return executed, ended, waits, ctx.Err()
		}
		if i == next {
			steps = a.beginTogether(ctx, assistantCalls[i:])
			next += len(steps)
		}
		tr, toolErr, stopErr := a.endStep(steps[0])
		steps = steps[1:]
		content := tr.Content
		if toolErr != nil {
			content = "Tool error: " + toolErr.Error() + "\n" + content
		} else if tr.IsError {
			content = "Tool error: " + content
		} else if call.Name == "edit_file" || call.Name == "write_file" || call.Name == "run_command" {
			*rejectedFile = "" // A command can write the file too.
		}
		messages[resultsStart+i].Content = a.capResult(content) + single
		fmt.Fprintf(&outcomes, "%s: %s\n", call.Name, strings.TrimSpace(strings.ToValidUTF8(content[:min(len(content), 360)], "")))
		messages[resultsStart+i].Change = tr.Change
		messages[resultsStart+i].Execution, messages[resultsStart+i].Owner, messages[resultsStart+i].About = tr.Execution, tr.Owner, a.ofPlan(tr.About...)
		*pictures = append(*pictures, tr.Images...)
		ended = ended || tr.EndTurn
		waits = waits || tr.AwaitOwner
		ran = ran || !tr.NotRun
		if err := save(messages); err != nil {
			return executed, ended, waits, err
		}
		executed++
		if stopErr != nil {
			return executed, ended, waits, stopErr
		}
		if ended || waits {
			// Steps sent along with it were meant for after the move, or for
			// after the owner's answer: run here, they would be wrong.
			for j := resultsStart + i + 1; j < len(messages); j++ {
				messages[j].Content = "Not run: the step before it ended this turn. Send it again if it is still needed."
			}
			return executed, ended, waits, save(messages)
		}
	}
	if attempted != nil && ran {
		summary := outcomes.String()
		attempted[signature] = strings.ToValidUTF8(summary[:min(len(summary), 1600)], "")
	}
	return executed, ended, waits, nil
}

// oneAtATime is how many steps in a row may ask for one thing before it is said.
const oneAtATime = 5

// oneThing says so when step after step looked up or ran a single thing.
func (a *Agent) oneThing(calls []provider.ToolCall) string {
	var many struct {
		Commands []string
		Paths    []string
	}
	if len(calls) != 1 || !together[calls[0].Name] && calls[0].Name != "run_command" ||
		json.Unmarshal(calls[0].Arguments, &many) == nil && len(many.Commands)+len(many.Paths) > 1 {
		a.alone = 0
		return ""
	}
	if a.alone++; a.alone%oneAtATime != 0 {
		return ""
	}
	ways, has := "", a.toolsNow().tools
	if _, ok := has["batch_read"]; ok {
		ways += "batch_read with every path, "
	}
	if _, ok := has["run_command"]; ok {
		ways += "run_command with every command, "
	}
	return fmt.Sprintf("\n\n[Mr. Code] The last %d steps asked for one thing each. Ask for all you still need in one step: %sseveral calls together.", a.alone, ways)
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
// one has nearly filled the model's room: the last tenth is for the reply. The newest part stays
// word for word; the rest is folded into a summary message placed before it.
// Nothing is deleted: the saved conversation keeps every message. It returns
// nil when nothing needed summarizing or the summary could not be written,
// and the request then falls back to the newest messages that fit.
func (a *Agent) summarize(ctx context.Context, messages []provider.Message) []provider.Message {
	if a.ContextBytes <= 0 || a.Provider == nil {
		return nil
	}
	from := lastSummary(messages)
	whole := a.room(a.ContextBytes)
	// Copies that are no longer sent do not count.
	sent := stillTrue(messages, a.earlier)
	conversation := requestBytes(a.withOpened(messages, sent[lastSummary(sent):]))
	if len(a.Instructions)+conversation <= whole/10*9 || conversation < whole/2 {
		return nil
	}
	// Keep about a third of the room verbatim, cut where no tool result is
	// separated from its call.
	cut, size := -1, 0
	for i := len(messages) - 1; i > from+1; i-- {
		size += requestBytes(messages[i : i+1])
		if size > whole/3 && messages[i].Role != "tool" {
			cut = i
			break
		}
	}
	if cut < 0 {
		return nil
	}
	out, _ := a.fold(ctx, messages, from, cut, "", whole/2)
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

var errNoSummary = errors.New("the model went on with the work instead of summarizing; the conversation stays as it is")

// calledLine is a step written as the conversation to summarize shows one, or
// nearly so: a tool's name in brackets, with what goes to it.
var calledLine = regexp.MustCompile(`(?m)^\s*(?:\[(?:\w+ )?[a-z]+(?:_[a-z]+)*\]\s*\{|<\w+ [a-z]+(?:_[a-z]+)+\b[^>\n]*>)`)

// tookAStep reports words that are a step of the work, not a summary.
func tookAStep(said string) bool {
	said = strings.TrimSpace(fencedCode.ReplaceAllString(said, ""))
	return calledLine.MatchString(said) || callEnd.MatchString(said) || strings.Contains(said, "｜DSML｜") || strings.HasPrefix(said, "<") && callMarkup.MatchString(said)
}

// sayOnce asks the model once, with no tools, and returns its words, and
// whether it called a tool all the same.
func (a *Agent) sayOnce(ctx context.Context, messages []provider.Message) (string, bool, error) {
	stream, err := a.Provider.Stream(ctx, provider.Request{Model: a.Model, Messages: messages})
	if err != nil {
		return "", false, err
	}
	defer stream.Close()
	var said strings.Builder
	called := false
	for {
		event, err := stream.Next(ctx)
		if errors.Is(err, io.EOF) {
			return said.String(), called, nil
		}
		if err != nil {
			return "", false, err
		}
		said.WriteString(event.TextDelta)
		called = called || len(event.ToolCalls) > 0
	}
}

// fold writes the summary of messages[from:cut] and places it before cut.
func (a *Agent) fold(ctx context.Context, messages []provider.Message, from, cut int, words string, room int) ([]provider.Message, error) {
	// The part to fold in, each item shortened until the whole fits the
	// room. The owner's own words go in whole, and are shortened last: a wish
	// in the middle of a long message is a wish.
	var text string
	for step := 0; step < 11; step++ {
		item, whole := 4096>>step, true
		if step >= 5 {
			item, whole = 4096>>(step-5), false
		}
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
			if len(content) > item && !m.Summary && !(whole && who == "owner") {
				content = strings.ToValidUTF8(content[:item/2]+" … "+content[len(content)-item/2:], "")
			}
			fmt.Fprintf(&b, "[%s] %s\n", who, strings.ToValidUTF8(content, ""))
			for _, call := range m.ToolCalls {
				args := string(call.Arguments)
				if len(args) > 300 {
					args = strings.ToValidUTF8(args[:300], "") + "…"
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
	defer a.spendTurn(ctx)()
	if a.SpendOK != nil {
		if err := a.SpendOK(); err != nil {
			return nil, err
		}
	}
	ask := []provider.Message{{Role: "system", Content: prompt}, {Role: "user", Content: text}}
	var summary string
	for tries := 0; ; tries++ {
		said, called, err := a.sayOnce(ctx, ask)
		if err != nil {
			return nil, err
		}
		if summary = strings.TrimSpace(said); summary == "" && !called {
			return nil, errors.New("the model sent no summary")
		}
		if !called && !tookAStep(summary) {
			break
		}
		// It went on with the work instead. Kept as a summary, that would be
		// all the model remembers; without one, the older memory stays.
		if tries == 2 {
			return nil, errNoSummary
		}
		ask = append(ask[:2:2], provider.Message{Role: "assistant", Content: cmp.Or(summary, "(a tool call)")}, provider.Message{Role: "user", Content: "That was a step of the work, and nothing ran. Write only the summary asked for."})
	}
	saved := ""
	if a.Checkpoint != nil { // only the main talk is saved and searched
		saved = " Every earlier message is saved; search_conversation finds the exact words."
	}
	note := provider.Message{Role: "user", Note: true, Summary: true, Content: NotePrefix + "Summary of the conversation before this point." + saved + "\n\n" + summary}
	out := append(append(append([]provider.Message(nil), messages[:cut]...), note), messages[cut:]...)
	if a.OnSummary != nil {
		a.OnSummary(cut - from)
	}
	return out, nil
}

// share is how much of a model's room one result may take: with a quarter each,
// a few fit beside the conversation. 0 is a model whose room nobody knows.
func share(room int) int {
	if room <= 0 {
		return 64 << 10
	}
	return room / 4
}

func (a *Agent) resultRoom() int {
	if Limits.ToolResultKB > 0 {
		return Limits.ToolResultKB << 10
	}
	return share(a.room(a.ContextBytes))
}

type roomKey struct{}

// WithRoom gives the tools called with it the model's room.
func WithRoom(ctx context.Context, result int) context.Context {
	return context.WithValue(ctx, roomKey{}, result)
}

// ForModel is WithRoom for a model whose whole room is room bytes.
func ForModel(ctx context.Context, room int) context.Context { return WithRoom(ctx, share(room)) }

// ResultRoom is how many bytes a tool may answer with: the owner's own number
// of KB, or what the model asking has room for.
func ResultRoom(ctx context.Context, ownKB int) int {
	if ownKB > 0 {
		return ownKB << 10
	}
	if room, ok := ctx.Value(roomKey{}).(int); ok {
		return room
	}
	return share(0)
}

// capResult keeps a tool result small when it is made: a longer one is saved
// whole to a file, and the conversation keeps its start, its end and where the
// rest is. Reading that file is paged, so it can never loop.
func (a *Agent) capResult(content string) string { return a.Shorten(content, a.resultRoom()) }

// Shorten keeps the start and end of long content and saves the whole with Spill.
func (a *Agent) Shorten(content string, resultBytes int) string {
	if len(content) <= resultBytes {
		return content
	}
	head, tail := content[:resultBytes*3/4], content[len(content)-resultBytes/4:]
	where := "it was not saved"
	if a.Spill != nil {
		if path, err := a.Spill(content); err == nil {
			where = "more of it is in " + path + "; read it in parts with read_file offset/limit"
		}
	}
	return strings.ToValidUTF8(head, "") + fmt.Sprintf("\n[… %d bytes left out here; %s …]\n", len(content)-len(head)-len(tail), where) + strings.ToValidUTF8(tail, "")
}

// awaitNote asks for the words the owner needs when a question is still open.
const awaitNote = "The owner has not answered your question yet. Say in one or two plain sentences what you need from them and what it is for. Nothing else runs until they answer."

// NotePrefix opens every message Mr. Code itself sends the model.
const NotePrefix = "[Mr. Code] "

// withNote adds Mr. Code's message for this round. The one it sent before is
// replaced while it is still the last message (nothing answered it), so notes
// never pile up; any other note, such as a command that ended, stays.
func withNote(messages []provider.Message, note, board, sent string) []provider.Message {
	if last := len(messages) - 1; last >= 0 && sent != "" && messages[last].Note && messages[last].Content == sent && len(messages[last].Images) == 0 {
		// Replacing the last note must never drop the board it carried.
		if board = strings.TrimSpace(board); board != "" && !strings.Contains(note, board) {
			note = board + "\n\n" + note
		}
		messages[last].Content, messages[last].Passing = NotePrefix+note, true
		return messages
	}
	// The model must never take Mr. Code's message for the owner's words.
	return append(messages, provider.Message{Role: "user", Content: NotePrefix + note, Note: true, Passing: true})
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
	a.earlier = len(history)
	messages, err := a.prepareMessages(ctx, history, userText, save)
	if err != nil {
		return result, err
	}
	var previousProgress, progressSent, boardSent, noteSent string
	var attempted map[[sha256.Size]byte]string
	managed := a.Drive || a.CheckResponse != nil
	var lastProblem, rejectedFile string
	recoveryAttempt := 0
	learned := false
	if room := LearnedRoom(a.Model); room > 0 && (a.ContextBytes <= 0 || a.ContextBytes == room) {
		a.ContextBytes, learned = room, true
	}
	budgetBytes, ownRoom := a.ContextBytes, a.ContextBytes
	if learned {
		ownRoom = 0
	}
	defer func() { a.ContextBytes = ownRoom }()
	// serving is the model that answers now, a backup or its own, and the room
	// declared for it; refused is what one that said it was full may carry.
	type served struct {
		model string
		room  int
	}
	serving := func() served {
		if backed, ok := a.Provider.(interface {
			Room(string, int) (string, int)
		}); ok {
			model, room := backed.Room(a.Model, ownRoom)
			return served{model, room}
		}
		return served{a.Model, ownRoom}
	}
	refused := map[served]int{}
	correctionNote := ""
	var networkRetries int
	var lastRound string
	sameRounds := 0
	known := make(map[[sha256.Size]byte]bool)
	// awaiting: a question to the owner is open, so the next words end the turn.
	awaiting := false
	// stopped counts replies in a row that took no step.
	stopped := 0
	// cuts and empties count replies cut off in the middle, and empty ones, in
	// a row; each is a paid call.
	cuts, empties := 0, 0
	// begun is the answer so far, when its last reply was cut at the model's
	// output limit and the next one goes on from there.
	begun := ""
	// closing: the work is proven and the model is reporting on the whole.
	closing := false
	// answering: the owner wrote while the end was being prepared.
	answering := false
	for {
		if err := ctx.Err(); err != nil {
			result.Messages = messages
			return result, err
		}
		if Limits.SameStepPause > 0 && recoveryAttempt >= Limits.SameStepPause {
			return a.pausedTurn(result, messages, save, recoveryAttempt, lastProblem)
		}
		if a.Yield != nil && a.Yield() {
			result.Messages, result.Yielded = messages, true
			return result, nil
		}
		if len(a.Steer) > 0 {
			attempted, begun, awaiting, stopped = nil, "", false, 0
			// The owner may take a message back meanwhile: never wait for one.
			for taking := true; taking; {
				select {
				case text := <-a.Steer:
					var about []string
					if a.About != nil {
						about = a.ofPlan(a.About(text)...)
					}
					messages = append(messages, provider.Message{Role: "user", Content: text, Note: strings.HasPrefix(text, NotePrefix), About: about})
					if a.OnSteer != nil {
						a.OnSteer(text)
					}
				default:
					taking = false
				}
			}
			if err := save(messages); err != nil {
				result.Messages = messages
				return result, err
			}
		}
		if closing && a.Reopened != nil && a.Reopened() {
			closing = false
		}
		progress := ""
		if a.Progress != nil && !closing {
			var pending bool
			progress, pending, err = a.Progress(ctx, messages)
			if err != nil {
				result.Messages = messages
				return result, err
			}
			// The owner wrote while Mr. Code's own check ran: their words go first.
			if len(a.Steer) > 0 {
				continue
			}
			if a.Drive && !pending && !answering {
				if a.Closing != nil {
					if correctionNote, answering = a.Closing(ctx); answering {
						continue
					}
				}
				if a.Closing == nil || correctionNote == "" {
					result.Messages = messages
					return result, ctx.Err()
				}
				closing, awaiting, stopped = true, false, 0
				lastProblem, recoveryAttempt = "", 0
			}
		}
		// The instructions never change between rounds. What Mr. Code has to
		// tell the model this round (the board when it changed, a correction)
		// is one message that stays in the conversation, so the model keeps
		// what it was told and the provider can reuse its cache.
		note := ""
		if progress != "" && progress != progressSent {
			note, progressSent = strings.TrimSpace(progress), progress
			if a.Shorter != nil {
				note = a.Shorter(note, messages)
			}
			boardSent = note
		}
		if correction := strings.TrimSpace(correctionNote); correction != "" {
			note = strings.TrimSpace(note + "\n\n" + correction)
		}
		correctionNote = ""
		if note != "" {
			messages = withNote(messages, note, boardSent, noteSent)
			noteSent = messages[len(messages)-1].Content
			if a.Part != nil {
				messages[len(messages)-1].Part = strings.Join(a.ofPlan(a.Part()), "")
			}
			if err := save(messages); err != nil {
				result.Messages = messages
				return result, err
			}
		}
		// A backup model that goes on may have less room, or more.
		now := serving()
		room := LearnedRoom(now.model)
		if now.room > 0 {
			room = weighed(now.model, now.room)
		}
		if most := refused[now]; most > 0 && (room <= 0 || most < room) {
			room = most
		}
		a.ContextBytes, budgetBytes = room, room
		declared := 0
		if ownRoom > 0 {
			declared = a.ContextBytes
		}
		if err := a.lockFits(declared); err != nil {
			result.Messages = messages
			return result, err
		}
		if summarized := a.summarize(ctx, messages); summarized != nil {
			if lastSummary(summarized) <= a.earlier {
				a.earlier += len(summarized) - len(messages)
			}
			messages = summarized
			if err := save(messages); err != nil {
				result.Messages = messages
				return result, err
			}
		}
		if a.OnResponse != nil {
			a.OnResponse()
		}

		landed := a.spendTurn(ctx)
		if a.SpendOK != nil {
			if err := a.SpendOK(); err != nil {
				landed()
				return a.pauseFor(result, messages, save, err.Error(), "")
			}
		}
		res, serr := a.streamRound(ctx, messages, a.Instructions, budgetBytes, progressSent)
		landed()
		if serr != nil {
			result.Messages = messages
			return result, serr
		}
		text, calls, order := res.text, res.calls, res.order
		finish, replay, readErr := res.finish, res.replay, res.readErr
		if res.images && refusesImages(readErr) {
			reason, _, _ := strings.Cut(readErr.Error(), "\n")
			if imageFault.MatchString(strings.ToLower(readErr.Error())) {
				messages = withoutLastImage(messages, reason)
				if err := save(messages); err != nil {
					result.Messages = messages
					return result, err
				}
				if a.OnRecovery != nil {
					a.OnRecovery("The picture was refused (" + reason + "); going on without it.")
				}
				continue
			}
			a.TextOnly.Store(a.Model, true)
			if a.OnRecovery != nil {
				a.OnRecovery(a.Model + " did not take the image (" + reason + "); asking again without it. Choose a model that reads images with /model.")
			}
			continue
		}
		if readErr == nil {
			// Retries count one stretch of trouble, not the whole turn.
			networkRetries = 0
			if finish != "length" {
				cuts = 0
			}
			if strings.TrimSpace(text) != "" || len(order) > 0 {
				empties = 0
			}
		}

		if readErr == nil && res.thinkingFault != "" {
			messages = withRejected(messages, text)
			correctionNote = a.recoverWork("The model got lost in its own thinking; asking again.", res.thinkingFault, &lastProblem, &recoveryAttempt)
			continue
		}

		if readErr == nil && strings.TrimSpace(text) == "" && len(order) == 0 &&
			(finish == "" || finish == "stop" || finish == "tool_calls") {
			readErr = ErrEmptyModelReply
		}
		if readErr != nil || finish == "context_limit" {
			sent := len(a.Instructions) + a.toolBytes() + requestBytes(messages[lastSummary(messages):])
			// A backup may have come in during the request: it refused, not the
			// one the budget was for.
			by := serving()
			if res.stoodIn != nil {
				by = served{res.stoodIn.Model, res.stoodIn.Room}
			}
			if by != now {
				now, budgetBytes = by, 0
			}
			newBudget, retry := a.handleContextLimit(now.model, budgetBytes, sent, finish, readErr)
			// With the plan alone past what is left, shortening the rest again
			// changes nothing.
			if retry && (a.Lock == "" || budgetBytes <= 0 || budgetBytes > len(a.Instructions)) {
				refused[now] = newBudget
				LearnRoom(now.model, newBudget)
				if OnLearned != nil {
					OnLearned(now.model, newBudget)
				}
				continue
			}
			if finish == "context_limit" || modelContextError(readErr) {
				result.Messages = messages
				if a.Lock != "" {
					return result, &LockRoom{Model: a.Model, Size: len(a.Instructions), Refused: true}
				}
				return result, ErrModelContext
			}
			if readErr != nil {
				emptyReply := errors.Is(readErr, ErrEmptyModelReply)
				var busy *provider.Busy
				isBusy := errors.As(readErr, &busy)
				if emptyReply {
					if empties++; !managed && Limits.SameStepPause > 0 && empties > 3*Limits.SameStepPause {
						return a.pausedTurn(result, messages, save, empties, "the model sent an empty reply")
					}
				}
				if emptyReply && managed && ctx.Err() == nil {
					// During work an empty reply is a step to ask for again,
					// in every role, never the end of the work.
					correctionNote = a.recoverWork("The model sent an empty reply; asking again.", "Your last reply was empty. Continue with the next step: a tool call, or your answer.", &lastProblem, &recoveryAttempt)
					continue
				}
				// A busy provider or a dropped connection is waited for and
				// picked up again, in chat and in work alike, until the owner
				// presses Esc or the network_retries setting runs out.
				if !retryableStreamErr(readErr) || Limits.NetworkRetries > 0 && networkRetries >= Limits.NetworkRetries || ctx.Err() != nil {
					result.Messages = messages
					return result, fmt.Errorf("read model stream: %w", readErr)
				}
				if a.OnReset != nil && strings.TrimSpace(text) != "" {
					a.OnReset()
				}
				if isBusy && busy.Next {
					// Another model is ready: the same step, with no wait.
					networkRetries = 0
					continue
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
				select {
				case <-a.RetryNow:
				default:
				}
				if a.OnRetry != nil {
					a.OnRetry(reason, networkRetries+1)
				}
				networkRetries++
				select {
				case <-time.After(delay):
				case <-a.RetryNow:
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
				if cuts++; Limits.SameStepPause > 0 && cuts > 3*Limits.SameStepPause {
					return a.pausedTurn(result, messages, save, cuts, "the reply was cut off at the model's output limit")
				}
			} else {
				messages = withRejected(messages, text)
				correctionNote = a.recoverWork("The reply was cut off at the model's output limit; asking for a shorter step.", "The provider cut off the response at its output limit. Send one short tool call, or a short answer.", &lastProblem, &recoveryAttempt)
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

		owner, fault := a.detectFault(text, order, res.servedBy)
		if fault != "" {
			messages = withRejected(messages, text)
			correctionNote = a.recoverWork(owner, fault, &lastProblem, &recoveryAttempt)
			continue
		}
		needsOwner := a.Drive && strings.HasPrefix(strings.TrimSpace(text), "NEEDS_OWNER:")
		if awaiting {
			if strings.TrimSpace(text) == "" {
				messages = withRejected(messages, text)
				correctionNote = a.recoverWork("Your answer is needed first.", awaitNote, &lastProblem, &recoveryAttempt)
				continue
			}
			needsOwner = true
		}
		if a.Drive && len(order) == 0 && !needsOwner && rejectedFile != "" {
			messages = withRejected(messages, text)
			correctionNote = a.recoverWork("The file change still needs a correction.", rejectedFile, &lastProblem, &recoveryAttempt)
			continue
		}
		if len(order) == 0 || needsOwner {
			if a.Drive && !needsOwner && !closing && a.Progress != nil {
				answering = false
				_, pending, err := a.Progress(ctx, messages)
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
						if _, pending, err = a.Progress(ctx, messages); err != nil {
							result.Messages = messages
							return result, err
						}
						if !pending {
							if a.Closing != nil {
								continue
							}
							result.AssistantText = answer
							return result, nil
						}
						if moved {
							// The check passed: the next round carries what
							// Mr. Code ran, and the board the task now in hand.
							correctionNote = report
							continue
						}
					}
					// It was asked twice for a step or a plain question and
					// still only talks: that is for the owner, so the work waits.
					if stopped++; stopped > 2 {
						result.Messages, result.NeedsOwner, result.AssistantText = messages, true, answer
						return result, nil
					}
					correctionNote = a.recoverWork("The plan is not proven yet; continuing.", cmp.Or(report, "The task is not proven yet."), &lastProblem, &recoveryAttempt)
					continue
				}
				if a.Closing != nil {
					messages = append(messages, provider.Message{Role: "assistant", Content: text, Replay: replay})
					if err := save(messages); err != nil {
						return result, err
					}
					begun = ""
					continue
				}
			}
			messages = append(messages, provider.Message{Role: "assistant", Content: text, Replay: replay})
			if err := save(messages); err != nil {
				result.Messages = messages
				return result, err
			}
			if closing && !needsOwner && a.Report != nil {
				if first := a.Report(ctx); first != "" {
					correctionNote, begun = first, ""
					continue
				}
			}
			result.Reported = closing
			result.NeedsOwner, result.AssistantText = needsOwner, begun+text
			return result, nil
		}
		assistantCalls := make([]provider.ToolCall, 0, len(order))
		for _, idx := range order {
			c := calls[idx]
			if len(bytes.TrimSpace(c.Arguments)) == 0 {
				c.Arguments = json.RawMessage("{}")
			}
			if tool := a.toolsNow().Lookup(c.Name); tool != nil {
				c.Arguments = asDeclared(tool.Spec(), c.Arguments)
			}
			if c.ID == "" || c.Name == "" || !json.Valid(c.Arguments) {
				// Asked again, in chat as in work.
				correctionNote = a.recoverWork("A step arrived incomplete; asking again.", fmt.Sprintf("The call at position %d was incomplete. Use a declared tool and send a complete JSON object.", idx+1), &lastProblem, &recoveryAttempt)
				break
			}
			if err := ValidateFileCall(c.Name, c.Arguments); err != nil {
				rejectedFile = err.Error()
				correctionNote = a.recoverWork("The file change was incomplete. Asking again.", rejectedFile, &lastProblem, &recoveryAttempt)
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
				fmt.Fprintf(&batch, "%s:%s\n", call.Name, sameStep(call))
			}
			if attempted == nil || previousProgress != progress {
				attempted = make(map[[sha256.Size]byte]string)
				previousProgress = progress
			}
			signature = sha256.Sum256([]byte(batch.String()))
			if lastOutcome, seen := attempted[signature]; seen {
				messages = withRejected(messages, text)
				correctionNote = a.recoverWork("The same steps were repeated with no change; asking for a different step.", "The same tool actions were already run and nothing has changed since.", &lastProblem, &recoveryAttempt)
				correctionNote += "\nTheir last results: " + lastOutcome
				continue
			}
		}
		begun, stopped = "", 0
		messages = append(messages, provider.Message{Role: "assistant", Content: text, ToolCalls: assistantCalls, Replay: replay})
		resultsStart := len(messages)
		for _, call := range assistantCalls {
			messages = append(messages, provider.Message{Role: "tool", ToolCallID: call.ID, Content: "Interrupted before a result was recorded. Outcome unknown. Inspect current project state before trying again."})
		}
		if err := save(messages); err != nil {
			result.Messages = messages
			return result, err
		}
		var pictures []string
		executed, ended, waits, err := a.executeCalls(ctx, messages, resultsStart, assistantCalls, attempted, signature, a.Steer, save, &pictures, &rejectedFile)
		awaiting = waits
		if err == nil && len(pictures) > 0 {
			// Every result of the round comes first; providers take no
			// picture inside one.
			messages = append(messages, provider.Message{Role: "user", Note: true, Images: pictures, Content: NotePrefix + "The pictures the step above brought back. Look at them as the person who will use it."})
			err = save(messages)
		}
		if fits := a.fitsNow(messages, assistantCalls); err == nil && fits != "" {
			messages = append(messages, provider.Message{Role: "user", Note: true, Content: NotePrefix + fits})
			err = save(messages)
		}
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
			fmt.Fprintf(&round, "%s %s\n", call.Name, sameStep(call))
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
		if round.String() == lastRound && messages[resultsStart].Content != notRunYet {
			sameRounds++
		} else {
			lastRound, sameRounds = round.String(), 1
		}
		// The model is told first and takes another way; the owner is asked
		// only when that changed nothing.
		if Limits.SameStepPause > 0 && sameRounds == Limits.SameStepPause {
			messages = append(messages, provider.Message{Role: "user", Note: true, Content: NotePrefix + fmt.Sprintf(sameStepNote, sameRounds)})
			if err := save(messages); err != nil {
				result.Messages = messages
				return result, err
			}
		} else if Limits.SameStepPause > 0 && sameRounds >= 2*Limits.SameStepPause {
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
	if tool := a.toolsNow().Lookup(call.Name); tool != nil {
		call.Arguments = asDeclared(tool.Spec(), call.Arguments)
	}
	if err := ValidateFileCall(call.Name, call.Arguments); err != nil {
		return ToolResult{}, err
	}
	result, toolErr, stopErr := a.executeTool(ctx, call)
	if stopErr != nil {
		return result, stopErr
	}
	return result, toolErr
}

func (a *Agent) executeTool(ctx context.Context, call provider.ToolCall) (ToolResult, error, error) {
	return a.endStep(a.beginStep(ctx, call))
}

// together are the tools that only look: those asked for side by side run at
// the same time. Every other step waits for the one before it.
var together = map[string]bool{"read_file": true, "batch_read": true, "list_files": true, "search_files": true, "find_files": true,
	"project_map": true, "code_navigation": true, "library_docs": true, "web_fetch": true, "web_search": true}

// toolStep is one tool call on its way. What comes before it and after it is
// done in order, one step at a time; only the tool itself runs beside others.
type toolStep struct {
	ctx    context.Context
	call   provider.ToolCall
	result ToolResult
	err    error
	tool   Tool
	done   chan struct{}
}

func (s *toolStep) wait() { <-s.done }

// beginTogether begins the first of calls, and with it those after it that may
// run beside it.
func (a *Agent) beginTogether(ctx context.Context, calls []provider.ToolCall) []*toolStep {
	steps := []*toolStep{a.beginStep(ctx, calls[0])}
	for _, call := range calls[1:] {
		if !together[calls[0].Name] || !together[call.Name] {
			break
		}
		steps = append(steps, a.beginStep(ctx, call))
	}
	return steps
}

func (a *Agent) beginStep(ctx context.Context, call provider.ToolCall) *toolStep {
	step := &toolStep{done: make(chan struct{})}
	var result ToolResult
	var toolErr error
	if call.Name == callServerTool {
		call, toolErr = a.serverCall(call)
	}
	if a.OnToolCall != nil {
		a.OnToolCall(call)
	}
	tools := a.toolsNow()
	tool, ok := tools.tools[call.Name]
	if toolErr != nil {
	} else if call.Name == findServerTools && a.Connected != nil {
		result, toolErr = a.findInServers(call.Arguments)
	} else if closed, shut := a.Closed[call.Name]; !ok && shut {
		toolErr = errors.New(closed.Why)
	} else if !ok {
		var names []string
		for _, spec := range tools.Specs() {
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
			ctx = WithRoom(ctx, a.resultRoom())
			step.tool = tool
		}
	}
	step.ctx, step.call, step.result, step.err = ctx, call, result, toolErr
	go func() {
		defer close(step.done)
		if step.tool != nil {
			step.result, step.err = tool.Call(ctx, call.Arguments)
			step.result.Content += notTaken(tool.Spec(), call.Arguments)
		}
	}()
	return step
}

func (a *Agent) endStep(step *toolStep) (ToolResult, error, error) {
	step.wait()
	ctx, call, result, toolErr := step.ctx, step.call, step.result, step.err
	var stopErr error
	if step.tool != nil && a.AfterTool != nil {
		stopErr = a.AfterTool(ctx, call, &result)
		if stopErr != nil {
			toolErr = errors.Join(toolErr, stopErr)
			if result.Execution != nil {
				for _, run := range []*provider.Execution{result.Execution, result.Execution.Check} {
					if run != nil && run.Status == "passed" {
						run.Status = "unverified"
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
			record := execution
			if execution.Check != nil {
				record = *execution.Check
				record.Plan = a.PlanID
			}
			if record.Status != "passed" && record.Said == "" {
				record.Said = result.Content
			}
			if err := a.RecordExecution(record); err != nil {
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

// writtenToolCall names the tool of a call written as plain text:
// `!function_call:{"call": "name", ...}`, a fenced json block with "name" and
// "arguments", or that object alone.
func writtenToolCall(text string) (string, bool) {
	// Shown as code, a call is talk about one.
	t := strings.TrimSpace(inlineCode.ReplaceAllString(text, ""))
	if t == "" {
		return "", false
	}
	for _, marker := range []string{"!function_call:", "function_call:", "<|tool_call|>"} {
		at := strings.Index(t, marker)
		// It starts a line when it is a call; inside a sentence it is only
		// talk about one.
		if at > 0 && t[at-1] != '\n' && (t[at-1] != '!' || marker != "function_call:") {
			at = -1
		}
		if at >= 0 {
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
			if marker == "function_call:" {
				continue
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
	// A file that has a "name" (package.json, a manifest) is not a call: a
	// call names its arguments too.
	call := func() (string, bool) {
		switch {
		case probe.Call != "":
			return probe.Call, true
		case probe.Name != "" && len(probe.Arguments) > 0:
			return probe.Name, true
		}
		return "", false
	}
	if json.Unmarshal([]byte(t), &probe) == nil {
		return call()
	}
	// The same object inside a fenced block, with little else around it: a
	// reply that explains something and shows an example is an answer.
	for _, fence := range []string{"```json", "```"} {
		at := strings.Index(t, fence)
		if at < 0 {
			continue
		}
		body := strings.TrimPrefix(t[at+len(fence):], "\n")
		after := ""
		if end := strings.Index(body, "```"); end >= 0 {
			body, after = body[:end], body[end+3:]
		}
		if len(strings.TrimSpace(t[:at]))+len(strings.TrimSpace(after)) > 300 {
			return "", false
		}
		probe.Name, probe.Call, probe.Arguments = "", "", nil
		if json.Unmarshal([]byte(strings.TrimSpace(body)), &probe) == nil {
			return call()
		}
	}
	return "", false
}

// toolBytes is what the tools' own descriptions take of every request.
func (a *Agent) toolBytes() int {
	size := 0
	if a.Tools != nil {
		for _, spec := range a.toolsSent() {
			size += specSize(spec)
		}
	}
	return size
}

// room is what the tools leave of the model's room. In a small model they
// never take more than half.
func (a *Agent) room(bytes int) int { return max(bytes-a.toolBytes(), bytes/2) }

// requestBytes is the size of the message text actually sent to the model.
func requestBytes(messages []provider.Message) int { return provider.Size(messages) }

// offloadOversized saves the largest tool results of a request to files, with a
// pointer in their place, until it fits. It works on a copy; the instructions
// and the owner's messages are never touched.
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

func (a *Agent) spendTurn(ctx context.Context) func() {
	if a.SpendTurn == nil {
		return func() {}
	}
	return a.SpendTurn(ctx)
}

// sameStep is what a call does, however it is written: a command's name for
// the owner does not make it another step.
func sameStep(call provider.ToolCall) []byte {
	var arguments any
	decoder := json.NewDecoder(bytes.NewReader(call.Arguments))
	decoder.UseNumber()
	if decoder.Decode(&arguments) != nil {
		return call.Arguments
	}
	if fields, ok := arguments.(map[string]any); ok && call.Name == "run_command" {
		delete(fields, "description")
	}
	normalized, _ := json.Marshal(arguments)
	return normalized
}
