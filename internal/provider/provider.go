package provider

import (
	"context"
	"encoding/json"
	"errors"
)

// ErrTransient marks a provider failure that is safe to retry (a stalled or
// dropped stream), as opposed to an auth/usage error that should surface.
var ErrTransient = errors.New("transient provider stream failure")

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Execution  *Execution `json:"execution,omitempty"`
	Replay     *Replay    `json:"replay,omitempty"`
}

// Replay preserves provider-native output items for the same model connection.
type Replay struct {
	Scope string            `json:"scope"`
	Items []json.RawMessage `json:"items"`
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
}

type ToolCall struct {
	Index     *int            `json:"-"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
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
	// WaitForModel leaves provider waits under the caller's cancellation.
	WaitForModel bool
}

// DeepSeekTrailer starts an internal classification suffix occasionally sent as text.
const DeepSeekTrailer = "<ds_safety>"

type Event struct {
	TextDelta    string
	ToolCalls    []ToolCall
	FinishReason string
	Usage        *Usage
	Replay       *Replay
}

type Usage struct {
	PromptTokens     int      `json:"prompt_tokens"`
	CompletionTokens int      `json:"completion_tokens"`
	CachedTokens     int      `json:"-"`
	CacheWriteTokens int      `json:"-"`
	Cost             *float64 `json:"cost,omitempty"`
}

type Stream interface {
	Next(context.Context) (Event, error)
	Close() error
}
type Provider interface {
	Stream(context.Context, Request) (Stream, error)
}
