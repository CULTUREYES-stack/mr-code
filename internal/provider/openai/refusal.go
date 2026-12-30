package openai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// What a provider means by a refusal is in its words, not in its number: 429
// is "slow down" at one and "your money is used up" at another.
var (
	// spent is money, a free allowance or a set spending limit used up: no
	// wait of minutes brings it back.
	spent = regexp.MustCompile(`(?i)credit_balance_exhausted|credit balance is too low|insufficient (?:balance|credits?|funds)|billing_(?:not_active|error)|payment[ _]required|spend_limit_(?:exceeded|reached)|spend limits?\b.{0,40}(?:reached|exceeded)|freetieronly|free (?:tier|quota).{0,60}exhausted|arrearage|overdue[ -]payment|exceeded_current_quota`)
	// used is an allowance used up: out, unless the refusal says when it is back.
	used = regexp.MustCompile(`(?i)usage_limit_(?:exceeded|reached)|usage limits?\b.{0,40}(?:reached|exceeded)|reached your (?:specified )?.{0,20}usage limits`)
	// soon is a limit that starts again by itself within minutes.
	soon = regexp.MustCompile(`(?i)\bper[ -](?:second|minute)\b|\b(?:rpm|tpm|rps)\b|\b(?:retry|try again|resets?|available(?: again)?) (?:in|after) \d`)
	// inWords is a wait named in the refusal's words: "try again in 1m20.5s".
	inWords = regexp.MustCompile(`(?i)\b(?:retry|try again|resets?|available(?: again)?) (?:in|after) (?:([\d.]+) ?h(?:ours?|rs?)?)? ?(?:([\d.]+) ?m(?:in(?:ute)?s?)?)? ?(?:([\d.]+) ?s(?:ec(?:ond)?s?)?)? ?(?:([\d.]+) ?(?:ms|milliseconds?))?(?:\W|$)`)
	// closed is a model or an account that is not open to this key.
	closed = regexp.MustCompile(`(?i)model_?not_?found|model_(?:decommissioned|deprecated|retired)|decommissioned|unpurchased|(?:does not|do not|don't) have access to (?:the |this )?model`)
)

// whyRefused reads one refusal, from a reply's status or from inside a stream:
// busy for a while, out for this model, or a fault of the request itself.
func (c *Client) whyRefused(status int, message string, header func(string) string, err error) error {
	switch {
	case status == http.StatusPaymentRequired && header("Retry-After") != "":
		return c.refusal(header, err) // costs still settling, not an empty account
	case (spent.MatchString(message) || used.MatchString(message) && !c.saysWhen(status, message, header)) && status != http.StatusUnprocessableEntity:
		return &provider.Out{Why: "has no credit or allowance left", Err: err}
	case (busyStatus(status) || used.MatchString(message) && c.saysWhen(status, message, header)) && !strings.EqualFold(header("X-Should-Retry"), "false"):
		busy := c.refusal(header, err)
		if busy.Wait == 0 {
			busy.Wait = waitInWords(message)
		}
		return busy
	case status == http.StatusPaymentRequired:
		return &provider.Out{Why: "has no credit or allowance left", Err: err}
	case status == http.StatusUnauthorized:
		return &provider.Out{Why: "was not reached: its provider refused the key", Err: err}
	case status == http.StatusGone || closed.MatchString(message):
		return &provider.Out{Why: "is not offered there", Err: err}
	case status == http.StatusForbidden || status == http.StatusNotFound:
		return &provider.Out{Why: "refused this request", Request: true, Err: err}
	}
	return err
}

// saysWhen reports a refusal for now that names its own wait.
func (c *Client) saysWhen(status int, message string, header func(string) string) bool {
	return status == http.StatusTooManyRequests && soon.MatchString(message) || waitInWords(message) > 0 || c.refusal(header, nil).Wait > 0
}

// waits are the names providers give an allowance; the first used up counts.
var waits = []string{"requests", "tokens", "project-tokens", "input-tokens", "output-tokens"}

// refusal is a busy answer with the provider's own wait: how long it says, or
// the moment the allowance that is used up starts again.
func (c *Client) refusal(header func(string) string, err error) *provider.Busy {
	busy := &provider.Busy{Wait: retryAfter(header("Retry-After")), Err: err}
	if ms, bad := strconv.ParseFloat(strings.TrimSpace(header("Retry-After-Ms")), 64); bad == nil && ms > 0 {
		busy.Wait = time.Duration(ms * float64(time.Millisecond))
	}
	empty := func(name string) bool { return strings.TrimSpace(header(name)) == "0" }
	for _, kind := range waits {
		if busy.Wait > 0 {
			break
		}
		if empty("X-RateLimit-Remaining-" + kind) {
			busy.Wait = resetIn(header("X-RateLimit-Reset-" + kind))
		} else if empty("Anthropic-RateLimit-" + kind + "-Remaining") {
			busy.Wait = resetIn(header("Anthropic-RateLimit-" + kind + "-Reset"))
		}
	}
	if empty("X-RateLimit-Remaining") && strings.TrimSpace(header("X-RateLimit-Reset")) != "" {
		if busy.Wait == 0 {
			busy.Wait = resetIn(header("X-RateLimit-Reset"))
		}
		busy.Shared = c.cfg.BaseURL == openRouter
	}
	return busy
}

// waitInWords is the wait a refusal names in its words, or 0.
func waitInWords(message string) time.Duration {
	wait := 0.0
	if m := inWords.FindStringSubmatch(message); m != nil {
		for i, unit := range []time.Duration{time.Hour, time.Minute, time.Second, time.Millisecond} {
			n, _ := strconv.ParseFloat(m[i+1], 64)
			wait += n * float64(unit)
		}
	}
	return time.Duration(min(wait, float64(24*time.Hour)))
}

// resetIn reads when an allowance starts again: 7.66s or 6m0s, seconds, a
// moment since 1970 in seconds or milliseconds, or a date.
func resetIn(value string) time.Duration {
	value = strings.TrimSpace(value)
	var wait time.Duration
	if n, err := strconv.ParseFloat(value, 64); err == nil {
		switch {
		case n > 1e12:
			wait = time.Until(time.UnixMilli(int64(n)))
		case n > 1e9:
			wait = time.Until(time.Unix(int64(n), 0))
		default:
			wait = time.Duration(n * float64(time.Second))
		}
	} else if d, err := time.ParseDuration(value); err == nil {
		wait = d
	} else if at, err := time.Parse(time.RFC3339, value); err == nil {
		wait = time.Until(at)
	}
	return min(max(0, wait), 24*time.Hour)
}

// streamRefusal is a refusal sent inside a reply that had begun.
func (c *Client) streamRefusal(code, message string, meta json.RawMessage) error {
	var said struct {
		Headers map[string]string `json:"headers"`
	}
	_ = json.Unmarshal(meta, &said)
	header := http.Header{}
	for name, value := range said.Headers {
		header.Set(name, value)
	}
	status, _ := strconv.Atoi(code)
	if status < 400 {
		err := fmt.Errorf("provider reported a stream error: %s %s", code, message)
		if said := code + " " + message; spent.MatchString(said) || used.MatchString(said) && !soon.MatchString(said) {
			return &provider.Out{Why: "has no credit or allowance left", Err: err}
		}
		return err
	}
	return c.whyRefused(status, message, header.Get, fmt.Errorf("provider returned HTTP %s: %s", code, message))
}
