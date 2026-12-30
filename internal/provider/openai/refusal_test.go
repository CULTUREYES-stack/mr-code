package openai

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// Each provider's own words say whether waiting helps: "busy" waits, "out"
// hands the work to the next model, "request" does so for a little, "fault" is about the request itself.
func TestWhatARefusalMeans(t *testing.T) {
	for _, c := range []struct {
		who, message, retry, want string
		status                    int
	}{
		{"openai busy", `{"error":{"code":"rate_limit_exceeded","message":"Rate limit reached for requests"}}`, "", "busy", 429},
		{"openai empty", `{"error":{"code":"credit_balance_exhausted","type":"insufficient_quota"}}`, "", "out", 429},
		{"openai limit", `{"error":{"code":"organization_spend_limit_exceeded","type":"insufficient_quota"}}`, "", "out", 429},
		{"anthropic busy", `{"error":{"type":"rate_limit_error","message":"This request would exceed your rate limit"}}`, "", "busy", 429},
		{"anthropic empty", `{"error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`, "", "out", 400},
		{"anthropic own limit", `{"error":{"message":"You have reached your specified API usage limits. You will regain access on 2027-01-01"}}`, "", "out", 400},
		{"alibaba minute", `{"error":{"code":"insufficient_quota","message":"You exceeded your current quota, please check your plan and billing details."}}`, "", "busy", 429},
		{"alibaba free", `{"error":{"code":"AllocationQuota.FreeTierOnly","message":"The free tier of the model has been exhausted."}}`, "", "out", 403},
		{"alibaba overdue", `{"error":{"code":"Arrearage","message":"Access denied, please make sure your account is in good standing."}}`, "", "out", 400},
		{"a minute's limit", `{"error":{"message":"Token usage limit per minute exceeded, retry shortly"}}`, "2", "busy", 429},
		{"a limit with its wait", `{"error":{"message":"Rate limit: usage limit reached."}}`, "20", "busy", 429},
		{"a limit with its wait in words", `{"error":{"message":"Usage limit exceeded for this window, try again in 5 seconds"}}`, "", "busy", 429},
		{"a limit with no wait", `{"error":{"message":"Usage limit reached"}}`, "", "out", 429},
		{"no money, whatever the wait", `{"error":{"message":"Insufficient balance"}}`, "20", "out", 429},
		{"moonshot", `{"error":{"type":"exceeded_current_quota_error"}}`, "", "out", 429},
		{"deepseek", `{"error":{"message":"Insufficient Balance"}}`, "", "out", 402},
		{"an allowance back in words", `{"error":{"message":"Usage limit reached, resets in 2 hours"}}`, "", "busy", 429},
		{"an allowance back, as forbidden", `{"error":{"message":"Usage limit reached"}}`, "60", "busy", 403},
		{"openrouter settling", `{"error":{"message":"in-flight budget"}}`, "3", "busy", 402},
		{"key", `{"error":{"message":"Incorrect API key provided"}}`, "", "out", 401},
		{"gone", `{"error":{"code":"model_not_found"}}`, "", "out", 404},
		{"a flagged message", `{"error":{"message":"Your input was flagged"}}`, "", "request", 403},
		{"no images there", `{"error":{"message":"No endpoints found that support image input"}}`, "", "request", 404},
		{"screening", `{"error":{"message":"input rejected"}}`, "", "fault", 422},
		{"too long", `{"error":{"message":"This model's maximum context length is 65536 tokens"}}`, "", "fault", 400},
	} {
		header := http.Header{}
		header.Set("Retry-After", c.retry)
		err := (&Client{}).whyRefused(c.status, c.message, header.Get, errors.New("refused"))
		var busy *provider.Busy
		var out *provider.Out
		got := "fault"
		if errors.As(err, &busy) {
			got = "busy"
		} else if errors.As(err, &out) {
			got = "out"
			if out.Request {
				got = "request"
			}
		}
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.who, got, c.want)
		}
	}
	header := http.Header{}
	header.Set("X-Should-Retry", "false")
	if err := (&Client{}).whyRefused(429, "too many tokens", header.Get, errors.New("refused")); errors.Is(err, provider.ErrTransient) {
		t.Error("asked again though the provider says not to")
	}
	if err := (&Client{}).streamRefusal("402", "Insufficient credits", nil); !errors.As(err, new(*provider.Out)) {
		t.Errorf("inside a reply: %v", err)
	}
}

func TestHowLongAProviderSaysToWait(t *testing.T) {
	soon := time.Now().Add(90 * time.Second)
	for _, c := range []struct {
		headers map[string]string
		want    time.Duration
	}{
		{map[string]string{"Retry-After": "20"}, 20 * time.Second},
		{map[string]string{"Retry-After-Ms": "2000"}, 2 * time.Second},
		{map[string]string{"X-RateLimit-Remaining-Requests": "0", "X-RateLimit-Reset-Requests": "2m59.56s"}, 179560 * time.Millisecond},
		{map[string]string{"X-RateLimit-Remaining-Requests": "9", "X-RateLimit-Reset-Requests": "6m", "X-RateLimit-Remaining-Tokens": "0", "X-RateLimit-Reset-Tokens": "7.66s"}, 7660 * time.Millisecond},
		{map[string]string{"X-RateLimit-Remaining-Tokens": "0", "X-RateLimit-Reset-Tokens": "300"}, 5 * time.Minute},
		{map[string]string{"Anthropic-RateLimit-Input-Tokens-Remaining": "0", "Anthropic-RateLimit-Input-Tokens-Reset": soon.UTC().Format(time.RFC3339)}, 90 * time.Second},
		{map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": json.Number(jsonInt(soon.UnixMilli())).String()}, 90 * time.Second},
		{map[string]string{}, 0},
	} {
		header := http.Header{}
		for name, value := range c.headers {
			header.Set(name, value)
		}
		if got := (&Client{}).refusal(header.Get, errors.New("429")).Wait; (got - c.want).Abs() > 2*time.Second {
			t.Errorf("%v: %s, want %s", c.headers, got, c.want)
		}
	}
}

func TestAWaitNamedInWords(t *testing.T) {
	for said, want := range map[string]time.Duration{
		"Please try again in 20s.":             20 * time.Second,
		"Please try again in 1m20.5s. Visit":   80500 * time.Millisecond,
		"try again in 250ms":                   250 * time.Millisecond,
		"Please retry in 45 seconds":           45 * time.Second,
		"retry after 2 minutes":                2 * time.Minute,
		"try again in 3h":                      3 * time.Hour,
		"Limit reached, resets in 2 hours":     2 * time.Hour,
		"try again later, limit 20 per minute": 0,
	} {
		err := (&Client{}).whyRefused(429, said, http.Header{}.Get, errors.New("429"))
		var busy *provider.Busy
		if !errors.As(err, &busy) || busy.Wait != want {
			t.Errorf("%q: %v, want %s", said, err, want)
		}
	}
}

func jsonInt(n int64) string { data, _ := json.Marshal(n); return string(data) }

// One set of facts, from each provider's own list.
func TestEveryProvidersListGivesTheSameFacts(t *testing.T) {
	list, err := decodeModels([]byte(`{"data":[
	 {"id":"groq","context_window":131072,"max_completion_tokens":32768},
	 {"id":"moonshot","context_length":262144,"supports_image_in":true},
	 {"id":"mistral","max_context_length":128000,"capabilities":{"vision":false,"completion_chat":true}},
	 {"id":"anthropic","max_input_tokens":1000000,"max_tokens":128000,"capabilities":{"image_input":{"supported":true}}},
	 {"id":"requesty","context_window":200000,"max_output_tokens":64000,"supports_vision":true,"pricing":[
	  {"prompt_tokens_threshold":0,"input_price":3e-06,"cached_price":3e-07,"output_price":1.5e-05},
	  {"prompt_tokens_threshold":200000,"input_price":6e-06,"cached_price":6e-07,"output_price":2.25e-05}]},
	 {"id":"openrouter","context_length":1048576,"top_provider":{"context_length":500000,"max_completion_tokens":65536},
	  "pricing":{"prompt":"0.00004","completion":"0.0002","input_cache_read":"0.000002","overrides":[{"min_prompt_tokens":272000,"prompt":"0.00008","completion":"0.0003","input_cache_read":"0.000004"}]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Model{}
	for _, m := range list {
		by[m.ID] = m
	}
	for id, want := range map[string][2]int{"groq": {131072, 32768}, "moonshot": {262144, 0}, "mistral": {128000, 0}, "anthropic": {1000000, 128000}, "requesty": {200000, 64000}, "openrouter": {500000, 65536}} {
		if got := by[id]; got.ContextLength != want[0] || got.MaxOutput != want[1] {
			t.Errorf("%s holds %d and answers %d, want %v", id, got.ContextLength, got.MaxOutput, want)
		}
	}
	for id, sees := range map[string]string{"moonshot": "text image", "mistral": "text", "anthropic": "text image", "requesty": "text image"} {
		if got := strings.Join(by[id].Architecture.InputModalities, " "); got != sees {
			t.Errorf("%s takes %q, want %q", id, got, sees)
		}
	}
	if p := by["requesty"].Pricing; p.Prompt != "3e-06" || p.Cached != "3e-07" || len(p.Above) != 1 || p.Above[0].Over != 200000 || p.Above[0].Prompt != "6e-06" {
		t.Errorf("requesty: %+v", p)
	}
	if p := by["openrouter"].Pricing; len(p.Above) != 1 || p.Above[0].Over != 272000 || p.Above[0].Completion != "0.0003" {
		t.Errorf("openrouter: %+v", p)
	}
}
