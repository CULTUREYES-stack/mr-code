package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// The terminal approval card's exact output (true-colour ANSI included) .
// The card's look is the owner's: a change here needs their yes.
var approvalGoldenEdit = "\x1b[38;2;182;139;255m╭──────────────────────────────────────────────────────────────────────────────╮\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m \x1b[1;38;2;182;139;255m● Change a file\x1b[0m                                              \x1b[38;2;63;185;80mcan be undone\x1b[0m   \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m                                                                              \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m   \x1b[38;2;182;139;255m✎ cmd/mrcode/tui.go\x1b[0m                                                        \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m   Replace one passage                                                        \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m   \x1b[38;2;63;185;80m+added line\x1b[0m                                                                \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m   \x1b[38;2;243;112;103m-removed line\x1b[0m                                                              \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m   \x1b[38;2;162;171;181m@@ -1 +1 @@\x1b[0m                                                                \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m    text line                                                                 \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m                                                                              \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m   \x1b[38;2;162;171;181min project · touches cmd/mrcode · /undo takes it back\x1b[0m                      \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m                                                                              \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m   Go ahead?                                                                  \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m   \x1b[38;2;182;139;255m❯ 1. \x1b[0m\x1b[1;38;2;182;139;255mYes, once\x1b[0m                                                             \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m     \x1b[38;2;162;171;181m2. \x1b[0mYes, and allow cmd/mrcode for this session                            \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m     \x1b[38;2;162;171;181m3. \x1b[0mYes, and always allow cmd/mrcode in this project                      \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m     \x1b[38;2;162;171;181m4. \x1b[0mNo, and tell Mr. Code what to do instead                              \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m                                                                              \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m \x1b[38;2;162;171;181m  ↑↓ or 1–4 · Space adds your words · Enter confirms · Esc stops\x1b[0m             \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m╰──────────────────────────────────────────────────────────────────────────────╯\x1b[0m"

var approvalGoldenIrrev = "\x1b[38;2;221;179;126m╭──────────────────────────────────────────────────────────────────────────────╮\x1b[0m\n\x1b[38;2;221;179;126m│\x1b[0m \x1b[1;38;2;182;139;255m● Run a command\x1b[0m                                         \x1b[1;38;2;221;179;126m⚠ cannot be undone\x1b[0m   \x1b[38;2;221;179;126m│\x1b[0m\n\x1b[38;2;221;179;126m│\x1b[0m                                                                              \x1b[38;2;221;179;126m│\x1b[0m\n\x1b[38;2;221;179;126m│\x1b[0m   \x1b[1;38;2;182;139;255m$ rm -rf build\x1b[0m                                                             \x1b[38;2;221;179;126m│\x1b[0m\n\x1b[38;2;221;179;126m│\x1b[0m                                                                              \x1b[38;2;221;179;126m│\x1b[0m\n\x1b[38;2;221;179;126m│\x1b[0m   \x1b[38;2;162;171;181min project · network example.com\x1b[0m                                           \x1b[38;2;221;179;126m│\x1b[0m\n\x1b[38;2;221;179;126m│\x1b[0m                                                                              \x1b[38;2;221;179;126m│\x1b[0m\n\x1b[38;2;221;179;126m│\x1b[0m   Go ahead?                                                                  \x1b[38;2;221;179;126m│\x1b[0m\n\x1b[38;2;221;179;126m│\x1b[0m     \x1b[38;2;162;171;181m1. \x1b[0mYes, once                                                             \x1b[38;2;221;179;126m│\x1b[0m\n\x1b[38;2;221;179;126m│\x1b[0m   \x1b[38;2;182;139;255m❯ 2. \x1b[0m\x1b[1;38;2;182;139;255mNo, and tell Mr. Code what to do instead\x1b[0m                              \x1b[38;2;221;179;126m│\x1b[0m\n\x1b[38;2;221;179;126m│\x1b[0m                                                                              \x1b[38;2;221;179;126m│\x1b[0m\n\x1b[38;2;221;179;126m│\x1b[0m \x1b[38;2;162;171;181m  ↑↓ or 1–2 · Space adds your words · Enter confirms · Esc stops\x1b[0m             \x1b[38;2;221;179;126m│\x1b[0m\n\x1b[38;2;221;179;126m╰──────────────────────────────────────────────────────────────────────────────╯\x1b[0m"

var approvalGoldenFolder = "\x1b[38;2;182;139;255m╭──────────────────────────────────────────────────────────────────────────────╮\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m \x1b[1;38;2;182;139;255m● Look in another folder\x1b[0m                                        \x1b[38;2;63;185;80monly reads\x1b[0m   \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m                                                                              \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m   /tmp/other                                                                 \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m   List its files                                                             \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m                                                                              \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m   \x1b[38;2;162;171;181min project · touches /tmp/other\x1b[0m                                            \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m                                                                              \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m   Go ahead?                                                                  \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m   \x1b[38;2;182;139;255m❯ 1. \x1b[0m\x1b[1;38;2;182;139;255mYes, look in it for this session\x1b[0m                                      \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m     \x1b[38;2;162;171;181m2. \x1b[0mYes, and always, from every project                                   \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m     \x1b[38;2;162;171;181m3. \x1b[0mNo, and tell Mr. Code what to do instead                              \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m                                                                              \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m│\x1b[0m \x1b[38;2;162;171;181m  ↑↓ or 1–3 · Space adds your words · Enter confirms · Esc stops\x1b[0m             \x1b[38;2;182;139;255m│\x1b[0m\n\x1b[38;2;182;139;255m╰──────────────────────────────────────────────────────────────────────────────╯\x1b[0m"

// approvalShapes is one card shape per kind of step the terminal can offer.
type approvalShape struct {
	name string
	msg  approvalMsg
}

func approvalShapes() []approvalShape {
	return []approvalShape{
		{
			name: "edit file",
			msg: approvalMsg{
				prompt: "edit file\nPath: hello.txt\n+hello from nod",
				tool:   "edit file",
				scope:  "hello.txt",
				rule:   "hello.txt",
				rules:  []string{"hello.txt"},
			},
		},
		{
			name: "run command",
			msg: approvalMsg{
				prompt: "run command\nWorking directory: ROOT\nCommand: go test ./...",
				tool:   "run command",
				scope:  "go test ./...",
				rule:   "go test commands",
				rules:  []string{"go test"},
			},
		},
		{
			name: "read folder",
			msg: approvalMsg{
				prompt: "read folder\n/tmp/other\nList its files",
				tool:   "read folder",
				scope:  "/tmp/other",
				rule:   "/tmp/other",
				rules:  []string{"/tmp/other"},
			},
		},
		{
			name: "test changes",
			msg: approvalMsg{
				prompt: "test watch\nTests changed",
				tool:   normalizeTool(testWatchAction),
			},
		},
		{
			name: "planned file",
			msg: approvalMsg{
				prompt: "change planned file\nPath: notes.md",
				tool:   normalizeTool(plannedFileAction),
				scope:  "notes.md",
			},
		},
		{
			name: "scope",
			msg: approvalMsg{
				prompt: "edit file\nPath: other.go\n+package other",
				tool:   normalizeTool(scopeAction),
				scope:  "other.go",
			},
		},
		{
			name: "straight to plan",
			msg: approvalMsg{
				prompt: "straight\nSkip the study",
				tool:   normalizeTool(straightAction),
			},
		},
		{
			name: "other agents' chats",
			msg: approvalMsg{
				prompt: "read chats\nClaude Code's chats in this project",
				tool:   normalizeTool(tools.ReadChatsAction),
			},
		},
		{
			name: "outside sandbox",
			msg: approvalMsg{
				prompt: "outside\nCommand: rm x",
				tool:   outsideSandbox,
				scope:  "rm x",
				rule:   "rm commands",
				rules:  []string{"rm x"},
			},
		},
		{
			name: "irreversible command",
			msg: approvalMsg{
				prompt:       "run command\nWorking directory: ROOT\nNetwork: example.com\nCommand: rm -rf build",
				tool:         "run command",
				scope:        "rm -rf build",
				irreversible: true,
			},
		},
		{
			name: "plain command with no rules",
			msg: approvalMsg{
				prompt: "run command\nCommand: go test ./...",
				tool:   "run command",
				scope:  "go test ./...",
			},
		},
	}
}

// pending prepares a shape's pending message on m: the root placeholder
// is filled with the model's real root so "in <project>" is the folder's own
// name, and the shape's extra setup runs.
func (s approvalShape) pending(m *model) *approvalMsg {
	msg := s.msg
	msg.prompt = strings.ReplaceAll(msg.prompt, "ROOT", m.root)
	msg.answer = make(chan bool, 1)
	return &msg
}

// TestRemoteAskMatchesApprovalView proves that for every card shape, the ask
// line the phone receives carries exactly what the terminal card renders —
// the title, the question, the plain tag, the cleaned body lines (with their
// kinds), the where line, every option in the terminal's order with the
// terminal's labels, and the highlighted option — and the terminal's own
// output is unchanged.
func TestRemoteAskMatchesApprovalView(t *testing.T) {
	for _, shape := range approvalShapes() {
		t.Run(shape.name, func(t *testing.T) {
			m := newBridgeModel(t)
			m.width, m.height = 100, 30
			pending := shape.pending(m)
			m.pending = pending

			ask := m.remoteAsk("ask-1", pending)
			view := ansi.Strip(m.approvalView(100))

			if ask.Kind != "approve" {
				t.Fatalf("kind = %q, want approve", ask.Kind)
			}
			// Title: the terminal draws "● <title>".
			if !strings.Contains(view, "● "+ask.Title) {
				t.Fatalf("terminal card lacks title %q:\n%s", ask.Title, view)
			}
			// Question: its own line on the terminal card (the box pads each
			// line to the full width, so compare the trimmed line).
			foundQuestion := false
			for _, line := range strings.Split(view, "\n") {
				line = strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "│╭╮╰╯─"))
				if line == ask.Question {
					foundQuestion = true
				}
			}
			if !foundQuestion {
				t.Fatalf("terminal card lacks question %q:\n%s", ask.Question, view)
			}
			// Tag: the terminal's plain tag, and the same as approvalTag.
			if want := approvalTag(shape.msg.tool, shape.msg.irreversible); ask.Tag != want {
				t.Fatalf("tag = %q, want %q", ask.Tag, want)
			}
			if ask.Tag != "" && !strings.Contains(view, ask.Tag) {
				t.Fatalf("terminal card lacks tag %q:\n%s", ask.Tag, view)
			}
			// Where line: joined by " · " as the terminal draws it (the
			// terminal may append its paging marker, which the ask omits).
			whereLine := "  " + strings.Join(ask.Where, " · ")
			if !strings.Contains(view, whereLine) {
				t.Fatalf("terminal card lacks where line %q:\n%s", whereLine, view)
			}
			// Body: each cleaned line appears on the terminal card, in order,
			// and the terminal renders each kind with its own style.
			at := 0
			for _, line := range ask.Body {
				idx := strings.Index(view[at:], line.Text)
				if idx < 0 {
					t.Fatalf("terminal card lacks body line %q (kind %q) after offset %d:\n%s", line.Text, line.Kind, at, view)
				}
				at += idx + len(line.Text)
			}
			// The action line and the Working directory/Network lines never
			// appear in the body.
			for _, line := range ask.Body {
				if strings.HasPrefix(line.Text, "run command") || strings.HasPrefix(line.Text, "edit file") ||
					strings.HasPrefix(line.Text, "Working directory:") || strings.HasPrefix(line.Text, "Network:") ||
					line.Text == "ROOT" {
					t.Fatalf("body kept a line that belongs elsewhere: %+v", line)
				}
			}
			// Options: the labels in the ask, in order, are the terminal's
			// labels in order, and only the highlighted one carries "❯ ".
			choices := pending.approvalChoices()
			if len(ask.Options) != len(choices) {
				t.Fatalf("options = %v, want %v", ask.Options, choices)
			}
			viewLines := strings.Split(view, "\n")
			lastLine := -1
			seenHighlight := 0
			for i, opt := range ask.Options {
				if opt.Value != choices[i] {
					t.Fatalf("option %d value = %q, want %q", i, opt.Value, choices[i])
				}
				marker := fmt.Sprintf("%d. %s", i+1, opt.Label)
				found := -1
				for li := lastLine + 1; li < len(viewLines); li++ {
					if strings.Contains(viewLines[li], marker) {
						found = li
						break
					}
				}
				if found < 0 {
					t.Fatalf("terminal card lacks option %q after line %d:\n%s", marker, lastLine, view)
				}
				lastLine = found
				highlighted := strings.Contains(viewLines[found], "❯ "+marker)
				if opt.Value == ask.Highlighted {
					seenHighlight++
					if !highlighted {
						t.Fatalf("terminal card does not mark option %q as highlighted:\n%s", marker, view)
					}
				} else if highlighted {
					t.Fatalf("terminal card highlighted %q but ask highlighted %q:\n%s", marker, ask.Highlighted, view)
				}
			}
			if seenHighlight != 1 {
				t.Fatalf("ask highlighted %d options, want exactly 1: %+v", seenHighlight, ask.Options)
			}
			if ask.Highlighted != choices[min(pending.choice, len(choices)-1)] {
				t.Fatalf("highlighted = %q, want the terminal's highlighted choice", ask.Highlighted)
			}
			// Both take the owner's words with the answer.
			if ask.Field == nil || ask.Field.Placeholder != cardWordsAsk || !strings.Contains(view, "Space adds your words") {
				t.Fatalf("a card takes no words: %+v\n%s", ask.Field, view)
			}
			// A count of "❯ " marks: exactly one highlighted option.
			if strings.Count(view, "❯ ") != 1 {
				t.Fatalf("terminal card has %d highlighted marks, want 1:\n%s", strings.Count(view, "❯ "), view)
			}
		})
	}
}

// TestTerminalApprovalViewUnchanged proves that at width 80 the terminal card
// is byte-identical to what approvalView drew before the shared card source
// was extracted (ANSI colours included).
func TestTerminalApprovalViewUnchanged(t *testing.T) {
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	themeBefore := testModel().themeName
	defer func() {
		lipgloss.SetColorProfile(before)
		restore := testModel()
		restore.applyTheme(themeBefore)
	}()

	m := testModel()
	m.applyTheme("dark")
	m.width, m.height = 80, 24
	m.pending = &approvalMsg{
		prompt: "edit file\nPath: cmd/mrcode/tui.go\nReplace one passage\n+added line\n-removed line\n@@ -1 +1 @@\n text line",
		answer: make(chan bool, 1),
		tool:   "edit file",
		scope:  "cmd/mrcode",
		rule:   "cmd/mrcode",
		rules:  []string{"cmd/mrcode"},
	}
	if got := m.approvalView(80); got != approvalGoldenEdit {
		t.Fatalf("edit card output changed:\nGOT:\n%q\nWANT:\n%q", got, approvalGoldenEdit)
	}

	m2 := testModel()
	m2.root = "/tmp/project"
	m2.applyTheme("dark")
	m2.width, m2.height = 80, 24
	m2.pending = &approvalMsg{
		prompt:       "run command\nWorking directory: /tmp/project\nNetwork: example.com\nCommand: rm -rf build",
		answer:       make(chan bool, 1),
		tool:         "run command",
		scope:        "rm -rf build",
		irreversible: true,
	}
	if got := m2.approvalView(80); got != approvalGoldenIrrev {
		t.Fatalf("irreversible command card output changed:\nGOT:\n%q\nWANT:\n%q", got, approvalGoldenIrrev)
	}

	m3 := testModel()
	m3.applyTheme("dark")
	m3.width, m3.height = 80, 24
	m3.coderModel = "deepseek/coder"
	m3.orchestraRole = "Coder"
	m3.orchestraModel = "deepseek/coder"
	m3.busy = true
	m3.pending = &approvalMsg{
		prompt: "read folder\n/tmp/other\nList its files",
		answer: make(chan bool, 1),
		tool:   "read folder",
		scope:  "/tmp/other",
		rule:   "/tmp/other",
		rules:  []string{"/tmp/other"},
	}
	if got := m3.approvalView(80); got != approvalGoldenFolder {
		t.Fatalf("read-folder card output changed:\nGOT:\n%q\nWANT:\n%q", got, approvalGoldenFolder)
	}
}

// TestRemoteAskBodyKindsAtWidth100 checks the cleaned body kinds directly: a
// diff's added, removed, hunk and text lines each carry their own kind, and
// the command and path prefixes are "$ " and "✎ ".
func TestRemoteAskBodyKindsAtWidth100(t *testing.T) {
	m := newBridgeModel(t)
	m.width, m.height = 100, 30
	pending := &approvalMsg{
		prompt: "edit file\nPath: hello.txt\ndiff --git a/hello.txt b/hello.txt\nindex 111..222\n--- a/hello.txt\n+++ b/hello.txt\n@@ -1 +1 @@\n-old line\n+hello from nod\n unchanged\n",
		answer: make(chan bool, 1),
		tool:   "edit file",
		scope:  "hello.txt",
	}
	ask := m.remoteAsk("ask-1", pending)
	wantBody := []remoteCardLine{
		{Kind: "path", Text: "✎ hello.txt"},
		{Kind: "hunk", Text: "@@ -1 +1 @@"},
		{Kind: "del", Text: "-old line"},
		{Kind: "add", Text: "+hello from nod"},
		{Kind: "text", Text: " unchanged"},
		{Kind: "text", Text: ""},
	}
	if len(ask.Body) != len(wantBody) {
		t.Fatalf("body = %#v, want %#v", ask.Body, wantBody)
	}
	for i := range wantBody {
		if ask.Body[i] != wantBody[i] {
			t.Fatalf("body[%d] = %#v, want %#v", i, ask.Body[i], wantBody[i])
		}
	}
	if ask.Tag != "can be undone" {
		t.Fatalf("tag = %q, want can be undone", ask.Tag)
	}
	where := strings.Join(ask.Where, " · ")
	if !strings.Contains(where, "in agent-phone") || !strings.Contains(where, "/undo takes it back") {
		t.Fatalf("where = %v, want the project and the undo phrase", ask.Where)
	}
	if strings.Contains(where, "touches ") {
		t.Fatalf("where = %v, a path already in the body is not repeated as touches", ask.Where)
	}
}

// TestRemoteAnswerSessionMatchesSKey proves that a "session" answer from the
// phone adds the same session rules, writes the same notice and clears the
// card exactly as the terminal's s key does.
func TestRemoteAnswerSessionMatchesSKey(t *testing.T) {
	// The terminal's s key on a reference model.
	key := testModel()
	key.width, key.height = 100, 30
	keyAnswer := make(chan bool, 1)
	key.pending = &approvalMsg{
		prompt: "edit file\nPath: hello.txt\n+hello from nod",
		answer: keyAnswer,
		tool:   "edit file",
		scope:  "hello.txt",
		rule:   "hello.txt",
		rules:  []string{"hello.txt"},
	}
	key.pending.opened = time.Now().Add(-time.Second)
	_, keyCmd := key.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
	keyDone, ok := keyCmd().(approvalDoneMsg)
	if !ok || !keyDone.approved {
		t.Fatalf("s key cmd = %#v, want approvalDoneMsg{approved: true}", keyCmd())
	}
	if !<-keyAnswer {
		t.Fatal("s key did not answer true")
	}
	keyNotice, ok := findBlock(&key, "Allowed for this session")
	if !ok || keyNotice.body != "hello.txt — until Mr. Code closes." {
		t.Fatalf("s key notice = %+v ok=%v", keyNotice, ok)
	}
	wantRules := append([]approvalRule(nil), key.sessionRules...)
	if len(wantRules) == 0 || wantRules[0] != (approvalRule{Tool: "edit file", Pattern: "hello.txt", Action: "allow"}) {
		t.Fatalf("s key sessionRules = %+v", wantRules)
	}

	// The same card answered from the phone with "session".
	h := connectRemote(t, linkFor(t, testLinkReply))
	h.m.width, h.m.height = 100, 30
	answer := make(chan bool, 1)
	h.m.Update(approvalMsg{
		prompt: "edit file\nPath: hello.txt\n+hello from nod",
		answer: answer,
		tool:   "edit file",
		scope:  "hello.txt",
		rule:   "hello.txt",
		rules:  []string{"hello.txt"},
	})
	ask := h.nod.waitSent("ask", 1)[0]
	id := ask["id"].(string)
	opts := ask["options"].([]any)
	wantLabel := ""
	for _, o := range opts {
		if m := o.(map[string]any); m["value"] == "session" {
			wantLabel = m["label"].(string)
		}
	}
	if wantLabel != "Yes, and allow hello.txt for this session" {
		t.Fatalf("session option label = %q", wantLabel)
	}

	cmd := h.m.remoteApplyAnswer(remoteAnswerMsg{id: id, value: "session"})
	if cmd == nil {
		t.Fatal("session answer returned no command")
	}
	if done, ok := cmd().(approvalDoneMsg); !ok || !done.approved {
		t.Fatalf("session cmd = %#v, want approvalDoneMsg{approved: true}", cmd())
	}
	select {
	case got := <-answer:
		if !got {
			t.Fatal("session answer sent false, want true")
		}
	case <-time.After(time.Second):
		t.Fatal("session answer did not reach the approval channel")
	}
	if h.m.pending != nil {
		t.Fatal("pending was not cleared")
	}
	if len(h.m.sessionRules) != len(wantRules) {
		t.Fatalf("sessionRules = %+v, want %+v", h.m.sessionRules, wantRules)
	}
	for i := range wantRules {
		if h.m.sessionRules[i] != wantRules[i] {
			t.Fatalf("sessionRules[%d] = %+v, want %+v", i, h.m.sessionRules[i], wantRules[i])
		}
	}
	gotNotice, ok := findBlock(h.m, "Allowed for this session")
	if !ok || gotNotice.body != keyNotice.body || gotNotice.kind != keyNotice.kind {
		t.Fatalf("phone notice = %+v ok=%v, want %+v", gotNotice, ok, keyNotice)
	}
	if b, ok := findBlock(h.m, "Answered from your phone"); !ok || b.body != wantLabel {
		t.Fatalf("phone-origin notice = %+v ok=%v, want %q", b, ok, wantLabel)
	}
	// The card was answered, so the bridge does not also tell the daemon it
	// was closed at the terminal.
	if len(h.nod.sent("ask_closed")) != 0 {
		t.Fatalf("ask_closed was sent after a phone answer: %v", h.nod.sent("ask_closed"))
	}
}

// TestRemoteAnswerAlwaysMatchesAKey proves that an "always" answer from the
// phone saves the same rule and writes the same notice as the terminal's a
// key, in a temp HOME/state dir so the owner's real rules are untouched.
func TestRemoteAnswerAlwaysMatchesAKey(t *testing.T) {
	// Both models share a clean HOME and XDG_CONFIG_HOME; each gets its own
	// state dir so their project rules do not collide.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData"))

	card := func(answer chan bool) approvalMsg {
		return approvalMsg{
			prompt: "run command\nCommand: go test ./...",
			answer: answer,
			tool:   "run command",
			scope:  "go test ./...",
			rule:   "go test commands",
			rules:  []string{"go test"},
		}
	}

	// The terminal's a key on a reference model.
	key := testModel()
	key.width, key.height = 100, 30
	key.stateDir = t.TempDir()
	keyAnswer := make(chan bool, 1)
	km := card(keyAnswer)
	key.pending = &km
	key.pending.opened = time.Now().Add(-time.Second)
	_, keyCmd := key.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	keyDone, ok := keyCmd().(approvalDoneMsg)
	if !ok || !keyDone.approved {
		t.Fatalf("a key cmd = %#v, want approvalDoneMsg{approved: true}", keyCmd())
	}
	if !<-keyAnswer {
		t.Fatal("a key did not answer true")
	}
	keyNotice, ok := findBlock(&key, "Approval saved")
	if !ok || keyNotice.body != "go test commands — allowed in every project. Use /rules to change it." {
		t.Fatalf("a key notice = %+v ok=%v", keyNotice, ok)
	}
	keyRules := key.loadRules()
	if len(keyRules) != 1 || keyRules[0] != (approvalRule{Tool: "run command", Pattern: "go test", Action: "allow", Global: true}) {
		t.Fatalf("a key saved rules = %+v, want the global go test rule", keyRules)
	}

	// The same card answered from the phone with "always".
	h := connectRemote(t, linkFor(t, testLinkReply))
	h.m.width, h.m.height = 100, 30
	h.m.stateDir = t.TempDir()
	answer := make(chan bool, 1)
	h.m.Update(card(answer))
	ask := h.nod.waitSent("ask", 1)[0]
	id := ask["id"].(string)
	wantLabel := ""
	for _, o := range ask["options"].([]any) {
		if m := o.(map[string]any); m["value"] == "always" {
			wantLabel = m["label"].(string)
		}
	}
	if wantLabel != "Yes, and always allow go test commands in every project" {
		t.Fatalf("always option label = %q", wantLabel)
	}

	cmd := h.m.remoteApplyAnswer(remoteAnswerMsg{id: id, value: "always"})
	if cmd == nil {
		t.Fatal("always answer returned no command")
	}
	if done, ok := cmd().(approvalDoneMsg); !ok || !done.approved {
		t.Fatalf("always cmd = %#v, want approvalDoneMsg{approved: true}", cmd())
	}
	select {
	case got := <-answer:
		if !got {
			t.Fatal("always answer sent false, want true")
		}
	case <-time.After(time.Second):
		t.Fatal("always answer did not reach the approval channel")
	}
	if h.m.pending != nil {
		t.Fatal("pending was not cleared")
	}
	gotNotice, ok := findBlock(h.m, "Approval saved")
	if !ok || gotNotice.body != keyNotice.body || gotNotice.kind != keyNotice.kind {
		t.Fatalf("phone notice = %+v ok=%v, want %+v", gotNotice, ok, keyNotice)
	}
	gotRules := h.m.loadRules()
	if len(gotRules) != len(keyRules) || gotRules[0] != keyRules[0] {
		t.Fatalf("saved rules = %+v, want %+v", gotRules, keyRules)
	}
	if b, ok := findBlock(h.m, "Answered from your phone"); !ok || b.body != wantLabel {
		t.Fatalf("phone-origin notice = %+v ok=%v, want %q", b, ok, wantLabel)
	}
	if len(h.nod.sent("ask_closed")) != 0 {
		t.Fatalf("ask_closed was sent after a phone answer: %v", h.nod.sent("ask_closed"))
	}
}

// TestRemoteAnswerAlwaysThisProject: an edit's always rule holds in this
// project, as the terminal's a key saves it (ruleEverywhere is false for an
// edit).
func TestRemoteAnswerAlwaysThisProject(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData"))

	m := newBridgeModel(t)
	m.stateDir = t.TempDir()
	answer := make(chan bool, 1)
	m.pending = &approvalMsg{
		prompt: "edit file\nPath: hello.txt\n+hello from nod",
		answer: answer,
		tool:   "edit file",
		scope:  "hello.txt",
		rule:   "hello.txt",
		rules:  []string{"hello.txt"},
	}
	cmd := m.applyAlwaysAllow()
	if cmd == nil {
		t.Fatal("applyAlwaysAllow returned nil")
	}
	if done, ok := cmd().(approvalDoneMsg); !ok || !done.approved {
		t.Fatalf("applyAlwaysAllow cmd = %#v", cmd())
	}
	if !<-answer || m.pending != nil {
		t.Fatal("applyAlwaysAllow did not answer or clear the card")
	}
	if b, ok := findBlock(m, "Approval saved"); !ok || b.body != "hello.txt — allowed in this project. Use /rules to change it." {
		t.Fatalf("notice = %+v ok=%v", b, ok)
	}
	rules := m.loadRules()
	if len(rules) != 1 || rules[0] != (approvalRule{Tool: "edit file", Pattern: "hello.txt", Action: "allow", Global: false}) {
		t.Fatalf("saved rules = %+v, want a project edit rule", rules)
	}
}

// TestRemoteDisallowedSessionRepliesAlreadyAnswered proves R2's guard: a
// card with no rules does not offer session or always, so a phone that sends
// either gets already_answered and the card stays open.
func TestRemoteDisallowedSessionRepliesAlreadyAnswered(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	answer := make(chan bool, 1)
	h.m.Update(approvalMsg{prompt: "run command\nCommand: go test ./...", answer: answer, tool: "run command"})
	ask := h.nod.waitSent("ask", 1)[0]
	id := ask["id"].(string)

	for i, value := range []string{"session", "always"} {
		cmd := h.m.remoteApplyAnswer(remoteAnswerMsg{id: id, value: value})
		if cmd != nil {
			t.Fatalf("%s on a card with no rules returned a command", value)
		}
		aa := h.nod.waitSent("already_answered", i+1)[i]
		if aa["id"] != id {
			t.Fatalf("already_answered id = %v, want %q", aa["id"], id)
		}
		// The card still waits, so the phone gets it again under a new name.
		h.m.remoteAfterUpdate()
		again := h.nod.waitSent("ask", i+2)[i+1]["id"].(string)
		if again == id {
			t.Fatal("the card came back under the answered name, which the phone hides")
		}
		id = again
	}
	if h.m.pending == nil || len(answer) != 0 || len(h.m.sessionRules) != 0 {
		t.Fatal("a disallowed answer cleared the card or changed the rules")
	}
	if _, ok := findBlock(h.m, "Approval saved"); ok {
		t.Fatal("a disallowed always answer saved a rule")
	}
}

// TestRemoteSecretAskCarriesNameOnly proves that a secret ask carries the key's
// name and why text only (no options), an empty answer is refused, and a typed key
// goes to the window without being shown.
func TestRemoteSecretAskCarriesNameOnly(t *testing.T) {
	m := newBridgeModel(t)
	m.width, m.height = 100, 30
	reply := make(chan string, 1)
	pending := &approvalMsg{prompt: "Connects your shop.", reply: reply, secret: "OPENAI_API_KEY"}
	m.pending = pending

	ask := m.remoteAsk("ask-secret", pending)
	if ask.Kind != "secret" {
		t.Fatalf("kind = %q, want secret", ask.Kind)
	}
	if ask.Secret != "OPENAI_API_KEY" {
		t.Fatalf("secret = %q, want OPENAI_API_KEY", ask.Secret)
	}
	if ask.Title != "A key is needed · OPENAI_API_KEY" {
		t.Fatalf("title = %q, want A key is needed · OPENAI_API_KEY", ask.Title)
	}
	if ask.Prompt != "Connects your shop." {
		t.Fatalf("prompt = %q, want the why text", ask.Prompt)
	}
	if len(ask.Options) != 0 || len(ask.Body) != 0 || len(ask.Where) != 0 || ask.Question != "" || ask.Highlighted != "" {
		t.Fatalf("secret ask carried extra card content: %+v", ask)
	}
	// The terminal's secret card shows the very same title.
	view := ansi.Strip(m.approvalView(100))
	if !strings.Contains(view, "A key is needed · OPENAI_API_KEY") || !strings.Contains(view, "Connects your shop.") {
		t.Fatalf("terminal secret card lacks the key name or why text:\n%s", view)
	}

	// An empty key is refused; a key typed on the phone goes to the same
	// reply the terminal's hidden field uses, and only its name is shown.
	h := connectRemote(t, linkFor(t, testLinkReply))
	h.m.Update(approvalMsg{prompt: "Connects your shop.", reply: reply, secret: "OPENAI_API_KEY"})
	sent := h.nod.waitSent("ask", 1)[0]
	id := sent["id"].(string)
	if cmd := h.m.remoteApplyAnswer(remoteAnswerMsg{id: id, value: "  "}); cmd != nil {
		t.Fatal("an empty key was accepted")
	}
	h.nod.waitSent("already_answered", 1)
	// The card comes back to the phone, and the key given there counts.
	h.m.remoteAfterUpdate()
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: h.nod.waitSent("ask", 2)[1]["id"].(string), value: "sk-from-phone"})
	select {
	case got := <-reply:
		if got != "sk-from-phone" {
			t.Fatalf("the window got %q, want the typed key", got)
		}
	default:
		t.Fatal("the key typed on the phone never reached the window")
	}
	if h.m.pending != nil {
		t.Fatal("the key card stayed open after the phone gave the key")
	}
	for _, b := range h.m.blocks {
		if strings.Contains(b.title+b.body, "sk-from-phone") {
			t.Fatalf("the key shows in the chat: %+v", b)
		}
	}
	// The JSON line itself: the name and why text, no options, no body.
	raw, _ := json.Marshal(ask)
	if !strings.Contains(string(raw), `"prompt":"Connects your shop."`) {
		t.Fatalf("the why text is missing from the ask: %s", raw)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("bad ask json: %v", err)
	}
	if decoded["secret"] != "OPENAI_API_KEY" || decoded["title"] != "A key is needed · OPENAI_API_KEY" {
		t.Fatalf("decoded ask = %v", decoded)
	}
	for _, field := range []string{"body", "where"} {
		if _, ok := decoded[field]; ok {
			t.Fatalf("secret ask json has %q: %s", field, raw)
		}
	}
	for _, field := range []string{"question", "highlighted", "tag"} {
		if v, ok := decoded[field]; ok && v != "" {
			t.Fatalf("secret ask json has %s=%v: %s", field, v, raw)
		}
	}
	if opts, ok := decoded["options"].([]any); ok && len(opts) != 0 {
		t.Fatalf("secret ask json has options: %s", raw)
	}
}

func TestRemoteToolOutputKeepsItsEnd(t *testing.T) {
	long := strings.Repeat("ok line\n", 3000) + "FAIL: the error at the end"
	got := remoteBody("tool", long)
	if len(got) > remoteMaxBody || !strings.HasSuffix(got, "FAIL: the error at the end") || !strings.HasPrefix(got, "… (start cut") {
		t.Fatalf("tool output kept %d bytes, start %q, end %q", len(got), got[:min(40, len(got))], got[max(0, len(got)-30):])
	}
	if short := remoteBody("tool", "done"); short != "done" {
		t.Fatalf("short output changed: %q", short)
	}
}
