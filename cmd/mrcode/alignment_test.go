package main

// The alignment tests hold the code, the flow and the screen to each other:
// a tool, command or setting that exists in one layer and not in the others
// fails here, so nothing is ever wired on one side only.

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// everyToolName is every tool a model can be offered, built the way the
// session builds them, plus the team tools named in orchestra.go.
func everyToolName(t *testing.T) []string {
	t.Helper()
	m := testModel()
	m.stateDir = t.TempDir()
	project, err := tools.NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return false, nil })
	if err != nil {
		t.Fatal(err)
	}
	all := append(project.Tools(), conversationSearchTool(nil, m.stateDir, func() string { return "" }, nil), importedChatTool(m.stateDir), m.skillTool(),
		m.proposePlanTool(func(int) {}), m.startWorkTool(func() {}, func() {}), m.setAsideTool(func(agreedAside) {}), m.keepNoteTool(), m.nameCauseTool(), m.tryToBreakTool(),
		openProjectTool(t.TempDir(), t.TempDir(), nil, func(string, bool) {}), m.serversToolOf(nil))
	all = append(all, m.proposeBeginTools(false, nil)...)
	seen := map[string]bool{}
	var names []string
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	for _, tool := range all {
		add(tool.Spec().Name)
	}
	// Offered only where a language server is installed.
	add("code_navigation")
	// The engine's own, offered when many servers' tools are connected.
	add("find_server_tools")
	files, _ := filepath.Glob("*.go")
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range regexp.MustCompile(`orchestraTool\("([a-z_]+)"`).FindAllStringSubmatch(string(source), -1) {
			add(match[1])
		}
	}
	sort.Strings(names)
	return names
}

// Every tool is placed in exactly one kind, and that kind decides what the
// proof does after it, which turns may use it, and how the screen names it.
func TestEveryToolIsWiredThroughEveryLayer(t *testing.T) {
	names := everyToolName(t)
	if len(names) < 15 {
		t.Fatalf("only %d tools found: %v", len(names), names)
	}
	for _, name := range names {
		kinds := 0
		for _, set := range []map[string]bool{readTools, workTools, changeTools} {
			if set[name] {
				kinds++
			}
		}
		if kinds != 1 {
			t.Errorf("%s is in %d tool kinds; put it in exactly one of readTools, workTools, changeTools (tool_kinds.go)", name, kinds)
		}
		if got := projectChange(providerCall(name)); got != changeTools[name] {
			t.Errorf("%s: proof treats it as a change=%v, its kind says %v", name, got, changeTools[name])
		}
		if title := stepTitle(name, nil); title == "• "+strings.ReplaceAll(name, "_", " ") {
			t.Errorf("%s has no plain name on screen (step.go stepNames or stepIcons)", name)
		} else if len(strings.Fields(title)) < 2 {
			t.Errorf("%s shows only %q: a sign is not a name", name, title)
		}
	}
	real := map[string]bool{}
	for _, name := range names {
		real[name] = true
	}
	for _, set := range []map[string]bool{readTools, workTools, changeTools, discoveryTools} {
		for name := range set {
			if !real[name] {
				t.Errorf("%s is listed in a tool kind but no such tool exists", name)
			}
		}
	}
	for name := range discoveryTools {
		if !readTools[name] {
			t.Errorf("%s folds as reading but is not a read tool", name)
		}
	}
}

// handledCommands reads the names runCommandNow answers, from its switch.
func handledCommands(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "commands.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "runCommandNow" {
			continue
		}
		for _, stmt := range fn.Body.List {
			sw, ok := stmt.(*ast.SwitchStmt)
			if !ok {
				continue
			}
			for _, clause := range sw.Body.List {
				for _, expr := range clause.(*ast.CaseClause).List {
					if lit, ok := expr.(*ast.BasicLit); ok {
						name, _ := strconv.Unquote(lit.Value)
						names = append(names, name)
					}
				}
			}
		}
	}
	if len(names) < 40 {
		t.Fatalf("only %d commands found in the switch", len(names))
	}
	return names
}

// Every command in the "/" list and /help runs, every command that runs is
// in the list (or is a named alias of one that is), and the guide names it.
func TestEveryCommandIsListedHandledAndDocumented(t *testing.T) {
	listed := map[string]bool{}
	for _, c := range slashCommands {
		listed[c.Name] = true
		if strings.TrimSpace(c.Description) == "" {
			t.Errorf("/%s has no description", c.Name)
		}
		m := testModel()
		m.stateDir = t.TempDir()
		m.runCommand("/" + c.Name)
		if strings.Contains(m.transcript, "Unknown command") || strings.Contains(m.transcript, "No command /"+c.Name) {
			t.Errorf("/%s is listed but nothing answers it", c.Name)
		}
	}
	for _, name := range handledCommands(t) {
		if !listed[name] && commandAliases[name] == "" {
			t.Errorf("/%s runs but is not in the command list or commandAliases", name)
		}
	}
	for alias, target := range commandAliases {
		if !listed[target] {
			t.Errorf("alias /%s points to /%s, which is not listed", alias, target)
		}
	}
	guide, err := os.ReadFile("../../docs/usage.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range slashCommands {
		if !strings.Contains(string(guide), "/"+c.Name) {
			t.Errorf("/%s is not in docs/usage.md", c.Name)
		}
	}
}

// Every setting is in the settings list, picks from a list of values, and is
// named in the guide.
func TestEverySettingIsInTheListAndTheGuide(t *testing.T) {
	m := testModel()
	m.settingsMenu()
	if m.menu == nil {
		t.Fatal("/settings opened no list")
	}
	labels := ""
	for _, item := range m.menu.items {
		labels += item.label + "\n"
	}
	guide, err := os.ReadFile("../../docs/usage.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range settings {
		if !strings.Contains(labels, s.key) {
			t.Errorf("setting %s is not in the /settings list", s.key)
		}
		if !strings.Contains(string(guide), s.key) {
			t.Errorf("setting %s is not in docs/usage.md", s.key)
		}
	}
}

func providerCall(name string) provider.ToolCall { return provider.ToolCall{Name: name} }

// The commands that take a project, a tab or a paste open a list when typed
// alone, and each pick runs the typed form.
func TestCommandsThatTookArgumentsOpenLists(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.runCommand("/tab")
	if m.menu == nil || m.menu.title != "Tabs" || len(m.menu.items) < 2 {
		t.Fatalf("/tab: %+v", m.menu)
	}
	m.closeMenu()
	m.runCommand("/project")
	if m.menu == nil || m.menu.items[len(m.menu.items)-1].label != "Another folder…" {
		t.Fatalf("/project: %+v", m.menu)
	}
	m.closeMenu()
	paste := t.TempDir() + "/paste"
	os.WriteFile(paste, []byte("first line\nsecond"), 0600)
	m.foldedPastes = []string{paste}
	m.runCommand("/open")
	if m.menu == nil || m.menu.items[0].detail != "first line" {
		t.Fatalf("/open: %+v", m.menu)
	}
	m.menu.items[0].pick(&m)
	if !strings.Contains(m.transcript, "second") {
		t.Fatal("picking a paste did not show it")
	}
}

// Every choice in every list a command opens can be picked without a crash,
// but for those that end the program or need a provider.
func TestEveryListChoiceCanBePicked(t *testing.T) {
	ownSettings(t)
	defer func(mode string) { alertMode = mode }(alertMode)
	skip := map[string]bool{"quit": true, "exit": true, "update": true, "connect": true, "providers": true, "model": true, "models": true}
	picked := map[string]int{}
	for _, c := range slashCommands {
		if skip[c.Name] {
			continue
		}
		probe := testModel()
		probe.stateDir = t.TempDir()
		probe.runCommand("/" + c.Name)
		if probe.menu == nil {
			continue
		}
		for i := range probe.menu.items {
			func() {
				m := testModel()
				m.stateDir = t.TempDir()
				m.runCommand("/" + c.Name)
				if m.menu == nil || i >= len(m.menu.items) {
					return
				}
				item := m.menu.items[i]
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("/%s → %q crashed: %v", c.Name, item.label, r)
					}
				}()
				m.closeMenu()
				if item.pick != nil {
					item.pick(&m)
					picked[c.Name]++
				}
			}()
		}
	}
	if len(picked) < 10 {
		t.Errorf("few menus open here, so little was tried: %v", picked)
	}
}

// guideReference is the guide's command and setting tables as the code has
// them; the guide must carry them row for row.
func guideReference() string {
	var b strings.Builder
	b.WriteString("## All commands\n\nType `/` to see them as a list; typing narrows it. A command that offers a choice opens a list when typed alone.\n\n| Command | What it does |\n|---|---|\n")
	for _, c := range slashCommands {
		fmt.Fprintf(&b, "| `/%s` | %s |\n", c.Name, c.Description)
	}
	var aliases []string
	for alias, target := range commandAliases {
		aliases = append(aliases, "`/"+alias+"` is `/"+target+"`")
	}
	sort.Strings(aliases)
	b.WriteString("\nAlso: " + strings.Join(aliases, ", ") + ".\n\n## All settings\n\n`/settings` lists these; pick one, then pick a value.\n\n| Setting | Starts at | What it sets |\n|---|---|---|\n")
	for _, s := range settings {
		start := fmt.Sprint(s.start)
		if s.start == 0 {
			start = "0 (" + s.zero + ")"
		} else if s.zero != "" {
			start += "; 0 = " + s.zero
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s |\n", s.key, start, s.about)
	}
	return b.String()
}

func TestGuideTablesMatchTheCode(t *testing.T) {
	guide, err := os.ReadFile("../../docs/usage.md")
	if err != nil {
		t.Fatal(err)
	}
	guide = bytes.ReplaceAll(guide, []byte("\r\n"), []byte("\n"))
	want := guideReference()
	if !strings.Contains(string(guide), want) {
		if os.Getenv("MRCODE_WRITE_GUIDE") != "" {
			text := string(guide)
			if at := strings.Index(text, "## All commands"); at >= 0 {
				text = text[:at]
			}
			os.WriteFile("../../docs/usage.md", []byte(strings.TrimRight(text, "\n")+"\n\n"+want), 0644)
			return
		}
		t.Fatal("docs/usage.md's command and setting tables differ from the code; run MRCODE_WRITE_GUIDE=1 go test ./cmd/mrcode -run GuideTables")
	}
}

// While work runs, every command answers where the owner can see it, in its
// card, a list or a picker, and never writes into the work's conversation
// or answers only on the status line.
func TestEveryCommandAnswersDuringWorkWithoutTouchingIt(t *testing.T) {
	// These act rather than show: quitting, stopping, and copying (its
	// answer is the clipboard and the status line).
	acts := map[string]bool{"quit": true, "exit": true, "stop": true, "cancel": true, "copy": true}
	for _, c := range slashCommands {
		if acts[c.Name] {
			continue
		}
		m := testModel()
		m.stateDir = t.TempDir()
		m.busy, m.working = true, true
		m.addBlock("assistant", "Mr. Code", "working on task 1")
		before := len(m.blocks)
		_, cmd := m.runCommand("/" + c.Name)
		if len(m.blocks) != before {
			t.Errorf("/%s wrote into the work's conversation: %q", c.Name, m.blocks[len(m.blocks)-1].title)
		}
		if m.infoCard == nil && m.menu == nil && m.modelPickerStage == 0 && cmd == nil {
			t.Errorf("/%s answered nothing visible during work (status: %q)", c.Name, m.status)
		}
	}
}

// A work turn gets every reading and changing tool, skills included, and can
// revise the plan; nothing a talking turn can do is missing from work.
func TestWorkTurnsGetEveryToolTheyNeed(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	project, err := tools.NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return false, nil })
	if err != nil {
		t.Fatal(err)
	}
	m.project = project
	have := map[string]bool{}
	for _, tool := range m.workToolset() {
		have[tool.Spec().Name] = true
	}
	for _, kind := range []map[string]bool{readTools, changeTools} {
		for name := range kind {
			if name == "code_navigation" || name == "find_server_tools" || name == "delegate_task" || name == "delegate_tasks" {
				continue // offered only with a language server, by the engine, or by the team
			}
			if !have[name] {
				t.Errorf("work turns lack %s", name)
			}
		}
	}
	if !have["propose_plan"] {
		t.Error("work turns cannot revise the plan")
	}
}

// A notice set for the owner reaches the screen; what a running turn is doing
// stays on its activity line and is not repeated in the footer.
func TestStatusNoticesReachTheScreen(t *testing.T) {
	m := testModel()
	m.width, m.height = 120, 30
	for _, notice := range []string{"Press Ctrl+C again to exit", "Esc again to rewind", "Paste too long", "Installing plugins · 3 of 316 · aikido"} {
		m.status = notice
		if !strings.Contains(m.View(), notice) {
			t.Errorf("%q never reaches the screen", notice)
		}
	}
	m.busy, m.status = true, "Waiting for model · Esc cancels"
	if footer := m.View(); strings.Count(footer, "Waiting for model") > 0 {
		t.Errorf("the turn's phase is repeated in the footer")
	}
}
