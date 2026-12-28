package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// awsFrame writes one event the way AWS frames it.
func awsFrame(kind, name, body string) []byte {
	var headers bytes.Buffer
	for _, h := range [][2]string{{":message-type", kind}, {map[string]string{"event": ":event-type", "exception": ":exception-type"}[kind], name}, {":content-type", "application/json"}} {
		headers.WriteByte(byte(len(h[0])))
		headers.WriteString(h[0])
		headers.WriteByte(7)
		_ = binary.Write(&headers, binary.BigEndian, uint16(len(h[1])))
		headers.WriteString(h[1])
	}
	var out bytes.Buffer
	_ = binary.Write(&out, binary.BigEndian, uint32(16+headers.Len()+len(body)))
	_ = binary.Write(&out, binary.BigEndian, uint32(headers.Len()))
	_ = binary.Write(&out, binary.BigEndian, crc32.ChecksumIEEE(out.Bytes()))
	out.Write(headers.Bytes())
	out.WriteString(body)
	_ = binary.Write(&out, binary.BigEndian, crc32.ChecksumIEEE(out.Bytes()))
	return out.Bytes()
}

type bedrockStandIn func(r *http.Request, body string) (int, []byte)

func (f bedrockStandIn) RoundTrip(r *http.Request) (*http.Response, error) {
	var sent []byte
	if r.Body != nil {
		sent, _ = io.ReadAll(r.Body)
	}
	code, reply := f(r, string(sent))
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(reply)), Request: r}, nil
}

func bedrockClient(t *testing.T, answer bedrockStandIn) *Client {
	t.Helper()
	c, err := New(Config{BaseURL: "https://bedrock-runtime.eu-west-1.amazonaws.com/", APIKey: "key-fixture", Client: &http.Client{Transport: answer}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The list holds what can chat, each under the ID it is called by: its own,
// or its inference profile's.
func TestBedrockListsWhatCanChat(t *testing.T) {
	answer := func(r *http.Request, _ string) (int, []byte) {
		if r.URL.Host != "bedrock.eu-west-1.amazonaws.com" || r.Header.Get("Authorization") != "Bearer key-fixture" {
			t.Errorf("asked %s", r.URL)
		}
		switch {
		case r.URL.Path == "/foundation-models":
			return 200, []byte(`{"modelSummaries":[
				{"modelId":"amazon.nova-pro-v1:0","modelName":"Nova Pro","providerName":"Amazon","inputModalities":["TEXT","IMAGE"],"outputModalities":["TEXT"],"responseStreamingSupported":true,"inferenceTypesSupported":["ON_DEMAND"],"modelLifecycle":{"status":"ACTIVE"}},
				{"modelId":"anthropic.claude-opus-5-5","modelName":"Claude Opus 5.5","providerName":"Anthropic","inputModalities":["TEXT","IMAGE"],"outputModalities":["TEXT"],"responseStreamingSupported":true,"inferenceTypesSupported":["INFERENCE_PROFILE"],"modelLifecycle":{"status":"ACTIVE"}},
				{"modelId":"old.model","modelName":"Old","providerName":"Old","inputModalities":["TEXT"],"outputModalities":["TEXT"],"responseStreamingSupported":true,"inferenceTypesSupported":["ON_DEMAND"],"modelLifecycle":{"status":"LEGACY"}},
				{"modelId":"stability.picture","modelName":"Picture","providerName":"Stability","inputModalities":["TEXT"],"outputModalities":["IMAGE"],"responseStreamingSupported":true,"inferenceTypesSupported":["ON_DEMAND"],"modelLifecycle":{"status":"ACTIVE"}},
				{"modelId":"cohere.rerank-v3","modelName":"Rerank","providerName":"Cohere","inputModalities":["TEXT"],"outputModalities":["TEXT"],"responseStreamingSupported":false,"inferenceTypesSupported":["ON_DEMAND"],"modelLifecycle":{"status":"ACTIVE"}}]}`)
		case r.URL.Query().Get("nextToken") == "":
			return 200, []byte(`{"nextToken":"a+b/c=","inferenceProfileSummaries":[{"inferenceProfileId":"eu.anthropic.claude-opus-5-5","inferenceProfileName":"EU Claude Opus 5.5","status":"ACTIVE","models":[{"modelArn":"arn:aws:bedrock:eu-west-1::foundation-model/anthropic.claude-opus-5-5"}]}]}`)
		case r.URL.Query().Get("nextToken") == "a+b/c=":
			return 200, []byte(`{"inferenceProfileSummaries":[{"inferenceProfileId":"us.anthropic.claude-opus-5-5","inferenceProfileName":"Resting","status":"INACTIVE","models":[{"modelArn":"arn:aws:bedrock:::foundation-model/anthropic.claude-opus-5-5"}]},{"inferenceProfileId":"global.anthropic.claude-opus-5-5","inferenceProfileName":"Global Claude Opus 5.5","status":"ACTIVE","models":[{"modelArn":"arn:aws:bedrock:::foundation-model/anthropic.claude-opus-5-5"}]},{"inferenceProfileId":"eu.cohere.rerank-v3","inferenceProfileName":"EU Rerank","status":"ACTIVE","models":[{"modelArn":"arn:aws:bedrock:eu-west-1::foundation-model/cohere.rerank-v3"}]}]}`)
		}
		t.Errorf("asked %s", r.URL)
		return 500, nil
	}
	models, err := bedrockClient(t, answer).Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range models {
		got = append(got, m.ID+"="+m.Name+"/"+strings.Join(m.Architecture.InputModalities, "+"))
	}
	if want := "amazon.nova-pro-v1:0=Amazon Nova Pro/text+image eu.anthropic.claude-opus-5-5=EU Claude Opus 5.5/text+image global.anthropic.claude-opus-5-5=Global Claude Opus 5.5/text+image"; strings.Join(got, " ") != want {
		t.Fatalf("listed %q", got)
	}
}

// A wrong key is said; a key that may not list asks for the model's name.
func TestBedrockListRefusals(t *testing.T) {
	for said, want := range map[string]string{
		`{"Message":"Invalid API Key format: Must start with pre-defined prefix"}`:             "Invalid API Key format",
		`{"Message":"User x is not authorized to perform: bedrock:ListFoundationModels on x"}`: ErrNoList.Error(),
		`{"Message":"bad key-fixture"}`: "bad [redacted]",
	} {
		_, err := bedrockClient(t, func(*http.Request, string) (int, []byte) { return 403, []byte(said) }).Models(context.Background())
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", said, err)
		}
	}
}

func read(t *testing.T, s provider.Stream) (text, thinking, args, finish string, usage provider.Usage, err error) {
	t.Helper()
	for {
		event, err := s.Next(context.Background())
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = nil
			}
			return text, thinking, args, finish, usage, err
		}
		text, thinking = text+event.TextDelta, thinking+event.ThinkingDelta
		for _, call := range event.ToolCalls {
			args += call.ID + call.Name + string(call.Arguments)
		}
		if event.FinishReason != "" {
			finish = event.FinishReason
		}
		if event.Usage != nil {
			usage = *event.Usage
		}
	}
}

func TestBedrockHoldsAConversation(t *testing.T) {
	picture := filepath.Join(t.TempDir(), "p.png")
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
	if err := os.WriteFile(picture, png, 0o600); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", 90)
	req := provider.Request{Model: "eu.anthropic.claude-opus-5-5", Tools: []provider.ToolSpec{{Name: "run", Parameters: map[string]any{"type": "object"}}, {Name: "look", Description: "Look", Parameters: map[string]any{"type": "object"}}},
		Messages: []provider.Message{
			{Role: "system", Content: "Be exact."},
			{Role: "user", Content: "Go", Images: []string{picture}},
			{Role: "assistant", ToolCalls: []provider.ToolCall{{ID: long, Name: "run"}, {ID: "b", Name: "look", Arguments: json.RawMessage(`{"a":1}`)}}},
			{Role: "tool", ToolCallID: long, Content: ""},
			{Role: "tool", ToolCallID: "b", Content: "seen"},
			{Role: "user", Content: "A note"},
		}}
	var frames []byte
	for _, f := range [][3]string{
		{"event", "messageStart", `{"role":"assistant","p":"ab"}`},
		{"event", "contentBlockDelta", `{"contentBlockIndex":0,"delta":{"reasoningContent":{"text":"hm"}}}`},
		{"event", "contentBlockDelta", `{"contentBlockIndex":0,"delta":{"reasoningContent":{"signature":"s"}}}`},
		{"event", "contentBlockStop", `{"contentBlockIndex":0}`},
		{"event", "contentBlockDelta", `{"contentBlockIndex":1,"delta":{"text":"Hel"}}`},
		{"event", "contentBlockDelta", `{"contentBlockIndex":1,"delta":{"text":"lo"}}`},
		{"event", "contentBlockStop", `{"contentBlockIndex":1}`},
		{"event", "contentBlockStart", `{"contentBlockIndex":2,"start":{"toolUse":{"toolUseId":"c1","name":"look"}}}`},
		{"event", "contentBlockDelta", `{"contentBlockIndex":2,"delta":{"toolUse":{"input":"{\"a\""}}}`},
		{"event", "contentBlockDelta", `{"contentBlockIndex":2,"delta":{"toolUse":{"input":":2}"}}}`},
		{"event", "contentBlockStop", `{"contentBlockIndex":2}`},
		{"event", "contentBlockStart", `{"contentBlockIndex":3,"start":{"toolUse":{"toolUseId":"c2","name":"run"}}}`},
		{"event", "contentBlockStop", `{"contentBlockIndex":3}`},
		{"event", "messageStop", `{"stopReason":"tool_use"}`},
		{"event", "metadata", `{"usage":{"inputTokens":10,"outputTokens":5,"totalTokens":115,"cacheReadInputTokens":70,"cacheWriteInputTokens":30},"metrics":{"latencyMs":1}}`},
	} {
		frames = append(frames, awsFrame(f[0], f[1], f[2])...)
	}
	SetEffort("high")
	defer SetEffort("")
	var sent string
	c := bedrockClient(t, func(r *http.Request, body string) (int, []byte) {
		if r.URL.String() != "https://bedrock-runtime.eu-west-1.amazonaws.com/model/eu.anthropic.claude-opus-5-5/converse-stream" || r.Header.Get("Authorization") != "Bearer key-fixture" {
			t.Errorf("sent to %s", r.URL)
		}
		sent = body
		return 200, frames
	})
	stream, err := c.Stream(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	text, thinking, args, finish, usage, err := read(t, stream)
	if err != nil || text != "Hello" || thinking != "hm" || args != `c1look{"a":2}c2run{}` || finish != "stop" {
		t.Fatalf("read %q %q %q %q %v", text, thinking, args, finish, err)
	}
	if usage.PromptTokens != 110 || usage.CompletionTokens != 5 || usage.CachedTokens != 70 || usage.CacheWriteTokens != 30 {
		t.Fatalf("usage %+v", usage)
	}
	id := callID(long)
	if len(id) != 40 || id == long || !regexp.MustCompile(`^call_[0-9a-f]+$`).MatchString(id) {
		t.Fatalf("Bedrock refuses the ID %q", id)
	}
	mark := `{"cachePoint":{"type":"default"}}`
	want := `{"messages":[{"role":"user","content":[{"text":"Go"},{"image":{"format":"png","source":{"bytes":"` + base64.StdEncoding.EncodeToString(png) + `"}}}]},` +
		`{"role":"assistant","content":[{"toolUse":{"input":{},"name":"run","toolUseId":"` + id + `"}},{"toolUse":{"input":{"a":1},"name":"look","toolUseId":"b"}}]},` +
		`{"role":"user","content":[{"toolResult":{"content":[{"text":"(empty)"}],"toolUseId":"` + id + `"}},{"toolResult":{"content":[{"text":"seen"}],"toolUseId":"b"}},{"text":"A note"},` + mark + `]}],` +
		`"outputConfig":{"effort":"high"},"system":[{"text":"Be exact."},` + mark + `],` +
		`"toolConfig":{"tools":[{"toolSpec":{"inputSchema":{"json":{"type":"object"}},"name":"run"}},{"toolSpec":{"description":"Look","inputSchema":{"json":{"type":"object"}},"name":"look"}}]}}`
	if sent != want {
		t.Fatalf("sent\n%s\nwant\n%s", sent, want)
	}
}

// What Bedrock refuses once is not sent again: a cache mark, an effort, or
// more room than the model has.
func TestBedrockSendsAgainWithoutWhatWasRefused(t *testing.T) {
	defer func(room int) { DefaultOutputCap = room }(DefaultOutputCap)
	DefaultOutputCap = 90000
	SetEffort("high")
	defer SetEffort("")
	var sent []string
	c := bedrockClient(t, func(_ *http.Request, body string) (int, []byte) {
		sent = append(sent, body)
		if strings.Contains(body, "cachePoint") {
			return 403, []byte(`{"message":"You invoked an unsupported model or your request did not allow prompt caching."}`)
		}
		if strings.Contains(body, "90000") {
			return 400, []byte(`{"message":"The maximum tokens you requested exceeds the model limit of 8192. Try again with a maximum tokens value that is lower than 8192."}`)
		}
		if strings.Contains(body, "outputConfig") {
			return 400, []byte(`{"message":"This model does not support the effort parameter."}`)
		}
		return 200, append(awsFrame("event", "contentBlockDelta", `{"delta":{"text":"ok"}}`), awsFrame("event", "messageStop", `{"stopReason":"max_tokens"}`)...)
	})
	stream, err := c.Stream(context.Background(), provider.Request{Model: "amazon.nova-pro-v1:0", Messages: []provider.Message{{Role: "user", Content: "Go"}}})
	if err != nil {
		t.Fatal(err)
	}
	text, _, _, finish, _, err := read(t, stream)
	if err != nil || text != "ok" || finish != "length" || len(sent) != 4 || !strings.Contains(sent[3], `"maxTokens":8192`) {
		t.Fatalf("%q %q %v %q", text, finish, err, sent)
	}
}

func TestBedrockStreamFailures(t *testing.T) {
	part := awsFrame("event", "contentBlockDelta", `{"delta":{"text":"par"}}`)
	damaged := append([]byte(nil), part...)
	damaged[len(damaged)-6] ^= 1
	for name, c := range map[string]struct {
		reply     []byte
		transient bool
		says      string
	}{
		"throttled":  {append(part[:len(part):len(part)], awsFrame("exception", "throttlingException", `{"message":"slow down key-fixture"}`)...), true, "slow down [redacted]"},
		"refused":    {awsFrame("exception", "validationException", `{"message":"Input is too long for requested model."}`), false, "Input is too long"},
		"broken off": {append(part[:len(part):len(part)], part[:20]...), true, "unexpected EOF"},
		"ended":      {part, true, "unexpected EOF"},
		"damaged":    {damaged, true, "damaged"},
		"malformed":  {awsFrame("event", "messageStop", `{"stopReason":"malformed_tool_use"}`), true, "malformed_tool_use"},
	} {
		client := bedrockClient(t, func(*http.Request, string) (int, []byte) { return 200, c.reply })
		stream, err := client.Stream(context.Background(), provider.Request{Model: "m", Messages: []provider.Message{{Role: "user", Content: "Go"}}})
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, _, _, err = read(t, stream)
		if err == nil || !strings.Contains(err.Error(), c.says) || (errors.Is(err, provider.ErrTransient) || errors.Is(err, io.ErrUnexpectedEOF)) != c.transient {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The address chosen before the list was there goes on as it was.
func TestOlderBedrockAddressStaysAsItWas(t *testing.T) {
	c, err := New(Config{BaseURL: "https://bedrock-runtime.eu-west-1.amazonaws.com/openai/v1"})
	if err != nil || c.cfg.Protocol != "" {
		t.Fatalf("%q %v", c.cfg.Protocol, err)
	}
}

// A key that may list the models and not the profiles still gets the models;
// a place without a list asks for the name.
func TestBedrockListsWhatItMay(t *testing.T) {
	models, err := bedrockClient(t, func(r *http.Request, _ string) (int, []byte) {
		if r.URL.Path == "/foundation-models" {
			return 200, []byte(`{"modelSummaries":[{"modelId":"amazon.nova-pro-v1:0","modelName":"Nova Pro","providerName":"Amazon","inputModalities":["TEXT"],"outputModalities":["TEXT"],"responseStreamingSupported":true,"inferenceTypesSupported":["ON_DEMAND"],"modelLifecycle":{"status":"ACTIVE"}}]}`)
		}
		return 403, []byte(`{"Message":"User x is not authorized to perform: bedrock:ListInferenceProfiles on x"}`)
	}).Models(context.Background())
	if err != nil || len(models) != 1 {
		t.Fatalf("%d models, %v", len(models), err)
	}
	if _, err := bedrockClient(t, func(*http.Request, string) (int, []byte) { return 404, nil }).Models(context.Background()); !errors.Is(err, ErrNoList) {
		t.Fatalf("no list: %v", err)
	}
}

// A piece of a reply damaged on the way is never read as words.
func TestABrokenPieceIsRefused(t *testing.T) {
	good := awsFrame("event", "messageStop", `{"stopReason":"end_turn"}`)
	if _, body, err := frame(bytes.NewReader(good)); err != nil || !strings.Contains(string(body), "end_turn") {
		t.Fatalf("%q %v", body, err)
	}
	change := func(at int, to byte) []byte { b := bytes.Clone(good); b[at] ^= to; return b }
	long := make([]byte, 12)
	binary.BigEndian.PutUint32(long, 26<<20)
	binary.BigEndian.PutUint32(long[8:], crc32.ChecksumIEEE(long[:8]))
	names := bytes.Clone(long)
	binary.BigEndian.PutUint32(names, 40)
	binary.BigEndian.PutUint32(names[4:], 39)
	binary.BigEndian.PutUint32(names[8:], crc32.ChecksumIEEE(names[:8]))
	for name, c := range map[string]struct {
		sent []byte
		want error
	}{
		"its size":       {change(3, 1), errBrokenFrame},
		"its words":      {change(len(good)-8, 1), errBrokenFrame},
		"a size of 26MB": {long, errBrokenFrame},
		"names past it":  {names, errBrokenFrame},
		"cut":            {good[:len(good)-3], io.ErrUnexpectedEOF},
		"nothing":        {nil, io.EOF},
	} {
		if _, _, err := frame(bytes.NewReader(c.sent)); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
