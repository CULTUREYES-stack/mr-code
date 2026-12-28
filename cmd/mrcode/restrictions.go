package main

import (
	"slices"
	"strings"
	"sync"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

// Restrictions are what holds at every permission level, trusted and an
// unwatched run included. Each is the owner's to set, in every project: ask
// first, never, or as the level says. They are kept with the approval rules,
// which only the owner changes.
const restrictionRule = "restriction"

type restriction struct {
	name, about string
	covers      func(m *model, action, detail string) bool
	// start is what a row nobody has set does: "" follows the permission level.
	start string
}

// commandOf is the command of a step, on either side of the sandbox.
func commandOf(action, detail string) string {
	if kind := normalizeTool(action); kind != "run command" && kind != outsideSandbox {
		return ""
	}
	return rulePattern("run command", detail)
}

// usesKey reports the approval line of a command that can use a found key.
func usesKey(detail string) bool {
	before, _, _ := strings.Cut(detail, "Command: ")
	return strings.Contains(before, "\n"+tools.UsesKeyLine)
}

// sends reports a command that hands something to the world.
func sends(command string) bool {
	command = namedByOption.ReplaceAllString(command, "")
	return sendsOut.MatchString(command) || gitPush.MatchString(command)
}

var restrictions = []restriction{
	{name: "Deleting or overwriting", about: "rm, git reset --hard, a moved-over file and the like", covers: func(_ *model, action, detail string) bool {
		command := commandOf(action, detail)
		if command == "" || !sends(command) {
			return command != "" && isIrreversible("run command", "Command: "+command)
		}
		// Beside a push, each of its other steps is judged by itself.
		parts, _ := scanCommand(command)
		return slices.ContainsFunc(parts, func(part string) bool {
			return !sends(part) && isIrreversible("run command", "Command: "+part)
		})
	}},
	{name: "Pushing, publishing, deploying", about: "what leaves this computer: git push, npm publish, a deploy", covers: func(m *model, action, detail string) bool {
		command := commandOf(action, detail)
		return command != "" && sends(m.scriptText(command))
	}},
	{name: "Leaving the project", about: "a change in another folder, or a command outside the sandbox", covers: func(_ *model, action, detail string) bool {
		return outsideFolder(detail) != "" && normalizeTool(action) != "read folder" || normalizeTool(action) == outsideSandbox
	}},
	{name: "Using a key he found", about: "a command given a key or password that is in your files", covers: func(_ *model, action, detail string) bool {
		return action == buildKeysAction || commandOf(action, detail) != "" && usesKey(detail)
	}},
	{name: "Your browser, screen and websites", about: "your own browser, the mouse and keyboard, using a site", covers: func(_ *model, action, _ string) bool {
		kind := normalizeTool(action)
		return kind == ownerBrowser || kind == wholeComputer || kind == useSite || kind == addExtension
	}},
	{name: "Connected tools (MCP)", about: "each one acts where Mr. Code cannot see or undo", covers: func(_ *model, action, _ string) bool {
		return normalizeTool(action) == "mcp"
	}},
	{name: movesRow, about: "this conversation leaves your project; reading another folder is not this", start: "ask", covers: func(m *model, action, _ string) bool {
		kind := normalizeTool(action)
		return (kind == "open project" || kind == "create folder") && !homeRoot(m.root)
	}},
	{name: shipsRow, about: "after Mr. Code tried to fix it himself", start: "ask", covers: func(_ *model, action, _ string) bool {
		return action == shipPrivateAction
	}},
	{name: changedDataRow, about: "data your plan reads is not as you approved it", start: "ask", covers: func(_ *model, action, _ string) bool {
		return action == changedDataAction || action == putDataBackAction
	}},
}

const (
	shipsRow = "Something private in what ships"
	movesRow = "Moving to another project"
)

// restrictionsMu guards model.restrictions: a turn reads it while the screen
// changes it.
var restrictionsMu sync.Mutex

var strictness = map[string]int{"level": 0, "ask": 1, "deny": 2}

// restrictionOn is what the owner set for a row. While Mr. Code runs, only
// their own pick loosens one: a rules file changed by anything else can make
// it stricter, never looser.
func (m *model) restrictionOn(r restriction) string {
	saved := r.start
	if saved == "" {
		saved = "level"
	}
	for _, rule := range readRules(globalRulesPath(), true) {
		if _, known := strictness[rule.Action]; known && rule.Tool == restrictionRule && rule.Pattern == r.name {
			saved = rule.Action
		}
	}
	restrictionsMu.Lock()
	defer restrictionsMu.Unlock()
	if m.restrictions == nil {
		m.restrictions = map[string]string{}
	}
	if held, ok := m.restrictions[r.name]; !ok || strictness[saved] > strictness[held] {
		m.restrictions[r.name] = saved
	}
	return m.restrictions[r.name]
}

func (m *model) restrict(r restriction, to string) error {
	if err := m.addRule(restrictionRule, r.name, to, true); err != nil {
		return err
	}
	restrictionsMu.Lock()
	defer restrictionsMu.Unlock()
	if m.restrictions == nil {
		m.restrictions = map[string]string{}
	}
	m.restrictions[r.name] = to
	return nil
}

// forbidden reports a step under a row the owner set to never.
func (m *model) forbidden(action, detail string) bool {
	return slices.ContainsFunc(restrictions, func(r restriction) bool {
		return m.restrictionOn(r) == "deny" && r.covers(m, action, detail)
	})
}

// asksFirst reports a step under a row the owner set to ask. An "always
// allow" that itself names the restricted step is their own exception; one
// for git in general is not.
func (m *model) asksFirst(action, detail string) bool {
	return slices.ContainsFunc(restrictions, func(r restriction) bool {
		return m.restrictionOn(r) == "ask" && r.covers(m, action, detail) && !m.allowedByName(r, action, detail)
	})
}

func (m *model) allowedByName(r restriction, action, detail string) bool {
	if got, _ := m.checkRule(action, detail); got != "allow" {
		return false
	}
	command := commandOf(action, detail)
	parts, _ := scanCommand(command)
	parts = append(parts, command)
	return command == "" || slices.ContainsFunc(append(m.loadRules(), m.sessionRules...), func(rule approvalRule) bool {
		return rule.Action == "allow" && normalizeTool(rule.Tool) == normalizeTool(action) && (rule.Pattern == command || r.covers(m, action, "Command: "+rule.Pattern)) &&
			slices.ContainsFunc(parts, func(part string) bool { return patternMatches(rule.Pattern, part) })
	})
}

// keepsSandbox reports that commands stay in the sandbox at trusted too.
func (m *model) keepsSandbox() bool {
	for _, r := range restrictions {
		if r.name == "Leaving the project" {
			return m.restrictionOn(r) != "level"
		}
	}
	return false
}

func (m *model) restrictionsMenu() {
	var items []menuItem
	for _, r := range restrictions {
		detail := map[string]string{"level": "as your permission level says", "ask": "asks you first, at every level", "deny": "never, at every level"}[m.restrictionOn(r)]
		items = append(items, menuItem{label: r.name, detail: detail, pick: func(m *model) tea.Cmd { m.restrictionMenu(r); return nil }})
	}
	items = append(items,
		menuItem{label: "Keys and passwords", detail: map[bool]string{true: "hidden from models; none stays in a file, a build or a commit unless you say so", false: "shown as they are; nothing keeps them out of files"}[tools.HideFoundKeys], pick: func(m *model) tea.Cmd {
			m.foundKeysMenu()
			m.menu.back = func(m *model) { m.restrictionsMenu() }
			return nil
		}},
		menuItem{label: "Proof and advisors", detail: "always on: weaker tests ask you, and a plan closes only when it is proven", pick: func(m *model) tea.Cmd { m.restrictionsMenu(); return nil }})
	menu := m.openMenu("Restrictions · they hold at every level, in every project", items)
	menu.back = func(m *model) { m.permissionsMenu() }
}

func (m *model) restrictionMenu(r restriction) {
	set := func(to string) func(*model) tea.Cmd {
		return func(m *model) tea.Cmd {
			if err := m.restrict(r, to); err != nil {
				m.addBlock("notice", "Restrictions", "Could not save: "+err.Error())
				return nil
			}
			m.restrictionsMenu()
			return nil
		}
	}
	on, level := m.restrictionOn(r), "trusted goes ahead; the other levels ask"
	if r.name == movesRow {
		level = "trusted and auto go ahead; the other levels ask"
	}
	if r.name == shipsRow {
		level = "trusted lets it stay; the other levels ask"
	}
	ask, never := "at every level, trusted too", "refused at every level, without asking"
	if r.name == changedDataRow {
		level = "trusted takes the changed data as approved and says which files; the other levels ask"
		never = "the work stops at every level, without asking"
	}
	if r.name == "Leaving the project" {
		if tools.SandboxAvailable() == tools.SandboxNone {
			ask += "; this system has no sandbox, so a command that says nothing about another folder is not seen"
		} else {
			ask += "; commands then stay in the sandbox at trusted"
		}
	}
	menu := m.openMenu(r.name+" · "+r.about, []menuItem{
		{label: "As the permission level says", detail: level, current: on == "level", pick: set("level")},
		{label: "Ask me first", detail: ask, current: on == "ask", pick: set("ask")},
		{label: "Never", detail: never, current: on == "deny", pick: set("deny")},
	})
	menu.back = func(m *model) { m.restrictionsMenu() }
}
