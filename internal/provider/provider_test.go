package provider

import (
	"context"
	"errors"
	"io"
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
