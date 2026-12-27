package provider

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// mockStream returns a fixed sequence of events then EOF.
type mockStream struct {
	events []Event
	i      int
	err    error
}

func (s *mockStream) Next(context.Context) (Event, error) {
	if s.err != nil {
		return Event{}, s.err
	}
	if s.i >= len(s.events) {
		return Event{}, io.EOF
	}
	e := s.events[s.i]
	s.i++
	return e, nil
}

func (s *mockStream) Close() error { return nil }

// mockProvider returns a stream from a fixed event list.
type mockProvider struct {
	streams [][]Event
	calls   int
}

func (p *mockProvider) Stream(_ context.Context, _ Request) (Stream, error) {
	p.calls++
	if p.calls > len(p.streams) {
		return nil, errors.New("no more streams")
	}
	return &mockStream{events: p.streams[p.calls-1]}, nil
}

func TestProviderInterfaceIsSatisfiedByMock(t *testing.T) {
	var p Provider = &mockProvider{}
	if p == nil {
		t.Fatal("mock should satisfy Provider interface")
	}
}

func TestStreamYieldsAllEventsThenEOF(t *testing.T) {
	p := &mockProvider{streams: [][]Event{
		{{TextDelta: "a"}, {TextDelta: "b"}, {FinishReason: "stop"}},
	}}
	stream, err := p.Stream(context.Background(), Request{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for {
		e, err := stream.Next(context.Background())
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if e.TextDelta != "" {
			got = append(got, e.TextDelta)
		}
	}
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("unexpected events: %v", got)
	}
}

func TestStreamErrorSurfaces(t *testing.T) {
	s := &mockStream{events: []Event{{TextDelta: "x"}}, err: io.ErrUnexpectedEOF}
	_, err := s.Next(context.Background())
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected EOF error, got %v", err)
	}
}

func TestRequestAndEventFieldsRoundTrip(t *testing.T) {
	req := Request{
		Model: "test-model",
		Messages: []Message{
			{Role: "user", Content: "hello"},
			{Role: "tool", ToolCallID: "call-1", Content: "result"},
		},
		Tools: []ToolSpec{{Name: "read_file", Description: "read a file"}},
	}
	if req.Model != "test-model" || len(req.Messages) != 2 || len(req.Tools) != 1 {
		t.Fatal("request fields not preserved")
	}
	evt := Event{TextDelta: "delta", FinishReason: "tool_calls"}
	if evt.TextDelta != "delta" || evt.FinishReason != "tool_calls" {
		t.Fatal("event fields not preserved")
	}
}

// A picture is told by what it holds, never by its name.
func TestImageDataReadsWhatTheFileIs(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{"a.txt": "\x89PNG\r\n\x1a\nrest", "b.png": "words"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if media, data, err := ImageData(filepath.Join(dir, "a.txt")); err != nil || media != "image/png" || data == "" {
		t.Errorf("a picture: %s %v", media, err)
	}
	for _, name := range []string{"b.png", "none.png"} {
		if _, _, err := ImageData(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s was read as a picture", name)
		}
	}
}

// Only a picture is sent as one, with its own kind, byte for byte.
func TestOnlyAPictureIsSentAsOne(t *testing.T) {
	picture := []byte("\x89PNG\r\n\x1a\nrest")
	path := filepath.Join(t.TempDir(), "a.png")
	if err := os.WriteFile(path, picture, 0o600); err != nil {
		t.Fatal(err)
	}
	media, data, err := ImageData(path)
	if back, _ := base64.StdEncoding.DecodeString(data); err != nil || media != "image/png" || string(back) != string(picture) {
		t.Fatalf("%q %q %v", media, data, err)
	}
	if err := os.WriteFile(path, []byte("only words"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ImageData(path); err == nil {
		t.Fatal("words were sent as a picture")
	}
}
