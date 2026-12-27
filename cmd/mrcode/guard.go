package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

type approvalRule struct {
	Tool    string `json:"tool"`
	Pattern string `json:"pattern"`
	Action  string `json:"action"`
	Global  bool   `json:"global,omitempty"`
	// Offline: the owner allowed it with the network closed, so with the
	// network open it asks. A rule saved before this covers both, as it did.
	Offline bool `json:"offline,omitempty"`
}

// trustProject reports whether the project is trusted and whether the owner has
// already decided. An untrusted project must not have its instruction files,
// hooks, or auto-discovered MCP servers loaded. A "no" decision persists so the
// prompt does not reappear every session.
func (m *model) trustProject() (trusted bool, decided bool) {
	data, err := os.ReadFile(filepath.Join(m.settingsDir(), "trusted"))
	if err != nil {
		return false, false
	}
	return strings.TrimSpace(string(data)) == "yes", true
}

func (m *model) setTrust(trusted bool) error {
	value := "no"
	if trusted {
		value = "yes"
	}
	// Trusting the project trusts its hooks as they are now; a hook that
	// changes later (a command or an edit can write it) runs only after the
	// project is trusted again.
	sums, _ := json.Marshal(hookSums(m.root))
	hookWarnMu.Lock()
	m.hookWarned = nil
	hookWarnMu.Unlock()
	if !trusted {
		sums = []byte("{}")
	}
	if err := writeState(filepath.Join(m.settingsDir(), "hooks.trusted"), sums, false); err != nil {
		return err
	}
	return writeState(filepath.Join(m.settingsDir(), "trusted"), []byte(value), false)
}

// hookWarnMu guards hookWarned: hooks run from the screen and from a turn.
var hookWarnMu sync.Mutex

// hookPhases are the moments a project's hooks run at.
var hookPhases = []string{"before", "after", "start", "message", "summary", "stop"}

// hookSums fingerprints the project's hook files.
func hookSums(root string) map[string]string {
	sums := map[string]string{}
	for _, phase := range hookPhases {
		if data, err := os.ReadFile(filepath.Join(root, ".mrcode", "hooks", phase)); err == nil {
			sum := sha256.Sum256(data)
			sums[phase] = hex.EncodeToString(sum[:])
		}
	}
	return sums
}

// hookTrusted reports whether a hook is the one the owner trusted.
func (m *model) hookTrusted(phase string) bool {
	sum := m.trustedHooks()[phase]
	return sum != "" && sum == hookSums(m.root)[phase]
}

// hookChosen reports a hook the owner trusted, whatever became of it.
func (m *model) hookChosen(phase string) bool { return m.trustedHooks()[phase] != "" }

func (m *model) trustedHooks() map[string]string {
	var trusted map[string]string
	data, err := os.ReadFile(filepath.Join(m.settingsDir(), "hooks.trusted"))
	if err != nil || json.Unmarshal(data, &trusted) != nil {
		return nil
	}
	return trusted
}

// Rules live in two places: the owner's rules for every project in the
// mrcode config folder, and this project's own rules in its box.
func globalRulesPath() string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "rules.json")
}

func readRules(path string, global bool) []approvalRule {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var list []approvalRule
	if json.Unmarshal(data, &list) != nil {
		return nil
	}
	for i := range list {
		list[i].Global = list[i].Global || global
	}
	return list
}

// rulesFault names a rules file that is there and cannot be read as rules,
// so it is neither ignored in silence nor written over.
func rulesFault(paths ...string) error {
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if path == "" || errors.Is(err, os.ErrNotExist) {
			continue
		}
		var list []approvalRule
		if err == nil {
			err = json.Unmarshal(data, &list)
		}
		if err != nil {
			return fmt.Errorf("the rules in %s hold nothing until the file is fixed (%w); it is left as it is", path, err)
		}
	}
	return nil
}

func (m *model) rulesPaths() []string {
	paths := []string{globalRulesPath()}
	if m.stateDir != "" {
		paths = append(paths, filepath.Join(m.settingsDir(), "rules.json"))
	}
	return paths
}

func (m *model) loadRules() []approvalRule {
	var project []approvalRule
	if m.stateDir != "" {
		project = readRules(filepath.Join(m.settingsDir(), "rules.json"), false)
	}
	return append(readRules(globalRulesPath(), true), project...)
}

func (m *model) saveRules(rules []approvalRule) error {
	if err := rulesFault(m.rulesPaths()...); err != nil {
		return err
	}
	var global, project []approvalRule
	for _, r := range rules {
		if r.Global {
			global = append(global, r)
		} else {
			project = append(project, r)
		}
	}
	write := func(path string, list []approvalRule) error {
		if list == nil {
			list = []approvalRule{}
		}
		data, err := json.MarshalIndent(list, "", "  ")
		if err != nil {
			return err
		}
		// Write only a file whose rules changed, so saving a project rule
		// never rewrites the rules for every project.
		old, readErr := os.ReadFile(path)
		if readErr == nil && string(old) == string(data) || readErr != nil && len(list) == 0 {
			return nil
		}
		return writeState(path, data, false)
	}
	var errs []error
	if path := globalRulesPath(); path != "" {
		errs = append(errs, write(path, global))
	}
	if m.stateDir != "" {
		errs = append(errs, write(filepath.Join(m.settingsDir(), "rules.json"), project))
	}
	return errors.Join(errs...)
}

func (m *model) addRule(tool, pattern, action string, global ...bool) error {
	return m.allowRule(approvalRule{Tool: tool, Pattern: pattern, Action: action, Global: len(global) > 0 && global[0]})
}

// holdRules keeps the saved rules to this window while it changes them.
func (m *model) holdRules() (func(), error) {
	if path := globalRulesPath(); path != "" {
		return holdFile(path)
	}
	return holdFile(filepath.Join(m.settingsDir(), "rules.json"))
}

// allowRule saves a rule in place of the one for the same step.
func (m *model) allowRule(rule approvalRule) error {
	release, err := m.holdRules()
	if err != nil {
		return err
	}
	defer release()
	rules := m.loadRules()
	for i := range rules {
		if rules[i].Tool == rule.Tool && rules[i].Pattern == rule.Pattern && rules[i].Global == rule.Global {
			rules[i] = rule
			return m.saveRules(rules)
		}
	}
	return m.saveRules(append(rules, rule))
}

// normalizeTool names the kind of a step from the exact label its tool asks
// with, or from the owner's word in /rules add. Nothing is guessed from parts
// of a name: an MCP tool called run_query is an MCP step, never a command.
func normalizeTool(action string) string {
	a := strings.ToLower(strings.TrimSpace(action))
	switch {
	case a == "run command", a == "run", a == "command", a == "shell", a == "bash":
		return "run command"
	case a == "edit file", a == "edit", a == "write", a == "file":
		return "edit file"
	case a == strings.ToLower(tools.ReadFolderAction), a == "read", a == "folder":
		return "read folder"
	case a == "fetch web page", a == "search the web", a == "web", a == "fetch":
		return "web"
	case a == "mcp", strings.HasPrefix(a, "mcp · "):
		return "mcp"
	}
	return a
}

// The steps that reach past the project's box, by their rule names.
var (
	useSite        = normalizeTool(tools.UseSiteAction)
	ownerBrowser   = normalizeTool(tools.OwnerBrowserAction)
	wholeComputer  = normalizeTool(tools.ComputerAction)
	outsideSandbox = normalizeTool(tools.OutsideSandboxAction)
	addExtension   = normalizeTool(tools.AddExtensionAction)
)

func patternMatches(pattern, target string) bool {
	pattern = strings.TrimSpace(pattern)
	target = strings.TrimSpace(target)
	if pattern == "" {
		return false
	}
	if strings.Contains(pattern, "*") {
		// A star stands for anything, slashes too: rm * covers rm -rf a/b.
		pieces := strings.Split(pattern, "*")
		for i := range pieces {
			pieces[i] = regexp.QuoteMeta(pieces[i])
		}
		matched, _ := regexp.MatchString("(?s)^"+strings.Join(pieces, ".*")+"$", target)
		return matched
	}
	return target == pattern || strings.HasPrefix(target, pattern+" ")
}

// sameProgram is a command with its program named the one way it has where
// names ignore case: RM and rm.exe are rm. For deny rules.
func sameProgram(command string) string {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return command
	}
	program, rest, more := strings.Cut(strings.TrimSpace(command), " ")
	program = strings.TrimSuffix(strings.ToLower(program), ".exe")
	if more {
		return program + " " + rest
	}
	return program
}

// checkRule reports allow, deny, or "" (no rule) for an action+detail pair.
// A rule matches only when its tool matches the action AND its pattern matches
// the target (command part or file path). Deny wins over allow. Global rules
// match every project; project-relative rules match only this project.
func (m *model) checkRule(action, detail string) (string, bool) {
	if m.forbidden(action, detail) {
		return "deny", true
	}
	// Rules allowed "for this session" hold until Mr. Code closes.
	rules := append(m.loadRules(), m.sessionRules...)
	want := normalizeTool(action)
	if want == "edit file" {
		target := editPathOf(detail)
		if target == "" {
			return "", false
		}
		foundAllow := false
		for _, r := range rules {
			if normalizeTool(r.Tool) != want {
				continue
			}
			// A relative folder is read inside the open project, so a rule for
			// all projects allows that folder in each of them.
			if !m.underFolder(target, r.Pattern) {
				continue
			}
			if r.Action == "deny" {
				return "deny", true
			}
			foundAllow = true
		}
		if foundAllow {
			return "allow", true
		}
		return "", false
	}
	if want == "read folder" || want == "web" {
		// A folder covers what is in it; a site covers its own sub-sites.
		target := rulePattern(action, detail)
		covers := func(pattern string) bool {
			if want == "web" {
				return pattern == "*" || pattern == detail || siteCovers(pattern, target)
			}
			if tools.LaunchFolder(pattern) {
				// The home folder's own files, never everything under it.
				return target == filepath.Clean(pattern)
			}
			return pathWithinDir(target, filepath.Clean(pattern))
		}
		verdict := ""
		for _, r := range rules {
			if normalizeTool(r.Tool) != want || !covers(strings.TrimSpace(r.Pattern)) {
				continue
			}
			if r.Action == "deny" {
				return "deny", true
			}
			verdict = "allow"
		}
		return verdict, verdict != ""
	}
	if want == useSite || want == ownerBrowser {
		// A site covers its own sub-sites, and one never allowed on the web is
		// not used either.
		target, verdict := rulePattern(action, detail), ""
		for _, r := range rules {
			tool, pattern := normalizeTool(r.Tool), strings.TrimSpace(r.Pattern)
			if tool != want && !(tool == "web" && r.Action == "deny") || pattern != "*" && !siteCovers(pattern, target) {
				continue
			}
			if r.Action == "deny" {
				return "deny", true
			}
			verdict = "allow"
		}
		return verdict, verdict != ""
	}
	if want == wholeComputer {
		detail = tools.WholeComputer
	}
	if want == outsideSandbox {
		// "Never allow" a command holds here too; a yes to it inside the
		// sandbox is not a yes outside.
		var kept []approvalRule
		for _, r := range rules {
			switch tool := normalizeTool(r.Tool); {
			case tool == outsideSandbox:
				r.Tool = "run command"
			case tool != "run command" || r.Action != "deny":
				continue
			}
			kept = append(kept, r)
		}
		return commandRule(kept, rulePattern(action, detail))
	}
	if want == "run command" {
		if outsideFolder(detail) != "" {
			// A rule for a program speaks for this project only.
			rules = slices.DeleteFunc(rules, func(r approvalRule) bool { return r.Action != "deny" })
		}
		if !networkClosed(detail) {
			rules = slices.DeleteFunc(rules, func(r approvalRule) bool { return r.Offline && r.Action != "deny" })
		}
		cmd := rulePattern("run command", detail)
		if cmd == "" {
			cmd = strings.TrimSpace(detail)
		}
		return commandRule(rules, cmd)
	}
	if want == normalizeTool(scopeAction) || want == "mcp" {
		detail = rulePattern(action, detail)
	}
	verdict := ""
	for _, r := range rules {
		matches := patternMatches(r.Pattern, detail)
		if want == "mcp" {
			// A tool's name only: one tool never covers another.
			matches = strings.TrimSpace(r.Pattern) == detail
		}
		if normalizeTool(r.Tool) != want || !matches {
			continue
		}
		if r.Action == "deny" {
			return "deny", true
		}
		verdict = "allow"
	}
	return verdict, verdict != ""
}

// networkClosed reports a command step whose network stays shut.
func networkClosed(detail string) bool {
	facts, _, _ := strings.Cut(detail, "Command: ")
	return strings.Contains(facts, "Network: closed")
}

// mentionsDenied reports a command that names a denied program anywhere, as
// a word, a path (/bin/rm) or quoted ("rm"): sudo -u x rm, xargs rm and
// sh -c 'rm x' all run it. Such a command is never allowed by a rule; the
// owner is asked.
func mentionsDenied(rules []approvalRule, cmd string) bool {
	words := strings.FieldsFunc(cmd, func(r rune) bool {
		return strings.ContainsRune(" \t\n;&|()<>{}'\"`$=", r)
	})
	for _, r := range rules {
		if normalizeTool(r.Tool) != "run command" || r.Action != "deny" {
			continue
		}
		// Every word of the deny, in order: a deny for "git push" asks about
		// "sudo git push", never about every git command.
		want := strings.Fields(r.Pattern)
		at := 0
		for _, word := range words {
			if at < len(want) && (word == want[at] || at == 0 && filepath.Base(strings.ReplaceAll(word, "\\", "")) == want[at]) {
				at++
			}
		}
		if len(want) > 0 && at == len(want) {
			return true
		}
	}
	return false
}

// bareCommand strips what stands in front of the command that actually runs:
// grouping, shell words, variable settings, wrappers and escapes.
func bareCommand(part string) string {
	for {
		part = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(part), "({!"))
		part = strings.TrimSpace(strings.TrimRight(part, ")}"))
		first, rest, _ := strings.Cut(part, " ")
		switch {
		case first == "":
			return part
		case shellWord[first]:
			part = rest
		case strings.Contains(first, "=") && !strings.HasPrefix(first, "="):
			part = rest
		case strings.Contains(first, "\\"):
			part = strings.ReplaceAll(first, "\\", "") + " " + rest
			part = strings.TrimSpace(part)
			if !strings.Contains(part, " ") {
				return part
			}
			first, rest, _ = strings.Cut(part, " ")
			if !shellWord[first] {
				return part
			}
			part = rest
		default:
			return part
		}
	}
}

// shellWord are words that start another command rather than being one.
var shellWord = map[string]bool{
	"if": true, "then": true, "else": true, "elif": true, "do": true, "while": true, "until": true,
	"time": true, "exec": true, "command": true, "builtin": true, "env": true, "nohup": true,
	"sudo": true, "doas": true, "nice": true, "xargs": true, "eval": true,
}

// commandRule decides a shell command against the saved rules.
//   - A deny matches the start of the whole command or of any part of it,
//     including commands hidden inside $(...), backticks and <(...).
//   - A rule naming the whole command exactly allows it.
//   - Otherwise every part must be allowed, and a command whose meaning a
//     prefix cannot capture (a hidden command, an escape, a comment, a
//     redirect to a file, an open quote) is never allowed by a prefix.
func commandRule(rules []approvalRule, cmd string) (string, bool) {
	cmd = strings.TrimSpace(cmd)
	parts, complex := scanCommand(cmd)
	allowAll := len(parts) > 0
	exact := false
	for _, r := range rules {
		if normalizeTool(r.Tool) != "run command" || r.Action != "deny" {
			continue
		}
		if patternMatches(r.Pattern, cmd) {
			return "deny", true
		}
		for _, part := range parts {
			for _, run := range runsOf(part, 0) {
				if patternMatches(r.Pattern, run) || patternMatches(sameProgram(r.Pattern), sameProgram(run)) {
					return "deny", true
				}
			}
		}
	}
	for _, r := range rules {
		if normalizeTool(r.Tool) == "run command" && r.Action == "allow" && strings.TrimSpace(r.Pattern) == cmd {
			exact = true
		}
	}
	if exact {
		return "allow", true
	}
	// A name no rule can read ($'\x72m', r${x}m) or one that is only
	// mentioned (echo rm) is the owner's to decide.
	if mentionsDenied(rules, unquoted(cmd)) || mentionsDenied(rules, cmd) || hasDenyRule(rules) && hiddenName(parts) {
		return "ask", true
	}
	if complex {
		return "", false
	}
	for _, part := range parts {
		allowed := false
		for _, r := range rules {
			if normalizeTool(r.Tool) == "run command" && r.Action == "allow" && patternMatches(r.Pattern, part) {
				allowed = true
				break
			}
		}
		if runs := runsOf(part, 0); strings.HasPrefix(part, "find ") && len(runs) > 1 {
			// What find runs or deletes needs a yes of its own.
			allowed = allowed && isPlainAllowed(rules, runs[1:])
		}
		allowAll = allowAll && allowed
	}
	if allowAll {
		return "allow", true
	}
	return "", false
}

// isPlainAllowed reports that a rule of the owner's allows each command.
func isPlainAllowed(rules []approvalRule, runs []string) bool {
	return !slices.ContainsFunc(runs, func(run string) bool {
		return !slices.ContainsFunc(rules, func(r approvalRule) bool {
			return normalizeTool(r.Tool) == "run command" && r.Action == "allow" && patternMatches(r.Pattern, run)
		})
	})
}

// scanCommand splits a shell line into the commands it runs, the way a shell
// reads it: quotes, escapes, ; && || | & and new lines. Commands hidden in
// $(...), backticks, <(...) and >(...) are returned as parts too. complex
// reports anything a prefix rule cannot judge safely.
func scanCommand(cmd string) (parts []string, complex bool) {
	var current strings.Builder
	flush := func() {
		if part := strings.TrimSpace(current.String()); part != "" {
			// "(rm x)", "{ rm x", "then rm x", "X=1 rm x", "\\rm x": the command
			// that runs is what a rule is about. A part that needed this is
			// never allowed by a prefix.
			if bare := bareCommand(part); bare != part {
				complex = true
				part = bare
			}
			if part != "" {
				parts = append(parts, part)
			}
		}
		current.Reset()
	}
	inner := func(body string) {
		sub, _ := scanCommand(body)
		parts = append(parts, sub...)
		complex = true
	}
	// closing finds the ) that closes an opening ( at i, minding quotes.
	closing := func(i int) int {
		depth, quote := 0, byte(0)
		for ; i < len(cmd); i++ {
			c := cmd[i]
			switch {
			case quote != 0:
				if c == '\\' && quote == '"' {
					i++
				} else if c == quote {
					quote = 0
				}
			case c == '\\':
				i++
			case c == '\'' || c == '"':
				quote = c
			case c == '(':
				depth++
			case c == ')':
				depth--
				if depth == 0 {
					return i
				}
			}
		}
		return -1
	}
	quote := byte(0)
	wordStart := true
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if quote == '\'' {
			current.WriteByte(c)
			if c == '\'' {
				quote = 0
			}
			continue
		}
		switch {
		case c == '\\':
			complex = true
			current.WriteByte(c)
			if i+1 < len(cmd) {
				i++
				current.WriteByte(cmd[i])
			}
		case c == '$' && i+1 < len(cmd) && (cmd[i+1] == '\'' || cmd[i+1] == '"'):
			// $'...' and $"..." read escapes the plain quotes do not.
			complex = true
			current.WriteByte(c)
		case c == '$' && i+1 < len(cmd) && cmd[i+1] == '(':
			end := closing(i + 1)
			if end < 0 {
				return append(parts, strings.TrimSpace(cmd[i:])), true
			}
			inner(cmd[i+2 : end])
			current.WriteString(cmd[i : end+1])
			i = end
		case c == '`':
			end := strings.IndexByte(cmd[i+1:], '`')
			if end < 0 {
				return append(parts, strings.TrimSpace(cmd[i:])), true
			}
			inner(cmd[i+1 : i+1+end])
			current.WriteString(cmd[i : i+2+end])
			i += 1 + end
		case quote == '"':
			current.WriteByte(c)
			if c == '"' {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
			current.WriteByte(c)
		case (c == '<' || c == '>') && i+1 < len(cmd) && cmd[i+1] == '(':
			end := closing(i + 1)
			if end < 0 {
				return append(parts, strings.TrimSpace(cmd[i:])), true
			}
			inner(cmd[i+2 : end])
			current.WriteString(cmd[i : end+1])
			i = end
		case c == '>' || c == '<':
			// 2>&1 and >&2 only join output streams; anything else names a file.
			if c == '>' && i+2 < len(cmd) && cmd[i+1] == '&' && (cmd[i+2] >= '0' && cmd[i+2] <= '9' || cmd[i+2] == '-') {
				current.WriteString(cmd[i : i+3])
				i += 2
			} else {
				complex = true
				current.WriteByte(c)
			}
		case c == '#' && wordStart:
			complex = true
			current.WriteString(cmd[i:])
			i = len(cmd)
		case c == '\n' || c == '\r' || c == ';':
			flush()
		case c == '&' || c == '|':
			flush()
			if i+1 < len(cmd) && cmd[i+1] == c {
				i++
			}
		default:
			current.WriteByte(c)
		}
		wordStart = c == ' ' || c == '\t' || c == ';' || c == '&' || c == '|' || c == '(' || c == '\n'
	}
	if quote != 0 {
		complex = true
	}
	flush()
	return parts, complex
}

// editPathOf pulls the "Path: X" value out of an edit approval detail.
func editPathOf(detail string) string {
	for _, line := range strings.Split(detail, "\n") {
		if p, ok := strings.CutPrefix(line, "Path: "); ok {
			return strings.TrimSpace(p)
		}
	}
	return ""
}

// pathWithinDir reports whether path is the directory dir or lives inside it.
func pathWithinDir(path, dir string) bool {
	if dir == "" || path == "" {
		return false
	}
	dir = strings.TrimRight(dir, string(filepath.Separator))
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// siteCovers reports whether a saved site covers another: itself and its
// sub-sites. One saved with a port covers that port; one saved without covers
// them all, as every rule saved before ports were told apart does.
func siteCovers(saved, site string) bool {
	if _, _, err := net.SplitHostPort(saved); err != nil {
		if host, _, err := net.SplitHostPort(site); err == nil {
			site = host
		}
	}
	return site != "" && (site == saved || strings.HasSuffix(site, "."+saved))
}

// rulePattern extracts the stable identifier [A] should save: the command for
// shell actions, the file path for edit actions.
func rulePattern(action, detail string) string {
	switch normalizeTool(action) {
	case useSite, ownerBrowser:
		where, _, _ := strings.Cut(detail, " · ")
		if where == tools.OpenTabs {
			return where
		}
		if site, err := url.Parse(where); err == nil {
			return strings.TrimPrefix(strings.ToLower(site.Hostname()), "www.") + tools.OwnPort(site)
		}
	case wholeComputer:
		return tools.WholeComputer
	case "run command", outsideSandbox:
		// The command is the last field and may span lines: all of it is the
		// command the rule names.
		if _, cmd, ok := strings.Cut(detail, "Command: "); ok {
			return strings.TrimSpace(cmd)
		}
	case "edit file":
		// [A] on an edit allows the whole directory, not just one file.
		// A file at the top of the project is allowed by itself: its folder
		// would be the whole project.
		if folder := outsideFolder(detail); folder != "" {
			return folder
		}
		if p := editPathOf(detail); p != "" {
			// Shown and saved with "/", the way the model and the owner write paths.
			if dir := path.Dir(filepath.ToSlash(p)); dir != "." && dir != "/" {
				return dir
			}
			return p
		}
	case normalizeTool(scopeAction):
		return anyProjectFile
	case "mcp":
		// One tool of one server, whatever it is given.
		if _, tool, ok := strings.Cut(action, " · "); ok {
			return tool
		}
	case normalizeTool(tools.LookAction):
		// One app: its address, or the project's own pages.
		where, _, _ := strings.Cut(detail, " · ")
		return where
	case "read folder":
		return strings.TrimPrefix(detail, "Folder: ")
	case "web":
		if strings.HasPrefix(detail, "Search: ") {
			return "web searches"
		}
		// The site, so one answer covers its pages.
		if target, err := url.Parse(detail); err == nil && target.Hostname() != "" {
			return strings.TrimPrefix(strings.ToLower(target.Hostname()), "www.") + tools.OwnPort(target)
		}
	}
	return ""
}

// outsideFolder is the folder outside the open project that a step changes,
// or "". A command is the last part of the detail, so nothing in it counts.
func outsideFolder(detail string) string {
	facts, _, _ := strings.Cut(detail, "Command: ")
	for _, line := range strings.Split(facts, "\n") {
		if folder, ok := strings.CutPrefix(line, tools.OutsideLine); ok {
			return folder
		}
	}
	return ""
}

// interpreters run the script or module named after them, so a rule names it.
var interpreters = toolSet("python", "python3", "node", "bash", "sh", "zsh", "ruby", "perl", "php", "deno", "bun", "lua", "Rscript", "osascript", "pwsh")

// commandWrappers run another command; a rule for them is the exact command.
var commandWrappers = toolSet("sudo", "env", "xargs", "nohup", "time", "timeout", "nice", "exec", "eval", "command", "builtin", "watch", "doas")

// hasSubcommands are programs whose first word decides what they do.
var hasSubcommands = toolSet("git", "gh", "docker", "podman", "kubectl", "helm", "npm", "pnpm", "yarn", "bunx", "npx", "cargo", "go", "aws", "gcloud", "az", "terraform", "vercel", "netlify", "wrangler", "firebase", "supabase", "heroku", "fly", "flyctl", "eas", "brew", "systemctl", "launchctl")

// ruleEverywhere reports whether an [A] answer for this kind of step holds in
// every project: a command, a site, a server's tool or the whole computer
// mean the same anywhere; a file, a folder or the app of this project do not.
func ruleEverywhere(tool string) bool {
	switch tool {
	case "edit file", normalizeTool(scopeAction), normalizeTool(tools.LookAction):
		return false
	}
	return true
}

// exactCommand names a command covered only as written; the card shows the
// command itself above.
const exactCommand = "this exact command"

// ruleScope is what "allow for this session" or "always allow" covers, and
// its name on the card. For a command it is each program the command runs,
// with its subcommand ("git status", "go test", "tail"), as other agents
// offer it; a command too complex to split is covered only as written.
func ruleScope(action, detail string) ([]string, string) {
	pattern := rulePattern(action, detail)
	command := normalizeTool(action) == "run command" || normalizeTool(action) == outsideSandbox
	if command && outsideFolder(detail) != "" {
		return nil, ""
	}
	if pattern == "" || !command {
		if pattern == "" {
			return nil, ""
		}
		return []string{pattern}, pattern
	}
	parts, complex := scanCommand(pattern)
	if complex || len(parts) == 0 {
		return []string{pattern}, exactCommand
	}
	var programs []string
	seen := map[string]bool{}
	for _, part := range parts {
		words := strings.Fields(part)
		program := words[0]
		switch {
		case commandWrappers[program]:
			// sudo, env, xargs and the like run whatever follows: only the
			// command as written is ever allowed.
			return []string{pattern}, exactCommand
		case interpreters[program]:
			// The script or module is the program; inline code is not.
			switch {
			case len(words) > 2 && words[1] == "-m":
				program += " -m " + words[2]
			case len(words) > 1 && !strings.HasPrefix(words[1], "-"):
				program += " " + words[1]
			default:
				return []string{pattern}, exactCommand
			}
		case hasSubcommands[program] && len(words) > 1 && strings.HasPrefix(words[1], "-"):
			// git -C . status: the options hide which command it is, and the
			// program alone would cover every one of them.
			return []string{pattern}, exactCommand
		case len(words) > 1 && !strings.ContainsAny(words[1][:1], "-./~$\"'") && !strings.ContainsAny(words[1], "./="):
			program += " " + words[1]
		}
		if !seen[program] {
			seen[program] = true
			programs = append(programs, program)
		}
	}
	label := strings.Join(programs, ", ")
	if len(programs) > 1 {
		label = strings.Join(programs[:len(programs)-1], ", ") + " and " + programs[len(programs)-1]
	}
	return programs, label + " commands"
}

// removeRule takes a saved rule away: in both places, or only where global
// says it is kept.
func (m *model) removeRule(tool, pattern string, global ...bool) bool {
	release, err := m.holdRules()
	if err != nil {
		return false
	}
	defer release()
	rules := m.loadRules()
	var filtered []approvalRule
	found := false
	for _, r := range rules {
		if normalizeTool(r.Tool) == normalizeTool(tool) && r.Pattern == pattern && (len(global) == 0 || r.Global == global[0]) {
			found = true
			continue
		}
		filtered = append(filtered, r)
	}
	if found {
		if err := m.saveRules(filtered); err != nil {
			return false
		}
	}
	return found
}

// runHook executes .mrcode/hooks/<phase> with a timeout, as other agents run
// hooks: the action, its detail and (after a command) its output arrive as
// JSON on stdin, and the action's name in MRCODE_ACTION. It returns whether
// the hook allowed the action (exit 0) and what it printed. A missing hook
// allows.
func (m *model) runHook(phase, action, detail, output string) (bool, string) {
	if !m.projectTrusted {
		return true, ""
	}
	hookPath := filepath.Join(m.root, ".mrcode", "hooks", phase)
	info, err := os.Stat(hookPath)
	if there := err == nil && info.Mode().IsRegular(); phase == "before" && m.hookChosen(phase) && (!there || !m.hookTrusted(phase)) {
		// The hook that may stop a step does not go away by being changed.
		return false, "the project's before hook was changed or removed since the owner trusted it, so nothing passes it. Only the owner decides: /trust takes the hooks as they are now."
	} else if !there {
		return true, ""
	}
	if !m.hookTrusted(phase) {
		hookWarnMu.Lock()
		warn := !m.hookWarned[phase]
		if m.hookWarned == nil {
			m.hookWarned = map[string]bool{}
		}
		m.hookWarned[phase] = true
		hookWarnMu.Unlock()
		if m.notify != nil && warn {
			m.notify("The project's " + phase + " hook is new or changed since you trusted this project, so it did not run. Open /trust and trust the project again to use it as it is now.")
		}
		return true, ""
	}
	ctx, cancel := within(context.Background(), hookSeconds)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		// PowerShell runs only a file named .ps1, so it gets a copy with that
		// name. The owner trusted this hook, so the script policy lets it run.
		script, err := os.ReadFile(hookPath)
		if err != nil {
			return false, err.Error()
		}
		dir, err := os.MkdirTemp("", "mrcode-hook-")
		if err != nil {
			return false, err.Error()
		}
		defer os.RemoveAll(dir)
		named := filepath.Join(dir, phase+".ps1")
		if err := os.WriteFile(named, script, 0o600); err != nil {
			return false, err.Error()
		}
		cmd = exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", named)
	} else {
		cmd = exec.CommandContext(ctx, "/bin/sh", hookPath)
	}
	cmd.Dir = m.root
	tools.Detach(cmd)
	cmd.Env = append(tools.CommandEnv(os.Environ()), "MRCODE_HOOK="+phase, "MRCODE_ACTION="+action)
	if len(detail) > 64<<10 {
		detail = detail[:64<<10]
	}
	if len(output) > 64<<10 {
		output = output[len(output)-64<<10:]
	}
	input, _ := json.Marshal(map[string]string{"hook": phase, "action": action, "detail": detail, "output": output, "project": m.root})
	cmd.Stdin = bytes.NewReader(input)
	// A program the hook leaves running may hold its output open: the hook is
	// over when it ends, not when that program does.
	cmd.WaitDelay = time.Second
	out, runErr := cmd.CombinedOutput()
	if errors.Is(runErr, exec.ErrWaitDelay) {
		runErr = nil
	}
	blocked := runErr != nil
	return !blocked, string(out)
}

// unquoted is a command as the shell reads it: r"m" and 'rm' and \rm are rm.
func unquoted(cmd string) string {
	return strings.NewReplacer("'", "", "\"", "", "\\", "").Replace(cmd)
}

// runsOf is what a command part runs, as a rule reads it: the program by
// its name, not its path; git without its global options; the command
// behind a wrapper that takes arguments (nice -n 5, timeout 5); and the
// commands inside sh -c '...'.
func runsOf(part string, depth int) []string {
	words := shellFields(part)
	for len(words) > 0 {
		words[0] = filepath.Base(words[0])
		switch first := words[0]; {
		case shellWord[first] || strings.Contains(first, "=") && !strings.HasPrefix(first, "=") || strings.HasPrefix(first, "-") || isNumberish(first):
			// A wrapper's own options and numbers stand before the command.
			words = words[1:]
		case first == "find" && depth < 3:
			runs := []string{strings.Join(words, " ")}
			for i, w := range words {
				if (w == "-exec" || w == "-execdir" || w == "-ok" || w == "-okdir") && i+1 < len(words) {
					runs = append(runs, runsOf(strings.Join(words[i+1:], " "), depth+1)...)
				}
				if w == "-delete" {
					runs = append(runs, "rm")
				}
			}
			return runs
		case first == "nice" || first == "timeout" || first == "stdbuf" || first == "ionice" || first == "chrt" || first == "taskset":
			words = words[1:]
			for len(words) > 0 && (strings.HasPrefix(words[0], "-") || isNumberish(words[0])) {
				if (words[0] == "-n" || words[0] == "-s" || words[0] == "-k" || words[0] == "-c") && len(words) > 1 {
					words = words[1:]
				}
				words = words[1:]
			}
		case (first == "sh" || first == "bash" || first == "zsh" || first == "dash" || first == "ksh") && depth < 3:
			for i := 1; i < len(words); i++ {
				if strings.HasPrefix(words[i], "-") && strings.Contains(words[i], "c") && !strings.HasPrefix(words[i], "--") && i+1 < len(words) {
					inner, _ := scanCommand(words[i+1])
					var runs []string
					for _, p := range inner {
						runs = append(runs, runsOf(p, depth+1)...)
					}
					return runs
				}
			}
			for _, w := range words[1:] {
				if strings.HasPrefix(w, "<") || strings.HasPrefix(w, ">") || strings.HasPrefix(w, "2>") {
					break
				}
				if !strings.HasPrefix(w, "-") {
					return []string{strings.Join(words, " ")}
				}
			}
			// No -c and no script: the commands come from stdin, which no
			// rule can read.
			return []string{"$stdin"}
		case sameProgram(first) == "git":
			out := []string{"git"}
			rest := words[1:]
			for len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
				if slices.Contains([]string{"-C", "-c", "--git-dir", "--work-tree", "--namespace", "--exec-path"}, rest[0]) && len(rest) > 1 {
					rest = rest[1:]
				}
				rest = rest[1:]
			}
			return []string{strings.Join(append(out, rest...), " ")}
		default:
			return []string{strings.Join(words, " ")}
		}
	}
	return nil
}

// shellFields splits a command part into words as the shell would, quotes
// joined and removed.
func shellFields(part string) []string {
	var words []string
	var word strings.Builder
	quote, inWord := rune(0), false
	for _, r := range part {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(r)
		case r == '\'':
			quote, inWord = r, true
		case r == '"':
			quote, inWord = r, true
		case r == '\\':
			inWord = true
		case r == ' ' || r == '\t' || r == '\n':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	if inWord {
		words = append(words, word.String())
	}
	return words
}

// lengthOfTime is a number or a length of time: 5, 0.5, 30s.
var lengthOfTime = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?[smhd]?$`)

func isNumberish(word string) bool {
	return lengthOfTime.MatchString(word)
}

func hasDenyRule(rules []approvalRule) bool {
	for _, r := range rules {
		if normalizeTool(r.Tool) == "run command" && r.Action == "deny" {
			return true
		}
	}
	return false
}

// hiddenName reports a part whose program name is built when it runs.
func hiddenName(parts []string) bool {
	for _, part := range parts {
		if runs := runsOf(part, 0); len(runs) > 0 {
			name, _, _ := strings.Cut(runs[0], " ")
			if strings.Contains(name, "$") {
				return true
			}
		}
		if strings.Contains(part, "$'") {
			return true
		}
	}
	return false
}
