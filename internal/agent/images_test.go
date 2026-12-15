package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// imagelessProvider refuses any request with an image, as a text model does.
type imagelessProvider struct{ requests []provider.Request }

func (p *imagelessProvider) Stream(_ context.Context, r provider.Request) (provider.Stream, error) {
	p.requests = append(p.requests, r)
	for _, m := range r.Messages {
		if len(m.Images) > 0 {
			return nil, errors.New("provider returned 404: No endpoints found that support image input")
		}
	}
	return &eventStream{events: []provider.Event{{TextDelta: "ok"}}}, nil
}

// A model that refuses an image is asked again without it, the owner hears
// why, and the chat goes on: later turns never send it the image again. A
// model that reads images still gets it from the same conversation.
func TestImageRefusalKeepsTheChat(t *testing.T) {
	p := &imagelessProvider{}
	registry, _ := NewToolRegistry()
	var said []string
	a := Agent{Provider: p, Model: "text", Tools: registry, Images: []string{"/a.png"}, OnRecovery: func(s string) { said = append(said, s) }}
	turn, err := a.RunTurn(context.Background(), nil, "what is this?")
	if err != nil || turn.AssistantText != "ok" || len(p.requests) != 2 {
		t.Fatalf("%+v, %v, %d requests", turn, err, len(p.requests))
	}
	if len(said) != 1 || !strings.Contains(said[0], "support image input") {
		t.Fatalf("owner heard %q", said)
	}
	a.Images = nil
	if _, err := a.RunTurn(context.Background(), turn.Messages, "and now?"); err != nil || len(p.requests) != 3 {
		t.Fatalf("next turn: %v, %d requests", err, len(p.requests))
	}
	if len(turn.Messages[0].Images) != 1 {
		t.Fatal("the saved message lost its image")
	}
	seeing := &eventProvider{responses: [][]provider.Event{{{TextDelta: "A cat."}}}}
	b := Agent{Provider: seeing, Model: "vision", Tools: registry, TextOnly: a.TextOnly}
	if _, err := b.RunTurn(context.Background(), turn.Messages, "look again"); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range seeing.requests[0].Messages {
		found = found || len(m.Images) == 1
	}
	if !found {
		t.Fatal("a model that reads images did not get it")
	}
}
