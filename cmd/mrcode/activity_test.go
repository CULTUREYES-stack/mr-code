package main

import (
	"context"
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	tea "github.com/charmbracelet/bubbletea"
)

func TestDiscoveryGroupsKeepCommandsAndFailuresVisible(t *testing.T) {
	m := testModel()
	m.busy, m.width = true, 120
	for _, step := range []struct{ name, id, args, result string }{
		{"read_file", "1", `{"path":"first.go","offset":4}`, "first output"},
		{"search_files", "2", `{"query":"TODO"}`, "second output"},
		{"read_file", "3", `{"path":"missing.go"}`, "ERROR: missing file"},
		{"run_command", "4", `{"command":"go test ./..."}`, ""},
	} {
		call := provider.ToolCall{Name: step.name, ID: step.id, Arguments: []byte(step.args)}
		m.handleEvent(uiEvent{kind: "tool", call: call})
		if step.result != "" {
			m.handleEvent(uiEvent{kind: "result", call: call, text: step.result})
		}
	}
	for _, want := range []string{"1 read · 1 search", "click or Ctrl+O to open", "missing file", "$ Run go test", "Running"} {
		if !strings.Contains(m.transcript, want) {
			t.Fatalf("missing %q in %s", want, m.transcript)
		}
	}
	if !strings.Contains(m.transcript, "1 read · 1 search · first.go") || strings.Contains(m.transcript, "first output") {
		t.Fatalf("a folded group names what was read and searched, and stays folded: %s", m.transcript)
	}
	for range 3 {
		m.navigateActivity(-1)
	}
	m.navigateActivity(0)
	if !strings.Contains(m.transcript, "first.go") || !strings.Contains(m.transcript, "TODO") {
		t.Fatal("expanding the group must recover both calls in order")
	}
	m.toggleTool(0)
	if !strings.Contains(m.transcript, "from line 4") || !strings.Contains(m.transcript, "first output") {
		t.Fatal("expanding the call must explain the requested line range and show its output")
	}
	m.runCommand("/activity full")
	if strings.Contains(m.transcript, "Explored project") || !strings.Contains(m.transcript, "second output") {
		t.Fatal("full mode should show calls and output")
	}
}

func TestCompletedCommandsFoldIntoOneReadableActivity(t *testing.T) {
	m := testModel()
	m.activityMode = "compact"
	for _, step := range []struct{ id, command, output string }{
		{"1", "go test ./internal/agent", "ok"},
		{"2", "go vet ./...", "clean"},
	} {
		call := provider.ToolCall{ID: step.id, Name: "run_command", Arguments: []byte(`{"command":"` + step.command + `"}`)}
		m.handleEvent(uiEvent{kind: "tool", call: call})
		m.handleEvent(uiEvent{kind: "result", call: call, text: step.output})
	}
	if !strings.Contains(m.transcript, "Activity · 2 commands") || strings.Contains(m.transcript, "go test ./internal/agent") {
		t.Fatalf("routine command output should stay folded into one activity row: %s", m.transcript)
	}
	m.toggleTool(^0)
	if !strings.Contains(m.transcript, "$ Run go test") || !strings.Contains(m.transcript, "$ Run go vet") {
		t.Fatalf("opening the activity should name every command: %s", m.transcript)
	}
	m.toggleTool(1)
	if !strings.Contains(m.transcript, "$ go vet ./...") {
		t.Fatalf("opening a step should show its whole command: %s", m.transcript)
	}
}

func TestPlanReviewLeavesResponseInChat(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.height = 24
	m.addBlock("assistant", "Mr. Code", "Here is how the receipt calculation works.")
	draftFor(t, &m, sampleDraft)
	card, err := m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	m.specCard, m.draftReady = &card, true
	if view := m.View(); !strings.Contains(view, "receipt calculation") || !strings.Contains(view, "/plan review") {
		t.Fatalf("plan readiness hid the conversation: %s", view)
	}
	m.runCommand("/plan review")
	if view := m.View(); !strings.Contains(view, "receipt calculation") || !strings.Contains(view, "Approve this plan?") ||
		m.transcriptViewport(m.panel()).Height < 5 ||
		len(strings.Split(view, "\n")) > m.height {
		t.Fatalf("plan review replaced chat or overflowed: %s", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.planReviewOpen() || !m.planReviewReady() {
		t.Fatal("closing review should keep the draft available")
	}
}

func TestNewPlanOpensItsCardUnderTheReply(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	draftFor(t, &m, sampleDraft)
	m.addBlock("assistant", "Mr. Code", "Here is the plan and why these checks cover the requested change.")
	card, err := m.buildSpecCard()
	if err != nil {
		t.Fatal(err)
	}
	m.specCard = &card
	m.draftReady = true
	m.Update(turnDoneMsg{taskStatus: "Plan drafted · 2 tasks. " + waitsForYes})
	if !m.planReviewOpen() {
		t.Fatal("a new plan should open its card by itself")
	}
	view := m.View()
	if !strings.Contains(view, "Here is the plan") || !strings.Contains(view, "Approve this plan?") {
		t.Fatalf("the reply and the card must both be visible: %s", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.planReviewOpen() || m.working {
		t.Fatal("a key already on its way answered a card that had just opened")
	}
	m.specSelfOpened = time.Now().Add(-time.Minute)
	m.input.Focus()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if m.planReviewOpen() || m.working || m.blueprintLocked || m.input.Value() != "y" {
		t.Fatalf("the first letter of a message answered the plan card: input=%q", m.input.Value())
	}
}

func TestPhaseTimeIsSeparateFromTurnTime(t *testing.T) {
	m := testModel()
	m.busy, m.status = true, "Waiting for model"
	m.turnStarted = time.Now().Add(-7 * time.Minute)
	m.Update(streamMsg{kind: "text", text: "The answer is streaming"})
	view := m.View()
	for _, want := range []string{"Responding ", "Turn 7m", "The answer is streaming"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in %s", want, view)
		}
	}
}

func TestModelRetryAndFinalStopStayVisible(t *testing.T) {
	m := testModel()
	m.busy = true
	m.turnStarted = time.Now().Add(-time.Minute)
	m.Update(streamMsg{kind: "retry", text: modelRetryMessage("context", 2)})
	view := m.View()
	if !strings.Contains(view, "Retrying") || !strings.Contains(view, "Retry 2") || !strings.Contains(view, "less history") {
		t.Fatalf("retry is not visible: %s", view)
	}
	m.Update(turnDoneMsg{err: agent.ErrModelContext, taskStatus: "0/1 proven · Open"})
	view = m.View()
	if !strings.Contains(view, "Stopped · see chat") || !strings.Contains(m.transcript, "ran out of room") ||
		!strings.Contains(m.transcript, "Saved work stays available") || strings.Contains(view, "Retrying") {
		t.Fatalf("stopped run was not reported: %s", view)
	}
}

func TestAdvisorEventsKeepTheTurnStreamMoving(t *testing.T) {
	m := testModel()
	m.busy = true
	m.streamQueue = make(chan tea.Msg, 1)
	_, next := m.Update(judgeEventMsg{agent.JudgeEvent{Model: "reviewer", Kind: "start"}})
	if next == nil || m.turnPhase() != "Advisor reviewing" {
		t.Fatal("starting a review must show its phase and keep receiving events")
	}
	m.streamQueue <- judgeEventMsg{agent.JudgeEvent{Model: "reviewer", Kind: "ok", Text: "Check confirmed"}}
	_, next = m.Update(next())
	if next == nil || !strings.Contains(m.transcript, "Check confirmed") {
		t.Fatal("the review must be shown and the final turn event must still be read")
	}
	m.streamQueue <- turnDoneMsg{}
	m.Update(next())
	if m.busy {
		t.Fatal("the turn stayed busy after the advisor finished")
	}
}

func TestOrchestraShowsWhichModelActedInWhichFolder(t *testing.T) {
	m := testModel()
	m.root, m.modelName, m.coderModel = "/projects/orchestra-fixture", "provider/main", "provider/coder"
	m.busy = true
	m.Update(judgeEventMsg{agent.JudgeEvent{Role: "Coder", Model: m.coderModel, Kind: "start", Text: "Task 1"}})
	m.Update(streamMsg{kind: "tool", call: provider.ToolCall{ID: "write-1", Role: "Coder", Model: m.coderModel, Name: "write_file", Arguments: []byte(`{"path":"answer.txt"}`)}})
	last := &m.blocks[len(m.blocks)-1]
	if !strings.Contains(last.title, "Coder") || !strings.Contains(last.actor, "provider/coder") || !strings.Contains(last.actor, m.root) {
		t.Fatalf("missing model or folder on the edit: %+v", last)
	}
	last.open = true
	m.refreshTranscript()
	if view := m.View(); !strings.Contains(view, "Folder /projects/orchestra-fixture") || !strings.Contains(view, "provider/coder") {
		t.Fatalf("expanded edit or folder hidden from the terminal:\n%s", view)
	}
	m.Update(judgeEventMsg{agent.JudgeEvent{Role: "Main", Model: m.modelName, Kind: "verify", Text: "Checking task 1"}})
	m.Update(streamMsg{kind: "tool", call: provider.ToolCall{ID: "proof", Name: "run_command", Arguments: []byte(`{"command":"test -f answer.txt"}`)}})
	if actor := m.blocks[len(m.blocks)-1].actor; !strings.Contains(actor, "Main · provider/main") {
		t.Fatalf("verification attributed to the wrong model: %q", actor)
	}
}

// The check being run shows exactly as written, alone and in a team.
func TestTheCheckBeingRunShowsExactly(t *testing.T) {
	for _, check := range []string{"test ! -e __pycache__", "set -e\ntest ! -e tests/__pycache__"} {
		m := testModel()
		m.width, m.height = 100, 40
		m.Update(streamMsg{kind: "mrcode", text: checkingLine("1", check)})
		m.Update(judgeEventMsg{agent.JudgeEvent{Role: "Mr. Code", Kind: "verify", Text: checkingLine("2", check)}})
		m.refreshTranscript()
		if got := strings.Count(ansi.Strip(m.transcript), "__pycache__"); got != 2 {
			t.Fatalf("%q showed __pycache__ %d times of 2:\n%s", check, got, ansi.Strip(m.transcript))
		}
	}
}

// A task's check shows in the header as Mr. Code's, with its own clock, not
// as the Coder's work.
func TestARunningCheckShowsAsMrCodes(t *testing.T) {
	m := testModel()
	m.width, m.coderModel, m.busy = 120, "provider/coder", true
	step := func() string { return ansi.Strip(strings.Split(m.View(), "\n")[1]) }
	_, coderLeaves := m.starts(context.Background(), "Coder", m.coderModel)
	defer coderLeaves()
	if now := step(); strings.Contains(now, "Verifying") || !strings.Contains(now, "Coder") {
		t.Fatalf("the Coder's work shows as a check: %s", now)
	}
	check, checked := m.starts(context.Background(), ownName, "")
	check.started = time.Now().Add(-3 * time.Minute)
	if now := step(); !strings.Contains(now, "Mr. Code · Verifying 3m") || strings.Contains(now, "Coder") {
		t.Fatalf("the running check is not shown as Mr. Code's, with its own clock: %s", now)
	}
	if strings.Contains(footerTop(m.View()), "check running") {
		t.Fatal("the check shows twice")
	}
	checked()
	if now := step(); strings.Contains(now, "Verifying") {
		t.Fatalf("the check stayed after it ended: %s", now)
	}
}

// footerTop is the footer's first row: what runs and the model.
func footerTop(view string) string {
	lines := strings.Split(view, "\n")
	return ansi.Strip(lines[len(lines)-footerRows])
}

// A plan its model has no room for stops the work with the question, whole, on
// the screen and on the phone.
func TestAPlanWithoutRoomAsksOnTheScreen(t *testing.T) {
	m := testModel()
	m.busy, m.width, m.height = true, 100, 40
	m.Update(turnDoneMsg{err: &agent.LockRoom{Model: "tiny", Size: 90 << 10, Room: 32 << 10}, taskStatus: "0/1 proven · Open"})
	phone := ""
	for _, b := range m.remoteBlocksPayload().Blocks {
		phone += b.Title + " " + b.Body
	}
	for place, text := range map[string]string{"screen": m.transcript, "phone": phone} {
		if text = strings.Join(strings.Fields(text), " "); !strings.Contains(text, "does not fit tiny") || !strings.Contains(text, "Which model with more room should do this?") {
			t.Errorf("the %s does not ask: %s", place, text)
		}
	}
}

// Small steps pass by in the status line; the chat keeps no line of them, and
// a failed step stays closed until it is opened, also after reopening.
func TestSmallStepsLeaveNoLineInTheChat(t *testing.T) {
	m := testModel()
	before := len(m.blocks)
	m.handleEvent(uiEvent{kind: "step", text: "Checking task 1:\nmore"})
	m.handleEvent(uiEvent{kind: "recovery", text: "the step came as text, not as a call."})
	if len(m.blocks) != before {
		t.Fatalf("a small step stayed in the chat: %+v", m.blocks[before:])
	}
	m.Update(judgeEventMsg{agent.JudgeEvent{Role: "Advisor", Model: "a", Kind: "start", Text: "Everything.\n" + askedLine + "Is it right?"}})
	m.Update(judgeEventMsg{agent.JudgeEvent{Role: "Advisor", Model: "a", Kind: "error", Text: "It paused.\nits whole answer"}})
	for _, block := range m.blocks[before:] {
		if strings.Contains(block.body, "Everything.") || strings.Contains(block.body, "whole answer") {
			t.Errorf("the chat shows what is between Mr. Code and an advisor: %q", block.body)
		}
	}
	m.messages = []provider.Message{{Role: "user", Summary: true, Content: "SECRETLY LONG SUMMARY"}, {Role: "assistant", ToolCalls: []provider.ToolCall{{ID: "1", Name: "read_file", Arguments: []byte(`{"path":"x"}`)}}}, {Role: "tool", ToolCallID: "1", Content: "Tool error: words for the model"}}
	m.restoreTranscript()
	for _, block := range m.blocks {
		if strings.Contains(block.body, "SECRETLY") || block.toolState == "Failed" && block.open {
			t.Errorf("after reopening, the chat shows %q", block.body)
		}
	}
}

// Mr. Code's own bookkeeping leaves no row on either screen; /activity full
// shows it, and one that failed or stands among other steps is not lost.
func TestOwnStepsLeaveNoRow(t *testing.T) {
	m := testModel()
	m.blocks = nil
	step := func(name, id, args, result string) {
		call := provider.ToolCall{Name: name, ID: id, Arguments: []byte(args)}
		m.handleEvent(uiEvent{kind: "tool", call: call})
		m.handleEvent(uiEvent{kind: "result", call: call, text: result})
	}
	step("judge_change", "1", `{}`, "This change is small.")
	m.addBlock("assistant", "Mr. Code", "Between.")
	step("read_file", "2", `{"path":"a.go"}`, "x")
	step("keep_note", "3", `{"note":"n"}`, "Kept.")
	phone := func() (all string) {
		for _, b := range m.remoteBlocksPayload().Blocks {
			all += b.Title + " " + b.Group + "\n"
		}
		return all
	}
	for screen, shown := range map[string]string{"terminal": ansi.Strip(m.transcript), "phone": phone()} {
		if strings.Contains(shown, "How big the change is") || strings.Contains(shown, "other step") || !strings.Contains(shown, "1 read") {
			t.Errorf("%s:\n%s", screen, shown)
		}
	}
	// Opened, the group lists the owner's steps only, on both.
	m.navigateActivity(0)
	if shown := ansi.Strip(m.transcript); strings.Contains(shown, "Kept a note") || !strings.Contains(shown, "a.go") {
		t.Errorf("the opened group:\n%s", shown)
	}
	if shown := phone(); strings.Contains(shown, "Kept a note") || !strings.Contains(shown, "a.go") {
		t.Errorf("the phone's group:\n%s", shown)
	}
	refused := provider.ToolCall{Name: "propose_study", ID: "9", Arguments: []byte(`{}`)}
	m.handleEvent(uiEvent{kind: "tool", call: refused})
	m.handleEvent(uiEvent{kind: "result", call: refused, text: "The study was not saved: words for the model", failed: true})
	if shown := ansi.Strip(m.transcript); strings.Contains(shown, "words for the model") || !strings.Contains(shown, "✗") {
		t.Errorf("a refusal for the model is previewed, or its row is gone:\n%s", shown)
	}
	m.runCommand("/activity full")
	if !strings.Contains(ansi.Strip(m.transcript), "How big the change is") {
		t.Errorf("/activity full lost it:\n%s", m.transcript)
	}
}

// A command that runs has a bubble of its own with its newest lines, also
// after finished steps, and folds to its name when it ends. The chat above is
// not drawn again for each piece.
func TestARunningCommandIsAnOpenBubble(t *testing.T) {
	m := testModel()
	m.width, m.height, m.busy = 100, 40, true
	m.addBlock("user", "You", "an earlier message")
	read := provider.ToolCall{ID: "1", Name: "read_file", Arguments: []byte(`{"path":"a.go"}`)}
	m.handleEvent(uiEvent{kind: "tool", call: read})
	m.handleEvent(uiEvent{kind: "result", call: read, text: "package a"})
	run := provider.ToolCall{ID: "2", Name: "run_command", Arguments: []byte(`{"command":"make all","description":"Build it all"}`)}
	m.handleEvent(uiEvent{kind: "tool", call: run})
	m.handleEvent(uiEvent{kind: "output", text: "one\ntwo"})
	m.blocks[0].body, m.blocks[0].cacheOK = "changed above", false
	m.handleEvent(uiEvent{kind: "output", text: "one\ntwo\nthree"})
	view := ansi.Strip(m.transcript)
	for _, want := range []string{"▾ $ Build it all", "│  two", "│  three", "an earlier message"} {
		if !strings.Contains(view, want) {
			t.Errorf("no %q while it runs:\n%s", want, view)
		}
	}
	if strings.Contains(view, "make all") {
		t.Errorf("the raw command is in the way:\n%s", view)
	}
	m.handleEvent(uiEvent{kind: "result", call: run, text: "one\ntwo\nthree\n(exit 0)"})
	view = ansi.Strip(m.transcript)
	for _, want := range []string{"▸ $ Build it all", "│  two", "│  three"} {
		if !strings.Contains(view, want) {
			t.Errorf("no %q when it ended:\n%s", want, view)
		}
	}
	if strings.Contains(view, "exit 0") || strings.Contains(view, "make all") {
		t.Errorf("it shows more than its few lines:\n%s", view)
	}
	change := provider.ToolCall{ID: "3", Name: "edit_file", Arguments: []byte(`{"path":"a.go"}`)}
	m.handleEvent(uiEvent{kind: "tool", call: change})
	m.handleEvent(uiEvent{kind: "result", call: change, text: "Edited a.go\n@@ -3 +3 @@\n same\n-old\n+new"})
	if view = ansi.Strip(m.transcript); !strings.Contains(view, "+1 −1") || !strings.Contains(view, "│  -old") || !strings.Contains(view, "│  +new") || strings.Contains(view, "same") || strings.Contains(view, "@@") {
		t.Errorf("a change does not show what went out and what came in:\n%s", view)
	}
	defer func(was int) { thinkingLines = was }(thinkingLines)
	thinkingLines = 5
	if blocks := m.remoteBlocksPayload().Blocks; blocks[len(blocks)-1].Lines != 5 {
		t.Errorf("the phone is not told how many lines stay: %+v", blocks[len(blocks)-1])
	}
	thinkingLines = 0
	m.refreshTranscript()
	if view = ansi.Strip(m.transcript); strings.Contains(view, "│  -old") {
		t.Errorf("folded by the owner, it still shows its lines:\n%s", view)
	}
}

// What a finished step came to is a few words that say something.
func TestAStepSaysWhatItCameTo(t *testing.T) {
	for _, c := range []struct{ tool, state, body, want string }{
		{"read_file", "Done", "package a\n\nfunc A() {\n}", "4 lines"},
		{"edit_file", "Done", "Edited a.go\n@@ -3 +3,2 @@\n-old\n+new\n+more", "+2 −1"},
		{"run_command", "Done", "not sandboxed: this ran with your account's full access\nbuilt in 3s\n(exit 0)", "built in 3s"},
		{"read_file", "Failed", "no such file", "no such file"},
	} {
		if got := stepPreview(transcriptBlock{toolName: c.tool, toolState: c.state, body: c.body}); got != c.want {
			t.Errorf("%s %s says %q, want %q", c.tool, c.state, got, c.want)
		}
	}
	if got := plainArguments([]byte(`{"query":"Total(","around":2}`)); got != "around: 2\nquery: Total(" {
		t.Errorf("a search opened reads %q", got)
	}
}

// The header and each step name the one who is really at work, with advisors
// reading beside Main.
func TestEachStepNamesWhoTookIt(t *testing.T) {
	m, _ := workerModel(t, "")
	m.coderModel, m.modelName = "coder", "main"
	event := func(role, model, kind string) { m.memberEvent(agent.JudgeEvent{Role: role, Model: model, Kind: kind}) }
	event("Advisor", "one", "start")
	event("Advisor", "two", "start")
	m.handleEvent(uiEvent{kind: "tool", call: provider.ToolCall{ID: "m", Name: "read_file"}})
	if step := m.blocks[len(m.blocks)-1]; !strings.HasPrefix(step.title, "Main · ") {
		t.Errorf("Main's step is shown as %q", step.title)
	}
	m.handleEvent(uiEvent{kind: "tool", call: provider.ToolCall{ID: "a", Name: "read_file", Role: "Advisor", Model: "one"}})
	if step := m.blocks[len(m.blocks)-1]; !strings.HasPrefix(step.title, "Advisor · ") || !strings.Contains(step.actor, "one") {
		t.Errorf("an advisor's step is shown as %q by %q", step.title, step.actor)
	}
	m.handleEvent(uiEvent{kind: "tool", call: provider.ToolCall{ID: "p", Name: "run_command", Role: "Mr. Code"}})
	if step := m.blocks[len(m.blocks)-1]; !strings.HasPrefix(step.title, "Mr. Code · ") {
		t.Errorf("the program's own check is shown as %q", step.title)
	}
	if role, _ := m.activeOrchestraRole(); role != "Main" {
		t.Errorf("Main waits for nobody, and the header says %s", role)
	}
	_, oneLeaves := m.starts(context.Background(), "Advisor", "one")
	_, twoLeaves := m.starts(context.Background(), "Advisor", "two")
	oneLeaves()
	if role, model := m.activeOrchestraRole(); role != "Advisor" || model != "two" {
		t.Errorf("the second still reads, and the header says %s %s", role, model)
	}
	twoLeaves()
	if role, _ := m.activeOrchestraRole(); role != "Main" {
		t.Errorf("nobody else is at work, and the header says %s", role)
	}
}

// Work beside Main never takes Main's place: not its words, its state, its
// size or its silence. Only the one Main waits for is shown.
func TestWorkBesideMainKeepsMainOnTheScreen(t *testing.T) {
	m, _ := workerModel(t, "")
	m.coderModel, m.modelName, m.busy = "coder", "main", true
	lane := func(claimed bool) (*bgLane, context.Context) {
		l := &bgLane{claimed: claimed, doneCh: make(chan struct{})}
		return l, context.WithValue(context.Background(), laneKey{}, l)
	}
	last := func() string { return m.blocks[len(m.blocks)-1].title }
	shows := func(when, want string) {
		t.Helper()
		if label, _, _, _ := m.turnFact(); !strings.HasPrefix(label, want) {
			t.Errorf("%s: the screen says %q, want %q", when, label, want)
		}
	}
	coderLane, coderCtx := lane(false)
	coder, coderLeaves := m.starts(coderCtx, "Coder", "coder")
	by := provider.ToolCall{ID: "c", Name: "read_file", Role: "Coder", Model: "coder"}
	m.Update(judgeEventMsg{agent.JudgeEvent{Role: "Coder", Model: "coder", Kind: "start", Text: "Task 1"}})
	m.handleEvent(uiEvent{kind: "text", text: "Main talks."})
	if last() != "Main · main" {
		t.Errorf("Main's words are shown as %q", last())
	}
	block := m.streamBlock
	for _, kind := range []string{"response", "retry", "recovery"} {
		m.handleEvent(uiEvent{kind: kind, text: "busy", call: by})
		if m.streamBlock != block || m.modelRetry != "" {
			t.Errorf("the Coder's %s broke into Main's words", kind)
		}
	}
	_, checked := m.starts(coderCtx, ownName, "")
	m.Update(judgeEventMsg{agent.JudgeEvent{Role: ownName, Kind: "verify", Text: "Checking task 1"}})
	shows("a check beside Main's words", "Main · Responding")
	m.handleEvent(uiEvent{kind: "tool", call: by})
	m.handleEvent(uiEvent{kind: "result", call: by})
	shows("the Coder's step beside Main's words", "Main · Responding")
	m.lastPromptTokens = 5
	coder.tokens.Store(900)
	m.Update(memberUsage{provider.Usage{PromptTokens: 900}})
	if m.promptUsed() != 5 || m.promptTokens != 900 {
		t.Errorf("the Coder's size is shown as Main's: %d, total %d", m.promptUsed(), m.promptTokens)
	}
	m.status = "Waiting for model"
	shows("a check beside a thinking Main", "Main · Thinking")
	checked()
	m.phaseStarted = time.Now().Add(-5 * time.Minute)
	m.turnStarted = m.phaseStarted
	shows("a silent Main beside a busy Coder", "Main · No response from main")

	// Main waits for an advisor: the Coder beside them changes nothing.
	advisorLane, advisorCtx := lane(true)
	advisor, advisorLeaves := m.starts(advisorCtx, "Advisor", "one")
	m.status = "Running wait_lane"
	coder.heard.Store(time.Now().Add(time.Second).UnixNano())
	m.handleEvent(uiEvent{kind: "tool", call: by})
	shows("waiting for an advisor", "Advisor · Thinking")
	advisor.heard.Store(time.Now().Add(-3 * time.Minute).UnixNano())
	shows("a silent advisor beside a busy Coder", "Advisor · No response from one")
	advisor.steps.Store(1)
	shows("an advisor's long step", "Advisor · Running tool")
	advisorLane.stopped = true
	shows("a stopped advisor", "Main · ")
	advisorLeaves()

	// A command of Main's own that it waits for is no member of the team.
	commandLane, _ := lane(true)
	commandLane.id = "command-1"
	m.lanes.add(commandLane)
	shows("waiting for its own command", "Main · ")
	m.lanes.drop(commandLane.id)

	coderLane.claimed = true
	m.handleEvent(uiEvent{kind: "text", text: "Coder talks.", call: by})
	if last() != "Coder · coder" {
		t.Errorf("the Coder's words are shown as %q", last())
	}
	if m.promptUsed() != 900 {
		t.Errorf("the Coder's own size is not shown: %d", m.promptUsed())
	}
	coderLeaves()
	m.handleEvent(uiEvent{kind: "text", text: "Main again."})
	if last() != "Main · main" || m.blocks[len(m.blocks)-1].body != "Main again." {
		t.Errorf("Main's words ran into the Coder's: %q", last())
	}
}

// Words that wait for the screen are joined only when one speaker said them.
func TestTwoSpeakersNeverShareAPiece(t *testing.T) {
	in := make(chan tea.Msg)
	out := relay(in)
	by := provider.ToolCall{Role: "Coder", Model: "coder"}
	for _, msg := range []streamMsg{{kind: "text", text: "a"}, {kind: "text", text: "b"}, {kind: "text", text: "c", call: by}} {
		in <- msg
	}
	if one, two := (<-out).(streamMsg), (<-out).(streamMsg); one.text != "ab" || one.call.Role != "" || two.text != "c" || two.call.Role != "Coder" {
		t.Errorf("%+v, %+v", one, two)
	}
}

// A folded run says who took the steps and what they read, not only how many.
func TestAFoldedRunNamesWhoAndWhat(t *testing.T) {
	m := testModel()
	m.judgeModels, m.width = []string{"adviser/one"}, 140
	for i, file := range []string{"a.go", "b.go", "c.go", "d.go", "e.go", "a.go"} {
		call := provider.ToolCall{Name: "read_file", ID: fmt.Sprint(i), Role: "Advisor", Model: "adviser/one", Arguments: []byte(`{"path":"` + file + `"}`)}
		m.handleEvent(uiEvent{kind: "tool", call: call})
		m.handleEvent(uiEvent{kind: "result", call: call, text: "x"})
	}
	if got := m.activitySummary(0, len(m.blocks)); !strings.Contains(got, "Advisor · Explored project · 6 reads · a.go, b.go, c.go, 2 more") {
		t.Fatal(got)
	}
}

// A step with several commands is titled by their number and opens to each.
func TestAStepOfSeveralCommandsSaysSo(t *testing.T) {
	args := []byte(`{"commands":["go vet ./...","go test ./..."]}`)
	if got := stepTitle("run_command", args); got != "$ Run 2 commands" {
		t.Fatal(got)
	}
	if got := toolDetail("run_command", args); !strings.Contains(got, "go vet ./...\ngo test ./...") {
		t.Fatal(got)
	}
	if one, two := stepTitle("run_command", []byte(`{"commands":["go vet ./..."]}`)), stepTitle("run_command", []byte(`{"command":"go vet ./..."}`)); one != two {
		t.Fatal(one, two)
	}
}
