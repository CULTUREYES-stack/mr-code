package openai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// Each keep-alive a provider sends is heard, and a stream that stalls before
// or after its headers ends as soon as its context is cancelled.
func TestAStalledProviderCanBeLeft(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("x") == "" && r.Header.Get("X-Stall") == "before" {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": keep-alive\n\n: keep-alive\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer func() { close(release); server.Close() }()
	for _, stall := range []string{"before", "after"} {
		client, err := New(Config{BaseURL: server.URL, APIKey: "k", Model: "m", Client: &http.Client{Transport: stallHeader{stall}}})
		if err != nil {
			t.Fatal(err)
		}
		var heard atomic.Int32
		ctx, cancel := context.WithCancel(provider.WithHeard(context.Background(), func() { heard.Add(1) }))
		time.AfterFunc(300*time.Millisecond, cancel)
		began := time.Now()
		stream, err := client.Stream(ctx, provider.Request{Messages: []provider.Message{{Role: "user", Content: "hi"}}})
		if err == nil {
			_, err = stream.Next(ctx)
			stream.Close()
		}
		if err == nil || time.Since(began) > 5*time.Second {
			t.Fatalf("%s: a stalled provider held on: %v after %s", stall, err, time.Since(began))
		}
		if stall == "after" && heard.Load() < 2 {
			t.Fatalf("keep-alives were not heard: %d", heard.Load())
		}
	}
}

type stallHeader struct{ where string }

func (s stallHeader) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Stall", s.where)
	return http.DefaultTransport.RoundTrip(r)
}
