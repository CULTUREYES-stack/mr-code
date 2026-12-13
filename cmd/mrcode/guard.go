package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

type approvalRule struct {
	Tool    string `json:"tool"`
	Pattern string `json:"pattern"`
	Action  string `json:"action"`
	Global  bool   `json:"global,omitempty"`
}

// trustProject reports whether the project is trusted and whether the owner has
// already decided. An untrusted project must not have its instruction files,
// hooks, or auto-discovered MCP servers loaded. A "no" decision persists so the
// prompt does not reappear every session.
func (m *model) trustProject() (trusted bool, decided bool) {
	data, err := os.ReadFile(filepath.Join(m.stateDir, "trusted"))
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
	return writeState(filepath.Join(m.stateDir, "trusted"), []byte(value), false)
}

func (m *model) loadRules() []approvalRule {
	data, err := os.ReadFile(filepath.Join(m.stateDir, "rules.json"))
	if err != nil {
		return nil
	}
	var list []approvalRule
	if json.Unmarshal(data, &list) != nil {
		return nil
	}
	return list
}

func (m *model) saveRules(rules []approvalRule) {
	data, _ := json.Marshal(rules)
	os.WriteFile(filepath.Join(m.stateDir, "rules.json"), data, 0600)
}

func (m *model) addRule(tool, pattern, action string, global ...bool) {
	rules := m.loadRules()
	isGlobal := len(global) > 0 && global[0]
	for _, r := range rules {
		if r.Tool == tool && r.Pattern == pattern && r.Global == isGlobal {
			r.Action = action
			r.Global = isGlobal
			m.saveRules(rules)
			return
		}
	}
	rules = append(rules, approvalRule{Tool: tool, Pattern: pattern, Action: action, Global: isGlobal})
	m.saveRules(rules)
}

func normalizeTool(action string) string {
	a := strings.ToLower(strings.TrimSpace(action))
	switch {
	case strings.Contains(a, "command") || strings.Contains(a, "shell") || strings.Contains(a, "run"):
		return "run command"
	case strings.Contains(a, "edit") || strings.Contains(a, "write") || strings.Contains(a, "file"):
		return "edit file"
	case strings.Contains(a, "web") || strings.Contains(a, "fetch") || strings.Contains(a, "search"):
		return "web"
	case strings.Contains(a, "mcp"):
		return "mcp"
	default:
		return a
	}
}

func patternMatches(pattern, target string) bool {
	pattern = strings.TrimSpace(pattern)
	target = strings.TrimSpace(target)
	if pattern == "" {
		return false
	}
	if strings.Contains(pattern, "*") {
		matched, _ := filepath.Match(pattern, target)
		return matched
	}
	return target == pattern || strings.HasPrefix(target, pattern+" ")
}

// checkRule reports allow, deny, or "" (no rule) for an action+detail pair.
// A rule matches only when its tool matches the action AND its pattern matches
// the target (command part or file path). Deny wins over allow. Global rules
// match every project; project-relative rules match only this project.
func (m *model) checkRule(action, detail string) (string, bool) {
	rules := m.loadRules()
	want := normalizeTool(action)
	if want == "edit file" {
		target := editPathOf(detail)
		if target == "" {
			return "", false
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(m.root, target)
		}
		target = filepath.Clean(target)
		foundAllow := false
		for _, r := range rules {
			if normalizeTool(r.Tool) != want {
				continue
			}
			// Global rules match every project; project-relative rules match
			// only this project.
			var matched bool
			if r.Global {
				matched = pathWithinDir(target, filepath.Clean(r.Pattern))
			} else {
				dir := r.Pattern
				if !filepath.IsAbs(dir) {
					dir = filepath.Join(m.root, dir)
				}
				matched = pathWithinDir(target, filepath.Clean(dir))
			}
			if !matched {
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
	var targets []string
	if want == "run command" {
		cmd := rulePattern("run command", detail)
		if cmd == "" {
			cmd = strings.TrimSpace(detail)
		}
		targets = append(splitCommand(cmd), cmd)
	} else {
		targets = []string{detail}
	}
	foundAllow := false
	for _, target := range targets {
		for _, r := range rules {
			if normalizeTool(r.Tool) != want {
				continue
			}
			var matched bool
			if r.Global {
				matched = patternMatches(r.Pattern, target)
			} else if !patternMatches(r.Pattern, target) {
				continue
			} else {
				matched = true
			}
			if !matched {
				continue
			}
			if r.Action == "deny" {
				return "deny", true
			}
			foundAllow = true
		}
	}
	if foundAllow {
		return "allow", true
	}
	return "", false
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

// rulePattern extracts the stable identifier [A] should save: the command for
// shell actions, the file path for edit actions.
func rulePattern(action, detail string) string {
	switch normalizeTool(action) {
	case "run command":
		for _, line := range strings.Split(detail, "\n") {
			if cmd, ok := strings.CutPrefix(line, "Command: "); ok {
				return strings.TrimSpace(cmd)
			}
		}
	case "edit file":
		// [A] on an edit allows the whole directory, not just one file.
		if p := editPathOf(detail); p != "" {
			return filepath.Dir(p)
		}
	}
	return ""
}

func splitCommand(cmd string) []string {
	var parts []string
	current := strings.Builder{}
	inQuote := false
	quoteChar := byte(0)
	flush := func() {
		if s := strings.TrimSpace(current.String()); s != "" {
			parts = append(parts, s)
		}
		current.Reset()
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if inQuote {
			if c == quoteChar {
				inQuote = false
			}
			current.WriteByte(c)
			continue
		}
		switch c {
		case '"', '\'', '`':
			inQuote = true
			quoteChar = c
			current.WriteByte(c)
		case '\n', '\r':
			flush()
		case ';':
			flush()
		case '&':
			if i+1 < len(cmd) && cmd[i+1] == '&' {
				flush()
				i++
			} else {
				flush()
			}
		case '|':
			if i+1 < len(cmd) && cmd[i+1] == '|' {
				current.WriteByte(c)
				current.WriteByte('|')
				i++
			} else {
				flush()
			}
		case '$':
			// command substitution $(...) or ${...}: treat the whole thing as one token boundary
			if i+1 < len(cmd) && cmd[i+1] == '(' {
				depth := 0
				for i < len(cmd) {
					if cmd[i] == '(' {
						depth++
					} else if cmd[i] == ')' {
						depth--
					}
					current.WriteByte(cmd[i])
					i++
					if depth == 0 {
						break
					}
				}
				continue
			}
			current.WriteByte(c)
		default:
			current.WriteByte(c)
		}
	}
	flush()
	if len(parts) <= 1 {
		return []string{strings.TrimSpace(cmd)}
	}
	return parts
}

func (m *model) removeRule(tool, pattern string) bool {
	rules := m.loadRules()
	var filtered []approvalRule
	found := false
	for _, r := range rules {
		if r.Tool == tool && r.Pattern == pattern {
			found = true
			continue
		}
		filtered = append(filtered, r)
	}
	if found {
		m.saveRules(filtered)
	}
	return found
}

// runHook executes .mrcode/hooks/<phase> with a timeout. It returns whether the
// hook allowed the action (exit 0) and any captured output. A missing hook allows.
func (m *model) runHook(phase string) (bool, string) {
	if !m.projectTrusted {
		return true, ""
	}
	hookPath := filepath.Join(m.root, ".mrcode", "hooks", phase)
	info, err := os.Stat(hookPath)
	if err != nil || !info.Mode().IsRegular() {
		return true, ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-File", hookPath)
	} else {
		cmd = exec.CommandContext(ctx, "/bin/sh", hookPath)
	}
	cmd.Dir = m.root
	cmd.Env = tools.CommandEnv(os.Environ())
	out, runErr := cmd.CombinedOutput()
	blocked := runErr != nil
	return !blocked, string(out)
}

func (m *model) rulesDisplay() string {
	rules := m.loadRules()
	if len(rules) == 0 {
		return "No saved rules. Use [A] in approval dialogs to save a rule."
	}
	var lines []string
	for _, r := range rules {
		lines = append(lines, fmt.Sprintf("%s · %s → %s", r.Tool, r.Pattern, r.Action))
	}
	return strings.Join(lines, "\n")
}

// setAutoMode turns autonomous approvals on/off and persists the choice.
func (m *model) setAutoMode(on bool) {
	m.autoMode = on
	if m.stateDir == "" {
		return
	}
	value := "off"
	if on {
		value = "on"
	}
	_ = writeState(filepath.Join(m.stateDir, "auto-mode"), []byte(value), false)
}
