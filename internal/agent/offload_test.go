package agent

import (
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

func TestOffloadOversizedToolOutput(t *testing.T) {
	big := strings.Repeat("x", 10000)
	msgs := []provider.Message{
		{Role: "system", Content: "foundation blueprint"},
		{Role: "user", Content: "the task"},
		{Role: "tool", Content: big},
	}
	var saved string
	a := &Agent{ContextBytes: 500, Spill: func(s string) (string, error) {
		saved = s
		return ".mrcode/artifacts/output-1.txt", nil
	}}
	out := a.offloadOversized(msgs)
	if saved != big {
		t.Fatal("the spill did not receive the full tool output")
	}
	if out[0].Content != "foundation blueprint" || out[1].Content != "the task" {
		t.Fatal("system foundation or user instruction was modified")
	}
	if !strings.Contains(out[2].Content, "full output saved to") {
		t.Fatalf("tool output was not replaced by a pointer: %q", out[2].Content)
	}
	if msgs[2].Content != big {
		t.Fatal("the stored conversation was mutated")
	}
}
