package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

// heldSecrets are keys the owner typed for this session. They live in memory
// only, reach commands as environment variables, and are cut out of everything
// the model, the screen and the saved conversation see.
type heldSecrets struct {
	mu     sync.Mutex
	values map[string]string
}

// minSecret is the shortest value taken as a key: cutting out a shorter one
// would cut ordinary text.
const minSecret = 6

var secretName = regexp.MustCompile(`^[A-Z][A-Z0-9_]{2,63}$`)

func (h *heldSecrets) set(name, value string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.values == nil {
		h.values = map[string]string{}
	}
	h.values[name] = value
}

// env is every held key as NAME=value, in a steady order.
func (h *heldSecrets) env() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for name, value := range h.values {
		out = append(out, name+"="+value)
	}
	sort.Strings(out)
	return out
}

// hide replaces every held key in a text with its name.
func (h *heldSecrets) hide(text string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for name, value := range h.values {
		text = strings.ReplaceAll(text, value, "["+name+"]")
	}
	return text
}

func (p *Project) askSecretTool() agent.Tool {
	return tool("ask_secret", "Ask the owner for a key, a token or a password. They type it in a card that shows only dots; you never see it. It is set as an environment variable for the commands you run in this session, and is kept nowhere else. Use this for every key: never ask for one in the chat, and never give the owner a line to paste with a key in it. Never print it or write it to a file.", map[string]any{
		"name": map[string]any{"type": "string", "description": "The environment variable the program reads, such as STRIPE_SECRET_KEY"},
		"why":  map[string]any{"type": "string", "description": "One plain line for the owner: what is being connected, what the key is for, and where they find it"},
	}, func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		var a struct{ Name, Why string }
		if err := json.Unmarshal(raw, &a); err != nil || strings.TrimSpace(a.Why) == "" {
			return agent.ToolResult{}, errors.New("name and why are required")
		}
		if !secretName.MatchString(a.Name) {
			return agent.ToolResult{Content: "name is an environment variable in capitals, such as STRIPE_SECRET_KEY", IsError: true}, nil
		}
		if _, taken := os.LookupEnv(a.Name); taken && len(CommandEnv([]string{a.Name + "="})) > 0 {
			return agent.ToolResult{Content: a.Name + " is already used by this computer; name the key the program reads", IsError: true}, nil
		}
		if p.AskSecret == nil {
			return agent.ToolResult{Content: "The owner is not here to type a key. Say which key is needed and what for.", IsError: true}, nil
		}
		value, err := p.AskSecret(ctx, a.Name, strings.TrimSpace(a.Why))
		if err != nil {
			return agent.ToolResult{}, err
		}
		if value == "" {
			return agent.ToolResult{Content: "The owner closed the card without typing a key. Everything waits for them: end your reply now and say in one or two plain sentences what it connects, where they find the key, and what can go on without it.", AwaitOwner: true}, nil
		}
		if len(value) < minSecret {
			return agent.ToolResult{Content: "What the owner typed is too short to be a key. Ask again, and say what the key looks like.", IsError: true}, nil
		}
		p.secrets.set(a.Name, value)
		return agent.ToolResult{Content: "The owner typed " + a.Name + ". Commands you run in this session read it from the environment. It is not saved: a new session asks again."}, nil
	})
}

// guardTool wraps a tool so no result carries a key the owner typed, and no
// read opens another agent's chats without the owner's yes.
func (p *Project) guardTool(inner agent.Tool) agent.Tool {
	return agent.ToolFunc{ToolSpec: inner.Spec(), Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		if refused, err := p.askChats(ctx, raw); err != nil || refused != "" {
			return agent.ToolResult{Content: refused, IsError: refused != ""}, err
		}
		result, err := inner.Call(ctx, raw)
		result.Content = p.secrets.hide(result.Content)
		if err != nil {
			if text := err.Error(); p.secrets.hide(text) != text {
				err = errors.New(p.secrets.hide(text))
			}
		}
		return result, err
	}}
}
