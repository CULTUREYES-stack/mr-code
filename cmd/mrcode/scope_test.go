package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

func writeCall(path string) provider.ToolCall {
	args, _ := json.Marshal(map[string]string{"path": path, "content": "x"})
	return provider.ToolCall{Name: "write_file", Arguments: args}
}

// The owner's yes opens the file: it joins the task in the plan, the plan
// stays the same plan, and nobody is asked about it again.
func TestTheOwnersYesOpensAFileToTheTask(t *testing.T) {
	m, root := workerModel(t, workerBlueprint)
	ctx := context.Background()
	asked, answer := 0, false
	m.project.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
		if action != scopeAction || !strings.Contains(detail, "Path: ") {
			t.Fatalf("wrong card: %s %s", action, detail)
		}
		asked++
		return answer, nil
	}
	drive := func() *agent.Agent {
		work := &agent.Agent{}
		m.drivePlan(work, m.readSpec())
		if _, _, err := work.Progress(ctx, nil); err != nil {
			t.Fatal(err)
		}
		return work
	}
	id := m.readSpec().ID
	work := drive()
	for range 2 {
		if err := work.BeforeTool(ctx, writeCall("sub/new.txt")); err == nil || !strings.Contains(err.Error(), "cannot edit sub/new.txt") {
			t.Fatalf("a no opened the file: %v", err)
		}
	}
	if asked != 1 {
		t.Fatalf("a no was asked again: %d", asked)
	}
	answer = true
	if err := work.BeforeTool(ctx, writeCall("b.txt")); err != nil {
		t.Fatalf("the owner's yes did not open the file: %v", err)
	}
	// A new start of the same work still has it, without asking.
	if err := drive().BeforeTool(ctx, writeCall("b.txt")); err != nil || asked != 2 {
		t.Fatalf("asked %d times, err %v", asked, err)
	}
	if now := m.readSpec(); now.ID != id || strings.Join(now.Tasks[0].Touches, ",") != "a.txt,b.txt" || strings.Join(now.Tasks[1].Touches, ",") != "b.txt" {
		t.Fatalf("the plan is not the same plan with one more file: %+v", now)
	}
	for _, path := range []string{".mrcode/spec.json", ".env"} {
		if err := work.BeforeTool(ctx, writeCall(path)); err == nil || asked != 2 {
			t.Fatalf("%s: asked %d, err %v", path, asked, err)
		}
	}
	// A file a command changed opens the same way, and no check is held back.
	if err := work.BeforeTool(ctx, provider.ToolCall{Name: "run_command"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "made.txt"), []byte("made"), 0600); err != nil {
		t.Fatal(err)
	}
	result := agent.ToolResult{}
	if err := work.AfterTool(ctx, provider.ToolCall{}, &result); err != nil || result.IsError || asked != 3 {
		t.Fatalf("asked %d, err %v, %+v", asked, err, result)
	}
	if still, err := m.stillOutside(ctx, id, nil); err != nil || len(still) != 0 {
		t.Fatalf("still outside: %v %v", still, err)
	}
	// Stopping at the card loses nothing: the change stays on record.
	m.project.ApproveCommand = func(context.Context, string, string) (bool, error) { return false, context.Canceled }
	if err := work.BeforeTool(ctx, provider.ToolCall{Name: "run_command"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "late.txt"), []byte("late"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := work.AfterTool(ctx, provider.ToolCall{}, &agent.ToolResult{}); err == nil {
		t.Fatal("the stop was lost")
	}
	if still, err := m.stillOutside(ctx, id, nil); err != nil || strings.Join(still, ",") != "late.txt" {
		t.Fatalf("a stop hid the change: %v %v", still, err)
	}
	// Approving one later addition leaves the other outstanding change visible.
	m.project.ApproveCommand = func(context.Context, string, string) (bool, error) { return true, nil }
	if err := os.WriteFile(filepath.Join(root, "other.txt"), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.noteOutside(m.outsidePath(id), map[string]string{}, []string{"other.txt"}); err != nil {
		t.Fatal(err)
	}
	if err := work.BeforeTool(ctx, writeCall("late.txt")); err != nil {
		t.Fatal(err)
	}
	if still, err := m.stillOutside(ctx, id, nil); err != nil || strings.Join(still, ",") != "other.txt" {
		t.Fatalf("wrong change cleared: %v %v", still, err)
	}
}

// The card asks at every level, offers the same four answers as any step,
// and "this session" and "always" hold for the next file.
func TestTheFileCardOffersEveryAnswer(t *testing.T) {
	m := testModel()
	m.stateDir, m.root = t.TempDir(), t.TempDir()
	m.width, m.height = 100, 40
	m.permissionMode = "auto"
	detail := "Path: src/turn.ts\nTask 4 (Voice) does not list this in the approved plan. A yes adds it."
	if got := m.decide(scopeAction, detail); got != "ask" {
		t.Fatalf("auto level: %s", got)
	}
	open := func() chan bool {
		rules, name := ruleScope(scopeAction, detail)
		answer := make(chan bool, 1)
		m.pending = &approvalMsg{prompt: scopeAction + "\n" + detail, answer: answer, rules: rules, rule: name, tool: normalizeTool(scopeAction)}
		return answer
	}
	answer := open()
	screen := m.View()
	for _, want := range []string{"src/turn.ts", "1. Yes, this file", "2. Yes, and any other project file", "3. Yes, and always", "4. No, keep to the plan"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("missing %q:\n%s", want, screen)
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	if <-answer || m.decide(scopeAction, detail) != "ask" {
		t.Fatal("no was taken as yes")
	}
	answer = open()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	if !<-answer || m.decide(scopeAction, "Path: other/file.go") != "allow" {
		t.Fatal("this session did not cover the next file")
	}
	m.sessionRules = nil
	answer = open()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	if !<-answer || m.decide(scopeAction, "Path: other/file.go") != "allow" {
		t.Fatal("always did not cover the next file")
	}
	if got, _ := m.checkRule("Edit file", "Path: src/turn.ts"); got == "allow" {
		t.Fatal("the answer opened more than it said")
	}
}

// A question that offers answers shows them: Enter takes the highlighted
// one, a number picks, and typed words are still the owner's own answer.
func TestAQuestionOffersItsAnswers(t *testing.T) {
	for _, c := range []struct {
		typed string
		down  int
		want  string
	}{{"", 0, "Blue"}, {"", 1, "Green"}, {"", 9, "Green"}, {"2", 0, "Green"}, {"2 of each", 0, "2 of each"}, {"red", 1, "red"}} {
		m := testModel()
		m.width, m.height = 90, 30
		reply := make(chan string, 1)
		m.pending = &approvalMsg{prompt: "Which colour?", reply: reply, options: answerOptions([]string{" Blue ", "", "Gre\x1b[31men"})}
		m.questionInput = textinput.New()
		m.questionInput.Focus()
		if screen := m.View(); !strings.Contains(screen, "❯ 1. Blue") || !strings.Contains(screen, "2. Green") || !strings.Contains(screen, "or type your own") {
			t.Fatalf("answers not shown:\n%s", screen)
		}
		for range c.down {
			m.Update(tea.KeyMsg{Type: tea.KeyDown})
		}
		if c.typed != "" {
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(c.typed)})
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if got := <-reply; got != c.want {
			t.Fatalf("typed %q, down %d: got %q", c.typed, c.down, got)
		}
	}
}

// "Always" is listed in /rules under its own name and can be taken back.
func TestAlwaysOnTheFileCardCanBeTakenBack(t *testing.T) {
	m := testModel()
	m.stateDir, m.root = t.TempDir(), t.TempDir()
	m.width, m.height = 120, 40
	if err := m.addRule(normalizeTool(scopeAction), anyProjectFile, "allow"); err != nil {
		t.Fatal(err)
	}
	m.runCommand("/rules")
	if screen := m.View(); !strings.Contains(screen, anyProjectFile) {
		t.Fatalf("not listed:\n%s", screen)
	}
	m.removeRule(normalizeTool(scopeAction), anyProjectFile)
	if m.decide(scopeAction, "Path: a.go") != "ask" {
		t.Fatal("removed, and still allowed")
	}
}

func TestChatApprovalStaysWithThePlannedFile(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	work := agent.Agent{Tools: registry}
	m.askForPlanned(&work, m.readSpec())
	asked := 0
	m.project.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
		if action != plannedFileAction {
			return true, nil
		}
		asked++
		return strings.Contains(detail, "Path: a.txt"), nil
	}
	for _, path := range []string{"a.txt", "a.txt", "b.txt"} {
		_, err := work.RunTool(t.Context(), writeCall(path))
		if (err != nil) != (path == "b.txt") {
			t.Fatalf("%s: %v", path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(m.root, "b.txt")); !os.IsNotExist(err) || asked != 2 {
		t.Fatalf("second file: %v, asked %d", err, asked)
	}
}

// A no to a file a command changed holds for the next command too.
func TestANoToACommandsFileIsAskedOnce(t *testing.T) {
	m, root := workerModel(t, workerBlueprint)
	ctx, asked := context.Background(), 0
	m.project.ApproveCommand = func(context.Context, string, string) (bool, error) { asked++; return false, nil }
	work := &agent.Agent{}
	m.drivePlan(work, m.readSpec())
	if _, _, err := work.Progress(ctx, nil); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"one", "two"} {
		if err := work.BeforeTool(ctx, provider.ToolCall{Name: "run_command"}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "scratch.txt"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		result := agent.ToolResult{}
		if err := work.AfterTool(ctx, provider.ToolCall{}, &result); err != nil || !result.IsError || !strings.Contains(result.Content, "scratch.txt") {
			t.Fatalf("the change went unsaid: %v %+v", err, result)
		}
	}
	if asked != 1 {
		t.Fatalf("asked %d times", asked)
	}
}

// A Coder that needs a file outside its task opens no card: Main asks for it
// when he hands the task over, and the owner's yes opens it.
func TestTheCoderAsksMainForAFile(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	cards := 0
	m.project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) {
		cards++
		return true, nil
	}
	plan := m.readSpec()
	coder := context.WithValue(t.Context(), coderRunKey{}, true)
	if ok, err := m.openForTask(coder, plan, plan.Tasks[0], []string{"new.txt"}); ok || err != nil || cards != 0 {
		t.Fatalf("the Coder opened a card: %t %v %d", ok, err, cards)
	}
	if ok, err := m.openForTask(t.Context(), plan, plan.Tasks[0], []string{"new.txt"}); !ok || err != nil || cards != 1 {
		t.Fatalf("Main could not ask: %t %v %d", ok, err, cards)
	}
	// What the owner allowed for good needs no card, for the Coder too.
	if err := m.addRule(normalizeTool(scopeAction), anyProjectFile, "allow"); err != nil {
		t.Fatal(err)
	}
	if ok, err := m.openForTask(coder, m.readSpec(), plan.Tasks[0], []string{"other.txt"}); !ok || err != nil {
		t.Fatalf("their standing yes did not count: %t %v", ok, err)
	}
}
