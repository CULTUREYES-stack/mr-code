package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrTransient marks a provider failure that is safe to retry (a stalled or
// dropped stream), as opposed to an auth/usage error that should surface.
var ErrTransient = errors.New("transient provider stream failure")

// Busy is a provider saying "not now": too many requests, overloaded, or a
// server error. The same request goes again after Wait (zero when the
// provider gave no time).
type Busy struct {
	Wait time.Duration
	// Shared says the provider's one allowance for all its free models is
	// used up, not only this model's.
	Shared bool
	// Next says another model is ready: the same step goes on at once.
	Next bool
	Err  error
}

func (e *Busy) Error() string   { return e.Err.Error() }
func (e *Busy) Unwrap() []error { return []error{ErrTransient, e.Err} }

// Out says a model cannot go on here, and waiting a little changes nothing: no
// credit, a refused key, a model that is not offered. Why follows its name.
type Out struct {
	Why string
	// Request: the request itself may be the reason, so the model rests a
	// little only.
	Request bool
	Err     error
}

func (e *Out) Error() string { return e.Err.Error() }
func (e *Out) Unwrap() error { return e.Err }

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Execution  *Execution `json:"execution,omitempty"`
	// Change is the lines a step changed, for the screen; never sent.
	Change string  `json:"change,omitempty"`
	Replay *Replay `json:"replay,omitempty"`
	// Note marks Mr. Code's own message to the model (the proof board, the
	// current task, a correction), sent as a user turn. It is not the owner's.
	Note bool `json:"note,omitempty"`
	// Passing marks a note that held for its turn only: the board, a
	// correction. It stays saved, and later turns do not send it.
	Passing bool `json:"passing,omitempty"`
	// Rejected marks a reply Mr. Code turned back. The model sees it; the
	// owner's transcript does not show it as an answer.
	Rejected bool `json:"rejected,omitempty"`
	// Summary marks Mr. Code's running summary of everything before it. A
	// request starts from the newest summary; the messages before it stay
	// saved and searchable.
	Summary bool `json:"summary,omitempty"`
	// Part names the task the work was on from this note on.
	Part string `json:"part,omitempty"`
	// Owner marks a step's result that carries the owner's own words.
	Owner bool `json:"owner,omitempty"`
	// About names the tasks this answer is about when it is not the task at
	// hand, AboutAll when it serves every one: it is there when its task is.
	About []string `json:"about,omitempty"`
	// Images are files the owner attached to this message; saved chats keep
	// the paths, and each request reads the bytes.
	Images []string `json:"images,omitempty"`
	// At is when the message was first saved, shown beside it on screen.
	// Providers never send it.
	At time.Time `json:"at,omitzero"`
}

// ImageData reads an attached image for a request: its media type and its
// bytes in base64.
func ImageData(path string) (string, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	media := http.DetectContentType(data)
	if !strings.HasPrefix(media, "image/") {
		return "", "", fmt.Errorf("%s is not an image", filepath.Base(path))
	}
	return media, base64.StdEncoding.EncodeToString(data), nil
}

// Replay preserves provider-native output items for the same model connection.
type Replay struct {
	Scope string            `json:"scope"`
	Items []json.RawMessage `json:"items"`
	// Beside says the items are the model's thinking, which goes with the
	// message; without it they stand in place of the message.
	Beside bool `json:"beside,omitempty"`
}

type Execution struct {
	At           string `json:"at,omitempty"`
	Command      string `json:"command"`
	Status       string `json:"status"`
	ExitCode     *int   `json:"exit_code,omitempty"`
	Workspace    string `json:"workspace,omitempty"`
	Plan         string `json:"plan,omitempty"`
	Task         string `json:"task,omitempty"`
	ProofVersion int    `json:"proof_version,omitempty"`
	// By says who ran a plan's check: the model (empty), Mr. Code when the
	// model said it was done ("mrcode"), a re-check next to a task that just
	// passed ("neighbour"), the final proof ("final"), or the owner ("owner").
	By string `json:"by,omitempty"`
	// Seconds is how long it ran.
	Seconds int `json:"seconds,omitempty"`
	// Said is the end of what a check that did not pass printed.
	Said string `json:"said,omitempty"`
	// Check is the task's own check when it ran as one of several commands:
	// the receipt is its own, not the group's.
	Check *Execution `json:"-"`
}

type ToolCall struct {
	Index     *int            `json:"-"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
	// Role and Model say which member of the team made the call; empty for Main.
	Role  string `json:"-"`
	Model string `json:"-"`
}

type ToolSpec struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"`
}

type Request struct {
	Model     string
	SessionID string
	Messages  []Message
	Tools     []ToolSpec
	// Effort is how hard this model is asked to think, one of the levels its
	// provider lists. The owner's own level goes before it; empty sends none.
	Effort string
}

// DeepSeekTrailer starts an internal classification suffix occasionally sent as text.
const DeepSeekTrailer = "<ds_safety>"

type Event struct {
	TextDelta string
	// ThinkingDelta is the model's reasoning text, where the provider shares
	// it. It is never sent back as the answer: see Replay.
	ThinkingDelta string
	ToolCalls     []ToolCall
	FinishReason  string
	Usage         *Usage
	Replay        *Replay
	// ServedBy is the company that ran the model, when a router says so.
	ServedBy string
	// Model is the model or revision the reply itself names.
	Model string
	// StoodIn is the owner's backup that answered in place of the model asked.
	StoodIn *Backup
}

type Usage struct {
	PromptTokens     int      `json:"prompt_tokens"`
	CompletionTokens int      `json:"completion_tokens"`
	CachedTokens     int      `json:"-"`
	CacheWriteTokens int      `json:"-"`
	Cost             *float64 `json:"cost,omitempty"`
}

type heardKey struct{}

// WithHeard tells a stream to call heard for every line the provider sends,
// a keep-alive included, so a wait is never taken for silence.
func WithHeard(ctx context.Context, heard func()) context.Context {
	return context.WithValue(ctx, heardKey{}, heard)
}

// Heard is the call WithHeard set, or nil.
func Heard(ctx context.Context) func() {
	heard, _ := ctx.Value(heardKey{}).(func())
	return heard
}

type Stream interface {
	Next(context.Context) (Event, error)
	Close() error
}
type Provider interface {
	Stream(context.Context, Request) (Stream, error)
}

// AboutAll marks an answer that serves whatever task is at hand.
const AboutAll = "*"
