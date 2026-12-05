package provider

import (
	"context"
	"encoding/json"
)

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Execution  *Execution `json:"execution,omitempty"`
}

type Execution struct {
	Command   string `json:"command"`
	Status    string `json:"status"`
	ExitCode  *int   `json:"exit_code,omitempty"`
	Workspace string `json:"workspace,omitempty"`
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
	Model    string
	Messages []Message
	Tools    []ToolSpec
}

type Event struct {
	TextDelta    string
	ToolCalls    []ToolCall
	FinishReason string
	Usage        *Usage
}

type Usage struct {
	PromptTokens     int      `json:"prompt_tokens"`
	CompletionTokens int      `json:"completion_tokens"`
	Cost             *float64 `json:"cost,omitempty"`
}

type Stream interface {
	Next(context.Context) (Event, error)
	Close() error
}
type Provider interface {
	Stream(context.Context, Request) (Stream, error)
}
