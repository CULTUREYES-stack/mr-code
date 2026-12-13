package agent

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

func TestRetryableStreamErr(t *testing.T) {
	for _, ok := range []error{provider.ErrTransient, io.ErrUnexpectedEOF, errors.New("read tcp: connection reset by peer"), errors.New("context: timeout")} {
		if !retryableStreamErr(ok) {
			t.Fatalf("expected retryable: %v", ok)
		}
	}
	for _, no := range []error{nil, errors.New("provider returned HTTP 401: bad key"), errors.New("provider reported a stream error: invalid request")} {
		if retryableStreamErr(no) {
			t.Fatalf("expected NOT retryable: %v", no)
		}
	}
}

func TestEmptyRepliesRetryAndThenStopWithReason(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{
		{{FinishReason: "stop"}}, {{FinishReason: "stop"}}, {{FinishReason: "stop"}},
	}}
	var attempts []int
	a := &Agent{Provider: p, Tools: &ToolRegistry{}, Drive: true,
		OnRetry: func(reason string, attempt int) {
			if reason != "empty" {
				t.Fatalf("wrong retry reason: %s", reason)
			}
			attempts = append(attempts, attempt)
		}}
	_, err := a.RunTurn(context.Background(), nil, "keep working")
	if !errors.Is(err, ErrEmptyModelReply) || len(attempts) != 2 || attempts[0] != 1 || attempts[1] != 2 {
		t.Fatalf("model went quiet: %v, attempts %v", err, attempts)
	}
}
