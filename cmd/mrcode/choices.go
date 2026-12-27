package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

// The lists the commands open. Each pick runs the same code the typed form
// runs, so a list and a typed command can never differ.

func (m *model) settingsMenu() {
	permission := permissionLabel(m.permissionMode)
	activity := m.activityMode
	if activity == "" {
		activity = "normal"
	}
	mouse := "off"
	if m.mouseOn {
		mouse = "on"
	}
	modelName := m.modelName
	if modelName == "" {
		modelName = "none yet"
	}
	items := []menuItem{
		{label: "Model", detail: modelName, pick: func(m *model) tea.Cmd { return m.enterPicker(1) }},
		{label: "Which company answers", detail: routeName() + " · OpenRouter only", pick: func(m *model) tea.Cmd { return m.handleRoute("") }},
		{label: "Permissions", detail: permission, pick: func(m *model) tea.Cmd { m.permissionsMenu(); return nil }},
		{label: "Saved approval rules", detail: fmt.Sprintf("%d", len(m.loadRules())), pick: func(m *model) tea.Cmd { m.rulesMenu(); return nil }},
		{label: "Theme", detail: m.themeName, pick: func(m *model) tea.Cmd { m.themeMenu(); return nil }},
		{label: "Mouse", detail: mouse, pick: func(m *model) tea.Cmd { m.mouseMenu(); return nil }},
		{label: "Tool detail", detail: activity, pick: func(m *model) tea.Cmd { m.activityMenu(); return nil }},
		{label: "Alerts", detail: alertMode, pick: func(m *model) tea.Cmd { m.alertsMenu(); return nil }},
		{label: "Footer", detail: "choose what it shows", pick: func(m *model) tea.Cmd { m.footerMenu(); return nil }},
		{label: "Keys found in files", detail: foundKeysLabel(), pick: func(m *model) tea.Cmd { m.foundKeysMenu(); return nil }},
		{label: "A commit for each proven task", detail: onOff(commitTasks), pick: func(m *model) tea.Cmd { m.commitTasksMenu(); return nil }},
		{label: "Daily usage note", detail: onOff(usageNoteOn()), pick: func(m *model) tea.Cmd { m.usageNoteMenu(); return nil }},
		{label: "Tips", detail: onOff(takeTip()), pick: func(m *model) tea.Cmd { m.tipsMenu(); return nil }},
		{label: "Errors after edits", detail: onOff(editErrors), pick: func(m *model) tea.Cmd { m.editErrorsMenu(); return nil }},
		{label: "Shortcuts", detail: fmt.Sprintf("%d", len(shortcuts)), pick: func(m *model) tea.Cmd { m.shortcutsMenu(); return nil }},
		{label: "Typing", detail: map[bool]string{false: "normal", true: "vim"}[vimTyping], pick: func(m *model) tea.Cmd { m.typingMenu(); return nil }},
	}
	for i := range settings {
		s := &settings[i]
		value := strconv.Itoa(*s.value)
		if *s.value == 0 {
			value = s.zero
		}
		items = append(items, menuItem{label: s.key + " = " + value, detail: s.about, pick: func(m *model) tea.Cmd { m.settingMenu(s); return nil }})
	}
	m.openMenu("Settings", items)
}

// settingMenu offers values around the current one; a typed number is used
// as it is.
func (m *model) settingMenu(s *setting) {
	choices := map[int]bool{*s.value: true, s.start: true}
	if s.start == 0 && strings.HasSuffix(s.key, "_tokens") {
		for _, v := range []int{8192, 16384, 32768, 65536, 131072} {
			choices[v] = true
		}
	} else if s.start <= 10 {
		for _, v := range []int{1, 2, 3, 5, 10, 20} {
			choices[v] = true
		}
	} else {
		for _, v := range []int{s.start / 4, s.start / 2, s.start * 2, s.start * 4, s.start * 8} {
			choices[max(1, v)] = true
		}
	}
	if s.zero != "" {
		choices[0] = true
	}
	var values []int
	for v := range choices {
		values = append(values, v)
	}
	sort.Ints(values)
	set := func(m *model, v int) tea.Cmd {
		m.handleSettings([]string{"/settings", s.key, strconv.Itoa(v)})
		return nil
	}
	var items []menuItem
	for _, v := range values {
		label := strconv.Itoa(v)
		detail := ""
		switch {
		case v == 0:
			label = "0 — " + s.zero
		case v == s.start:
			detail = "where Mr. Code starts"
		}
		value := v
		items = append(items, menuItem{label: label, detail: detail, current: v == *s.value, pick: func(m *model) tea.Cmd { return set(m, value) }})
	}
	m.openMenu(s.key+" — "+s.about, items).number = set
}

func (m *model) permissionsMenu() {
	mode := func(name string) func(m *model) tea.Cmd {
		return func(m *model) tea.Cmd { m.handleAuto([]string{"/permissions", name}); return nil }
	}
	m.openMenu("Permissions for this project", []menuItem{
		{label: "Ask each time", detail: "every change and command waits for your answer", current: m.permissionMode == "", pick: mode("ask")},
		{label: "Allow file changes", detail: "edits go ahead; commands still ask", current: m.permissionMode == "edits", pick: mode("edits")},
		{label: "Allow everything that can be undone", detail: "still asks: " + autoStillAsks, current: m.permissionMode == "auto", pick: mode("auto")},
		{label: "Trusted: every step goes ahead", detail: "commands run with your whole account; what you never allow, your restrictions, weaker tests and a key left behind still stop or ask", current: m.permissionMode == "trusted", pick: mode("trusted")},
		{label: "Restrictions…", detail: "what asks you first, or never happens, at every level, trusted too", pick: func(m *model) tea.Cmd { m.restrictionsMenu(); return nil }},
		{label: "Commands…", detail: "for each command: ask each time, always allow, or never allow", pick: func(m *model) tea.Cmd { m.commandsMenu(); return nil }},
		{label: "Apps…", detail: "he never clicks, types or reads words in an app you keep; a picture of the whole screen still shows it", pick: func(m *model) tea.Cmd { return openApps }},
		{label: "Saved approval rules…", detail: "see or remove what you allowed before", pick: func(m *model) tea.Cmd { m.rulesMenu(); return nil }},
		{label: "Where Mr. Code can reach", detail: "files, commands and sandbox", pick: func(m *model) tea.Cmd { m.permissionFacts(); return nil }},
	})
}

func (m *model) rulesMenu() {
	var items []menuItem
	for _, r := range m.loadRules() {
		if r.Tool == restrictionRule {
			continue
		}
		rule := r
		where := "this project"
		if rule.Global {
			where = "every project"
		}
		shown := oneLine(rule.Pattern)
		items = append(items, menuItem{label: rule.Action + " · " + rule.Tool + " · " + shown, detail: where, pick: func(m *model) tea.Cmd {
			m.confirmMenu("Remove this rule? "+rule.Tool+" · "+shown+" — Mr. Code asks again next time", "Remove it", "Keep it", func(m *model) {
				if m.removeRule(rule.Tool, rule.Pattern, rule.Global) {
					m.addBlock("notice", "Rule removed", rule.Tool+" · "+shown+" — Mr. Code asks again next time.")
				}
			})
			return nil
		}})
	}
	if len(items) == 0 {
		items = append(items, menuItem{label: "No saved rules", detail: "answer \"always allow\" in an approval to save one"})
	}
	if err := rulesFault(m.rulesPaths()...); err != nil {
		m.addBlock("notice", "Approval rules", err.Error())
	}
	m.openMenu("Saved approval rules", items)
}

func (m *model) themeMenu() {
	var items []menuItem
	for _, t := range themes {
		name := t.name
		items = append(items, menuItem{label: name, current: name == m.themeName, pick: func(m *model) tea.Cmd { m.handleTheme("/theme " + name); return nil }})
	}
	m.openMenu("Theme", items)
}

func (m *model) mouseMenu() {
	m.openMenu("Mouse", []menuItem{
		{label: "On", detail: "scroll, click rows, select text with Shift held", current: m.mouseOn, pick: func(m *model) tea.Cmd { m.handleMouse("/mouse on"); return nil }},
		{label: "Off", detail: "the terminal's own scrolling and selection", current: !m.mouseOn, pick: func(m *model) tea.Cmd { m.handleMouse("/mouse off"); return nil }},
	})
}

func (m *model) activityMenu() {
	current := m.activityMode
	if current == "" {
		current = "normal"
	}
	var items []menuItem
	for _, choice := range []struct{ name, about string }{
		{"compact", "one line per group of steps"},
		{"normal", "each step on its own line"},
		{"full", "each step with its output"},
	} {
		name := choice.name
		items = append(items, menuItem{label: name, detail: choice.about, current: name == current, pick: func(m *model) tea.Cmd { m.handleActivity("/activity " + name); return nil }})
	}
	m.openMenu("Tool detail", items)
}

func (m *model) modeMenu() {
	m.openMenu("Working mode", []menuItem{
		{label: "Developer", detail: "small orders are done right away; something to build gets a plan first", current: !m.guided, pick: func(m *model) tea.Cmd { m.handleMode([]string{"/mode", "developer"}); return nil }},
		{label: "Guided", detail: "talk an idea through with read-only tools first", current: m.guided, pick: func(m *model) tea.Cmd { m.handleMode([]string{"/mode", "guided"}); return nil }},
	})
}

// confirmMenu asks yes or no from a list; the yes item names what happens.
func (m *model) confirmMenu(title, yes, no string, run func(m *model)) {
	// No is highlighted first; nothing is marked as already chosen.
	m.openMenu(title, []menuItem{
		{label: yes, pick: func(m *model) tea.Cmd { run(m); return nil }},
		{label: no, pick: func(m *model) tea.Cmd { return nil }},
	}).index = 1
}

// rewindMenu shows the latest file edit and offers to restore it.
func (m *model) rewindMenu(redo bool) {
	word, command := "Undo", "/undo"
	if redo {
		word, command = "Redo", "/redo"
	}
	if m.project == nil {
		m.addBlock("notice", "File history", "No project is open yet, so there is no step to take back or redo.")
		return
	}
	var files []string
	preview, id, err := m.project.RewindPreview(redo, &files)
	if err != nil || id == "" {
		if err == nil {
			err = fmt.Errorf("no step has changed files yet")
		}
		m.addBlock("notice", "File history", err.Error())
		return
	}
	m.addBlock("notice", "File history", preview)
	if len(files) > 0 {
		items := []menuItem{{label: "Keep the files as they are", pick: func(*model) tea.Cmd { return nil }}}
		for i, file := range files {
			items = append(items, menuItem{label: "Undo " + strconv.Quote(file), pick: func(m *model) tea.Cmd {
				m.runCommand(command + " " + id + "." + strconv.Itoa(i+1))
				return nil
			}})
		}
		if len(files) > 1 {
			items = append(items, menuItem{label: fmt.Sprintf("Undo all %d files…", len(files)), pick: func(m *model) tea.Cmd {
				m.confirmMenu("Undo all listed files, including any edits you made during the command?", "Undo all", "Keep the files as they are", func(m *model) { m.runCommand(command + " " + id + ".all") })
				return nil
			}})
		}
		items = append(items, menuItem{label: "Keep this step for good", detail: "undo then goes on with the step before it", pick: func(m *model) tea.Cmd {
			m.runCommand(command + " " + id + ".leave")
			return nil
		}})
		m.openMenu("Which change should be undone?", items)
		return
	}
	if !redo && strings.Contains(preview, "No file can be put back.") {
		m.confirmMenu("Pass over this step?", "Pass over it; undo goes on with the step before", "Close", func(m *model) { m.runCommand(command + " " + id + ".leave") })
		return
	}
	m.confirmMenu(word+" this step?", word+" it", "Keep the files as they are", func(m *model) { m.runCommand(command + " " + id) })
}

func (m *model) rewindChoices() {
	m.openMenu("Rewind", []menuItem{
		{label: "Rewind the chat", detail: "your last message comes back as a draft; files stay", pick: func(m *model) tea.Cmd { m.handleRewind([]string{"/rewind", "chat"}); return nil }},
		{label: "Undo the last step that changed files", detail: "an edit, a command or a git step; shows it first", pick: func(m *model) tea.Cmd { m.rewindMenu(false); return nil }},
		{label: "Redo what was undone", detail: "shows it first", pick: func(m *model) tea.Cmd { m.rewindMenu(true); return nil }},
		{label: "Clear the undo history", detail: m.undoHistorySize(), pick: func(m *model) tea.Cmd {
			m.confirmMenu("Clear the undo history?", "Clear it", "Keep it", func(m *model) {
				if m.project == nil {
					return
				}
				guard, err := m.lockWork()
				if err == nil {
					defer guard.Close()
					err = m.project.ClearCheckpoints()
				}
				if err != nil {
					m.addBlock("notice", "Undo history", err.Error())
					return
				}
				m.addBlock("notice", "Undo history", "Cleared. Undo starts again from the next step.")
			})
			return nil
		}},
	})
}

func (m *model) undoHistorySize() string {
	if m.project == nil {
		return "no project is open"
	}
	steps, size := m.project.CheckpointUsage()
	return fmt.Sprintf("%d steps · %s; files stay as they are", steps, humanSize(size))
}

func (m *model) trustMenu() {
	m.openMenu("Use this project's own files?", []menuItem{
		{label: "Use them", detail: "its hooks and skills run; its rules files are read, and each plan quotes the ones you agree to", current: m.projectTrusted, pick: func(m *model) tea.Cmd { m.handleTrust("/trust yes"); return nil }},
		{label: "Do not use them", detail: "hooks, skills and rules files stay unread", current: !m.projectTrusted, pick: func(m *model) tea.Cmd { m.handleTrust("/trust no"); return nil }},
	})
}

func (m *model) memoryMenu() {
	m.openMenu("Notes for this project", []menuItem{
		{label: "Show my notes", pick: func(m *model) tea.Cmd { m.handleMemory("/memory show"); return nil }},
		{label: "Add a note", detail: "write it, then Enter", pick: func(m *model) tea.Cmd {
			m.input.SetValue("/memory add ")
			m.input.CursorEnd()
			return nil
		}},
		{label: "What he learned here", detail: "from failed checks that passed, and your words on cards", pick: func(m *model) tea.Cmd { m.learnedMenu(); return nil }},
	})
}

// learnedMenu lists what this project taught, newest first; a pick can remove it.
func (m *model) learnedMenu() {
	var items []menuItem
	for _, fact := range slices.Backward(m.learnedAll()) {
		items = append(items, menuItem{label: fact.words(), pick: func(m *model) tea.Cmd {
			m.confirmMenu("Remove this? "+fact.words(), "Remove it", "Keep it", func(m *model) {
				said := "Removed. He is not given it again."
				if err := m.forgetLearned(fact); err != nil {
					said = "Not removed: " + err.Error()
				}
				m.addBlock("notice", "What he learned here", said)
			})
			return nil
		}})
	}
	if len(items) == 0 {
		m.addBlock("notice", "What he learned here", "Nothing yet.")
		return
	}
	m.openMenu("What he learned here", items).back = func(m *model) { m.memoryMenu() }
}

func (m *model) instructionsMenu() {
	items := []menuItem{{label: "Propose a cleanup", detail: "reads them and suggests; changes nothing", pick: func(m *model) tea.Cmd { return m.doctorOrganize() }}}
	for _, key := range []string{"shared", tools.OwnRules} {
		if info, err := os.Stat(instructionPath(m, key)); err != nil || !info.Mode().IsRegular() {
			continue
		}
		name := key
		items = append(items, menuItem{label: "Remove " + instructionPath(m, name) + "…", pick: func(m *model) tea.Cmd {
			m.confirmMenu("Remove "+instructionPath(m, name)+"? Project files and the plan stay.", "Remove it", "Keep it", func(m *model) {
				m.handleInstructions([]string{"/instructions", "remove", name})
				m.handleInstructions([]string{"/instructions", "remove", name, "confirm"})
			})
			return nil
		}})
	}
	m.openMenu("Instructions", items)
}

func (m *model) installMenu() {
	m.openMenu("Mr. Code "+m.updateVersion+" is available", []menuItem{
		{label: "Install it now", detail: "start Mr. Code again after", pick: func(m *model) tea.Cmd { _, cmd := m.runCommand("/update install"); return cmd }},
		{label: "Later", pick: func(m *model) tea.Cmd { m.runCommand("/update later"); return nil }},
	})
}

// projectMenu lists the projects the owner has worked on; a pick opens it the
// same way /project <folder> does. Another folder is typed after /project.
func (m *model) projectMenu() {
	var items []menuItem
	open := map[string]string{}
	for _, w := range m.otherWindows() {
		open[w.Root] = w.State
	}
	for _, p := range knownProjectList(50) {
		folder := p.folder
		detail := folder + " · last used " + p.used.Format("2 Jan")
		if p.chat != "" {
			detail += " · " + p.chat
		}
		if state, ok := open[folder]; ok {
			detail += " · open in another window, " + state
		}
		items = append(items, menuItem{label: filepath.Base(folder), detail: detail, current: folder == m.root, pick: func(m *model) tea.Cmd {
			_, cmd := m.runCommand("/project " + folder)
			return cmd
		}})
	}
	items = append(items, menuItem{label: "Another folder…", detail: "type its path after /project", pick: func(m *model) tea.Cmd {
		m.input.SetValue("/project ")
		m.input.CursorEnd()
		return nil
	}})
	m.openMenu("Open a project", items)
}

// tabMenu lists the open tabs with a new tab and closing this one.
func (m *model) tabMenu() {
	m.saveTabState()
	var items []menuItem
	for i, tab := range m.tabs {
		n := i
		label := fmt.Sprintf("Tab %d", i+1)
		detail := "new conversation"
		if name, ok := readName(strings.TrimSuffix(tab.sessionPath, ".json") + ".name"); tab.sessionPath != "" && ok && name != "" {
			detail = name
		} else if len(tab.messages) > 0 {
			detail = firstLineOf(tab.messages[0].Content)
		}
		items = append(items, menuItem{label: label, detail: detail, current: i == m.tabIndex, pick: func(m *model) tea.Cmd {
			if m.busy || m.working {
				m.waitsForWork("tab")
				return nil
			}
			m.switchTab(n)
			return nil
		}})
	}
	items = append(items, menuItem{label: "New tab", detail: "another conversation in this project", pick: func(m *model) tea.Cmd {
		if m.busy || m.working {
			m.waitsForWork("tab")
			return nil
		}
		m.newTab()
		return nil
	}})
	if len(m.tabs) > 1 {
		items = append(items, menuItem{label: "Close this tab", detail: "its conversation stays saved", pick: func(m *model) tea.Cmd {
			if m.busy || m.working {
				m.waitsForWork("tab")
				return nil
			}
			m.closeTab(m.tabIndex)
			return nil
		}})
	}
	m.openMenu("Tabs", items)
}

// pasteMenu lists the pastes that were folded; a pick shows one whole.
func (m *model) pasteMenu() {
	if len(m.foldedPastes) == 0 {
		m.addBlock("notice", "Pasted text", "Nothing has been folded yet. A long paste folds into one line; /open shows it again.")
		return
	}
	var items []menuItem
	for i, path := range m.foldedPastes {
		n := i
		first := ""
		if data, err := os.ReadFile(path); err == nil {
			first = firstLineOf(string(data))
		}
		items = append(items, menuItem{label: fmt.Sprintf("Paste %d", i+1), detail: first, pick: func(m *model) tea.Cmd {
			m.addBlock("notice", "Pasted text", m.openPaste(n))
			return nil
		}})
	}
	m.openMenu("Folded pastes", items)
}

// commonCommands are the commands most projects run, offered in /permissions
// so the owner can decide them before the work asks. A rule for "git status"
// covers "git status --short"; "git push" stays its own row.
var commonCommands = []string{
	"ls", "cat", "grep", "find", "mkdir", "cp", "mv", "touch", "rm",
	"git status", "git diff", "git log", "git show", "git branch", "git add", "git commit", "git checkout", "git switch", "git stash", "git fetch", "git pull", "git merge", "git rebase", "git push",
	"npm install", "npm test", "npm run", "npx", "pnpm install", "pnpm test", "pnpm run", "yarn install", "yarn test",
	"pip install", "pytest", "python3 -m pytest", "python3 -m unittest",
	"go test", "go build", "go run", "go vet", "go mod tidy", "cargo build", "cargo test", "cargo run", "make",
	"docker", "gh", "curl", "wget",
}

// commandsMenu lists commands with what Mr. Code does for each: asks each
// time, always allows, or never allows. Typing narrows the list; a command
// not in it can be added by typing it.
func (m *model) commandsMenu() {
	state := map[string]approvalRule{}
	for _, rule := range append(slices.Clone(m.sessionRules), m.loadRules()...) {
		if normalizeTool(rule.Tool) == "run command" {
			state[rule.Pattern] = rule
		}
	}
	names := slices.Clone(commonCommands)
	for pattern := range state {
		if !slices.Contains(names, pattern) {
			names = append(names, pattern)
		}
	}
	var items []menuItem
	for _, name := range names {
		command := name
		detail := "asks each time"
		if rule, ok := state[command]; ok {
			detail = map[string]string{"allow": "always allowed", "deny": "never allowed"}[rule.Action]
			if slices.Contains(m.sessionRules, rule) {
				detail = "allowed for this session"
			}
			if rule.Global {
				detail += " · every project"
			}
		}
		items = append(items, menuItem{label: command, detail: detail, pick: func(m *model) tea.Cmd { m.commandChoice(command); return nil }})
	}
	menu := m.openMenu("Commands · type to find one, or to add your own", items)
	menu.back = func(m *model) { m.permissionsMenu() }
	menu.other = func(m *model, text string) tea.Cmd { m.commandChoice(text); return nil }
}

// appsMsg holds the apps that have a window open now.
type appsMsg []string

func openApps() tea.Msg {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return appsMsg(tools.RunningApps(ctx))
}

// keepsApp reports an app the owner keeps from Mr. Code's mouse and keyboard.
func (m *model) keepsApp(program string) bool {
	return slices.ContainsFunc(m.loadRules(), func(r approvalRule) bool {
		return r.Action == "deny" && normalizeTool(r.Tool) == wholeComputer && tools.AppName(r.Pattern) == tools.AppName(program)
	})
}

// appsMenu lists the open apps and the kept ones; a pick turns one over.
func (m *model) appsMenu(open appsMsg) {
	names := slices.Clone([]string(open))
	for _, r := range m.loadRules() {
		if r.Action == "deny" && normalizeTool(r.Tool) == wholeComputer && r.Pattern != "*" && !slices.ContainsFunc(names, func(name string) bool { return tools.AppName(name) == tools.AppName(r.Pattern) }) {
			names = append(names, r.Pattern)
		}
	}
	turn := func(name string) tea.Cmd {
		if m.keepsApp(name) {
			for _, r := range m.loadRules() {
				if normalizeTool(r.Tool) == wholeComputer && tools.AppName(r.Pattern) == tools.AppName(name) {
					m.removeRule(r.Tool, r.Pattern, r.Global)
				}
			}
		} else if err := m.addRule(wholeComputer, name, "deny", true); err != nil {
			m.addBlock("notice", "Apps", "Could not save: "+err.Error())
			return nil
		}
		m.appsMenu(open)
		return nil
	}
	var items []menuItem
	for _, name := range names {
		detail := "he asks before he uses the computer, below trusted"
		if m.keepsApp(name) {
			detail = "never used, in every project"
		}
		items = append(items, menuItem{label: name, detail: detail, current: m.keepsApp(name), pick: func(*model) tea.Cmd { return turn(name) }})
	}
	menu := m.openMenu("Apps Mr. Code never uses · pick one, or type its name", items)
	menu.back = func(m *model) { m.permissionsMenu() }
	menu.other = func(_ *model, text string) tea.Cmd { return turn(strings.TrimSpace(text)) }
}

// commandChoice sets one command: ask each time, always allow, or never allow.
// The rule is the same one an approval's "always allow" saves.
func (m *model) commandChoice(command string) {
	set := func(action string) func(m *model) tea.Cmd {
		return func(m *model) tea.Cmd {
			var err error
			m.sessionRules = slices.DeleteFunc(slices.Clone(m.sessionRules), func(r approvalRule) bool {
				return normalizeTool(r.Tool) == "run command" && r.Pattern == command
			})
			m.removeRule("run command", command)
			if action != "" {
				err = m.addRule("run command", command, action, true)
			}
			if err != nil {
				m.addBlock("notice", "Commands", "Could not save: "+err.Error())
				return nil
			}
			m.commandsMenu()
			return nil
		}
	}
	current := ""
	for _, rule := range m.loadRules() {
		if normalizeTool(rule.Tool) == "run command" && rule.Pattern == command && (current == "" || rule.Global) {
			current = rule.Action
		}
	}
	session := current == "" && slices.ContainsFunc(m.sessionRules, func(r approvalRule) bool {
		return normalizeTool(r.Tool) == "run command" && r.Pattern == command
	})
	ask := "you answer allow once, allow for the session, or no"
	if session {
		ask = "now it runs without asking until Mr. Code closes; this takes that back"
	}
	always := "runs without asking, in every project"
	if isIrreversible("run command", "Command: "+command) {
		always += " · ⚠ it cannot be undone"
	}
	menu := m.openMenu(command, []menuItem{
		{label: "Ask each time", detail: ask, current: current == "" && !session, pick: set("")},
		{label: "Always allow", detail: always, current: current == "allow", pick: set("allow")},
		{label: "Never allow", detail: "refused without asking", current: current == "deny", pick: set("deny")},
	})
	menu.back = func(m *model) { m.commandsMenu() }
}

// modeAllows reports whether the session's permission level lets a step go
// ahead without asking. A step that cannot be undone, and a connected tool
// (MCP), which acts where Mr. Code cannot see or undo, always ask.
func (m *model) modeAllows(action, detail string) bool {
	if action == strayKeyAction || action == buildKeysAction || action == testWatchAction || m.asksFirst(action, detail) {
		return false
	}
	// Trusted is the owner's green light for every step in this project.
	if m.permissionMode == "trusted" {
		return true
	}
	if rulesEdit(action, detail) {
		return false
	}
	// What a task may change beyond the approved plan is the owner's to judge
	// below trusted.
	if kind := normalizeTool(action); kind == ownerBrowser || kind == wholeComputer || kind == outsideSandbox || kind == addExtension || strings.Contains(detail, tools.OutsideSandboxLine) {
		// Past the project's box, the first yes is always the owner's own.
		return false
	}
	if action == straightAction || action == tools.ReadChatsAction || action == otherChatsAction || action == scopeAction || action == generalRuleAction || action == "Assign model" || normalizeTool(action) == "install plugin" {
		return false
	}
	if isIrreversible(action, detail) || normalizeTool(action) == "mcp" || normalizeTool(action) == useSite || action == plannedFileAction || strings.Contains(detail, "\n"+tools.BackgroundLine) || usesKey(detail) {
		return false
	}
	return m.permissionMode == "auto" || m.permissionMode == "edits" && normalizeTool(action) == "edit file"
}

// permissionLabel names a permission level in plain words.
func permissionLabel(mode string) string {
	return map[string]string{"": "ask each time", "edits": "file changes allowed", "auto": "allowed, except what cannot be undone", "trusted": "trusted: every step goes ahead, and commands run with the owner's whole account, outside the sandbox"}[mode]
}

// decide is the one answer to "may this step go ahead?", on screen and in a
// headless run: the owner's "never allow" refuses; their "always allow" or
// the permission level lets it go; anything else asks.
func (m *model) decide(action, detail string) string {
	allowed, found := m.checkRule(action, detail)
	switch {
	case !(found && allowed == "deny") && m.changesGuard(action, detail):
		// What the owner allows is changed only with their yes.
		return "ask"
	case found && allowed == "deny":
		return "deny"
	case m.asksFirst(action, detail):
		return "ask"
	case found && allowed == "allow":
		return "allow"
	case !found && m.modeAllows(action, detail):
		logEvent("approval", "allowed by the permission level: "+action, nil)
		return "allow"
	}
	return "ask"
}

// guardPath finds, in a command, the files that hold what the owner allows.
var guardPath = regexp.MustCompile(`(?i)\.mrcode[/\\]+hooks\b|\.mrcodeignore|mrcode["'\\]*[/\\]+(?:projects[/\\][^\s;&|]*)?(?:rules\.json|settings\.json|permission\b|trusted\b|hooks\.trusted|found-keys|keys-left|leaks-left|keys-in-builds)`)

// changesGuard reports a step that could change what the owner allows: an
// edit of one of those files, or a command that names one and does more than
// read it.
// shortcut: a command that builds the name while it runs is not seen; below trusted the sandbox stops it.
func (m *model) changesGuard(action, detail string) bool {
	switch normalizeTool(action) {
	case "edit file":
		return tools.OwnersGuard(editPathOf(detail))
	case "run command", outsideSandbox:
		command := rulePattern(action, detail)
		if !guardPath.MatchString(command) {
			return m.writesNever(command)
		}
		parts, complex := scanCommand(command)
		if complex || strings.Contains(command, ">") {
			return true
		}
		for _, part := range parts {
			if !guardPath.MatchString(part) {
				continue
			}
			switch strings.Fields(part)[0] {
			case "cat", "head", "tail", "less", "grep", "rg", "ls", "wc", "diff", "stat", "file", "shasum":
			default:
				return true
			}
		}
		return false
	}
	return false
}

// writesNever reports a command that names a folder the owner never lets be
// edited, in a step that writes.
func (m *model) writesNever(command string) bool {
	var folders []string
	for _, r := range append(m.loadRules(), m.sessionRules...) {
		if normalizeTool(r.Tool) == "edit file" && r.Action == "deny" {
			folders = append(folders, r.Pattern)
		}
	}
	if len(folders) == 0 {
		return false
	}
	parts, _ := scanCommand(command)
	for _, part := range parts {
		words := strings.Fields(unquoted(strings.ReplaceAll(part, ">", " > ")))
		if len(words) == 0 {
			continue
		}
		writes := slices.Contains(words, ">")
		switch filepath.Base(words[0]) {
		case "cp", "mv", "rm", "tee", "touch", "ln", "install", "rsync", "truncate", "dd", "mkdir", "rmdir", "chmod", "patch", "unlink":
			writes = true
		case "sed", "perl":
			writes = writes || slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(w, "-i") || strings.HasPrefix(w, "-pi") })
		}
		for _, word := range words {
			if writes && slices.ContainsFunc(folders, func(folder string) bool { return m.underFolder(word, folder) }) {
				return true
			}
		}
	}
	return false
}

// underFolder reports a path in a rule's folder, as the disk reads names: on
// macOS and Windows letter case does not count. Relative ones start at the
// project.
func (m *model) underFolder(target, folder string) bool {
	full := func(p string) string {
		if !filepath.IsAbs(p) {
			p = filepath.Join(m.root, p)
		}
		if p = filepath.Clean(p); runtime.GOOS != "linux" {
			p = strings.ToLower(p)
		}
		return p
	}
	return pathWithinDir(full(target), full(folder))
}

// oneLine keeps a list row on one line: a script shows its first line.
func oneLine(text string) string {
	if first, _, more := strings.Cut(text, "\n"); more {
		return first + " …"
	}
	return text
}

// saveLevel keeps the owner's permission level with the project, so coming
// back to it, or resuming one of its chats, sets it as it was. It is also
// where every project without a level of its own starts; a project that has
// one keeps it.
func (m *model) saveLevel() string {
	err := writeSetting("permission", []byte(m.permissionMode))
	if m.launch || m.stateDir == "" {
		return " Every project that has no level of its own starts with it." + notKept(err)
	}
	if own := writeState(filepath.Join(m.settingsDir(), "permission"), []byte(m.permissionMode), false); own != nil {
		err = own
	}
	return " It stays so in this project, and a project that has no level of its own starts with it." + notKept(err)
}

// autoStillAsks is what the level "everything that can be undone" leaves to
// the owner, in the same words everywhere.
const autoStillAsks = "a push, a deletion, a publish, a website, your browser or screen, a change in another folder, a key found in your files, a command in the background, a rules file and connected tools (MCP)"

// savedLevel is the level the owner set in this project, or else the one they
// set last anywhere; set is false when they never set one.
func (m *model) savedLevel() (level string, set bool) {
	data, err := []byte(nil), os.ErrNotExist
	if !m.launch && m.stateDir != "" {
		data, err = os.ReadFile(filepath.Join(m.settingsDir(), "permission"))
	}
	if err != nil {
		path := everywherePath("permission")
		if path == "" {
			return "", false
		}
		if data, err = os.ReadFile(path); err != nil {
			return "", false
		}
	}
	if level := string(data); level == "edits" || level == "auto" || level == "trusted" {
		return level, true
	}
	return "", true
}
