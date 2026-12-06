package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type approvalRule struct {
	Tool    string `json:"tool"`
	Pattern string `json:"pattern"`
	Action  string `json:"action"`
}

func (m *model) trustProject() (bool, error) {
	trustFile := filepath.Join(m.stateDir, "trusted")
	if _, err := os.Stat(trustFile); err == nil {
		return true, nil
	}
	return false, fmt.Errorf("project trust not yet confirmed")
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

func (m *model) addRule(tool, pattern, action string) {
	rules := m.loadRules()
	for _, r := range rules {
		if r.Tool == tool && r.Pattern == pattern {
			r.Action = action
			m.saveRules(rules)
			return
		}
	}
	rules = append(rules, approvalRule{Tool: tool, Pattern: pattern, Action: action})
	m.saveRules(rules)
}

func (m *model) checkRule(action, detail string) (string, bool) {
	parts := splitCommand(detail)
	rules := m.loadRules()
	for _, part := range parts {
		for _, r := range rules {
			if strings.Contains(strings.ToLower(action), strings.ToLower(r.Tool)) ||
				strings.Contains(strings.ToLower(part), strings.ToLower(r.Pattern)) {
				if r.Action == "deny" {
					return "deny", true
				}
				return r.Action, true
			}
		}
	}
	return "", false
}

func splitCommand(cmd string) []string {
	var parts []string
	current := strings.Builder{}
	inQuote := false
	quoteChar := byte(0)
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
		case '"', '\'':
			inQuote = true
			quoteChar = c
			current.WriteByte(c)
		case ';':
			if current.Len() > 0 {
				parts = append(parts, strings.TrimSpace(current.String()))
				current.Reset()
			}
		case '&':
			if i+1 < len(cmd) && cmd[i+1] == '&' {
				if current.Len() > 0 {
					parts = append(parts, strings.TrimSpace(current.String()))
					current.Reset()
				}
				i++
			} else {
				current.WriteByte(c)
			}
		case '|':
			if i+1 < len(cmd) && cmd[i+1] == '|' {
				current.WriteByte(c)
				current.WriteByte('|')
				i++
			} else {
				if current.Len() > 0 {
					parts = append(parts, strings.TrimSpace(current.String()))
					current.Reset()
				}
			}
		default:
			current.WriteByte(c)
		}
	}
	if current.Len() > 0 {
		parts = append(parts, strings.TrimSpace(current.String()))
	}
	if len(parts) <= 1 {
		return []string{cmd}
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

func (m *model) runHooks(phase string) {
	hookPath := filepath.Join(m.root, ".mrcode", "hooks", phase)
	if info, err := os.Stat(hookPath); err != nil || !info.Mode().IsRegular() {
		return
	}
	cmd := exec.Command("/bin/sh", hookPath)
	cmd.Dir = m.root
	out, err := cmd.CombinedOutput()
	if len(out) > 0 {
		m.addBlock("notice", "Hook "+phase, string(out))
	}
	if err != nil {
		m.addBlock("notice", "Hook "+phase+" failed", err.Error())
	}
}

func (m *model) rulesDisplay() string {
	rules := m.loadRules()
	if len(rules) == 0 {
		return "No saved rules. Use [A] in approval dialogs to save a rule."
	}
	var lines []string
	for _, r := range rules {
		lines = append(lines, fmt.Sprintf("%s %s %s → %s", r.Tool, r.Pattern, "", r.Action))
	}
	return strings.Join(lines, "\n")
}