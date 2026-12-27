package agent

import (
	"context"
	"encoding/json"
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

// A picture a tool brings back reaches the model after every result of its
// round, and the next note does not replace it.
func TestAPictureFromAToolReachesTheModel(t *testing.T) {
	look := ToolFunc{ToolSpec: provider.ToolSpec{Name: "look"}, Run: func(context.Context, json.RawMessage) (ToolResult, error) {
		return ToolResult{Content: "seen", Images: []string{"/tmp/app.png"}}, nil
	}}
	registry, err := NewToolRegistry(look)
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Tools: registry}
	calls := []provider.ToolCall{{ID: "1", Name: "look", Arguments: json.RawMessage(`{}`)}, {ID: "2", Name: "look", Arguments: json.RawMessage(`{}`)}}
	messages := []provider.Message{{Role: "assistant", ToolCalls: calls}, {Role: "tool", ToolCallID: "1"}, {Role: "tool", ToolCallID: "2"}}
	var pictures []string
	if _, _, _, err := a.executeCalls(t.Context(), messages, 1, calls, nil, [32]byte{}, nil, func([]provider.Message) error { return nil }, &pictures, new(string)); err != nil || len(pictures) != 2 {
		t.Fatal(err, pictures)
	}
	kept := withNote([]provider.Message{{Role: "user", Note: true, Images: pictures, Content: "the pictures"}}, "go on", "", "")
	if len(kept) != 2 || len(kept[0].Images) != 2 {
		t.Fatalf("%+v", kept)
	}
}

// Mr. Code's own message for a round is replaced while nothing answered it;
// another note, such as a command that ended, is never overwritten.
func TestANoteOfSomethingElseStays(t *testing.T) {
	first := withNote([]provider.Message{{Role: "user", Content: "go"}}, "Board: 1 of 3", "Board: 1 of 3", "")
	sent := first[len(first)-1].Content
	if again := withNote(first, "Board: 2 of 3", "Board: 2 of 3", sent); len(again) != 2 || !strings.Contains(again[1].Content, "2 of 3") {
		t.Fatalf("the round's note piled up: %+v", again)
	}
	ended := append(first, provider.Message{Role: "user", Note: true, Content: NotePrefix + "Shell 1 failed"})
	if kept := withNote(ended, "Board: 2 of 3", "Board: 2 of 3", sent); len(kept) != 4 || !strings.Contains(kept[2].Content, "Shell 1 failed") {
		t.Fatalf("the shell's note was lost: %+v", kept)
	}
}

// bigPicture refuses one picture for its size and reads the others.
type bigPicture struct{ requests []provider.Request }

func (p *bigPicture) Stream(_ context.Context, r provider.Request) (provider.Stream, error) {
	p.requests = append(p.requests, r)
	for _, m := range r.Messages {
		if len(m.Images) > 0 && m.Images[0] == "/huge.png" {
			return nil, errors.New("provider returned 400: image is too large: 9 MB")
		}
	}
	return &eventStream{events: []provider.Event{{TextDelta: "ok"}}}, nil
}

// A picture that is too large is left out by itself: the model still gets the
// others, and is not told it reads none.
func TestOnePictureRefusedForItsSizeLeavesTheOthers(t *testing.T) {
	p := &bigPicture{}
	registry, _ := NewToolRegistry()
	a := Agent{Provider: p, Model: "seeing", Tools: registry, Images: []string{"/huge.png"}}
	earlier := []provider.Message{{Role: "user", Content: "first", Images: []string{"/small.png"}}, {Role: "assistant", Content: "Seen."}}
	turn, err := a.RunTurn(context.Background(), earlier, "and this?")
	if err != nil || turn.AssistantText != "ok" || len(p.requests) != 2 {
		t.Fatalf("%+v, %v, %d requests", turn, err, len(p.requests))
	}
	sent := p.requests[1].Messages
	text, pictures := "", 0
	for _, m := range sent {
		text, pictures = text+m.Content, pictures+len(m.Images)
	}
	if pictures != 1 || !strings.Contains(text, "too large") || strings.Contains(text, "reads no images") || a.textOnly() {
		t.Fatalf("%d pictures, text only %t:\n%s", pictures, a.textOnly(), text)
	}
}
