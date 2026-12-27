package main

import (
	"encoding/json"
	"net"
	"os/exec"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	tea "github.com/charmbracelet/bubbletea"
)

func phoneShows(m *model, text string) bool {
	raw, _ := json.Marshal(m.remoteBlocksPayload())
	return strings.Contains(string(raw), text)
}

// A message from the phone never takes what is half typed at the keyboard.
func TestAPhoneMessageLeavesTheDraft(t *testing.T) {
	for _, busy := range []bool{true, false} {
		m := serverModel(t)
		m.busy, m.steer = busy, make(chan string, 4)
		m.input.SetValue("half typed")
		m.remoteMessage("hello from the phone", nil, "")
		if got := m.input.Value(); got != "half typed" || m.phoneBack.Text != "hello from the phone" {
			t.Errorf("busy %t: the draft became %q", busy, got)
		}
	}
}

// What waits behind a card or a turn is shown on the phone that sent it, and
// goes when the card is answered, also when no turn runs.
func TestAWaitingMessageIsSeenAndGoes(t *testing.T) {
	m := serverModel(t)
	m.pending = &approvalMsg{tool: "run_command", prompt: "ls", answer: make(chan bool, 1)}
	before := m.remoteFingerprint()
	m.remoteMessage("/help", nil, "")
	if !phoneShows(m, "/help") || m.remoteFingerprint() == before {
		t.Error("the message is not on the phone")
	}
	m.pending = nil
	m.Update(approvalDoneMsg{approved: true})
	if len(m.queued) != 0 {
		t.Errorf("still waiting: %q", m.queued)
	}
}

// A tap runs the row the phone showed, wherever it is now, or none.
func TestATapRunsTheRowThatWasShown(t *testing.T) {
	picked := ""
	item := func(name string) menuItem {
		return menuItem{label: name, pick: func(*model) tea.Cmd { picked = name; return nil }}
	}
	for _, c := range []struct{ tap, filter, want string }{
		{"pick:1:remove", "", "remove"},
		{"pick:1:remove", "remove", "remove"},
		{"pick:0:keep", "remove", ""},
		{"pick:0", "", "keep"}, // a page opened before the names were sent
	} {
		m := serverModel(t)
		picked = ""
		m.menu = &menu{title: "Pick", items: []menuItem{item("keep"), item("remove")}, filter: c.filter}
		m.remoteAnswerScreen(c.tap, "")
		if picked != c.want {
			t.Errorf("%s with the list at %q ran %q, want %q", c.tap, c.filter, picked, c.want)
		}
	}
}

// A step's detail that changed is sent, and a very long chat still fits the
// link's line with its newest messages.
func TestTheWholeChatReachesThePhone(t *testing.T) {
	m := serverModel(t)
	for range 4 {
		m.addBlock("tool", "Coder", "same")
	}
	m.blocks[0].detail = "first"
	before := m.remoteFingerprint()
	m.blocks[0].detail = "later"
	if m.remoteFingerprint() == before {
		t.Error("a changed detail is not sent")
	}
	for _, c := range []struct {
		text string
		all  bool
	}{{"<", true}, {"س", true}, {"\x01", false}} {
		m.blocks = nil
		for range remoteMaxBlocks {
			m.blocks = append(m.blocks, transcriptBlock{kind: "assistant", title: "Mr. Code", body: strings.Repeat(c.text, 8<<10/len(c.text))})
		}
		m.blocks = append(m.blocks, transcriptBlock{kind: "user", title: "You", body: "the newest"})
		got := m.remoteBlocksPayload()
		if remoteSize(got.Blocks) > remoteMaxLine || got.Blocks[len(got.Blocks)-1].Body != "the newest" || c.all && len(got.Blocks) < remoteMaxBlocks {
			t.Errorf("%q: %d blocks, %d bytes", c.text, len(got.Blocks), remoteSize(got.Blocks))
		}
	}
}

// Words the model never read return to who wrote them: the phone's to the
// phone, the keyboard's to the box, and all to the box with no phone linked.
func TestAStoppedTurnGivesTheWordsBackToTheirWriter(t *testing.T) {
	for _, linked := range []bool{true, false} {
		m := serverModel(t)
		m.client, m.modelName = &openai.Client{}, "main-model"
		m.busy, m.steer = true, make(chan string, 4)
		if linked {
			here, there := net.Pipe()
			defer here.Close()
			defer there.Close()
			m.remote = &remote{m: m, conn: here}
		}
		m.passOn("from the keyboard")
		m.remoteMessage("from the phone", nil, "")
		back := m.backToPhone(m.takeWaiting())
		box, phone := "from the keyboard", "from the phone"
		if !linked {
			box, phone = "from the keyboard|from the phone", ""
		}
		if strings.Join(back, "|") != box || m.phoneBack.Text != phone {
			t.Errorf("linked %t: the box got %q, the phone %q", linked, back, m.phoneBack.Text)
		}
	}
}

// A project with no commit yet is still a git project.
func TestANewGitProjectNamesItsBranch(t *testing.T) {
	m := serverModel(t)
	m.root = t.TempDir()
	if m.branch() != "" {
		t.Fatal("a plain folder has a branch")
	}
	if out, err := exec.Command("git", "init", "-b", "start", m.root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %s", out)
	}
	if got := m.branch(); got != "start" {
		t.Errorf("branch %q", got)
	}
}
