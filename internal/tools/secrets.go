package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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
	// found are the names given to keys found in files and output; fresh
	// says one was found since the model was last told how they work.
	found map[string]bool
	fresh bool
	// private are the keys in the project's environment files, by their own
	// names; inFiles are found keys its other files already hold.
	private map[string]string
	inFiles map[string]bool
	// signIns are the tokens of connected services. Nobody uses them by name.
	signIns map[string]bool
	// settings are the environment files' other values. Any may be a login
	// no name gives away, so what a command prints shows them by name.
	settings map[string]string
	// shown remembers texts already read for keys, as of shownAt.
	shown   map[string]string
	shownAt string
}

// HideFoundKeys: a key found in a file or in output reaches the model, the
// screen and the saved chats by a name only, such as [FOUND_KEY_0A1B2C3D4E5F]. The
// owner turns it off in /settings.
var HideFoundKeys = true

// foundKey matches keys by the shapes their services give them, and the
// value of a secret-named setting (API_KEY=..., "password": "...").
// shortcut: known shapes only; a key of another shape stays as it is, add its shape in key_guard.go.
var foundKey = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----` +
	`|\b(?:sk-(?:proj-|ant-[a-z0-9]+-|or-v1-)?[A-Za-z0-9_\-]{20,}|(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}|whsec_[A-Za-z0-9]{20,}` +
	`|gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{40,}|glpat-[A-Za-z0-9_\-]{20,}|xox[abposr]-[A-Za-z0-9\-]{10,}` +
	`|AIza[0-9A-Za-z_\-]{35}|AKIA[0-9A-Z]{16}|hf_[A-Za-z0-9]{30,}|nvapi-[A-Za-z0-9_\-]{30,}|rpa_[A-Za-z0-9]{20,}|opsk_[A-Za-z0-9_\-]{16,})` +
	`|(?i:[A-Z0-9_]*(?:SECRET|TOKEN|PASSWORD|PASSWD|API_?KEY|PRIVATE_?KEY)(?:_[A-Z0-9]+)*)["']?\s*[:=]\s*["']?([A-Za-z0-9_\-+/=.~]{8,})`)

// secretValue: a setting's value is taken as a key only when it looks like
// one, letters and digits, so code (process.env.API_KEY) and words stay.
func secretValue(value string) bool {
	if strings.Contains(value, ".") && !strings.HasPrefix(value, "eyJ") {
		return false
	}
	return strings.ContainsAny(value, "0123456789") && strings.IndexFunc(value, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }) >= 0
}

const foundPrefix = "FOUND_KEY_"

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

// env is what a command gets as NAME=value, in a steady order: every key the
// owner typed, and a found one only when the command names it, so using one
// always shows in the command the owner is asked about.
func (h *heldSecrets) env(command string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for name, value := range h.values {
		if !h.found[name] || strings.Contains(command, name) {
			out = append(out, name+"="+value)
		}
	}
	sort.Strings(out)
	return out
}

// UsesKeyLine is the approval line of a command that can use a key found in
// the project: the names it calls, or the files that hold one.
const UsesKeyLine = "Uses a key from your files: "

// usedBy lists the found keys a command names and, when it can reach the
// network, the project files it names that hold a key.
// shortcut: files are looked up from the project's folder, by the words of the command; one a script opens by itself is not seen.
func (h *heldSecrets) usedBy(root, command string, network bool) (uses []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for name := range h.found {
		if strings.Contains(command, name) {
			uses = append(uses, name)
		}
	}
	sort.Strings(uses)
	if !network || !HideFoundKeys {
		return uses
	}
	for _, word := range strings.FieldsFunc(command, func(r rune) bool { return strings.ContainsRune(" \t\r\n'\"`=;|&<>()@,", r) }) {
		path := word
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 || slices.Contains(uses, word) {
			continue
		}
		data, _ := os.ReadFile(path)
		text := string(data)
		holds := func(value string) bool { return strings.Contains(text, value) }
		if len(shapedKeys(text)) > 0 || slices.ContainsFunc(slices.Collect(maps.Values(h.private)), holds) ||
			slices.ContainsFunc(slices.Collect(maps.Keys(h.found)), func(name string) bool { return holds(h.values[name]) }) {
			uses = append(uses, word)
		}
	}
	return uses
}

// hide replaces every held key in a text with its name, after taking in
// the keys it finds there.
func (h *heldSecrets) hide(text string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if HideFoundKeys {
		h.find(text)
	}
	type held struct{ name, value string }
	all := make([]held, 0, len(h.values)+len(h.private))
	for name, value := range h.values {
		all = append(all, held{name, value})
	}
	if HideFoundKeys {
		for name, value := range h.private {
			all = append(all, held{name, value})
		}
	}
	for value := range h.signIns {
		all = append(all, held{"SIGN_IN", value})
	}
	// The longest first, so a key inside another is never cut in half.
	sort.Slice(all, func(i, j int) bool {
		if len(all[i].value) != len(all[j].value) {
			return len(all[i].value) > len(all[j].value)
		}
		return all[i].name < all[j].name
	})
	for _, one := range all {
		text = strings.ReplaceAll(text, one.value, "["+one.name+"]")
	}
	return text
}

// wordIsSecret reports a password that is one plain word. A default everyone
// knows, or a word another setting holds too, says nothing by itself.
func (h *heldSecrets) wordIsSecret(name, value string) bool {
	if len(value) < 6 || !passwordName.MatchString(name) || knownDefault.MatchString(value) {
		return false
	}
	for other, v := range h.settings {
		if strings.EqualFold(v, value) && !passwordName.MatchString(other) {
			return false
		}
	}
	return true
}

var passwordName = regexp.MustCompile(`(?i)(pass|pwd|secret|token)`)

var knownDefault = regexp.MustCompile(`(?i)^(postgres|password|passwd|secret|admin|mysql|redis|rabbitmq|example|default|changeme|localhost|development|production|testing|disabled|enabled|required)$`)

// hideOutput hides what a command printed: the keys, and every other value
// of the project's environment files.
func (h *heldSecrets) hideOutput(text string) string {
	text = h.hide(text)
	if !HideFoundKeys {
		return text
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	names := sortedNames(h.settings)
	sort.SliceStable(names, func(i, j int) bool { return len(h.settings[names[i]]) > len(h.settings[names[j]]) })
	for _, name := range names {
		value := h.settings[name]
		if everydayValue.MatchString(value) {
			if h.wordIsSecret(name, value) {
				text = regexp.MustCompile(`\b`+regexp.QuoteMeta(value)+`\b`).ReplaceAllLiteralString(text, "["+name+"]")
				continue
			}
			// The word alone is in every other message; only the setting is hidden.
			text = strings.ReplaceAll(text, name+"="+value, name+"=["+name+"]")
			continue
		}
		text = strings.ReplaceAll(text, value, "["+name+"]")
	}
	return text
}

// find holds each key in a text that is not held yet, by a name of its own.
// h.mu is held.
func (h *heldSecrets) find(text string) {
	for _, value := range keysIn(text) {
		held := false
		for _, v := range h.values {
			held = held || v == value
		}
		for _, v := range h.private {
			held = held || v == value
		}
		if held {
			continue
		}
		if h.values == nil {
			h.values = map[string]string{}
		}
		if h.found == nil {
			h.found = map[string]bool{}
		}
		// The name comes from the key itself, so a name in an older chat
		// never stands for another key.
		sum := sha256.Sum256([]byte(value))
		name := foundPrefix + strings.ToUpper(hex.EncodeToString(sum[:6]))
		h.values[name], h.found[name], h.fresh = value, true, true
	}
}

// reveal puts back each found key for its name, byte for byte, in what the
// model writes into a file.
func (h *heldSecrets) reveal(text string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for name := range h.found {
		text = strings.ReplaceAll(text, "["+name+"]", h.values[name])
	}
	return text
}

var foundName = regexp.MustCompile(`\[` + foundPrefix + `[0-9A-F]{12}\]`)

// revealArgs puts the found keys back in a tool call's text fields. A call
// that names none is left exactly as it is; one naming a key not seen in
// this session is refused, so a name is never written in place of a key.
func (h *heldSecrets) revealArgs(raw json.RawMessage) (json.RawMessage, error) {
	if !strings.Contains(string(raw), "["+foundPrefix) {
		return raw, nil
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var args any
	if decoder.Decode(&args) != nil {
		return raw, nil
	}
	var walk func(any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case string:
			return h.reveal(v)
		case map[string]any:
			for key, item := range v {
				v[key] = walk(item)
			}
		case []any:
			for i, item := range v {
				v[i] = walk(item)
			}
		}
		return v
	}
	out, err := json.Marshal(walk(args))
	if err != nil {
		return raw, nil
	}
	if unknown := foundName.FindString(string(out)); unknown != "" {
		return nil, errors.New(unknown + " is a key not seen in this conversation yet: read the file that holds it again, then write")
	}
	return out, nil
}

// told reports once whether keys were found since the model last heard how
// they work.
func (h *heldSecrets) told() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	fresh := h.fresh
	h.fresh = false
	return fresh
}

func (p *Project) askSecretTool() agent.Tool {
	return tool("ask_secret", "Ask the owner for a key, a token or a password, in a card that shows only dots.\n- The commands of this session get it as an environment variable; you never see it.\n- Never in the chat, never printed or written. The app needs it later: save_key.", map[string]any{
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
			return agent.ToolResult{Content: "The owner gave no key.\nEnd here: what it connects, where they find it, and what can go on without it.", AwaitOwner: true}, nil
		}
		if len(value) < minSecret {
			return agent.ToolResult{Content: "What the owner typed is too short to be a key. Ask again, and say what the key looks like.", IsError: true}, nil
		}
		p.secrets.set(a.Name, value)
		return agent.ToolResult{Content: "The owner typed " + a.Name + ". Commands you run in this session read it from the environment. It is not saved: a new session asks again, unless save_key keeps it for the app."}, nil
	})
}

// guardTool wraps a tool so no result carries a key the owner typed, and no
// read opens another agent's chats without the owner's yes.
func (p *Project) guardTool(inner agent.Tool) agent.Tool {
	var off func() bool
	if f, ok := inner.(agent.ToolFunc); ok {
		off = f.Off
	}
	return agent.ToolFunc{ToolSpec: inner.Spec(), Off: off, Run: func(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
		if err := agent.ValidateFileCall(inner.Spec().Name, raw); err != nil {
			return agent.ToolResult{}, err
		}
		if refused, err := p.askChats(ctx, raw); err != nil || refused != "" {
			return agent.ToolResult{Content: refused, IsError: refused != ""}, err
		}
		if name := inner.Spec().Name; name == "write_file" || name == "edit_file" {
			revealed, err := p.secrets.revealArgs(raw)
			if err != nil {
				return agent.ToolResult{Content: err.Error(), IsError: true}, nil
			}
			raw = revealed
			p.secrets.learnEnv(p.Root)
			var args struct{ Path, Content, New string }
			if json.Unmarshal(raw, &args) == nil {
				path := args.Path
				if !filepath.IsAbs(path) {
					path = filepath.Join(p.Root, path)
				}
				had, _ := os.ReadFile(path)
				if refused := p.secrets.keyInText(args.Content+"\n"+args.New, string(had)); refused != "" {
					return agent.ToolResult{Content: refused, IsError: true}, nil
				}
			}
		}
		before := p.secrets.foundNames()
		result, err := inner.Call(ctx, raw)
		result.Content = p.secrets.hide(result.Content)
		if name := inner.Spec().Name; slices.Contains([]string{"read_file", "batch_read", "search_files", "write_file", "edit_file"}, name) && !strings.Contains(string(raw), SavedOutputs) {
			p.secrets.sawInFiles(before)
		}
		if p.secrets.told() {
			result.Content += "\n\n[Mr. Code] Keys here are shown by name, such as [FOUND_KEY_0A1B2C3D4E5F].\n- A command reads one as $FOUND_KEY_0A1B2C3D4E5F.\n- Written back in its own file, the name becomes the key. For the app: save_key (a Coder tells Main)."
		}
		if err != nil {
			if text := err.Error(); p.secrets.hide(text) != text {
				err = errors.New(p.secrets.hide(text))
			}
		}
		return result, err
	}}
}

// HideSignIn holds a service's token, so no text shows it.
func (p *Project) HideSignIn(token string) {
	if p == nil || len(token) < minSecret {
		return
	}
	p.secrets.mu.Lock()
	defer p.secrets.mu.Unlock()
	if p.secrets.signIns == nil {
		p.secrets.signIns = map[string]bool{}
	}
	p.secrets.signIns[token] = true
}

// Hide cuts held and found keys out of a text, as every tool result is.
func (p *Project) Hide(text string) string {
	if p == nil {
		return text
	}
	return p.secrets.hide(text)
}
