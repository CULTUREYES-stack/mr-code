package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func testModel() model {
	input := textarea.New()
	input.SetHeight(3)
	input.Prompt = "› "
	input.ShowLineNumbers = false
	v := viewport.New(80, 20)
	return model{clipboardWrite: func(string) error { return nil }, modelName: "test-model", root: filepath.Join(testHome, "project"), input: input, viewport: v, width: 80, height: 24, status: "Ready", apiStatus: "Setup required", streamQueue: make(chan tea.Msg, 8), approvalQueue: make(chan approvalMsg)}
}

func TestMissingProjectPathIsExplainedWithoutSystemErrorText(t *testing.T) {
	message := friendlyError(fmt.Errorf("lstat /Users/owner/garden: no such file or directory"))
	if strings.Contains(message, "lstat") || strings.Contains(message, "ERROR:") || !strings.Contains(message, "list the project folder") {
		t.Fatalf("missing path was not explained plainly: %q", message)
	}
}

func TestTUILayoutShowsProjectComposerAndStatus(t *testing.T) {
	m := testModel()
	m.transcript = m.welcome()
	m.viewport.SetContent(m.transcript)
	view := m.View()
	for _, want := range []string{"Mr. Code", "· project", "test-model", "/help"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view lacks %q: %s", want, view)
		}
	}
}

func TestProvidersOpensActionablePicker(t *testing.T) {
	m := testModel()
	m.input.SetValue("/providers")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	view := m.View()
	if m.modelPickerStage != 1 || !strings.Contains(view, "Choose a provider") ||
		!strings.Contains(view, "Anthropic") || !strings.Contains(view, "Alibaba Cloud") || len(m.blocks) != 0 {
		t.Fatalf("expected the supported provider picker, got %s", view)
	}
}
func TestApprovalRenderedInUIAndApprovalDecisionDelivered(t *testing.T) {
	m := testModel()
	answer := make(chan bool, 1)
	m.pending = &approvalMsg{prompt: "run command\nCommand: go test ./...", answer: answer, tool: "run command", scope: "one command"}
	view := m.View()
	// The card shows the command, its scope, and the decision.
	for _, want := range []string{"Run a command", "go test ./...", "Yes, once", "No, and tell Mr. Code"} {
		if !strings.Contains(view, want) {
			t.Fatalf("approval card missing %q: %s", want, view)
		}
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if got := <-answer; !got {
		t.Fatal("approval was not sent")
	}
}
func TestToolAndStreamEventsAreVisibleInViewport(t *testing.T) {
	m := testModel()
	m.handleEvent(uiEvent{kind: "tool", call: provider.ToolCall{Name: "read_file", Arguments: []byte(`{"path":"README.md"}`)}})
	m.handleEvent(uiEvent{kind: "result", call: provider.ToolCall{Name: "read_file"}, text: "read contents"})
	// The row reads like a line in a terminal, not a function call.
	if !strings.Contains(m.viewport.View(), "README.md") || !strings.Contains(m.viewport.View(), "1 line") {
		t.Fatalf("tool activity absent: %s", m.viewport.View())
	}
}
func TestCancelKeyCancelsActiveTurnWithoutQuitting(t *testing.T) {
	m := testModel()
	ctxCanceled := false
	m.busy = true
	m.cancelTurn = func() { ctxCanceled = true }
	got, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd != nil {
		t.Fatal("Ctrl+C should not quit while a turn is running")
	}
	if !ctxCanceled {
		t.Fatal("Ctrl+C did not cancel active turn")
	}
	if got.(*model).status != "Cancelling · Ctrl+C exits" {
		t.Fatalf("unexpected status: %s", got.(*model).status)
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("second Ctrl+C must exit without waiting for the turn")
	}
	m.input.SetValue("/quit")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("/quit must exit even while a turn is cancelling")
	}
}
func TestNarrowTerminalViewDoesNotPanic(t *testing.T) {
	m := testModel()
	m.width = 20
	m.height = 10
	m.viewport = viewport.New(20, 3)
	lines := strings.Split(m.View(), "\n")
	t.Logf("%d lines", len(lines))
	for _, line := range lines {
		if ansi.StringWidth(line) > 20 {
			t.Errorf("wider than the window: %q", ansi.Strip(line))
		}
	}
}

func TestSlashCommandPickerFiltersAndShowsActions(t *testing.T) {
	m := testModel()
	m.input.SetValue("/m")
	m.updateCommandPicker()
	if !m.showCommands || len(m.commandMatches) < 2 {
		t.Fatalf("expected model and mcp suggestions, got %#v", m.commandMatches)
	}
	view := m.View()
	if !strings.Contains(view, "Commands") || !strings.Contains(view, "/model") {
		t.Fatalf("slash suggestions absent: %s", view)
	}
}

func TestToolOutputIsCollapsedWithPreviewAndToggle(t *testing.T) {
	m := testModel()
	call := provider.ToolCall{ID: "shell", Name: "run_command", Arguments: []byte(`{"command":"run the check"}`)}
	m.handleEvent(uiEvent{kind: "text", text: "I’ll run the check."})
	m.handleEvent(uiEvent{kind: "tool", call: call})
	m.handleEvent(uiEvent{kind: "output", text: "first line\nlive progress"})
	if view := m.View(); !strings.Contains(view, "Running") || !strings.Contains(view, "live progress") {
		t.Fatalf("no visible progress while command is active: %s", view)
	}
	m.handleEvent(uiEvent{kind: "result", call: call, text: "first line\nmore output"})
	m.handleEvent(uiEvent{kind: "text", text: "The check passed."})
	view := m.View()
	// Folded: one row, with the step's name.
	if !strings.Contains(view, "$ Run ") || !strings.Contains(view, "▸") {
		t.Fatalf("tool should be collapsed by default and readable: %s", view)
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})
	if !strings.Contains(m.viewport.View(), "▾") {
		t.Fatalf("Ctrl+O did not expand tool: %s", m.viewport.View())
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlO})
	if !strings.Contains(m.viewport.View(), "▸") {
		t.Fatalf("second Ctrl+O did not collapse back: %s", m.viewport.View())
	}
}

// Esc closes what the owner opened before it ever stops the work.
func TestEscFoldsOpenedOutputBeforeStoppingTheWork(t *testing.T) {
	m := testModel()
	stopped := false
	m.busy, m.cancelTurn = true, func() { stopped = true }
	m.blocks = append(m.blocks,
		transcriptBlock{kind: "tool", title: "first", toolState: "Done", body: "one\ntwo"},
		transcriptBlock{kind: "tool", title: "second", toolState: "Done", body: "three\nfour"})
	m.refreshTranscript()
	press := func(key tea.KeyType) { m.Update(tea.KeyMsg{Type: key}) }
	press(tea.KeyCtrlO) // the group
	press(tea.KeyCtrlDown)
	press(tea.KeyCtrlO) // one result inside it
	if !m.blocks[0].groupOpen || !m.blocks[0].open && !m.blocks[1].open {
		t.Fatalf("nothing was opened: %+v", m.blocks)
	}
	press(tea.KeyEsc)
	if m.blocks[0].open || m.blocks[1].open || !m.blocks[0].groupOpen || stopped {
		t.Fatal("the first Esc must fold only the result")
	}
	press(tea.KeyEsc)
	if m.blocks[0].groupOpen || stopped {
		t.Fatal("the second Esc must fold the group and leave the work running")
	}
	press(tea.KeyEsc)
	if !stopped {
		t.Fatal("with nothing open, Esc must stop the work")
	}
	stopped, m.cancelRequested = false, false
	press(tea.KeyCtrlO)
	press(tea.KeyCtrlC)
	if !stopped {
		t.Fatal("Ctrl+C must always stop the work")
	}
}

func TestSlashModelCommandChangesModelForNextTurn(t *testing.T) {
	m := testModel()
	m.input.SetValue("/model openrouter/new-model")
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := updated.(*model).modelName; got != "openrouter/new-model" {
		t.Fatalf("model not updated: %q", got)
	}
}

func TestConnectChecksProviderAndKeepsLastWorkingConnection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			t.Errorf("unexpected probe: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer fixture-key" {
			http.Error(w, "rejected", http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"working-model"}]}`)
	}))
	defer server.Close()

	m := testModel()
	m.agent = &agent.Agent{}
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	var working any
	for _, key := range []string{"fixture-key", "bad-key"} {
		m.input.SetValue("/connect")
		m.Update(enter)
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(server.URL + "/v1")})
		if got := m.connectionInput.Value(); got != server.URL+"/v1" {
			t.Fatalf("pasted endpoint = %q", got)
		}
		m.Update(enter)
		m.connectionInput.SetValue("working-model")
		m.Update(enter)
		m.connectionInput.SetValue(key)
		if strings.Contains(m.View(), key) {
			t.Fatal("API key visible in connection form")
		}
		_, cmd := m.Update(enter)
		if !strings.Contains(m.View(), "Checking") {
			t.Fatal("API check is missing from status")
		}
		batch, ok := cmd().(tea.BatchMsg)
		if !ok {
			t.Fatal("expected connection request")
		}
		var received bool
		for _, work := range batch {
			if result, ok := work().(connectionMsg); ok {
				m.Update(result)
				received = true
			}
		}
		if !received || m.client == nil || m.agent.Provider != m.provider() ||
			m.modelName != "working-model" || len(m.models) != 1 || !strings.Contains(m.View(), "Connected") {
			t.Fatalf("working provider missing: %s", m.View())
		}
		if key == "fixture-key" {
			working = m.client
		}
		if m.client != working || m.apiKey != "fixture-key" {
			t.Fatal("a rejected key replaced the working connection")
		}
	}
	if !strings.Contains(m.transcript, "Authentication failed") || strings.Contains(m.transcript, "bad-key") {
		t.Fatalf("connection error not shown safely: %s", m.transcript)
	}
}

func TestUnknownSlashCommandStaysLocal(t *testing.T) {
	m := testModel()
	m.input.SetValue("/modle")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || m.busy || len(m.messages) != 0 ||
		!strings.Contains(m.transcript, "Try /model") {
		t.Fatalf("expected a local /model suggestion, got %s", m.transcript)
	}
}

func TestStartupUpdateOfferCanBeDeferred(t *testing.T) {
	useHome(t.Setenv, t.TempDir())
	defer func(saved string) { updateOS = saved }(updateOS)
	updateOS = "darwin"
	m := testModel()
	_, cmd := m.Update(updateMsg{tag: "v9.0.0"})
	if cmd != nil || m.updateVersion != "v9.0.0" || strings.Count(m.transcript, "New version 9.0.0 is out") != 1 || !strings.Contains(m.View(), "Update v9.0.0 · /update") {
		t.Fatal("the update is offered on the screen and in the footer, without running commands")
	}
	m.runCommand("/update")
	if m.menu == nil || m.menu.items[1].label != "Later" {
		t.Fatal("/update did not offer install or later")
	}
	m.updateMenu(tea.KeyMsg{Type: tea.KeyDown})
	m.updateMenu(tea.KeyMsg{Type: tea.KeyEnter})
	if m.updateVersion != "" || m.updateInstalled {
		t.Fatal("deferring the offer should leave the installed version in place")
	}
}

func TestUpdateNoticeShowsAnInAppAction(t *testing.T) {
	defer func(saved string) { updateOS = saved }(updateOS)
	updateOS = "darwin"
	m := testModel()
	m.Update(updateMsg{tag: "v9.0.0", requested: true})
	next := "/update install"
	if !strings.Contains(m.View(), "Update v9.0.0 · /update") || !strings.Contains(m.transcript, next) {
		t.Fatal("the updater must show the next action")
	}
	m.Update(updateInstalledMsg{})
	if !m.updateInstalled || m.updateVersion != "" || !strings.Contains(m.transcript, "/restart") || !strings.Contains(m.View(), "v9.0.0 ready · /restart") {
		t.Fatal("the updater must show how to restart")
	}
	if _, cmd := m.runCommand("/restart"); cmd == nil || !m.restart {
		t.Fatal("/restart did not close the screen to reopen the new version")
	}
}

func TestUpdateInstallKeepsTheUIResponsive(t *testing.T) {
	defer func(saved string) { updateOS = saved }(updateOS)
	updateOS = "darwin"
	m := testModel()
	_, cmd := m.runCommand("/update install")
	if cmd == nil || !m.updateInstalling || !strings.Contains(m.View(), "Installing update") {
		t.Fatal("install should run asynchronously with a visible status")
	}
	m.Update(updateInstalledMsg{output: "mrcode 0.2.8\nUpdated Mr. Code"})
	if m.updateInstalling || !strings.Contains(m.transcript, "Updated Mr. Code") {
		t.Fatal("install completion should restore status and show installer output")
	}
}

func TestStreamingUsageAndMouseScroll(t *testing.T) {
	m := testModel()
	m.streamQueue = make(chan tea.Msg, 4)
	m.busy = true
	m.addBlock("assistant", "Mr. Code", "earlier line\n"+strings.Repeat("more lines\n", 35))
	_, _ = m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp})
	if !m.transcriptScrolled {
		t.Fatal("scroll did not pause following output")
	}
	m.arrived = relay(m.streamQueue)
	m.streamQueue <- streamMsg(uiEvent{kind: "text", text: "first delta "})
	m.streamQueue <- streamMsg(uiEvent{kind: "text", text: "second delta"})
	m.streamQueue <- provider.Usage{PromptTokens: 13}
	m.streamQueue <- turnDoneMsg{}
	for m.busy {
		m.Update(m.waitStream()())
	}
	if !strings.Contains(ansi.Strip(m.transcript), "first delta second delta") || m.viewport.YOffset < 0 {
		t.Fatal("batched deltas were lost or scroll changed")
	}
	if m.promptTokens != 13 {
		t.Fatal("usage interrupted stream delivery")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlL})
	if m.transcriptScrolled {
		t.Fatal("Ctrl+L did not return to live output")
	}
}

func TestOpenProjectRequestsFreshWorkspace(t *testing.T) {
	m := testModel()
	m.root = t.TempDir()
	target, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, cmd := m.runCommand("/project " + target)
	if m.nextProject != target || m.root == target || cmd == nil {
		t.Fatalf("root=%q target=%q cmd=%v", m.root, m.nextProject, cmd != nil)
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("project switch should close the current TUI before opening the new one")
	}
}

func TestOwnerShellUsesProjectRunnerWithoutModel(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	approved := false
	project, err := tools.NewProject(m.root, func(_ context.Context, action, detail string) (bool, error) {
		approved = action == "run command" && strings.Contains(detail, "Command: echo ready")
		return approved, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	m.project = project
	m.input.SetValue("!echo ready")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || m.cancelTurn == nil {
		t.Fatal("local shell should start without a model and provide cancellation")
	}
	if batch, ok := cmd().(tea.BatchMsg); ok {
		for _, run := range batch {
			run()
		}
	}
	result := (<-m.streamQueue).(streamMsg)
	m.Update(result)
	m.Update(<-m.streamQueue)
	// The owner typed the command: it runs without asking the owner again.
	if approved || m.busy || m.apiStatus != "Setup required" || !strings.Contains(result.text, "ready") ||
		len(m.messages) != 1 || m.messages[0].Execution == nil {
		t.Fatalf("shell did not finish through the normal execution path: %+v, %s", result, m.status)
	}
}

func TestMouseSelectsClickedToolAndShowsFullOutput(t *testing.T) {
	m := testModel()
	m.tabs = make([]tabContext, 2)
	m.addBlock("notice", "Before", "One line\nanother line")
	output := "one\ntwo\nthree\nfour"
	m.blocks = append(m.blocks,
		transcriptBlock{kind: "tool", title: "first", toolState: "Done", body: output},
		transcriptBlock{kind: "tool", title: "second", toolState: "Done", body: "other"})
	m.refreshTranscript()
	click := func(want string) {
		for y, row := range strings.Split(m.View(), "\n") {
			if !strings.Contains(ansi.Strip(row), want) {
				continue
			}
			m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: 4, Y: y})
			m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease, X: 4, Y: y})
			return
		}
		t.Fatalf("could not find %q in chat", want)
	}
	click("Activity ·")
	click("first")
	if !m.blocks[1].open || m.blocks[2].open || !strings.Contains(m.transcript, "four") {
		t.Fatal("the clicked tool must expand its full output")
	}
}

func TestRulesEngineSavesAndRemovesRules(t *testing.T) {
	ownSettings(t)
	m := testModel()
	m.stateDir = t.TempDir()
	m.addRule("run command", "echo one", "allow")
	rules := m.loadRules()
	if len(rules) != 1 || rules[0].Tool != "run command" || rules[0].Action != "allow" {
		t.Fatalf("rule not saved: %+v", rules)
	}
	action, found := m.checkRule("run command", "echo one")
	if !found || action != "allow" {
		t.Fatal("rule not matched")
	}
	realDetail := "Working directory: /tmp\nCommand: echo one"
	if action, found := m.checkRule("run command", realDetail); !found || action != "allow" {
		t.Fatal("rule did not match the real approval detail format")
	}
	m.addRule("run command", "cd build && make", "allow")
	if action, found := m.checkRule("run command", "Working directory: /tmp\nCommand: cd build && make"); !found || action != "allow" {
		t.Fatal("compound command rule did not match")
	}
	m.removeRule("run command", "echo one")
	m.removeRule("run command", "cd build && make")
	if len(m.loadRules()) != 0 {
		t.Fatal("rule not removed")
	}
}

func TestEditRuleFolderScope(t *testing.T) {
	m := testModel()
	m.root = "/proj"
	m.stateDir = t.TempDir()
	m.addRule("Edit file", ".", "allow")
	for _, d := range []string{"Path: index.html\nx", "Path: ./index.html\nx", "Path: src/a.ts\nx", "Path: ./src/deep/b.ts\nx"} {
		if a, found := m.checkRule("Edit file", d); !found || a != "allow" {
			t.Fatalf("workspace-root rule did not cover %q", d)
		}
	}
	n := len(m.loadRules())
	m.addRule("Edit file", ".", "allow")
	if len(m.loadRules()) != n {
		t.Fatal("duplicate folder rule was not deduped")
	}

	m2 := testModel()
	m2.root = "/proj"
	m2.stateDir = t.TempDir()
	m2.addRule("Edit file", "src", "allow")
	for _, d := range []string{"Path: src/a.ts\nx", "Path: ./src/deep/b.ts\nx"} {
		if a, found := m2.checkRule("Edit file", d); !found || a != "allow" {
			t.Fatalf("subfolder rule did not cover %q", d)
		}
	}
	if _, found := m2.checkRule("Edit file", "Path: index.html\nx"); found {
		t.Fatal("a src/ rule must not cover the root")
	}
}

// On Windows the update installs in the session like everywhere else: the
// running program moves aside and the new one takes its place.
func TestWindowsUpdateInstallsInTheSession(t *testing.T) {
	defer func(saved string) { updateOS = saved }(updateOS)
	updateOS = "windows"
	m := testModel()
	m.Update(updateMsg{tag: "v9.0.0"})
	if !strings.Contains(m.transcript, "New version 9.0.0 is out") || !strings.Contains(m.View(), "Update v9.0.0 · /update") {
		t.Fatalf("the Windows offer is not shown: %s", m.transcript)
	}
	if _, cmd := m.runCommand("/update install"); cmd == nil || !m.updateInstalling {
		t.Fatal("Windows did not install in the session")
	}
}

// A busy turn is never cut by a restart.
func TestRestartWaitsForTheTurn(t *testing.T) {
	m := testModel()
	m.busy = true
	if _, cmd := m.runCommand("/restart"); cmd != nil || m.restart {
		t.Fatal("/restart closed the screen during a turn")
	}
}

// Scrolled up, the owner gets back to the bottom by End with nothing typed,
// by Ctrl+End, or by clicking the footer's follow-output line.
func TestScrolledUpTheBottomIsOneKeyOrClickAway(t *testing.T) {
	m := testModel()
	for i := 0; i < 80; i++ {
		m.addBlock("notice", "Line", fmt.Sprintf("line %d", i))
	}
	m.refreshTranscript()
	scrollUp := func() {
		m.transcriptScrolled = true
		m.viewport.GotoTop()
	}
	atBottom := func(how string) {
		if m.transcriptScrolled || !m.viewport.AtBottom() {
			t.Fatalf("%s did not go back to the bottom", how)
		}
	}

	scrollUp()
	m.Update(tea.KeyMsg{Type: tea.KeyEnd})
	atBottom("End")

	scrollUp()
	m.input.SetValue("half a sentence")
	m.Update(tea.KeyMsg{Type: tea.KeyEnd})
	if !m.transcriptScrolled {
		t.Fatal("End with typed text must stay in the text")
	}
	m.input.SetValue("")
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlEnd})
	atBottom("Ctrl+End")

	scrollUp()
	rows := strings.Split(m.View(), "\n")
	footer := ansi.Strip(rows[m.height-footerRows])
	x := strings.Index(footer, "Ctrl+L follow output")
	if x < 0 {
		t.Fatalf("the footer does not offer to follow output:\n%s", footer)
	}
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: x + 2, Y: m.height - footerRows})
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease, X: x + 2, Y: m.height - footerRows})
	atBottom("A click on the footer")

	// The Latest button: on the chat's last line, at the right, only while
	// scrolled up, and a click on it goes back to the newest message.
	scrollUp()
	rows = strings.Split(m.View(), "\n")
	y := -1
	for i, row := range rows {
		if strings.Contains(ansi.Strip(row), strings.TrimSpace(latestButton)) {
			y = i
		}
	}
	if y < 0 {
		t.Fatalf("no Latest button while scrolled up:\n%s", m.View())
	}
	row := ansi.Strip(rows[y])
	x = ansi.StringWidth(row[:strings.Index(row, strings.TrimSpace(latestButton))])
	if !strings.HasPrefix(row, "╭") {
		t.Fatalf("the Latest button is not on the input box's border: %q", row)
	}
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionPress, X: x + 1, Y: y})
	m.Update(tea.MouseMsg{Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease, X: x + 1, Y: y})
	atBottom("A click on Latest")
	if strings.Contains(ansi.Strip(m.View()), strings.TrimSpace(latestButton)) {
		t.Fatal("the Latest button stays at the bottom")
	}

	// Scrolled down by hand, with the wheel or Page Down, it goes too.
	for _, down := range []tea.Msg{tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress}, tea.KeyMsg{Type: tea.KeyPgDown}} {
		scrollUp()
		for i := 0; i < 200 && m.transcriptScrolled; i++ {
			m.Update(down)
		}
		if strings.Contains(ansi.Strip(m.View()), strings.TrimSpace(latestButton)) {
			t.Fatalf("the Latest button stays at the bottom after %T", down)
		}
	}
}

// /restart opens the very chat it closed, or a new one when nothing was
// saved, with the launch flags of this run and never the last chat by guess.
func TestRestartReopensTheSameChat(t *testing.T) {
	launched := []string{"-C", "/old", "-c", "--trusted", "--inline"}
	got := strings.Join(restartArgs(restartRequest{root: "/p", chat: "session-7"}, launched), " ")
	if got != "-C /p --chat=session-7 --trusted --inline" {
		t.Fatalf("restart with a chat: %q", got)
	}
	got = strings.Join(restartArgs(restartRequest{root: "/p"}, launched), " ")
	if got != "-C /p --trusted --inline" {
		t.Fatalf("restart with no saved chat: %q", got)
	}
}

// A provider's refusal reads as its own words: no JSON, no account id.
func TestAProviderRefusalReadsPlainly(t *testing.T) {
	err := fmt.Errorf("read model stream: %w", errors.New(`provider returned HTTP 422: {"error":{"message":"Provider returned error","code":422,"metadata":{"raw":"{\"error\":{\"message\":\"input rejected by content safety screening\"}}","provider_name":"Nvidia","is_byok":false}},"user_id":"org_abc123"}`))
	if got := friendlyError(err); got != "The provider refused the request (HTTP 422): input rejected by content safety screening." {
		t.Fatalf("got %q", got)
	}
	if got := friendlyError(errors.New("provider returned HTTP 500: upstream gone")); got != "provider returned HTTP 500: upstream gone" {
		t.Fatalf("a non-JSON answer changed: %q", got)
	}
}

// The model is never held up by the screen: every word is taken at once, none
// is lost or out of order, and what waits is one piece.
func TestWordsNeverWaitForTheScreen(t *testing.T) {
	in := make(chan tea.Msg)
	out := relay(in)
	want := ""
	for i := range 5000 {
		in <- streamMsg{kind: "text", text: fmt.Sprintf("%d ", i)}
		want += fmt.Sprintf("%d ", i)
	}
	call := provider.ToolCall{ID: "1", Name: "run_command"}
	in <- streamMsg{kind: "tool", call: call}
	in <- streamMsg{kind: "output", text: "one"}
	in <- streamMsg{kind: "output", text: "one\ntwo"}
	in <- streamMsg{kind: "result", call: call}
	in <- streamMsg{kind: "thinking", text: "so"}
	in <- streamMsg{kind: "text", text: "Done."}
	in <- turnDoneMsg{}
	got := ""
	for _, kind := range []string{"text", "tool", "output", "result", "thinking", "text"} {
		msg := (<-out).(streamMsg)
		if msg.kind != kind {
			t.Fatalf("%q came where %q belongs", msg.kind, kind)
		}
		got += msg.text
	}
	if got != want+"one\ntwosoDone." {
		t.Fatalf("%d letters came of %d", len(got), len(want))
	}
	if _, ok := (<-out).(turnDoneMsg); !ok {
		t.Fatal("the end was lost")
	}
}

// Drawing only the end of the chat gives the same chat as drawing it all.
func TestTheEndIsDrawnAsTheWhole(t *testing.T) {
	m := testModel()
	m.busy = true
	m.addBlock("user", "You", "Look at it")
	for i := range 6 {
		call := provider.ToolCall{ID: fmt.Sprint(i), Name: "read_file", Arguments: json.RawMessage(`{"path":"a.go"}`)}
		m.handleEvent(uiEvent{kind: "tool", call: call})
		m.handleEvent(uiEvent{kind: "result", call: call, text: "one\ntwo"})
		if i%2 == 0 {
			m.handleEvent(uiEvent{kind: "response"})
		}
		for _, kind := range []string{"thinking", "text"}[i%2:] {
			for range 4 {
				m.handleEvent(uiEvent{kind: kind, text: "some **more** words\n\n"})
				got, rows := m.transcript, maps.Clone(m.toolRows)
				m.refreshTranscript()
				if got != m.transcript || !maps.Equal(rows, m.toolRows) {
					t.Fatalf("step %d, %s:\n%s\n--- whole:\n%s", i, kind, got, m.transcript)
				}
			}
		}
	}
}

// A reply looks the same while it is written as when it is done.
func TestAGrowingReplyLooksAsWhenDone(t *testing.T) {
	reply := "First **words** of it, with `code` and /tasks.\n\n## A heading\n\nText under it\non two lines.\n\n- one\n- two\n\n  more of two\n\n- three\n\nA paragraph.\n\n1. first\n\n2. second\n\n```go\nfunc a() {\n\n}\n```\nRight after the code.\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n> said\n\nمرحبا بك\n\nThe end, which cost $1.20."
	var b transcriptBlock
	for i := 1; i <= len(reply); i++ {
		if !utf8.ValidString(reply[:i]) {
			continue
		}
		if got, want := b.grow(reply[:i], 60), markKnown(renderMarkdown(reply[:i], 60)); strings.TrimRight(got, "\n") != strings.TrimRight(want, "\n") {
			t.Fatalf("after %q:\n%s\n--- whole:\n%s", reply[max(0, i-40):i], got, want)
		}
	}
	if len(b.grown) < len(reply)/2 {
		t.Fatalf("only %d of %d letters are kept", len(b.grown), len(reply))
	}
}
