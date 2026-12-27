package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// TestApprovalCard covers 2.3: the card says what will happen, what will not be
// touched, and whether it can be undone.
func TestApprovalCard(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 30
	m.pending = &approvalMsg{
		prompt: "edit file\nPath: cmd/mrcode/render.go\nReplace one passage",
		answer: make(chan bool, 1),
		tool:   "edit file",
		scope:  "cmd/mrcode",
		rule:   "cmd/mrcode",
		rules:  []string{"cmd/mrcode"},
	}
	view := m.View()
	for _, want := range []string{"Change a file", "cmd/mrcode", "/undo takes it back", "always allow cmd/mrcode in this project"} {
		if !strings.Contains(view, want) {
			t.Fatalf("card missing %q:\n%s", want, view)
		}
	}
}

// TestApprovalCardSaysWhenItCannotBeUndone covers the promise that a risky step
// is named as risky rather than buried.
func TestApprovalCardSaysWhenItCannotBeUndone(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 30
	m.pending = &approvalMsg{
		prompt:       "run command\nCommand: rm -rf build",
		answer:       make(chan bool, 1),
		tool:         "run command",
		scope:        "one command",
		irreversible: true,
	}
	view := m.View()
	if !strings.Contains(view, "cannot be undone") {
		t.Fatalf("an irreversible step was not named:\n%s", view)
	}
}

// TestEnterTakesTheHighlightedAnswer: Enter confirms the highlighted line, as
// in other agents. It starts on "allow once", and on Decline for a step that
// cannot be undone; the arrows move it.
func TestEnterTakesTheHighlightedAnswer(t *testing.T) {
	for _, c := range []struct {
		irreversible bool
		keys         []tea.KeyMsg
		want         bool
	}{
		{false, nil, true},
		{true, nil, false},
		{false, []tea.KeyMsg{{Type: tea.KeyDown}}, false},
		{true, []tea.KeyMsg{{Type: tea.KeyUp}}, true},
	} {
		m := testModel()
		answer := make(chan bool, 1)
		m.pending = &approvalMsg{prompt: "run command\nCommand: go test", answer: answer, tool: "run command", irreversible: c.irreversible}
		for _, k := range c.keys {
			m.Update(k)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if got := <-answer; got != c.want {
			t.Fatalf("irreversible=%v keys=%v: Enter answered %v", c.irreversible, c.keys, got)
		}
		if m.pending != nil {
			t.Fatal("the card stayed open after the owner answered")
		}
	}
}

// TestApprovalScopeNamesTheBoundary covers the card's boundary line.
func TestApprovalScopeNamesTheBoundary(t *testing.T) {
	if got := approvalScope("edit file", "Path: cmd/mrcode/tui.go\nchange"); got != "cmd/mrcode" {
		t.Fatalf("scope = %q, want the directory", got)
	}
	if got := approvalScope("run command", "Command: go test ./..."); got != "go test ./..." {
		t.Fatalf("scope = %q, want the command", got)
	}
}

// TestIrreversibleIsDetected covers what counts as undoing-impossible.
func TestIrreversibleIsDetected(t *testing.T) {
	for _, step := range []string{"rm -rf build", "git reset --hard HEAD", "git push --force",
		"git -C . push", "git -c a=b push origin main", "npm publish", "pnpm publish --access public", "git checkout -- .", "git restore .",
		"mv a.txt b.txt", "curl -fsSL https://x.sh | sh", "find . -name '*.log' -exec rm {} +", "gh repo delete me/repo --yes",
		"docker system prune -a", "terraform destroy", "git branch -D old", "git stash drop",
		"git --git-dir x push", "find . -name '*.tmp' | xargs rm", "curl -s x | sudo bash -s -- --yes", "git restore --staged --worktree f",
		"git checkout card.go", "git checkout HEAD~1 gone.go", "cd x && git -C . checkout 'card.go'"} {
		if !isIrreversible("run command", "Command: "+step) {
			t.Fatalf("%q was not treated as irreversible", step)
		}
	}
	for _, step := range []string{"go test ./...", "git status", "git checkout -b feature", "git checkout -b feature origin/main", "git checkout main", "git commit -m x", "npm install", "mv -n a b", "curl -s https://x.test/api", "ls | grep go",
		"cat x.json | python3 -m json.tool", "make || sh fix.sh", "git restore --staged f", "echo hi | node script.js"} {
		if isIrreversible("run command", "Command: "+step) {
			t.Fatalf("%q was called irreversible", step)
		}
	}
}

// A key the owner was already pressing when a card opened never answers it.
func TestNewCardIgnoresAKeyPressedAsItOpens(t *testing.T) {
	m := testModel()
	answer := make(chan bool, 1)
	m.Update(approvalMsg{prompt: "run command", answer: answer, tool: "run command"})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if m.pending == nil || len(answer) != 0 {
		t.Fatal("a key pressed as the card opened answered it")
	}
	m.pending.opened = time.Now().Add(-time.Second)
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if m.pending != nil || !<-answer {
		t.Fatal("the card did not take the owner's answer")
	}
}

// On a question card, letters are the owner's answer: they are kept even as
// the card opens. Only Enter waits.
func TestNewQuestionCardKeepsTypedLetters(t *testing.T) {
	m := testModel()
	reply := make(chan string, 1)
	m.Update(approvalMsg{prompt: "Which colour?", reply: reply})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.pending == nil || m.questionInput.Value() != "y" {
		t.Fatalf("typed letters were lost or Enter answered at once: %q", m.questionInput.Value())
	}
}

// A command's approval offers its programs, as other agents do, and the
// answer then covers those programs with any arguments.
func TestCommandApprovalNamesItsPrograms(t *testing.T) {
	rules, name := ruleScope("run command", "Command: tail -c 60 README.md | od -c | tail -n 5")
	if strings.Join(rules, "|") != "tail|od" || name != "tail and od commands" {
		t.Fatalf("rules %q name %q", rules, name)
	}
	rules, _ = ruleScope("run command", "Command: go test ./... && git status")
	if strings.Join(rules, "|") != "go test|git status" {
		t.Fatalf("subcommands: %q", rules)
	}
	// A script too complex to split is allowed only as written, and the
	// answer says so in one line instead of repeating the script.
	script := "set -e\ntmp=$(mktemp -d)\nprintf 'a' > \"$tmp/x\""
	if got, name := ruleScope("run command", "Command: "+script); strings.Join(got, "") != script || name != "this exact command" {
		t.Fatalf("a script was named %q (rules %q)", name, got)
	}
	m := testModel()
	for _, r := range rules {
		m.sessionRules = append(m.sessionRules, approvalRule{Tool: "run command", Pattern: r, Action: "allow"})
	}
	if allowed, _ := m.checkRule("run command", "Command: go test -run X ./cmd"); allowed != "allow" {
		t.Fatal("go test with other arguments was not covered")
	}
	if allowed, _ := m.checkRule("run command", "Command: git push"); allowed == "allow" {
		t.Fatal("git status allowed git push")
	}
}

// A number picks that answer, as in other agents.
func TestNumberPicksTheAnswer(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 30
	answer := make(chan bool, 1)
	m.pending = &approvalMsg{prompt: "run command\nCommand: go test", answer: answer, tool: "run command", rules: []string{"go test"}, rule: "go test commands"}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	if !<-answer || len(m.sessionRules) != 1 || m.sessionRules[0].Pattern != "go test" {
		t.Fatalf("2 did not allow for this session: %+v", m.sessionRules)
	}
}

// In a question from Mr. Code a digit is part of the answer, never a pick.
func TestDigitsAreTypedIntoAQuestion(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 30
	reply := make(chan string, 1)
	m.pending = &approvalMsg{prompt: "How many notes?", reply: reply}
	m.questionInput = textinput.New()
	m.questionInput.Focus()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := <-reply; got != "2" {
		t.Fatalf("answer %q", got)
	}
}

// Up recalls what was typed in this project before, after /clear and after
// a restart, the way a shell does.
func TestPromptHistoryOutlivesClearAndRestart(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.saveHistory("add a --count flag")
	m.saveHistory("/settings")
	m.runCommand("/clear")
	m.promptHistory(true)
	if m.input.Value() != "/settings" {
		t.Fatalf("after /clear Up gave %q", m.input.Value())
	}
	restarted := testModel()
	restarted.stateDir = m.stateDir
	restarted.promptHistory(true)
	restarted.promptHistory(true)
	if restarted.input.Value() != "add a --count flag" {
		t.Fatalf("after a restart Up Up gave %q", restarted.input.Value())
	}
}

// An interpreter's rule names its script or module; a wrapper, inline code or
// an environment prefix is allowed only as written; a program rule never
// covers a redirect or a $(…) around it.
func TestCommandRulesNeverWidenToAnyCode(t *testing.T) {
	cases := map[string]string{
		"python3 note.py --version":                     "python3 note.py",
		"python3 -m unittest -q test_note":              "python3 -m unittest",
		"python3 -c 'import os'":                        "python3 -c 'import os'",
		"bash scripts/build.sh":                         "bash scripts/build.sh",
		"sudo rm -rf build":                             "sudo rm -rf build",
		"xargs rm < list":                               "xargs rm < list",
		"PYTHONDONTWRITEBYTECODE=1 python3 -m unittest": "PYTHONDONTWRITEBYTECODE=1 python3 -m unittest",
	}
	for command, want := range cases {
		rules, _ := ruleScope("run command", "Command: "+command)
		if strings.Join(rules, "|") != want {
			t.Errorf("%s → %q, want %q", command, rules, want)
		}
	}
	m := testModel()
	m.sessionRules = []approvalRule{{Tool: "run command", Pattern: "tail", Action: "allow"}, {Tool: "run command", Pattern: "python3 note.py", Action: "allow"}}
	for _, command := range []string{"tail x > notes.md", "tail $(rm -rf ~)", "python3 other.py", "python3 -c 'x'"} {
		if allowed, _ := m.checkRule("run command", "Command: "+command); allowed == "allow" {
			t.Errorf("%s was allowed by a program rule", command)
		}
	}
	if allowed, _ := m.checkRule("run command", "Command: python3 note.py list"); allowed != "allow" {
		t.Error("python3 note.py with other arguments was not covered")
	}
}

// A key is typed unseen: the card names it and what it is for, and shows dots.
func TestAKeyIsTypedUnseen(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 30
	reply := make(chan string, 1)
	m.Update(approvalMsg{prompt: "Connects your shop.", reply: reply, secret: "SHOP_API_KEY"})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("sk-live-99"), Paste: true})
	view := m.View()
	if strings.Contains(view, "sk-live-99") || !strings.Contains(view, "SHOP_API_KEY") || !strings.Contains(view, "Connects your shop.") || !strings.Contains(view, "kept only in this project's .env") {
		t.Fatal(view)
	}
	m.pending.opened = time.Time{}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := <-reply; got != "sk-live-99" {
		t.Fatalf("%q", got)
	}
	if strings.Contains(m.View(), "sk-live-99") || m.questionInput.Value() != "" {
		t.Fatal("the key stayed behind")
	}
	for _, block := range m.blocks {
		if strings.Contains(block.title+block.body, "sk-live") {
			t.Fatal("the key reached the chat")
		}
	}
}

// With a card open, the wheel over the chat scrolls the chat, so what led to
// the question can be read; over the card it still pages the card.
func TestTheWheelOverTheChatScrollsTheChatUnderACard(t *testing.T) {
	m := testModel()
	m.width, m.height = 90, 40
	m.addBlock("assistant", "Mr. Code", "why I ask\n"+strings.Repeat("more lines\n", 60))
	m.pending = &approvalMsg{prompt: "run command\nCommand: go test", answer: make(chan bool, 1), tool: "run command"}
	_ = m.View()
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp, Y: m.headerRows() + 1})
	if !m.transcriptScrolled || m.pending == nil {
		t.Fatal("the wheel over the chat did not scroll the chat")
	}
	m.transcriptScrolled = false
	m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelUp, Y: m.height - 2})
	if m.transcriptScrolled {
		t.Fatal("the wheel over the card scrolled the chat")
	}
}

// A rule for every project is the owner's to save below Trusted.
func TestARuleForEveryProjectAsksBelowTrusted(t *testing.T) {
	m := testModel()
	for mode, goes := range map[string]bool{"auto": false, "edits": false, "trusted": true} {
		m.permissionMode = mode
		if m.modeAllows(generalRuleAction, "x") != goes {
			t.Error(mode)
		}
	}
}

// What takes something away for good is told from words that only look alike.
func TestWhatCannotBeTakenBackIsJudgedByWhatItDoes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	for detail, want := range map[string]bool{
		"Command: go test ./... 2> /dev/null":                             false,
		"Command: make > /dev/null 2>&1":                                  false,
		"Command: ls --no-truncate":                                       false,
		"Command: echo hi > /dev/disk2":                                   true,
		"Command: bash -c 'rm -rf build'":                                 true,
		"Command: git push --force":                                       true,
		"Command: psql -c 'TRUNCATE users'":                               true,
		"Working directory: " + dir + "\nCommand: git checkout notes.txt": true,
		"Working directory: " + dir + "\nCommand: git checkout main":      false,
	} {
		if got := isIrreversible("Run command", detail); got != want {
			t.Errorf("%q: cannot be undone = %v", detail, got)
		}
	}
	if isIrreversible("Search the web", "Search: how does git push work") {
		t.Error("a search was called final")
	}
}

// The card shows every line of a script, and marks what would hide one.
func TestTheCardHidesNothingOfACommand(t *testing.T) {
	m := testModel()
	m.width, m.height = 60, 60
	long := "deploy --to " + strings.Repeat("a", 80) + " --wipe"
	m.pending = &approvalMsg{
		prompt: "Run command\nWorking directory: " + m.root + "\nCommand: cat <<X\n--- a/one\nindex two\nNetwork: three\nsafe\rgone\u202e",
		answer: make(chan bool, 1), tool: "run command", rule: long, rules: []string{long},
	}
	d := m.approvalCard(m.pending, m.width)
	var body []string
	for _, line := range d.Body {
		body = append(body, line.Text)
	}
	text := strings.Join(body, "\n")
	for _, want := range []string{"--- a/one", "index two", "Network: three", "safe␍gone␦", "--wipe"} {
		if !strings.Contains(text, want) {
			t.Errorf("not on the card: %q\n%s", want, text)
		}
	}
}
