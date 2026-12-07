package agent

import (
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
