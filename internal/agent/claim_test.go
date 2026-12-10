package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// TestClaimWithoutAToolIsRefused covers the failure seen in a real run: the reply
// said the file had been created while no tool ran, so no file existed. The
// driver checks the claim against what actually happened.
func TestClaimWithoutAToolIsRefused(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{
		{{TextDelta: "The file `greet.go` has been created with the following content."}},
	}}
	a := &Agent{Provider: p, Tools: &ToolRegistry{tools: map[string]Tool{}}}
	_, err := a.RunTurn(context.Background(), nil, "create greet.go")
	if err == nil {
		t.Fatal("a claim of work with no tool behind it was accepted")
	}
	if !strings.Contains(err.Error(), "no tool ran") {
		t.Fatalf("the refusal does not say nothing ran: %v", err)
	}
}

// TestClaimWithARealToolPasses covers the other side: when a tool did run, the
// same sentence is true and must not be refused.
func TestClaimWithARealToolPasses(t *testing.T) {
	idx := 0
	p := &eventProvider{responses: [][]provider.Event{
		{{ToolCalls: []provider.ToolCall{{Index: &idx, ID: "w", Name: "write_file", Arguments: []byte(`{"path":"a.go","content":"x"}`)}}}},
		{{TextDelta: "The file `a.go` has been created."}},
	}}
	registry, err := NewToolRegistry(ToolFunc{
		ToolSpec: provider.ToolSpec{Name: "write_file", Parameters: map[string]string{"type": "object"}},
		Run: func(context.Context, json.RawMessage) (ToolResult, error) {
			return ToolResult{Content: "Wrote a.go"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Provider: p, Tools: registry}
	turn, err := a.RunTurn(context.Background(), nil, "create a.go")
	if err != nil {
		t.Fatalf("a true claim after a real write was refused: %v", err)
	}
	if turn.ToolCalls != 1 {
		t.Fatalf("the tool did not run: %+v", turn)
	}
}

// TestAGenuineAnswerIsNotTreatedAsAClaim covers the false positive that would
// make this useless: an answer that reports nothing done must pass.
func TestAGenuineAnswerIsNotTreatedAsAClaim(t *testing.T) {
	p := &eventProvider{responses: [][]provider.Event{{{TextDelta: "The total is wrong because the discount is subtracted twice."}}}}
	a := &Agent{Provider: p, Tools: &ToolRegistry{tools: map[string]Tool{}}}
	if _, err := a.RunTurn(context.Background(), nil, "why is the total wrong?"); err != nil {
		t.Fatalf("an ordinary answer was refused: %v", err)
	}
}
