package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// AlibabaURL is Alibaba Cloud Model Studio's international address. It takes a
// key of any workspace there; other regions and a workspace's own address are
// recognized too.
const AlibabaURL = "https://dashscope-intl.aliyuncs.com/compatible-mode/v1"

var alibabaHost = regexp.MustCompile(`^https://(dashscope[\w-]*|[\w-]+\.[\w-]+\.maas)\.aliyuncs\.com/`)

// Alibaba says whether an address is Alibaba Cloud Model Studio's.
func Alibaba(address string) bool { return alibabaHost.MatchString(address) }

// alibabaYuan are the regions whose prices are not in dollars.
var alibabaYuan = regexp.MustCompile(`^https://(dashscope(-finance)?|[\w-]+\.cn-[\w-]+\.maas)\.aliyuncs\.com/`)

type alibabaModel struct {
	Model, Name string
	Prices      []struct {
		Range  string `json:"range_name"`
		Prices []struct {
			Type  string
			Price json.RawMessage
			Unit  string `json:"price_unit"`
		}
	}
	Takes struct {
		In  []string `json:"request_modality"`
		Out []string `json:"response_modality"`
	} `json:"inference_metadata"`
	Info struct {
		Context int `json:"context_window"`
		Output  int `json:"max_output_tokens"`
	} `json:"model_info"`
}

// alibabaFacts adds what Alibaba keeps in a list of its own: prices, room, and
// what a model takes. Its chat list gives names alone. When that list does not
// answer, the models stay as they are, with no price.
func (c *Client) alibabaFacts(ctx context.Context, models []Model) []Model {
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	root, _, _ := strings.Cut(c.cfg.BaseURL, "/compatible-mode")
	facts := map[string][]alibabaModel{}
	for page, seen := 1, 0; page <= 50; page++ {
		var list struct {
			Output struct {
				Total  int
				Models []alibabaModel
			}
		}
		if c.getJSON(ctx, fmt.Sprintf("%s/api/v1/models?page_no=%d&page_size=100&language=en-US", root, page), &list) != nil {
			break
		}
		for _, one := range list.Output.Models {
			facts[one.Model] = append(facts[one.Model], one)
		}
		seen += len(list.Output.Models)
		if len(list.Output.Models) == 0 || seen >= list.Output.Total {
			break
		}
	}
	dollars := !alibabaYuan.MatchString(c.cfg.BaseURL + "/")
	var chat []Model
	for _, m := range models {
		if m.alibaba(facts[m.ID], dollars) {
			c.mark(m.ID, facts[m.ID])
			chat = append(chat, m)
		}
	}
	return chat
}

// mark notes a model that Alibaba prices the making of a cache for: it keeps
// what it read when asked. Without asking, a hit is not promised.
func (c *Client) mark(id string, facts []alibabaModel) {
	for _, one := range facts {
		for _, part := range one.Prices {
			for _, p := range part.Prices {
				if kind := strings.ToLower(p.Type); strings.Contains(kind, "cache") && strings.Contains(kind, "creat") {
					c.capsMu.Lock()
					if c.marked == nil {
						c.marked = map[string]bool{}
					}
					c.marked[id] = true
					c.capsMu.Unlock()
					return
				}
			}
		}
	}
}

func (c *Client) marks(model string) bool {
	c.capsMu.Lock()
	defer c.capsMu.Unlock()
	return c.marked[model] && !c.refused[model+" cache"]
}

// keepRead asks for what was read up to the last message to be kept, and the
// instructions apart, which every new task begins with.
func (c *Client) keepRead(model string, messages []map[string]any) {
	if !c.marks(model) {
		return
	}
	mark := func(message map[string]any) bool {
		parts, _ := message["content"].([]any)
		if text, _ := message["content"].(string); text != "" {
			parts = []any{map[string]any{"type": "text", "text": text}}
		}
		if len(parts) == 0 {
			return false
		}
		if last, ok := parts[len(parts)-1].(map[string]any); ok {
			last["cache_control"] = map[string]string{"type": "ephemeral"}
		}
		message["content"] = parts
		return true
	}
	if len(messages) > 1 && messages[0]["role"] == "system" {
		mark(messages[0])
	}
	for _, message := range slices.Backward(messages) {
		if mark(message) {
			return
		}
	}
}

func (c *Client) getJSON(ctx context.Context, address string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	c.authorize(req)
	resp, err := c.cfg.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(into)
}

// alibabaMillion is the one unit read: "Per 1M tokens" as it answers, "per
// million tokens" in its guide.
var alibabaMillion = regexp.MustCompile(`(?i)^per (1m|million) tokens$`)

// alibabaLonger reads a price's range, such as 32k<Input<=128k.
var alibabaLonger = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*([km]?)\s*<\s*(?:input|token)`)

// alibaba takes on what the provider says of this model, and reports whether
// it answers in words. A model sold at two places, or at two hours of the day,
// counts at the dearer price: a spending limit is never passed unseen.
func (m *Model) alibaba(facts []alibabaModel, dollars bool) bool {
	prices := map[int]Price{} // by the length a price begins above
	for _, one := range facts {
		if out := one.Takes.Out; len(out) > 0 && !slices.ContainsFunc(out, func(kind string) bool { return strings.EqualFold(kind, "text") }) {
			return false
		}
		if m.Name == "" {
			m.Name = one.Name
		}
		m.ContextLength, m.MaxOutput = max(m.ContextLength, one.Info.Context), max(m.MaxOutput, one.Info.Output)
		if len(m.Architecture.InputModalities) == 0 {
			for _, kind := range one.Takes.In {
				m.Architecture.InputModalities = append(m.Architecture.InputModalities, strings.ToLower(kind))
			}
		}
		for _, part := range one.Prices {
			over := 0
			if found := alibabaLonger.FindStringSubmatch(part.Range); found != nil {
				n, _ := strconv.ParseFloat(found[1], 64)
				over = int(n * map[string]float64{"": 1, "k": 1e3, "m": 1e6}[strings.ToLower(found[2])])
			}
			at := prices[over]
			for _, p := range part.Prices {
				each, ok := number(p.Price)
				if !ok || !alibabaMillion.MatchString(p.Unit) {
					continue // a guessed unit would count a wrong price
				}
				kind := strings.ToLower(p.Type)
				var into *json.Number
				switch {
				case strings.Contains(kind, "batch"), strings.Contains(kind, "creation_1h"): // kept for 5 minutes, the default
				case strings.Contains(kind, "creat"), strings.Contains(kind, "write"):
					into = &at.Written
				case strings.Contains(kind, "cache"):
					into = &at.Cached
				case kind == "input_token", kind == "thinking_input_token":
					into = &at.Prompt
				case kind == "output_token", kind == "thinking_output_token":
					into = &at.Completion
				}
				if into == nil {
					continue
				}
				if had, err := into.Float64(); err != nil || each/1e6 > had {
					*into = json.Number(strconv.FormatFloat(each/1e6, 'g', -1, 64))
				}
			}
			prices[over] = at
		}
	}
	first := prices[0]
	if first.Prompt == "" || first.Completion == "" {
		return true
	}
	if !dollars {
		in, _ := first.Prompt.Float64()
		out, _ := first.Completion.Float64()
		m.Pricing.Yuan = fmt.Sprintf("¥%.4g in / ¥%.4g out per 1M", in*1e6, out*1e6)
		if len(prices) > 1 {
			m.Pricing.Yuan = "from " + m.Pricing.Yuan // a longer request costs more
		}
		return true
	}
	m.Pricing.Price = first
	for over, price := range prices {
		if over > 0 && price.Prompt != "" && price.Completion != "" {
			m.Pricing.Above = append(m.Pricing.Above, PriceAbove{price, over})
		}
	}
	slices.SortFunc(m.Pricing.Above, func(a, b PriceAbove) int { return a.Over - b.Over })
	return true
}
