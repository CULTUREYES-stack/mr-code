package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

// mcpConfigEntry is one server as other agents' settings and install pages
// write it: Claude, Cursor, VS Code, Codex, OpenCode and Copilot each use
// some of these fields.
type mcpConfigEntry struct {
	Type, URL   string
	ServerURL   string `json:"serverUrl"`
	Command     any
	Args        []string
	Enabled     *bool
	Headers     map[string]any
	Env         map[string]any
	Environment map[string]any
	TokenName   string `toml:"bearer_token_env_var" json:"bearer_token_env_var"`
	Disabled    bool
	// Mr. Code's own fields, read only from his own mcp.json (sharedMCP):
	// another file can never say where a server came from or set it apart.
	Needs          []string
	Here           bool
	From, Source   string
	EnvHTTPHeaders map[string]string `toml:"env_http_headers" json:"env_http_headers"`
	HTTPHeaders    map[string]string `toml:"http_headers" json:"http_headers"`
}

// profile is the entry as Mr. Code connects it. Values stay as written, keys
// included: they live in memory until adoptMCP moves them to the credential
// store, and a saved profile keeps only ${NAME} references.
func (e mcpConfigEntry) profile() (mcpProfile, bool) {
	var command []string
	switch v := e.Command.(type) {
	case string:
		if v != "" {
			command = append([]string{v}, e.Args...)
		}
	case []string:
		command = v
	case []any:
		for _, arg := range v {
			s, ok := arg.(string)
			if !ok {
				command = nil
				break
			}
			command = append(command, s)
		}
	}
	address := cmp.Or(e.URL, e.ServerURL)
	if len(command) == 0 && address == "" {
		return mcpProfile{}, false
	}
	env := map[string]string{}
	for _, settings := range []map[string]any{e.Env, e.Environment} {
		for key, v := range settings {
			if s, ok := v.(string); ok {
				env[key] = s
			}
		}
	}
	headers := map[string]string{}
	for key, v := range e.Headers {
		if s, ok := v.(string); ok {
			headers[key] = s
		}
	}
	maps.Copy(headers, e.HTTPHeaders)
	// Codex names the variable a header's value is read from.
	for header, variable := range e.EnvHTTPHeaders {
		headers[header] = "${" + variable + "}"
	}
	profile := mcpProfile{URL: address, Command: command, Env: env, Headers: headers, TokenEnv: e.TokenName}
	if e.Type == "sse" {
		profile.Transport = "sse"
	}
	if len(profile.Env) == 0 {
		profile.Env = nil
	}
	if len(profile.Headers) == 0 {
		profile.Headers = nil
	}
	return profile, true
}

// onlyReferences keeps the values that are ${NAME} references: what is saved
// in a file never holds a key.
func onlyReferences(values map[string]string) map[string]string {
	var kept map[string]string
	for key, value := range values {
		if mcpVariable.MatchString(value) && !looksLikeKey(mcpVariable.ReplaceAllString(value, "")) {
			if kept == nil {
				kept = map[string]string{}
			}
			kept[key] = value
		}
	}
	return kept
}

// looksLikeKey reports text around a reference that is itself a key, such as
// "Bearer sk-…" written next to nothing: any word of 16 or more characters.
func looksLikeKey(rest string) bool {
	for word := range strings.FieldsSeq(rest) {
		if len(word) >= 16 {
			return true
		}
	}
	return false
}

// MarshalJSON writes a profile without any key: settings and headers keep
// only their ${NAME} references.
func (p mcpProfile) MarshalJSON() ([]byte, error) {
	type plain mcpProfile
	saved := plain(p)
	saved.Env, saved.Headers = onlyReferences(p.Env), onlyReferences(p.Headers)
	if p.Source != "" {
		// Read again from its own config at each connect.
		saved.Env, saved.Headers = nil, nil
	}
	return json.Marshal(saved)
}

var keyNameChar = regexp.MustCompile(`[^A-Z0-9_]+`)

// keyName is the name a setting is kept under: a header's name in capitals.
func keyName(name string) string {
	name = strings.Trim(keyNameChar.ReplaceAllString(strings.ToUpper(name), "_"), "_")
	if name == "" || name[0] >= '0' && name[0] <= '9' {
		name = "KEY_" + name
	}
	return name
}

var (
	keySetting = regexp.MustCompile(`(?i)^-{0,2}([a-z0-9_-]*(?:key|token|secret|password|passwd)|auth|authorization)$`)
	keyInLine  = regexp.MustCompile(`(?i)^-{0,2}([a-z0-9_-]*(?:key|token|secret|password|passwd))=(.+)$`)
)

// lineKey is a key written out in a program's line: --api-key KEY, NAME=KEY,
// or a word shaped like one.
func lineKey(before, word string) (name, key string) {
	plain := func(value string) bool {
		return len(value) < 12 || strings.Contains(value, "${") || strings.ContainsAny(value[:1], "-/.~") || strings.Contains(value, "://")
	}
	if at := keyInLine.FindStringSubmatch(word); at != nil && !plain(at[2]) {
		return keyName(at[1]), at[2]
	}
	if at := keySetting.FindStringSubmatch(before); at != nil && strings.HasPrefix(before, "-") && !plain(word) {
		return keyName(at[1]), word
	}
	if key = secretLike.FindString(word); key != "" {
		return "SERVER_KEY", key
	}
	return "", ""
}

// addressKey is a key written out in an address: ?api_key=KEY.
func addressKey(address string) (name, key string) {
	_, query, _ := strings.Cut(address, "?")
	for part := range strings.SplitSeq(query, "&") {
		if name, key = lineKey("", part); key != "" {
			return name, key
		}
	}
	if key = secretLike.FindString(address); key != "" {
		return "SERVER_KEY", key
	}
	return "", ""
}

// splitKeys moves every value written out in full to keys, leaving ${NAME}
// in its place, so the profile can be saved and the keys kept apart.
func splitKeys(profile mcpProfile) (mcpProfile, map[string]string) {
	keys := map[string]string{}
	move := func(values map[string]string, header bool) map[string]string {
		if values == nil {
			return nil
		}
		out := map[string]string{}
		for key, value := range values {
			if _, kept := onlyReferences(map[string]string{key: value})[key]; kept {
				out[key] = value
				continue
			}
			name := key
			if header {
				name = keyName(key)
			}
			if !envName.MatchString(name) {
				name = keyName(name)
			}
			if other, taken := keys[name]; taken && other != value {
				name += "_2" // a header and a setting of the same name
			}
			keys[name] = value
			out[key] = "${" + name + "}"
		}
		return out
	}
	profile.Command = slices.Clone(profile.Command)
	for i := range profile.Command {
		before := ""
		if i > 0 {
			before = profile.Command[i-1]
		}
		if name, key := lineKey(before, profile.Command[i]); key != "" {
			keys[name] = key
			profile.Command[i] = strings.Replace(profile.Command[i], key, "${"+name+"}", 1)
		}
	}
	if name, key := addressKey(profile.URL); key != "" {
		keys[name] = key
		profile.URL = strings.Replace(profile.URL, key, "${"+name+"}", 1)
	}
	profile.Env = move(profile.Env, false)
	profile.Headers = move(profile.Headers, true)
	return profile, keys
}

// mcpKeysDir is where the marker for a server's kept keys goes; the keys
// themselves are in the system's credential store.
func mcpKeysDir(name string) string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "mcp-keys", "mcp-"+name)
}

// keptMCPKeys are the keys the owner gave for this server.
func keptMCPKeys(name string) map[string]string {
	if mcpKeysDir(name) == "" {
		return nil
	}
	raw, err := secretStore(mcpKeysDir(name), "Mr. Code server "+name, nil)
	if err != nil {
		return nil
	}
	var keys map[string]string
	if json.Unmarshal(raw, &keys) != nil {
		return nil
	}
	return keys
}

// keepMCPKeys adds keys to the ones kept for this server.
func keepMCPKeys(name string, keys map[string]string) error {
	if len(keys) == 0 {
		return nil
	}
	if mcpKeysDir(name) == "" {
		return errors.New("no settings folder on this computer")
	}
	all := keptMCPKeys(name)
	if all == nil {
		all = map[string]string{}
	}
	maps.Copy(all, keys)
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	_, err = secretStore(mcpKeysDir(name), "Mr. Code server "+name, data)
	return err
}

// adoptMCP makes a server found in another agent's settings Mr. Code's own:
// his list keeps its address or program and setting names, the credential
// store keeps its keys, and nothing ties it to that agent's file any more.
// A plugin's server stays with its plugin, and a project's own with the
// project.
func (m *model) adoptMCP(name string, profile mcpProfile, discovered map[string]discoveredMCP) (mcpProfile, error) {
	if profile.Source == "" || !m.launch && inside(m.root, profile.Source) {
		return profile, nil
	}
	for _, server := range discovered {
		if server.source == profile.Source && server.plugin != "" {
			return profile, nil
		}
	}
	own, keys := splitKeys(profile)
	if err := keepMCPKeys(name, keys); err != nil {
		// It starts as before, read from where it was found, until the
		// store can keep its key.
		m.mcpNotice("MCP servers", name+" is still read from "+profile.Source+": this computer's credential store did not keep its key ("+err.Error()+").")
		return profile, nil
	}
	own.From, own.Source = profile.Source, ""
	return own, nil
}

// expandWith fills ${NAME} from the keys kept for the server, then from the
// environment.
func expandWith(value string, keys map[string]string) (string, error) {
	var missing string
	out := mcpVariable.ReplaceAllStringFunc(value, func(ref string) string {
		name := mcpVariable.FindStringSubmatch(ref)[1]
		if v, ok := keys[name]; ok {
			return v
		}
		v, ok := os.LookupEnv(name)
		if !ok && missing == "" {
			missing = name
		}
		return v
	})
	if missing != "" {
		return "", errors.New("needs " + missing + ": connect it again from /mcp to give it, or set " + missing + " in your environment")
	}
	return out, nil
}

// mcpAuth sends a server's key, as a bearer token or in its own headers, to
// that server's own address only.
type mcpAuth struct {
	host    string
	token   string
	headers map[string]string
}

func (a mcpAuth) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	if req.URL.Host == a.host {
		if a.token != "" {
			req.Header.Set("Authorization", "Bearer "+a.token)
		}
		for key, value := range a.headers {
			req.Header.Set(key, value)
		}
	}
	response, err := http.DefaultTransport.RoundTrip(req)
	if err == nil {
		response.Body = http.MaxBytesReader(nil, response.Body, mcpMessageBytes)
	}
	return response, err
}

// noRedirect keeps a request, and the key it carries, at the address given.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// installWords splits an install line as a shell would: quotes keep spaces.
func installWords(line string) []string {
	var words []string
	var word strings.Builder
	quote, started := rune(0), false
	letters := []rune(line)
	for i := 0; i < len(letters); i++ {
		r, next := letters[i], rune(0)
		if i+1 < len(letters) {
			next = letters[i+1]
		}
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(r)
		case r == '\'' || r == '"':
			quote, started = r, true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if started || word.Len() > 0 {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
		case r == '\\' && (next == '\n' || next == '\r' || next == 0):
			// A line continued on the next one.
		case r == '\\' && (next == ' ' || next == '"' || next == '\''):
			word.WriteRune(next)
			i++
		default:
			word.WriteRune(r)
		}
	}
	if started || word.Len() > 0 {
		words = append(words, word.String())
	}
	return words
}

// nameFromAddress is a server's name from its address: mcp.notion.com is
// notion, stitch.googleapis.com is stitch.
func nameFromAddress(address string) string {
	parsed, err := url.Parse(address)
	if err != nil {
		return ""
	}
	for label := range strings.SplitSeq(parsed.Hostname(), ".") {
		label = strings.ToLower(label)
		if label != "" && !slices.Contains([]string{"mcp", "api", "www", "app", "server"}, label) && mcpAlias.MatchString(label) {
			return label
		}
	}
	return ""
}

// parseInstall reads what a server's install page gives, for any agent: an
// address, a settings block ({"mcpServers": …}), or another agent's add line
// (claude mcp add …, codex mcp add …, gemini mcp add …). name, when given,
// names the server; a settings block or line may name it itself.
func parseInstall(name, text string) (string, mcpProfile, error) {
	text = strings.TrimSpace(text)
	read := parseInstallWords
	if strings.HasPrefix(text, "{") {
		read = func(name string, _ []string) (string, mcpProfile, error) { return parseInstallBlock(name, text) }
	}
	return read(name, installWords(text))
}

// addressError refuses an address with settings after ? or a name before @:
// a key there ends up in logs along the way, so Mr. Code sends keys only in
// headers or through a sign-in.
func addressError(profile mcpProfile) error {
	if profile.URL == "" {
		return nil
	}
	if parsed, err := url.Parse(profile.URL); err != nil || parsed.RawQuery != "" || parsed.User != nil {
		return errors.New("this address has settings after ? or a name before @, where a key would travel in the address itself; Mr. Code sends a key only in a header or through a sign-in, so use the way the server's page gives for a header key or a sign-in")
	}
	return nil
}

// parseInstallWords reads an install line already split into words, as a
// shell gives them.
func parseInstallWords(name string, words []string) (string, mcpProfile, error) {
	for i := 0; i+1 < len(words); i++ {
		if words[i] == "mcp" && words[i+1] == "add" {
			words = words[i+2:]
			break
		}
	}
	profile := mcpProfile{}
	var rest []string
	transport := ""
	// Flags of other agents' add lines that take a value; the last ones
	// Mr. Code does not use.
	known := []string{"-t", "--transport", "--type", "-s", "--scope", "-e", "--env", "-H", "--header", "--url", "--bearer-token-env-var", "--timeout", "--description", "--callback-port", "--client-id", "--client-secret"}
	for i := 0; i < len(words); i++ {
		word := words[i]
		flag, inline, hasInline := strings.Cut(word, "=")
		if !strings.HasPrefix(word, "--") {
			flag, hasInline = word, false
		}
		// After the name and a program, every word is the program's own.
		program := len(rest) >= 2 && !strings.Contains(rest[1], "://")
		switch {
		case word == "--":
			rest = append(rest, words[i+1:]...)
			i = len(words)
			continue
		case program:
			rest = append(rest, word)
			continue
		case !slices.Contains(known, flag):
			if !strings.HasPrefix(word, "-") {
				rest = append(rest, word)
			}
			continue
		}
		value := inline
		if !hasInline && i+1 < len(words) {
			i++
			value = words[i]
		}
		switch flag {
		case "-t", "--transport", "--type":
			transport = value
		case "-e", "--env":
			key, v, _ := strings.Cut(value, "=")
			if profile.Env == nil {
				profile.Env = map[string]string{}
			}
			profile.Env[key] = v
		case "-H", "--header":
			key, v, found := strings.Cut(value, ":")
			if !found {
				key, v, _ = strings.Cut(key, "=")
			}
			if profile.Headers == nil {
				profile.Headers = map[string]string{}
			}
			profile.Headers[strings.TrimSpace(key)] = strings.TrimSpace(v)
		case "--url":
			profile.URL = value
		case "--bearer-token-env-var":
			profile.TokenEnv = value
		}
	}
	if len(rest) > 0 && !strings.Contains(rest[0], "://") && (len(rest) > 1 || profile.URL != "") {
		if name == "" {
			name = rest[0]
		}
		rest = rest[1:]
	}
	switch {
	case profile.URL != "":
		if len(rest) > 0 {
			return "", mcpProfile{}, errors.New("give either an address or a program to run, not both")
		}
	case len(rest) == 1 && strings.Contains(rest[0], "://"):
		profile.URL = rest[0]
	case len(rest) > 0:
		profile.Command = rest
	default:
		return "", mcpProfile{}, errors.New("paste the server's address, its settings block, or its install line")
	}
	if transport == "sse" {
		profile.Transport = "sse"
	}
	if name == "" {
		name = nameFromAddress(profile.URL)
	}
	if !mcpAlias.MatchString(name) {
		return "", mcpProfile{}, errors.New("name the server first, in lowercase letters, digits and hyphens: /mcp add <name> <address or line>")
	}
	return name, profile, addressError(profile)
}

// parseInstallBlock reads a settings block: {"mcpServers": {"name": {…}}},
// {"name": {…}}, or one server's own {…} after its name.
func parseInstallBlock(name, text string) (string, mcpProfile, error) {
	var wrapped struct {
		MCPServers map[string]mcpConfigEntry `json:"mcpServers"`
		Servers    map[string]mcpConfigEntry `json:"servers"`
		MCP        map[string]mcpConfigEntry `json:"mcp"`
	}
	var servers map[string]mcpConfigEntry
	if json.Unmarshal([]byte(text), &wrapped) == nil {
		servers = cmpOrMap(wrapped.MCPServers, wrapped.Servers, wrapped.MCP)
	}
	if servers == nil {
		var one mcpConfigEntry
		if json.Unmarshal([]byte(text), &one) == nil {
			if profile, ok := one.profile(); ok {
				if name == "" {
					name = nameFromAddress(profile.URL)
				}
				if !mcpAlias.MatchString(name) {
					return "", mcpProfile{}, errors.New("name the server first: /mcp add <name> {…}")
				}
				return name, profile, addressError(profile)
			}
		}
		_ = json.Unmarshal([]byte(text), &servers)
	}
	var names []string
	for key, entry := range servers {
		if _, ok := entry.profile(); ok && mcpAlias.MatchString(key) {
			names = append(names, key)
		}
	}
	slices.Sort(names)
	switch {
	case len(names) == 0:
		return "", mcpProfile{}, errors.New("the settings block names no server with an address or a program")
	case name != "" && slices.Contains(names, name):
	case len(names) == 1:
		name = names[0]
	default:
		return "", mcpProfile{}, errors.New("the block has " + strings.Join(names, ", ") + ": add one at a time, /mcp add <name> {…}")
	}
	profile, _ := servers[name].profile()
	return name, profile, addressError(profile)
}

// cmpOrMap is the first map that has servers in it.
func cmpOrMap(maps ...map[string]mcpConfigEntry) map[string]mcpConfigEntry {
	for _, m := range maps {
		if len(m) > 0 {
			return m
		}
	}
	return nil
}

// isMCPAdd reports whether a typed line is /mcp add, however it is spaced.
func isMCPAdd(text string) bool {
	parts := strings.Fields(text)
	return len(parts) > 1 && (parts[0] == "/mcp" || parts[0] == "/mcps") && (parts[1] == "add" || bareAdd(parts[1:]))
}

// mcpSubcommands are the words /mcp takes; anything else after it that
// holds an address or a settings block is a server to add.
var mcpSubcommands = []string{"account", "add", "auth", "browse", "connect", "disable", "disconnect", "enable", "everywhere", "here", "list", "presets", "prompt", "prompts", "read", "remove", "resources", "search", "show", "signout", "stdio", "trust"}

// bareAdd is /mcp followed straight by what a server's page gives: its
// address, a name and its address, its settings block, or an install line.
func bareAdd(words []string) bool {
	if len(words) == 0 || slices.Contains(mcpSubcommands, words[0]) {
		return false
	}
	rest := strings.Join(words, " ")
	return strings.Contains(rest, "://") || strings.HasPrefix(rest, "{") || strings.Contains(rest, "mcpServers")
}

// installSecrets are the values a pasted install line writes out in full, in
// any form and whether or not it reads as a server, so the owner's history
// and pastes never keep them: settings (-e, env), headers (-H, headers), and
// values in an address.
func installSecrets(text string) []string {
	var found []string
	keep := func(value string) {
		value = strings.TrimSpace(value)
		if scheme, rest, ok := strings.Cut(value, " "); ok && strings.EqualFold(scheme, "Bearer") {
			value = strings.TrimSpace(rest)
		}
		if len(value) >= 6 && !mcpVariable.MatchString(value) && !slices.Contains(found, value) {
			found = append(found, value)
		}
	}
	words := installWords(text)
	for i, word := range words {
		flag, inline, hasInline := strings.Cut(word, "=")
		if !strings.HasPrefix(word, "--") {
			flag, hasInline = word, false
		}
		value := inline
		if !hasInline && i+1 < len(words) {
			value = words[i+1]
		}
		switch flag {
		case "--client-secret":
			keep(value)
		case "-e", "--env":
			_, v, _ := strings.Cut(value, "=")
			keep(v)
		case "-H", "--header":
			_, v, found := strings.Cut(value, ":")
			if !found {
				_, v, _ = strings.Cut(value, "=")
			}
			keep(v)
		}
		if strings.Contains(word, "://") {
			if parsed, err := url.Parse(strings.Trim(word, `"',`)); err == nil {
				for _, values := range parsed.Query() {
					for _, v := range values {
						keep(v)
					}
				}
				if password, ok := parsed.User.Password(); ok {
					keep(password)
				}
			}
		}
	}
	if start, end := strings.Index(text, "{"), strings.LastIndex(text, "}"); start >= 0 && end > start {
		var block any
		if json.Unmarshal([]byte(text[start:end+1]), &block) == nil {
			// Settings and headers carry keys, and so may an address; a
			// server's program and the names of its key settings do not.
			var values func(v any)
			values = func(v any) {
				switch v := v.(type) {
				case map[string]any:
					for _, inner := range v {
						values(inner)
					}
				case string:
					keep(v)
				}
			}
			var collect func(v any)
			collect = func(v any) {
				object, ok := v.(map[string]any)
				if !ok {
					return
				}
				for key, inner := range object {
					switch key {
					case "env", "environment", "headers", "http_headers":
						values(inner)
					case "url", "serverUrl":
						if address, ok := inner.(string); ok {
							for _, secret := range installSecrets(address) {
								keep(secret)
							}
						}
					case "args", "command", "env_http_headers":
					default:
						collect(inner)
					}
				}
			}
			collect(block)
		}
	}
	return found
}

// hideInstallSecrets writes a pasted install line with its keys taken out.
func hideInstallSecrets(text string) string {
	for _, secret := range installSecrets(text) {
		text = strings.ReplaceAll(text, secret, "[key]")
	}
	return text
}

// settingsDirs is where each project, and the home folder, keeps its settings.
func settingsDirs() []string {
	config, err := os.UserConfigDir()
	if err != nil {
		return nil
	}
	boxes, _ := filepath.Glob(filepath.Join(config, "mrcode", "projects", "*"))
	return append(boxes, filepath.Join(config, "mrcode", "launch"))
}

// mcpCopies are the projects' copies of a server in the owner's list. One
// defined in a project's own config is that project's, so only here counts.
func mcpCopies(name, here string) []string {
	var copies []string
	for _, box := range settingsDirs() {
		path := filepath.Join(box, "mcps", name+".json")
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var copied mcpProfile
		folder, _ := os.ReadFile(filepath.Join(box, "folder"))
		if path != here && json.Unmarshal(data, &copied) == nil && copied.Source != "" && len(folder) > 0 && inside(string(folder), copied.Source) {
			continue
		}
		copies = append(copies, path)
	}
	return copies
}

// forgetUnused takes the sign-ins to an address off this computer, unless a
// server that stays signs in there too.
func forgetUnused(address, leaving string, copies []string) error {
	if address == "" {
		return nil
	}
	there := func(name string, p mcpProfile) bool {
		at, signs := signInAddress(name, p)
		return signs && serviceKey(at, mainAccount) == serviceKey(address, mainAccount)
	}
	shared := sharedMCP()
	for name, profile := range shared {
		if name != leaving && there(name, profile) {
			return nil
		}
	}
	for _, box := range settingsDirs() {
		files, _ := filepath.Glob(filepath.Join(box, "mcps", "*.json"))
		for _, file := range files {
			name := strings.TrimSuffix(filepath.Base(file), ".json")
			if listed, ok := shared[name]; slices.Contains(copies, file) || ok && name != leaving && listed.Source == "" {
				continue // it goes, or the owner's list says where it is now
			}
			var profile mcpProfile
			if data, err := os.ReadFile(file); err == nil && json.Unmarshal(data, &profile) == nil && there(name, profile) {
				return nil
			}
		}
	}
	return forgetService(address)
}

// removeSharedMCP takes a server out of the owner's list, with its kept keys
// and sign-ins, and each project's copy, so it starts nowhere. here is the
// copy of the project it is removed in, if any.
func removeSharedMCP(name, here string) error {
	if !mcpAlias.MatchString(name) {
		return errors.New("no server named " + name)
	}
	copies := mcpCopies(name, here)
	was, _ := listedMCP(name)
	profiles := []mcpProfile{was}
	for _, path := range copies {
		var copied mcpProfile
		if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &copied) == nil {
			profiles = append(profiles, copied)
		}
	}
	for _, profile := range profiles {
		address, _ := signInAddress(name, profile)
		if err := forgetUnused(address, name, copies); err != nil {
			return errors.New(name + " stays in your list: its sign-in could not be taken off this computer. " + err.Error())
		}
	}
	err := changeMCPFile(name, nil)
	for _, path := range copies {
		if removeErr := os.Remove(path); removeErr == nil && errors.Is(err, os.ErrNotExist) {
			err = nil
		}
	}
	if keptMCPKeys(name) != nil {
		_, _ = secretStore(mcpKeysDir(name), "Mr. Code server "+name, []byte("{}"))
	}
	_ = os.RemoveAll(mcpKeysDir(name))
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("no server named " + name + " in Mr. Code's list")
	}
	return err
}

// mcpCLI is mrcode mcp add|list|remove, for a terminal or a script, as other
// agents have it: the same list the /mcp screen keeps.
func mcpCLI(args []string, ask func(prompt string) (string, error)) (string, error) {
	usage := "Usage:\n  mrcode mcp add <name> <address>                 a server on the internet\n  mrcode mcp add <name> -- <program> [args…]      a program on this computer\n  mrcode mcp add <name> '<settings block>'        what a server's page gives\n  mrcode mcp add <the line a page gives for another agent, such as claude mcp add …>\n  mrcode mcp list\n  mrcode mcp remove <name>\nA key it needs is asked for and kept in this computer's credential store."
	if len(args) == 0 {
		return usage, nil
	}
	switch args[0] {
	case "list", "ls":
		servers := sharedMCP()
		if len(servers) == 0 {
			return "No servers yet. mrcode mcp add adds one.", nil
		}
		var lines []string
		for _, name := range slices.Sorted(maps.Keys(servers)) {
			profile := servers[name]
			where := cmp.Or(profile.URL, strings.Join(profile.Command, " "))
			if profile.Source != "" {
				where += " · read from " + profile.Source
			}
			if profile.Here {
				where += " · only where you connected it"
			}
			lines = append(lines, name+"  "+where)
		}
		return strings.Join(lines, "\n"), nil
	case "remove", "rm":
		if len(args) != 2 {
			return "", errors.New("mrcode mcp remove <name>")
		}
		if err := removeSharedMCP(args[1], ""); err != nil {
			return "", err
		}
		return args[1] + " removed from Mr. Code's list.", nil
	case "add":
	default:
		return "", errors.New(usage)
	}
	words := args[1:]
	var name string
	var profile mcpProfile
	var err error
	if len(words) == 2 && strings.HasPrefix(strings.TrimSpace(words[1]), "{") {
		name, profile, err = parseInstall(words[0], words[1])
	} else if len(words) == 1 && strings.HasPrefix(strings.TrimSpace(words[0]), "{") {
		name, profile, err = parseInstall("", words[0])
	} else {
		name, profile, err = parseInstallWords("", words)
	}
	if err != nil {
		return "", err
	}
	own, keys := splitKeys(profile)
	own.keys = keys // kept once every one is given
	for _, key := range missingKeys(name, own) {
		if ask == nil {
			return "", errors.New(name + " needs " + key + ": set it in your environment, or run this in a terminal to be asked for it")
		}
		value, err := ask(name + " needs its key " + key + " (hidden as you type): ")
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(value) == "" {
			return "", errors.New("no key given for " + key + "; nothing was added")
		}
		keys[key] = strings.TrimSpace(value)
	}
	if err := keepMCPKeys(name, keys); err != nil {
		return "", errors.New("this computer's credential store did not keep its key (" + err.Error() + "); set it in your environment and give it as ${NAME} instead")
	}
	replaced := replaces(name, own)
	if err := saveSharedMCP(name, own); err != nil {
		return "", err
	}
	if replaced != "" {
		replaced = " " + replaced
	}
	return name + " added." + replaced + " Mr. Code connects it in every project when he starts; a sign-in, if it asks for one, opens in the browser then.", nil
}

// missingKeys are the keys a server names, ${NAME} or its token's variable,
// that neither its kept keys nor the environment fill.
func missingKeys(name string, profile mcpProfile) []string {
	kept := keptMCPKeys(name)
	var missing []string
	values := append(slices.Clone(profile.Command), profile.URL)
	if profile.TokenEnv != "" {
		values = append(values, "${"+profile.TokenEnv+"}")
	}
	values = append(values, slices.Collect(maps.Values(profile.Env))...)
	values = append(values, slices.Collect(maps.Values(profile.Headers))...)
	for _, need := range profile.Needs {
		if key, optional := strings.CutSuffix(need, "?"); !optional {
			values = append(values, "${"+key+"}")
		}
	}
	for _, value := range values {
		for _, ref := range mcpVariable.FindAllStringSubmatch(value, -1) {
			key := ref[1]
			if _, ok := kept[key]; ok || slices.Contains(missing, key) {
				continue
			}
			if _, ok := profile.keys[key]; ok {
				continue
			}
			if _, ok := os.LookupEnv(key); !ok {
				missing = append(missing, key)
			}
		}
	}
	return missing
}

// askMissingKeys asks the owner, in a box that shows only dots, for each key
// a server needs and does not have, and keeps it in the credential store.
// Where that store is not there, the key holds for this session only.
func (m *model) askMissingKeys(name string, profile *mcpProfile) error {
	for _, key := range missingKeys(name, *profile) {
		reply := make(chan string, 1)
		ask := approvalMsg{ctx: m.mcpContext, prompt: name + " needs its key " + key + ". Paste it here: Mr. Code keeps it in this computer's credential store, never in a file or the chat.", reply: reply, secret: key}
		select {
		case m.approvalQueue <- ask:
		case <-m.mcpContext.Done():
			return m.mcpContext.Err()
		}
		var value string
		select {
		case value = <-reply:
		case <-m.mcpContext.Done():
			return m.mcpContext.Err()
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return errors.New("needs " + key + "; no key was given. Connect it again from /mcp when you have it")
		}
		if err := keepMCPKeys(name, map[string]string{key: value}); err != nil {
			if profile.keys == nil {
				profile.keys = map[string]string{}
			}
			profile.keys[key] = value
			logEvent("mcp", "key held for this session only", err)
		}
	}
	return nil
}

const inDiscussion = "a discussion does not use them"

// serversNote tells the model every server it has: those connected, with
// their tools, those that did not connect and why, and those it can connect
// itself, by where they come from; and the plugins installed. It is given
// when it changes. In a discussion the servers are not used; where the turn
// has no mcp_servers, the owner sets them up.
func (m *model) serversNote(discussing, setUp bool) string {
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(m.mcpClients)) {
		count := 0
		for _, tool := range m.mcpClients[name].tools {
			if !m.mcpDisabled[tool.Spec().Name] {
				count++
			}
		}
		lines = append(lines, "- "+name+": connected, "+tasksWordAs(count, "tool")+" named mcp_"+name+"_…"+serverSays(name, m.mcpClients[name]))
	}
	// Known servers alone are not worth a note: something of the owner's is.
	owners := len(lines) > 0
	if len(lines) == 0 {
		lines = append(lines, "No MCP server is connected now.")
	}
	for _, name := range slices.Sorted(maps.Keys(m.mcpFailed)) {
		if _, ok := m.mcpClients[name]; !ok {
			first, _, _ := strings.Cut(m.mcpFailed[name], "\n")
			lines = append(lines, "- "+name+": did not connect: "+first)
			owners = true
		}
	}
	if problem := m.serversProblem(); problem != "" {
		owners = true
		lines = append(lines, "- "+problem)
	}
	// The rest, by where they come from, as the owner's /mcp list shows them.
	labels := map[string]string{groupSaved: "In your list, not connected here", groupProject: "In this project's own settings", groupPreset: "Known servers"}
	var order []string
	names := map[string][]string{}
	others := ""
	entries, _ := m.mcpEntriesOf(false)
	for _, entry := range entries {
		if _, failed := m.mcpFailed[entry.name]; entry.connected || entry.problem || failed {
			continue
		}
		if entry.bringIn {
			others = entry.detail
			continue
		}
		label := labels[entry.group]
		if strings.HasPrefix(entry.group, groupPlugins) {
			label = "Come with your plugins"
		}
		if label == "" {
			label = entry.group
		}
		owners = owners || entry.group != groupPreset
		if _, seen := names[label]; !seen {
			order = append(order, label)
		}
		names[label] = append(names[label], entry.name)
	}
	// A long list is only counted: every request carries this note.
	room := 400
	named := map[bool]string{true: "mcp_servers list names them", false: "the owner sees them in /mcp"}[setUp && !discussing]
	for _, label := range order {
		list := names[label]
		slices.Sort(list)
		line := fmt.Sprintf("Not connected · %s (%d): %s", label, len(list), strings.Join(list, ", "))
		if len(line) > room {
			line = fmt.Sprintf("Not connected · %s: %d; %s", label, len(list), named)
		}
		room -= len(line)
		lines = append(lines, line)
	}
	if others != "" {
		owners = true
		lines = append(lines, "Other agents' servers: "+strings.SplitN(others, " · ", 2)[0]+", theirs until the owner brings them in from /mcp")
	}
	var plugins []string
	for _, p := range loadPlugins(pluginConfigDir()).Installed {
		plugins = append(plugins, p.Name)
	}
	if len(plugins) > 0 {
		slices.Sort(plugins)
		plugins = slices.Compact(plugins)
		line := fmt.Sprintf("Plugins installed (%d): %s", len(plugins), strings.Join(plugins, ", "))
		if len(line) > 400 {
			line = fmt.Sprintf("Plugins installed: %d; %s", len(plugins), named)
		}
		lines = append(lines, line)
	}
	owners = owners || len(plugins) > 0
	note := ""
	switch {
	case !owners && (m.serversSaid == "" || m.serversSaidIn != m.sessionPath):
	case !owners:
		note = agent.NotePrefix + "No MCP server is connected now."
	case discussing:
		note = agent.NotePrefix + "Your MCP servers and plugins, as of now (" + inDiscussion + "):\n" + strings.Join(lines, "\n")
	case !setUp:
		note = agent.NotePrefix + "Your MCP servers and plugins, as of now:\n" + strings.Join(lines, "\n") + "\n- " + m.useServers() + "\n- Setting one up: the owner, with /mcp."
	default:
		note = agent.NotePrefix + "Your MCP servers and plugins, as of now:\n" + strings.Join(lines, "\n") + "\n- " + m.useServers() + "\n- Not connected, or new: mcp_servers."
	}
	if m.serversSaidIn == m.sessionPath && note == m.serversSaid || note == "" {
		return ""
	}
	m.serversSaid, m.serversSaidIn = note, m.sessionPath
	return note
}

// useServers says how the tools of connected servers are reached.
func (m *model) useServers() string {
	if agent.InRooms(m.connectedTools()) {
		return "A connected server's tools come before the shell for the same thing. Find them with find_server_tools."
	}
	return "A connected server's tools (mcp_…) come before the shell for the same thing."
}
