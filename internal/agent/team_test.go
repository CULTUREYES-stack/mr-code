package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// Every advisor's outcome reaches Main, a failure included.
func TestEveryAdvisorOutcomeReachesMain(t *testing.T) {
	registry, _ := NewToolRegistry()
	says := &Agent{Model: "a", Tools: registry, Provider: &eventProvider{responses: [][]provider.Event{{{TextDelta: "this deletes the receipts table"}}}}}
	silent := &Agent{Model: "b", Tools: registry, Provider: failingProvider{}}
	team := &Team{Judges: []*Agent{says, silent}}
	findings := team.Consult(context.Background(), nil, "review")
	if !strings.Contains(findings, "a: this deletes the receipts table") || !strings.Contains(findings, "b could not answer") {
		t.Fatalf("an outcome was lost: %q", findings)
	}
}

type failingProvider struct{}

func (failingProvider) Stream(context.Context, provider.Request) (provider.Stream, error) {
	return nil, errors.New("provider returned HTTP 401: bad key")
}
