package openai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// The model a reply names is passed on in every protocol.
func TestAReplySaysWhichModelWroteIt(t *testing.T) {
	for protocol, body := range map[string]string{
		"":        `data: {"model":"m-0901","choices":[{"delta":{"content":"hi"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n",
		Messages:  `data: {"type":"message_start","message":{"model":"m-0901","usage":{"input_tokens":1}}}` + "\n\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}` + "\n\n" + `data: {"type":"message_stop"}` + "\n\n",
		Responses: `data: {"type":"response.created","response":{"model":"m-0901"}}` + "\n\n" + `data: {"type":"response.output_text.delta","delta":"hi"}` + "\n\n" + `data: {"type":"response.completed","response":{"model":"m-0901"}}` + "\n\n",
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, body)
		}))
		client, err := New(Config{BaseURL: server.URL, APIKey: "fixture", Model: "m", Protocol: protocol})
		if err != nil {
			t.Fatal(err)
		}
		stream, err := client.Stream(context.Background(), provider.Request{Model: "m", Messages: []provider.Message{{Role: "user", Content: "go"}}})
		if err != nil {
			t.Fatal(err)
		}
		named := ""
		for {
			event, err := stream.Next(context.Background())
			if event.Model != "" {
				named = event.Model
			}
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("%q: %v", protocol, err)
			}
		}
		stream.Close()
		server.Close()
		if named != "m-0901" {
			t.Errorf("%q: the reply's model was %q", protocol, named)
		}
	}
}
