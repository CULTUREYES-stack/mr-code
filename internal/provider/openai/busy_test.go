package openai

import (
	"testing"
	"time"
)

func TestBusyRefusalsAndOutputLimits(t *testing.T) {
	for code, want := range map[int]bool{429: true, 529: true, 500: true, 503: true, 400: false, 401: false, 402: false, 404: false} {
		if busyStatus(code) != want {
			t.Fatalf("HTTP %d busy = %t", code, !want)
		}
	}
	if retryAfter("20") != 20*time.Second || retryAfter("") != 0 || retryAfter("soon") != 0 {
		t.Fatal("Retry-After in seconds not read")
	}
	if got := outputCapFrom("max_tokens: 64000 > 32000, which is the maximum allowed number of output tokens for claude-x"); got != 32000 {
		t.Fatalf("cap = %d", got)
	}
	if outputCapFrom("messages: too long") != 0 {
		t.Fatal("a refusal about something else named a cap")
	}
	c := &Client{}
	if c.outputCap("m") != DefaultOutputCap {
		t.Fatal("default output room")
	}
	c.setOutputCap("m", 8192)
	if c.outputCap("m") != 8192 || c.outputCap("other") != DefaultOutputCap {
		t.Fatal("caps are per model")
	}
}
