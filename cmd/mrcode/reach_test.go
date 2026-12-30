package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// What reaches past the project's box asks below trusted until the owner's
// own yes covers it, and that yes covers only what its card named.
func TestReachingPastTheBoxWaitsForTheOwner(t *testing.T) {
	ownSettings(t)
	outside := func(command string) string {
		return "Working directory: /p\nWhy: it needs the keychain\nOutside the sandbox: all\nCommand: " + command
	}
	site := "https://www.shop.example · /cart\n- click \"Pay\""
	for _, c := range []struct {
		action, detail, same, other string
	}{
		{tools.UseSiteAction, site, "https://pay.shop.example · /", "https://notshop.example · /"},
		{tools.OwnerBrowserAction, site, "https://shop.example · /", "https://mail.example · /"},
		{tools.ComputerAction, "Look at the screen\n- open \"Calendar\"", "Look at the screen\n- type \"x\"", ""},
		{tools.OutsideSandboxAction, outside("docker ps"), outside("docker ps -a"), outside("python3 x.py")},
	} {
		m := testModel()
		m.stateDir = t.TempDir()
		for level, want := range map[string]string{"": "ask", "edits": "ask", "auto": "ask", "trusted": "allow"} {
			m.permissionMode = level
			if got := m.decide(c.action, c.detail); got != want {
				t.Errorf("%s at %q: %s, want %s", c.action, level, got, want)
			}
		}
		m.permissionMode = "auto"
		rules, label := ruleScope(c.action, c.detail)
		if len(rules) != 1 || label == "" {
			t.Fatalf("%s: %v %q", c.action, rules, label)
		}
		m.sessionRules = append(m.sessionRules, approvalRule{Tool: normalizeTool(c.action), Pattern: rules[0], Action: "allow"})
		if got := m.decide(c.action, c.same); got != "allow" {
			t.Errorf("%s: the yes does not cover %q", c.action, c.same)
		}
		if c.other != "" && m.decide(c.action, c.other) != "ask" {
			t.Errorf("%s: the yes covers %q too", c.action, c.other)
		}
		m.pending = &approvalMsg{prompt: c.action + "\n" + c.detail, rules: rules, rule: label, tool: normalizeTool(c.action), scope: approvalScope(c.action, c.detail), irreversible: isIrreversible(c.action, c.detail)}
		if title := m.pending.title(); title == "Approve a step" || m.pending.scope == "nothing outside this project" {
			t.Errorf("%s has no card of its own: %s, %s", c.action, title, m.pending.scope)
		}
	}
	// So do the cards on keys and on what ships: each says what it is about,
	// at every level.
	for _, action := range []string{otherChatsAction, generalRuleAction, "Install plugin"} {
		card := &approvalMsg{prompt: action + "\nmore", tool: normalizeTool(action), scope: approvalScope(action, "")}
		if card.title() != action || card.scope == "nothing outside this project" {
			t.Errorf("%s: the card says %s, %s", action, card.title(), card.scope)
		}
	}
	for _, action := range []string{buildKeysAction, shipPrivateAction, strayKeyAction, changedDataAction, putDataBackAction} {
		card := &approvalMsg{prompt: action, tool: normalizeTool(action), scope: approvalScope(action, "")}
		_, question := approvalCardText(card, 80)
		if card.title() == "Approve a step" || question == "Go ahead?" || card.scope == "nothing outside this project" {
			t.Errorf("%s has no card of its own: %s, %s, %s", action, card.title(), question, card.scope)
		}
		if isIrreversible(action, "") != (action != strayKeyAction && action != changedDataAction && action != putDataBackAction) {
			t.Errorf("%s: what is out cannot be taken back, a key in a file and a yes to data can", action)
		}
	}
	m := testModel()
	m.stateDir = t.TempDir()
	// Below trusted, a yes inside the sandbox is not a yes outside it.
	m.permissionMode = "auto"
	m.sessionRules = []approvalRule{{Tool: "run command", Pattern: "docker ps", Action: "allow"}, {Tool: "run command", Pattern: "git push", Action: "deny"}, {Tool: "web", Pattern: "bad.example", Action: "deny"}}
	if got := m.decide(tools.OutsideSandboxAction, outside("docker ps")); got != "ask" {
		t.Errorf("a yes inside the sandbox went outside it: %s", got)
	}
	if got := m.decide(tools.OutsideSandboxAction, outside("ls && git push")); got != "deny" {
		t.Errorf("never allow does not hold outside the sandbox: %s", got)
	}
	// An app the owner keeps stays kept whatever else is allowed, and the rest
	// of the computer does not close with it.
	m.appsMenu(appsMsg{"Mail", "Calendar"})
	m.menu.items[0].pick(&m)
	m.sessionRules = append(m.sessionRules, approvalRule{Tool: wholeComputer, Pattern: tools.WholeComputer, Action: "allow"})
	if !m.keepsApp("mail") || !m.keepsApp("Mail.app") || m.keepsApp("Calendar") || m.decide(tools.ComputerAction, "Look at the screen") != "allow" {
		t.Errorf("keeping Mail: %v", m.loadRules())
	}
	m.menu.items[0].pick(&m)
	if m.keepsApp("Mail") {
		t.Error("Mail stays kept after the owner gave it back")
	}
	// A yes to one site is not a yes to the list of open tabs, nor the reverse.
	tabs := tools.OpenTabs + " · looks for \"bank\""
	if rules, _ := ruleScope(tools.OwnerBrowserAction, tabs); len(rules) != 1 || rules[0] != tools.OpenTabs || m.decide(tools.OwnerBrowserAction, tabs) != "ask" {
		t.Errorf("the open tabs have no rule of their own: %v", rules)
	}
	for _, action := range []string{tools.UseSiteAction, tools.OwnerBrowserAction} {
		if got := m.decide(action, "https://bad.example · /"); got != "deny" {
			t.Errorf("%s on a site never allowed: %s", action, got)
		}
	}
}

// A website, the app and the screen can be seen while an idea is talked
// through or planned. Commands run too, but for a guided talk.
func TestPagesAreSeenInEveryTalk(t *testing.T) {
	for name, set := range map[string]func(*model) []string{
		"conversation": func(*model) []string { return nil },
		"guided":       func(m *model) []string { m.guided = true; return nil },
		"plan":         func(*model) []string { return []string{"plan"} },
	} {
		t.Run(name, func(t *testing.T) {
			m, p, _ := connectedModel(t, use("look_at_app", `{"address":"http://localhost:1","start":"touch started"}`), says("Done."))
			action := set(m)
			m.busy = true
			var said string
			if name == "guided" {
				m.agent.OnToolResult = func(_ provider.ToolCall, r agent.ToolResult, _ error) { said = r.Content }
			}
			m.runTurn("how does it look?", action...)()
			for _, tool := range []string{"browser", "computer", "look_at_app"} {
				if !slices.Contains(p.offered["main"][0], tool) {
					t.Errorf("%s is missing", tool)
				}
			}
			if slices.Contains(p.offered["main"][0], "run_command") == (name == "guided") {
				t.Error("run_command is offered in the wrong talk")
			}
			if name == "guided" && !strings.Contains(said, "No command runs") {
				t.Error(said)
			}
		})
	}
}

// Main checks what is installed while he writes a plan, and what he sees comes
// back to him; the files wait for the owner's yes.
func TestMainChecksWhileAPlanIsWritten(t *testing.T) {
	m, p, _ := connectedModel(t, use("run_command", `{"command":"echo installed-24"}`), says("Done."))
	m.permissionMode = "trusted"
	var said string
	m.agent.OnToolResult = func(_ provider.ToolCall, r agent.ToolResult, err error) { said = fmt.Sprint(r.Content, err) }
	m.busy = true
	m.runTurn("write the plan", "plan")()
	if !strings.Contains(said, "installed-24") {
		t.Errorf("the check did not run: %s", said)
	}
	for _, tool := range []string{"write_file", "edit_file"} {
		if slices.Contains(p.offered["main"][0], tool) {
			t.Errorf("%s is open before the owner's yes", tool)
		}
	}
}

func TestABrowserStepReadsAsOneLine(t *testing.T) {
	for call, want := range map[string]string{
		`{"address":"https://shop.example","steps":[{"do":"type","on":"Name","text":"Salma"},{"do":"click","on":"Pay"}]}`: "◉ Browser · https://shop.example · type Name · click Pay",
		`{"whose":"owner"}`: "◉ Your browser · look",
	} {
		if got := stepTitle("browser", []byte(call)); got != want {
			t.Errorf("%q", got)
		}
	}
	if got := stepTitle("computer", []byte(`{"steps":[{"do":"open","text":"Calendar"},{"do":"double_click","x":1,"y":2}]}`)); got != "▣ Computer · open Calendar · double click" {
		t.Errorf("%q", got)
	}
}
