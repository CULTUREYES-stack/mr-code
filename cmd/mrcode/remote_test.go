package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// fakeNod is a real unix-socket server standing in for the nod daemon. It
// records every line Mr. Code's bridge sends and can push lines back.
type fakeNod struct {
	t   *testing.T
	ln  net.Listener
	dir string

	mu    sync.Mutex
	conn  net.Conn
	lines [][]byte
	types []string
	hello map[string]any
	link  map[string]any
	pushQ []string
	// readerDone is closed when the read goroutine of the current
	// connection returns (EOF or a replaced connection). Each accepted
	// connection gets its own channel, so a reconnect never reuses one.
	readerDone chan struct{}
}

// newFakeNod listens on <dir>/nod.sock and answers ensure-link with link.
func newFakeNod(t *testing.T, link map[string]any) *fakeNod {
	t.Helper()
	// macOS caps unix socket paths at about 104 bytes, so use a short /tmp dir.
	dir, err := os.MkdirTemp(shortTempBase(), "mnod-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "nod.sock"))
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	f := &fakeNod{t: t, ln: ln, dir: dir, link: link}
	// The fake is no real daemon: nothing to replace.
	prevReplace := replaceOldNod
	replaceOldNod = func(string) error { return nil }
	t.Cleanup(func() { replaceOldNod = prevReplace })
	t.Cleanup(func() { ln.Close() })
	go f.accept()
	return f
}

func (f *fakeNod) accept() {
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		done := make(chan struct{})
		f.mu.Lock()
		old := f.conn
		f.conn = c
		f.readerDone = done
		queued := f.pushQ
		f.pushQ = nil
		f.mu.Unlock()
		if old != nil {
			old.Close()
		}
		for _, q := range queued {
			_, _ = c.Write([]byte(q + "\n"))
		}
		go f.read(c, done)
	}
}

// currentReader returns the channel closed when the current connection's
// read goroutine returns. A nil-safe helper: no connection yet returns an
// already-closed channel.
func (f *fakeNod) currentReader() <-chan struct{} {
	f.mu.Lock()
	done := f.readerDone
	f.mu.Unlock()
	if done == nil {
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return done
}

// waitReader waits until the current connection's read goroutine has
// returned, so every line already written to the socket has been recorded.
// Call it only after the bridge closed its end of the connection (off,
// unlink, remoteLost); otherwise the reader is still waiting for more lines.
func (f *fakeNod) waitReader(t *testing.T) {
	t.Helper()
	select {
	case <-f.currentReader():
	case <-time.After(3 * time.Second):
		t.Fatal("fake nod reader did not finish")
	}
}

func (f *fakeNod) read(c net.Conn, done chan struct{}) {
	defer close(done)
	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 0, 64<<10), 2<<20)
	for sc.Scan() {
		line := append([]byte(nil), sc.Bytes()...)
		var m map[string]any
		_ = json.Unmarshal(line, &m)
		typ, _ := m["type"].(string)
		f.mu.Lock()
		f.lines = append(f.lines, line)
		f.types = append(f.types, typ)
		if typ == "hello" {
			f.hello = m
		}
		f.mu.Unlock()
		if typ == "ensure-link" && f.link != nil {
			data, _ := json.Marshal(f.link)
			_, _ = c.Write(append(data, '\n'))
		}
	}
}

// push tells the connected bridge a line as the daemon would.
func (f *fakeNod) push(line string) {
	f.mu.Lock()
	c := f.conn
	if c == nil {
		f.pushQ = append(f.pushQ, line)
		f.mu.Unlock()
		return
	}
	f.mu.Unlock()
	if _, err := c.Write([]byte(line + "\n")); err != nil {
		f.t.Fatalf("push: %v", err)
	}
}

// sent returns every line of one type as decoded maps.
func (f *fakeNod) sent(typ string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for i, line := range f.lines {
		if f.types[i] != typ {
			continue
		}
		var m map[string]any
		if json.Unmarshal(line, &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

// waitSent waits for at least n lines of one type.
func (f *fakeNod) waitSent(typ string, n int) []map[string]any {
	f.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		out := f.sent(typ)
		if len(out) >= n {
			return out
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("timed out waiting for %d %q lines; got %d (all: %v)", n, typ, len(out), f.typesSnapshot())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// settled waits until no new line has come for a moment and returns how
// many lines of typ came, so a test counts from where connecting ended.
func (f *fakeNod) settled(typ string) int {
	f.t.Helper()
	n := -1
	for i := 0; i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
		if now := len(f.typesSnapshot()); now == n {
			break
		} else {
			n = now
		}
	}
	return len(f.sent(typ))
}

func (f *fakeNod) typesSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.types...)
}

// remoteHarness is a model pointed at a fake daemon, with an inbox for the
// lines the bridge delivers.
type remoteHarness struct {
	m      *model
	nod    *fakeNod
	inbox  chan tea.Msg
	remote *remote
}

// connectRemote builds a model whose /remote-control turns Nod on against
// the fake daemon, and runs the start flow to completion.
func connectRemote(t *testing.T, link map[string]any) *remoteHarness {
	t.Helper()
	nod := newFakeNod(t, link)
	t.Setenv("NOD_DIR", nod.dir)
	h := &remoteHarness{m: newBridgeModel(t), nod: nod, inbox: make(chan tea.Msg, 64)}
	h.remote = &remote{m: h.m, linkCh: make(chan remoteLink, 1)}
	h.remote.onMsg = func(msg tea.Msg) {
		select {
		case h.inbox <- msg:
		default:
		}
	}
	h.m.remote = h.remote
	cmd := h.m.handleRemote("/remote-control")
	if cmd == nil {
		t.Fatalf("handleRemote returned no command: %+v", h.m.blocks[len(h.m.blocks)-1])
	}
	h.run(cmd)
	return h
}

// run carries a command and the commands its answers return through
// Update, as the Bubble Tea loop would.
func (h *remoteHarness) run(cmd tea.Cmd) {
	for i := 0; cmd != nil && i < 4; i++ {
		_, cmd = h.m.Update(cmd())
	}
}

// deliver runs one message through Update the way the Bubble Tea loop would.
func (h *remoteHarness) deliver(msg tea.Msg) {
	h.m.Update(msg)
}

// drain applies queued lines from the daemon (answer, message, ...).
func (h *remoteHarness) drain(wait time.Duration) {
	deadline := time.After(wait)
	for {
		select {
		case msg := <-h.inbox:
			h.m.Update(msg)
		case <-deadline:
			return
		}
	}
}

// newBridgeModel is a ready test model rooted at a short temp project.
func newBridgeModel(t *testing.T) *model {
	t.Helper()
	m := testModel()
	m.root = filepath.Join(shortTestDir(t), "agent-phone")
	if err := os.MkdirAll(m.root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	m.stateDir = t.TempDir()
	m.modelName, m.client = "", nil
	return &m
}

// shortTempBase is /tmp on macOS and Linux (unix socket paths there are
// capped at about 104 bytes) and the system temp folder on Windows.
func shortTempBase() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return "/tmp"
}

func shortTestDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(shortTempBase(), "mrc-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// lastBlock returns the newest transcript block.
func lastBlock(m *model) transcriptBlock {
	if len(m.blocks) == 0 {
		return transcriptBlock{}
	}
	return m.blocks[len(m.blocks)-1]
}

// findBlock returns the last block whose title equals title.
func findBlock(m *model, title string) (transcriptBlock, bool) {
	for i := len(m.blocks) - 1; i >= 0; i-- {
		if m.blocks[i].title == title {
			return m.blocks[i], true
		}
	}
	return transcriptBlock{}, false
}

const testLinkReply = `{"type":"link","url":"https://machine.tailnet.ts.net","code":"482913","expiresIn":600,"paired":false,"mode":"ready","reason":""}`

func linkFor(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("bad link json: %v", err)
	}
	return m
}

// --- ask mirroring ---------------------------------------------------------

func TestRemoteApprovalAskCarriesTerminalWords(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))

	answer := make(chan bool, 1)
	h.m.Update(approvalMsg{
		prompt: "run command\nCommand: go test ./...",
		answer: answer,
		tool:   "run command",
		rules:  []string{"go test"},
		rule:   "go test commands",
		scope:  "go test ./...",
	})
	asks := h.nod.waitSent("ask", 1)
	ask := asks[0]
	if ask["kind"] != "approve" || ask["title"] != "Run a command" {
		t.Fatalf("ask = %v, want approve / Run a command", ask)
	}
	if ask["question"] != "Go ahead?" {
		t.Fatalf("question = %q, want Go ahead?", ask["question"])
	}
	if ask["prompt"] != "run command\nCommand: go test ./..." {
		t.Fatalf("prompt = %q, want the card's prompt verbatim (ANSI stripped)", ask["prompt"])
	}
	if ask["irreversible"] != false {
		t.Fatalf("irreversible = %v, want false", ask["irreversible"])
	}
	if _, ok := ask["moreChoices"]; ok {
		t.Fatalf("moreChoices is retired but still sent: %v", ask)
	}
	if ask["highlighted"] != "allow" || ask["tool"] != "run command" {
		t.Fatalf("highlighted=%v tool=%v", ask["highlighted"], ask["tool"])
	}
	if ask["tag"] != "" {
		t.Fatalf("tag = %v, want no tag for a command", ask["tag"])
	}
	// All four terminal options reach the phone, in the terminal's order,
	// with the terminal's labels and values.
	opts := ask["options"].([]any)
	wantOpts := [][2]string{
		{"Yes, once", "allow"},
		{"Yes, and allow go test commands for this session", "session"},
		{"Yes, and always allow go test commands in every project", "always"},
		{"No, and tell Mr. Code what to do instead", "decline"},
	}
	if len(opts) != len(wantOpts) {
		t.Fatalf("options = %v, want %d (%v)", opts, len(wantOpts), wantOpts)
	}
	for i, w := range wantOpts {
		o := opts[i].(map[string]any)
		if o["label"] != w[0] || o["value"] != w[1] {
			t.Fatalf("option %d = %v, want %q / %q", i, o, w[0], w[1])
		}
	}
	// The cleaned body: the action line is dropped, the command reads "$ …",
	// and the where line names the project (the command is shown whole, so no
	// "touches").
	body := ask["body"].([]any)
	if len(body) != 1 {
		t.Fatalf("body = %v, want one line", body)
	}
	if b := body[0].(map[string]any); b["kind"] != "command" || b["text"] != "$ go test ./..." {
		t.Fatalf("body line = %v, want command / $ go test ./...", b)
	}
	where := ask["where"].([]any)
	if len(where) != 1 || where[0] != "in agent-phone" {
		t.Fatalf("where = %v, want [in agent-phone]", where)
	}
	// The terminal card for the same pending message says the very same words.
	h.m.width = 100
	view := ansi.Strip(h.m.View())
	for _, want := range []string{"Run a command", "Go ahead?", "Yes, once", "Yes, and allow go test commands for this session", "Yes, and always allow go test commands in every project", "No, and tell Mr. Code what to do instead", "$ go test ./...", "in agent-phone"} {
		if !strings.Contains(view, want) {
			t.Fatalf("terminal card lacks %q:\n%s", want, view)
		}
	}
}

func TestRemoteApprovalAskIrreversibleAndEditTag(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))

	// Irreversible command: starts on Decline, red tag, decline highlighted.
	answer := make(chan bool, 1)
	h.m.Update(approvalMsg{
		prompt:       "run command\nCommand: rm -rf build",
		answer:       answer,
		tool:         "run command",
		scope:        "rm -rf build",
		irreversible: true,
	})
	ask := h.nod.waitSent("ask", 1)[0]
	if ask["irreversible"] != true {
		t.Fatalf("irreversible = %v, want true", ask["irreversible"])
	}
	if ask["highlighted"] != "decline" {
		t.Fatalf("highlighted = %v, want decline for an irreversible step", ask["highlighted"])
	}
	if ask["tag"] != "⚠ cannot be undone" {
		t.Fatalf("tag = %q, want ⚠ cannot be undone", ask["tag"])
	}
	h.m.width = 100
	if view := h.m.View(); !strings.Contains(view, "⚠ cannot be undone") {
		t.Fatalf("terminal card lacks the irreversible tag:\n%s", view)
	}

	// Clear the card, then an edit: green tag, no session/always choices.
	h.m.pending.opened = time.Now().Add(-time.Second)
	h.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	h.nod.waitSent("ask_closed", 1)

	answer2 := make(chan bool, 1)
	h.m.Update(approvalMsg{
		prompt: "edit file\nPath: cmd/mrcode/remote.go\nReplace one passage",
		answer: answer2,
		tool:   "edit file",
		rules:  []string{"cmd/mrcode"},
		rule:   "cmd/mrcode",
		scope:  "cmd/mrcode",
	})
	asks := h.nod.waitSent("ask", 2)
	edit := asks[1]
	if edit["title"] != "Change a file" {
		t.Fatalf("edit title = %v, want Change a file", edit["title"])
	}
	// The tag is the terminal's plain words; the undo phrase lives on the
	// where line, exactly as the terminal card puts it.
	if edit["tag"] != "can be undone" {
		t.Fatalf("edit tag = %q, want the plain terminal words can be undone", edit["tag"])
	}
	if _, ok := edit["moreChoices"]; ok {
		t.Fatalf("moreChoices is retired but still sent: %v", edit)
	}
	if edit["highlighted"] != "allow" {
		t.Fatalf("edit highlighted = %v, want allow", edit["highlighted"])
	}
	editOpts := edit["options"].([]any)
	wantEditOpts := [][2]string{
		{"Yes, once", "allow"},
		{"Yes, and allow cmd/mrcode for this session", "session"},
		{"Yes, and always allow cmd/mrcode in this project", "always"},
		{"No, and tell Mr. Code what to do instead", "decline"},
	}
	if len(editOpts) != len(wantEditOpts) {
		t.Fatalf("edit options = %v, want %d", editOpts, len(wantEditOpts))
	}
	for i, w := range wantEditOpts {
		o := editOpts[i].(map[string]any)
		if o["label"] != w[0] || o["value"] != w[1] {
			t.Fatalf("edit option %d = %v, want %q / %q", i, o, w[0], w[1])
		}
	}
	editBody := edit["body"].([]any)
	if len(editBody) != 2 {
		t.Fatalf("edit body = %v, want two lines (path, text)", editBody)
	}
	if b := editBody[0].(map[string]any); b["kind"] != "path" || b["text"] != "✎ cmd/mrcode/remote.go" {
		t.Fatalf("edit body line 0 = %v, want path / ✎ cmd/mrcode/remote.go", b)
	}
	if b := editBody[1].(map[string]any); b["kind"] != "text" || b["text"] != "Replace one passage" {
		t.Fatalf("edit body line 1 = %v, want text / Replace one passage", b)
	}
	editWhere := fmt.Sprint(edit["where"])
	for _, want := range []string{"in agent-phone", "touches cmd/mrcode", "/undo takes it back"} {
		if !strings.Contains(editWhere, want) {
			t.Fatalf("edit where = %v, lacks %q", edit["where"], want)
		}
	}
	h.m.width = 100
	if view := ansi.Strip(h.m.View()); !strings.Contains(view, "can be undone") || !strings.Contains(view, "/undo takes it back") {
		t.Fatalf("terminal edit card lacks its undo words:\n%s", view)
	}
}

func TestRemoteApprovalAskSpecialTools(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	cases := []struct {
		name      string
		msg       approvalMsg
		title     string
		question  string
		options   [][2]string // every option, label and value, in the terminal's order
		highlight string
	}{
		{
			name:      "test watch",
			msg:       approvalMsg{prompt: "test watch", answer: make(chan bool, 1), tool: normalizeTool(testWatchAction)},
			title:     "Review test changes",
			question:  "Accept these test changes?",
			options:   [][2]string{{"Accept: the tests may stay as they are now", "allow"}, {"Send back: the model puts the tests back or fixes the code", "decline"}},
			highlight: "allow",
		},
		{
			name:      "approved data",
			msg:       approvalMsg{prompt: "rows/a.csv: its content", answer: make(chan bool, 1), tool: normalizeTool(changedDataAction)},
			title:     "The data changed after you approved it",
			question:  "Go on with the data as it is now?",
			options:   [][2]string{{"Yes, this is the approved data from now on", "allow"}, {"No, do not use it", "decline"}},
			highlight: "allow",
		},
		{
			name:      "data put back",
			msg:       approvalMsg{prompt: "rows/a.csv: its content", answer: make(chan bool, 1), tool: normalizeTool(putDataBackAction)},
			title:     "A copy of the approved data is kept",
			question:  "Put it back as you approved it, and go on?",
			options:   [][2]string{{"Yes, put it back; keep what is there now to one side", "allow"}, {"No, stop here", "decline"}},
			highlight: "allow",
		},
		{
			name:      "planned file",
			msg:       approvalMsg{prompt: "change planned file", answer: make(chan bool, 1), tool: normalizeTool(plannedFileAction)},
			title:     "Change a file the plan builds",
			question:  "Build it in the plan's work, or change it now?",
			options:   [][2]string{{"Change it now, outside the plan", "allow"}, {"Go on with the plan's work; it builds this file there", "decline"}},
			highlight: "decline",
		},
		{
			name:      "scope",
			msg:       approvalMsg{prompt: "scope", answer: make(chan bool, 1), tool: normalizeTool(scopeAction)},
			title:     "Change a file this task does not list",
			question:  "Let this task change it?",
			options:   [][2]string{{"Yes, this file", "allow"}, {"No, keep to the plan", "decline"}},
			highlight: "allow",
		},
		{
			name:      "straight",
			msg:       approvalMsg{prompt: "straight", answer: make(chan bool, 1), tool: normalizeTool(straightAction)},
			title:     "No study, no design",
			question:  "Go straight to the plan?",
			options:   [][2]string{{"Yes, straight to the plan", "allow"}, {"No, study and design it with me first", "decline"}},
			highlight: "allow",
		},
		{
			name:      "read chats",
			msg:       approvalMsg{prompt: "read chats", answer: make(chan bool, 1), tool: normalizeTool("Read another agent's chats")},
			title:     "Read another agent's private chats",
			question:  "May Mr. Code read them?",
			options:   [][2]string{{"Yes, for this session", "allow"}, {"No, keep them private", "decline"}},
			highlight: "allow",
		},
		{
			name:     "outside sandbox",
			msg:      approvalMsg{prompt: "outside", answer: make(chan bool, 1), tool: outsideSandbox, rules: []string{"rm x"}, rule: "rm commands"},
			title:    "Run a command outside the sandbox",
			question: "Let it run with your whole account?",
			options: [][2]string{
				{"Yes, once", "allow"},
				{"Yes, and allow rm commands outside the sandbox for this session", "session"},
				{"Yes, and always allow rm commands outside the sandbox in every project", "always"},
				{"No, and tell Mr. Code what to do instead", "decline"},
			},
			highlight: "allow",
		},
		{
			// Looking in a folder takes many reads: the terminal offers
			// session, always and decline, never a bare "once".
			name:     "read folder",
			msg:      approvalMsg{prompt: "read folder", answer: make(chan bool, 1), tool: "read folder", rules: []string{"/tmp/x"}, rule: "/tmp/x"},
			title:    "Look in another folder",
			question: "Go ahead?",
			options: [][2]string{
				{"Yes, look in it for this session", "session"},
				{"Yes, and always, from every project", "always"},
				{"No, and tell Mr. Code what to do instead", "decline"},
			},
			highlight: "session",
		},
	}
	for i, c := range cases {
		h.m.Update(c.msg)
		asks := h.nod.waitSent("ask", i+1)
		ask := asks[i]
		if ask["kind"] != "approve" || ask["title"] != c.title || ask["question"] != c.question {
			t.Fatalf("%s: kind=%v title=%v question=%v, want approve / %q / %q", c.name, ask["kind"], ask["title"], ask["question"], c.title, c.question)
		}
		if _, ok := ask["moreChoices"]; ok {
			t.Fatalf("%s: moreChoices is retired but still sent: %v", c.name, ask)
		}
		if ask["highlighted"] != c.highlight {
			t.Fatalf("%s: highlighted = %v, want %q", c.name, ask["highlighted"], c.highlight)
		}
		opts := ask["options"].([]any)
		if len(opts) != len(c.options) {
			t.Fatalf("%s: options = %v, want %v", c.name, opts, c.options)
		}
		for j, w := range c.options {
			o := opts[j].(map[string]any)
			if o["label"] != w[0] || o["value"] != w[1] {
				t.Fatalf("%s: option %d = %v, want %q / %q", c.name, j, o, w[0], w[1])
			}
		}
		// Close the card with n before the next one.
		h.m.pending.opened = time.Now().Add(-time.Second)
		h.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
		h.nod.waitSent("ask_closed", i+1)
	}
}

// --- answers from the phone -------------------------------------------------

func TestRemoteAnswerAllowUnblocksAndClearsPending(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	answer := make(chan bool, 1)
	h.m.Update(approvalMsg{prompt: "run command\nCommand: go test ./...", answer: answer, tool: "run command", rules: []string{"go test"}})
	ask := h.nod.waitSent("ask", 1)[0]
	id := ask["id"].(string)

	cmd := h.m.remoteApplyAnswer(remoteAnswerMsg{id: id, value: "allow"})
	if cmd == nil {
		t.Fatalf("allow returned no command")
	}
	if done, ok := cmd().(approvalDoneMsg); !ok || !done.approved {
		t.Fatalf("cmd() = %#v, want approvalDoneMsg{approved: true}", cmd())
	}
	select {
	case got := <-answer:
		if !got {
			t.Fatal("answer channel got false, want true")
		}
	case <-time.After(time.Second):
		t.Fatal("answer channel was not sent to")
	}
	if h.m.pending != nil {
		t.Fatal("pending was not cleared")
	}
	if h.m.status != "Running approved action" {
		t.Fatalf("status = %q, want Running approved action", h.m.status)
	}
	if b, ok := findBlock(h.m, "Answered from your phone"); !ok || b.body != "Yes, once" {
		t.Fatalf("notice block = %+v ok=%v, want Answered from your phone / Yes, once", b, ok)
	}
	// A second tap on the same card is refused to the daemon.
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: id, value: "allow"})
	aa := h.nod.waitSent("already_answered", 1)[0]
	if aa["id"] != id {
		t.Fatalf("already_answered id = %v, want %q", aa["id"], id)
	}
}

func TestRemoteAnswerDeclineSendsFalse(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	answer := make(chan bool, 1)
	h.m.Update(approvalMsg{prompt: "run command\nCommand: rm -rf build", answer: answer, tool: "run command", irreversible: true})
	id := h.nod.waitSent("ask", 1)[0]["id"].(string)

	cmd := h.m.remoteApplyAnswer(remoteAnswerMsg{id: id, value: "decline"})
	if cmd == nil {
		t.Fatal("decline returned no command")
	}
	if done, ok := cmd().(approvalDoneMsg); !ok || done.approved {
		t.Fatalf("cmd() = %#v, want approvalDoneMsg{approved: false}", cmd())
	}
	select {
	case got := <-answer:
		if got {
			t.Fatal("answer channel got true, want false")
		}
	case <-time.After(time.Second):
		t.Fatal("answer channel was not sent to")
	}
	if h.m.pending != nil || h.m.status != "Denied" {
		t.Fatalf("pending=%v status=%q, want cleared / Denied", h.m.pending, h.m.status)
	}
	if b, ok := findBlock(h.m, "Answered from your phone"); !ok || b.body != "No, and tell Mr. Code what to do instead" {
		t.Fatalf("notice = %+v ok=%v", b, ok)
	}
}

func TestRemoteAnswerWrongIDGetsAlreadyAnswered(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	answer := make(chan bool, 1)
	h.m.Update(approvalMsg{prompt: "run command\nCommand: go test", answer: answer, tool: "run command"})
	real := h.nod.waitSent("ask", 1)[0]["id"].(string)

	if cmd := h.m.remoteApplyAnswer(remoteAnswerMsg{id: "someone-elses-id", value: "allow"}); cmd != nil {
		t.Fatal("wrong id must not answer")
	}
	aa := h.nod.waitSent("already_answered", 1)[0]
	if aa["id"] != "someone-elses-id" {
		t.Fatalf("already_answered id = %v", aa["id"])
	}
	if h.m.pending == nil || len(answer) != 0 {
		t.Fatal("wrong id cleared the pending card or sent an answer")
	}
	// No pending card at all also gets already_answered.
	h.m.pending = nil
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: real, value: "allow"})
	aa = h.nod.waitSent("already_answered", 2)[1]
	if aa["id"] != real {
		t.Fatalf("second already_answered id = %v, want %q", aa["id"], real)
	}
}

func TestRemoteQuestionAnswerFillsReply(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	reply := make(chan string, 1)
	h.m.Update(approvalMsg{prompt: "Which colour?", reply: reply, options: []string{"Blue", "Green"}})
	ask := h.nod.waitSent("ask", 1)[0]
	if ask["kind"] != "question" || ask["title"] != "Mr. Code asks" || ask["question"] != "Which colour?" {
		t.Fatalf("question ask = %v", ask)
	}
	opts := ask["options"].([]any)
	if len(opts) != 2 || opts[0].(map[string]any)["label"] != "Blue" || opts[1].(map[string]any)["value"] != "Green" {
		t.Fatalf("question options = %v", opts)
	}
	if ask["highlighted"] != "Blue" {
		t.Fatalf("question highlighted = %v, want Blue", ask["highlighted"])
	}
	id := ask["id"].(string)

	// Pick the second option by its text.
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: id, value: "Green"})
	select {
	case got := <-reply:
		if got != "Green" {
			t.Fatalf("reply = %q, want Green", got)
		}
	case <-time.After(time.Second):
		t.Fatal("reply channel was not sent to")
	}
	if h.m.pending != nil || h.m.status != "Continuing" {
		t.Fatalf("pending=%v status=%q, want cleared / Continuing", h.m.pending, h.m.status)
	}
	if b, ok := findBlock(h.m, "Answered from your phone"); !ok || b.body != "Green" {
		t.Fatalf("notice = %+v ok=%v", b, ok)
	}

	// An option index picks that option.
	reply2 := make(chan string, 1)
	h.m.Update(approvalMsg{prompt: "Which colour?", reply: reply2, options: []string{"Blue", "Green"}})
	id2 := h.nod.waitSent("ask", 2)[1]["id"].(string)
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: id2, value: "0"})
	select {
	case got := <-reply2:
		if got != "Blue" {
			t.Fatalf("index reply = %q, want Blue", got)
		}
	case <-time.After(time.Second):
		t.Fatal("reply channel was not sent to")
	}

	// A typed answer reaches the reply channel word for word.
	reply3 := make(chan string, 1)
	h.m.Update(approvalMsg{prompt: "Which colour?", reply: reply3, options: []string{"Blue", "Green"}})
	id3 := h.nod.waitSent("ask", 3)[2]["id"].(string)
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: id3, text: "Purple, please"})
	select {
	case got := <-reply3:
		if got != "Purple, please" {
			t.Fatalf("typed reply = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("reply channel was not sent to")
	}
}

func TestTheKeyFromThePhoneReachesTheWindow(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	reply := make(chan string, 1)
	h.m.Update(approvalMsg{prompt: "Connects your shop.", reply: reply, secret: "SHOP_API_KEY"})
	ask := h.nod.waitSent("ask", 1)[0]
	if ask["kind"] != "secret" {
		t.Fatalf("kind = %v, want secret", ask["kind"])
	}
	if ask["title"] != "A key is needed · SHOP_API_KEY" {
		t.Fatalf("title = %v, want A key is needed · SHOP_API_KEY", ask["title"])
	}
	if ask["secret"] != "SHOP_API_KEY" {
		t.Fatalf("secret = %v, want the key name SHOP_API_KEY", ask["secret"])
	}
	if ask["prompt"] != "Connects your shop." {
		t.Fatalf("prompt = %v, want only the prompt text", ask["prompt"])
	}
	if opts, ok := ask["options"].([]any); ok && len(opts) != 0 {
		t.Fatalf("secret ask carried options: %v", opts)
	}
	if ask["question"] != "" || ask["highlighted"] != "" || ask["tag"] != "" {
		t.Fatalf("secret ask carried question/highlighted/tag: %v", ask)
	}
	if _, ok := ask["body"]; ok {
		t.Fatalf("secret ask carried a body: %v", ask)
	}
	if _, ok := ask["where"]; ok {
		t.Fatalf("secret ask carried a where line: %v", ask)
	}
	// The key's name is shown; its value is never sent because the bridge
	// never has it.
	raw, _ := json.Marshal(ask)
	if strings.Contains(string(raw), "Connects your shop.\"") == false {
		t.Fatalf("the why text is missing from the ask: %s", raw)
	}

	if ask["phoneKey"] != true {
		t.Fatalf("the key request does not say this window takes a key from the phone: %v", ask)
	}
	// The key typed on the phone is the answer; it is never echoed.
	id := ask["id"].(string)
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: id, value: "typed-key"})
	if len(reply) != 1 || <-reply != "typed-key" {
		t.Fatal("the key typed on the phone did not reach the window")
	}
}

// --- terminal answers and ask_closed ----------------------------------------

func TestRemoteTerminalKeyClosesAsk(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	answer := make(chan bool, 1)
	h.m.Update(approvalMsg{prompt: "run command\nCommand: go test", answer: answer, tool: "run command"})
	ask := h.nod.waitSent("ask", 1)[0]
	h.m.pending.opened = time.Now().Add(-time.Second) // past the grace period

	h.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if h.m.pending != nil {
		t.Fatal("terminal key did not clear the card")
	}
	if got := <-answer; got {
		t.Fatal("n sent true, want false")
	}
	closed := h.nod.waitSent("ask_closed", 1)[0]
	if closed["id"] != ask["id"] {
		t.Fatalf("ask_closed = %v, want id %v", closed, ask["id"])
	}
	// The answer from the terminal wins: a late phone tap gets already_answered.
	h.m.remoteApplyAnswer(remoteAnswerMsg{id: ask["id"].(string), value: "allow"})
	aa := h.nod.waitSent("already_answered", 1)[0]
	if aa["id"] != ask["id"] {
		t.Fatalf("already_answered = %v", aa)
	}
}

func TestRemoteAllowKeyAlsoClosesAsk(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	answer := make(chan bool, 1)
	h.m.Update(approvalMsg{prompt: "run command\nCommand: go test", answer: answer, tool: "run command"})
	h.nod.waitSent("ask", 1)
	h.m.pending.opened = time.Now().Add(-time.Second)
	h.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if got := <-answer; !got {
		t.Fatal("y sent false, want true")
	}
	h.nod.waitSent("ask_closed", 1)
}

// --- messages from the phone ------------------------------------------------

func TestRemoteMessageIdleAddsOnlyTheUserBlock(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	// Idle: queueEnter goes straight to sendMessage, which notices the phone
	// origin, adds the owner's block and marks the turn busy.
	withModel(t, h.m)
	cmd := h.m.remoteMessage("check the mobile layout next", nil, "")
	if cmd == nil {
		t.Fatal("idle message returned no turn command")
	}
	seen := 0
	for _, b := range h.m.blocks {
		if strings.Contains(b.body, "check the mobile layout next") {
			seen++
			if b.kind != "user" {
				t.Fatalf("block %+v repeats the phone message", b)
			}
		}
	}
	if seen != 1 {
		t.Fatalf("the phone message shows %d times, want once as the owner's message", seen)
	}
	if !h.m.busy || !strings.HasPrefix(h.m.status, "Waiting for model") {
		t.Fatalf("busy=%v status=%q, want the turn started as a typed message would", h.m.busy, h.m.status)
	}
}

func TestRemoteMessageWhilePendingIsHeldInQueued(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	answer := make(chan bool, 1)
	h.m.Update(approvalMsg{prompt: "run command\nCommand: go test", answer: answer, tool: "run command"})
	h.nod.waitSent("ask", 1)

	h.m.remoteMessage("hold this until the card closes", nil, "")
	if len(h.m.queued) != 1 || h.m.queued[0] != "hold this until the card closes" {
		t.Fatalf("queued = %v, want the phone message held", h.m.queued)
	}
	if _, ok := findBlock(h.m, "From your phone"); ok {
		t.Fatal("a held message was already added to the transcript")
	}
}

func TestRemoteMessageWhileBusyQueues(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	withModel(t, h.m)
	h.m.busy = true
	h.m.status = "Waiting for model · Esc cancels"
	// No steer channel in this harness: passOn returns false and it queues.
	h.m.remoteMessage("also check the docs", nil, "")
	if b, ok := findBlock(h.m, "From your phone"); ok {
		t.Fatalf("notice block %+v repeats the queued message", b)
	}
	if len(h.m.queued) != 1 || h.m.queued[0] != "also check the docs" {
		t.Fatalf("queued = %v, want the message queued for the next step", h.m.queued)
	}
}

// --- link card ----------------------------------------------------------------

// t1Lines splits a card body into its lines when the real colours are
// stripped, so the assertions read the words a person sees.
func t1Lines(body string) []string {
	return strings.Split(ansi.Strip(body), "\n")
}

func TestRemoteT1CardWords(t *testing.T) {
	// First time on a ready internet link: what it is, the QR, the address
	// and the code, the two home-screen steps, the safety line - in order.
	title, body := remoteCard(remoteLink{URL: "https://machine.tailnet.ts.net", Code: "482913", Paired: false, Mode: "ready"}, "http://127.0.0.1:8790", 100)
	if title != "Nod · phone remote is on" {
		t.Fatalf("title = %q", title)
	}
	lines := t1Lines(body)
	qi := -1
	for i, line := range lines {
		if line == qrSentinel {
			qi = i
		}
	}
	if qi < 0 {
		t.Fatalf("first-time card has no QR block at width 100:\n%s", body)
	}
	wantHead := []string{"Scan with your phone camera:"}
	for i, want := range wantHead {
		if i >= len(lines) || lines[i] != want {
			t.Fatalf("line %d = %q, want %q:\n%s", i, lines[i], want, body)
		}
	}
	qrRows := lines[qi+1:]
	nQR := 0
	for _, line := range qrRows {
		if !qrLineRunes(line) {
			break
		}
		nQR++
	}
	if nQR < 10 {
		t.Fatalf("QR block has %d lines, want a full code:\n%s", nQR, body)
	}
	rest := qrRows[nQR:]
	wantRest := []string{
		"",
		"Or open: https://machine.tailnet.ts.net",
		"Code: 482913 · works once, 10 minutes",
		"Add the page to your Home Screen, then type the code there.",
	}
	if len(rest) != len(wantRest) {
		t.Fatalf("after the QR block there are %d lines, want %d:\n%s", len(rest), len(wantRest), body)
	}
	for i, want := range wantRest {
		if rest[i] != want {
			t.Fatalf("after QR line %d = %q, want %q:\n%s", i, rest[i], want, body)
		}
	}
	if strings.Contains(ansi.Strip(body), "Tailscale") {
		t.Fatalf("first-time card with a ready link mentions Tailscale:\n%s", body)
	}
	// The address and the code carry the accent colour (ANSI on) when the
	// terminal has colours.
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	_, colored := remoteCard(remoteLink{URL: "https://machine.tailnet.ts.net", Code: "482913", Paired: false, Mode: "ready"}, "http://127.0.0.1:8790", 100)
	lipgloss.SetColorProfile(before)
	if ansi.Strip(colored) == colored {
		t.Fatalf("the card has no colour at all; the address and code should be accent bold")
	}
	if !strings.Contains(strings.Split(ansi.Strip(colored), "\n")[0], "Scan with your phone camera:") {
		t.Fatalf("coloured card does not start with the plain first line")
	}

	// Tailscale missing: the plain steps, the loopback address, no QR and no
	// pairing code; a phone linked before is told it still is.
	title, body = remoteCard(remoteLink{URL: "", Code: "482913", Paired: false, Mode: "missing"}, "http://127.0.0.1:8790", 100)
	if title != "Nod · phone remote needs Tailscale" {
		t.Fatalf("missing title = %q", title)
	}
	lines = t1Lines(body)
	wantMissing := []string{
		"Your Mr. Code session on your phone needs a way for the phone to reach this computer.",
		"",
		"1. Install Tailscale (free): https://tailscale.com/download",
		"2. Sign in on this computer, then type /remote-control again.",
		"",
		"On this computer only (not from a phone): http://127.0.0.1:8790 · code: 482913",
		"Stop it with /remote-control off.",
	}
	if len(lines) != len(wantMissing) {
		t.Fatalf("missing card has %d lines, want %d:\n%s", len(lines), len(wantMissing), body)
	}
	for i, want := range wantMissing {
		if lines[i] != want {
			t.Fatalf("missing line %d = %q, want %q:\n%s", i, lines[i], want, body)
		}
	}
	if strings.Contains(body, qrSentinel) || strings.Contains(body, "Pairing code") || strings.Contains(body, "█") || strings.Contains(body, "▀") {
		t.Fatalf("missing card has a QR or a pairing code:\n%s", body)
	}
	title, body = remoteCard(remoteLink{URL: "", Code: "482913", Paired: true, Mode: "missing"}, "http://127.0.0.1:8790", 100)
	lines = t1Lines(body)
	if title != "Nod · phone remote needs Tailscale" {
		t.Fatalf("missing (linked before) title = %q", title)
	}
	found := false
	for _, line := range lines {
		if line == "Your phone was linked before — after Tailscale is on, type /remote-control again and open the same address." {
			found = true
		}
	}
	if !found || lines[len(lines)-1] != "Stop it with /remote-control off." {
		t.Fatalf("linked-before line missing or out of place:\n%s", body)
	}

	// remoteLocalURL follows config.json's port when there is one.
	dir := shortTestDir(t)
	os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"port": 18790}`), 0o600)
	if got := remoteLocalURL(dir); got != "http://127.0.0.1:18790" {
		t.Fatalf("remoteLocalURL = %q, want the configured port", got)
	}
}

func TestRemoteControlStartPrintsT1FromDaemon(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	if h.nod.hello == nil {
		t.Fatalf("bridge sent no hello; lines: %v", h.nod.typesSnapshot())
	}
	if h.nod.hello["project"] != "agent-phone" {
		t.Fatalf("hello project = %v, want agent-phone (base of root)", h.nod.hello["project"])
	}
	if h.nod.hello["window"] == "" {
		t.Fatalf("hello = %v, want a window id", h.nod.hello)
	}
	b, ok := findBlock(h.m, "Nod · phone remote is on")
	if !ok {
		t.Fatalf("no link card in the transcript: %v", h.m.blocks)
	}
	text := ansi.Strip(b.body)
	for _, want := range []string{
		"Scan with your phone camera:",
		"Or open: https://machine.tailnet.ts.net",
		"Code: 482913 · works once, 10 minutes",
		"Add the page to your Home Screen, then type the code there.",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("link card lacks %q:\n%s", want, text)
		}
	}
	if !strings.Contains(text, qrSentinel) || !strings.Contains(text, "█") && !strings.Contains(text, "▀") {
		t.Fatalf("link card lacks the QR block:\n%s", text)
	}
	// The daemon was asked for the link after hello.
	types := h.nod.typesSnapshot()
	hi, ei := -1, -1
	for i, typ := range types {
		if typ == "hello" && hi < 0 {
			hi = i
		}
		if typ == "ensure-link" && ei < 0 {
			ei = i
		}
	}
	if hi < 0 || ei < 0 || hi > ei {
		t.Fatalf("line order = %v, want hello before ensure-link", types)
	}

	// Typing /remote-control again once paired writes nothing in the chat:
	// one passing line in the footer, and no code.
	link := h.nod.link
	link["paired"] = true
	before := len(h.m.blocks)
	cmd := h.m.handleRemote("/remote-control")
	h.deliver(cmd())
	if len(h.m.blocks) != before || h.m.status != "On your phone · /remote-control off" {
		t.Fatalf("paired: blocks %d→%d, status %q", before, len(h.m.blocks), h.m.status)
	}
	// One more phone gets a code of its own, once, and nobody is unlinked.
	h.deliver(h.m.handleRemote("/remote-control pair")())
	if len(h.m.blocks) != before+1 || !strings.Contains(ansi.Strip(h.m.blocks[before].body), "Code: ") || slices.Contains(h.nod.typesSnapshot(), "unlink") {
		t.Fatalf("one more phone: blocks %d→%d", before, len(h.m.blocks))
	}
	h.deliver(h.m.handleRemote("/remote-control")())
	if len(h.m.blocks) != before+1 {
		t.Fatal("the code is shown again without being asked for")
	}
	// The phone's chat never carries the link's own cards.
	for _, b := range h.m.remoteBlocksPayload().Blocks {
		if strings.HasPrefix(b.Title, "Nod") {
			t.Fatalf("the phone chat carries %q", b.Title)
		}
	}
}

func TestRemoteControlStartShowsTailscaleHint(t *testing.T) {
	h := connectRemote(t, linkFor(t, `{"type":"link","url":"","code":"111222","expiresIn":600,"paired":false,"mode":"missing","reason":""}`))
	b, ok := findBlock(h.m, "Nod · phone remote needs Tailscale")
	if !ok {
		t.Fatalf("no link card: %v", h.m.blocks)
	}
	text := ansi.Strip(b.body)
	for _, want := range []string{
		"1. Install Tailscale (free): https://tailscale.com/download",
		"2. Sign in on this computer, then type /remote-control again.",
		"On this computer only (not from a phone): http://127.0.0.1:8790",
		"Stop it with /remote-control off.",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing-Tailscale card lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Pairing code") || strings.Contains(text, qrSentinel) {
		t.Fatalf("missing-Tailscale card must carry no QR and no pairing code:\n%s", text)
	}
}

func TestRemoteControlStartShowsFunnelOffReason(t *testing.T) {
	h := connectRemote(t, linkFor(t, `{"type":"link","url":"","code":"111222","expiresIn":600,"paired":false,"mode":"funnel_failed","reason":"tailscale funnel --bg 8790: exit status 1: Tailscale is stopped"}`))
	b, ok := findBlock(h.m, "Nod · phone remote needs Funnel on")
	if !ok {
		t.Fatalf("no Funnel card: %v", h.m.blocks)
	}
	text := ansi.Strip(b.body)
	for _, want := range []string{
		"Tailscale is installed, but Funnel is off: tailscale funnel --bg 8790: exit status 1: Tailscale is stopped",
		"1. Open Tailscale on this computer, or run: tailscale funnel 8790",
		"2. Turn Funnel on, then type /remote-control again.",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("Funnel card lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Pairing code") || strings.Contains(text, qrSentinel) || strings.Contains(text, "█") {
		t.Fatalf("Funnel card must carry no QR and no pairing code:\n%s", text)
	}
}

func TestRemoteControlOffAndUnlink(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	if !h.remote.connected() {
		t.Fatal("not connected after /remote-control")
	}

	// off: closes the socket and says so.
	cmd := h.m.handleRemote("/remote-control off")
	if cmd != nil {
		t.Fatal("off returned a command")
	}
	if h.remote.connected() {
		t.Fatal("off left the socket open")
	}
	b, ok := findBlock(h.m, "Nod")
	if !ok || b.body != "Nod is off. This session stays in the terminal only." {
		t.Fatalf("off notice = %+v ok=%v", b, ok)
	}
	// With Nod off, nothing is mirrored to the daemon. The bridge closed its
	// socket, so the fake's reader sees EOF: wait for it to finish recording
	// the lines that were already in flight before off, then snapshot.
	h.nod.waitReader(t)
	before := len(h.nod.typesSnapshot())
	h.m.addBlock("assistant", "Mr. Code", "a reply with no phone watching")
	if got := len(h.nod.typesSnapshot()); got != before {
		t.Fatalf("a line was sent while Nod was off: %v", h.nod.typesSnapshot()[before:])
	}
	// Nothing arrives later either: the bridge stays off.
	time.Sleep(50 * time.Millisecond)
	if got := len(h.nod.typesSnapshot()); got != before {
		t.Fatalf("a line was sent while Nod was off: %v", h.nod.typesSnapshot()[before:])
	}

	// Turn it back on, then unlink.
	cmd = h.m.handleRemote("/remote-control")
	h.deliver(cmd())
	if !h.remote.connected() {
		t.Fatal("not reconnected")
	}
	h.m.handleRemote("/remote-control unlink")
	unl := h.nod.waitSent("unlink", 1)
	if len(unl) != 1 {
		t.Fatalf("unlink lines = %v", unl)
	}
	// It is said when it is done, and when it could not be.
	h.m.Update(remoteUnlinkedMsg{failed: "disk full"})
	if b, ok = findBlock(h.m, "Nod"); !ok || b.body != "The phone is still linked: disk full" {
		t.Fatalf("unlink failed = %+v ok=%v", b, ok)
	}
	h.m.Update(remoteUnlinkedMsg{})
	if b, ok = findBlock(h.m, "Nod"); !ok || b.body != "The phone is unlinked. Type /remote-control to pair again." {
		t.Fatalf("unlink notice = %+v ok=%v", b, ok)
	}
	if h.remote.connected() {
		t.Fatal("unlinked left the socket open")
	}
}

// A word it does not know is answered with the ones it does, and an older
// link's answer still becomes the right card.
func TestRemoteControlUnknownWordAndOlderLink(t *testing.T) {
	m := newBridgeModel(t)
	if cmd := m.handleRemote("/remote-control sideways"); cmd != nil || !strings.Contains(lastBlock(m).body, "/remote-control unlink") {
		t.Fatalf("%q", lastBlock(m).body)
	}
	for want, link := range map[string]remoteLink{
		"Nod · phone remote needs Tailscale": {Mode: "ready"},
		"Nod · phone remote is on":           {URL: "https://a.example", Code: "123456"},
	} {
		if title, _ := remoteCard(link, "http://127.0.0.1:1", 100); title != want {
			t.Errorf("%+v: %q", link, title)
		}
	}
}

// Turned off while it was still starting, it stays off.
func TestOffWhileStartingStaysOff(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	h.m.handleRemote("/remote-control off")
	start := h.m.handleRemote("/remote-control")
	h.m.handleRemote("/remote-control off")
	if _, next := h.m.Update(start()); next != nil || h.remote.connected() || h.remote.wanted {
		t.Fatal("the phone was connected after off")
	}
	// Words that begin like a key's name reach the phone.
	if got := phoneWords("Tables made · Esc cancels · Entering text"); got != "Tables made · Entering text" {
		t.Errorf("status on the phone: %q", got)
	}
}

func TestRemoteControlCompanionFailedIsOneLine(t *testing.T) {
	// A state dir with no socket and no nod binary: the start says so in one
	// line and changes nothing else.
	dir := shortTestDir(t)
	t.Setenv("NOD_DIR", dir)
	t.Setenv("NOD_BIN", filepath.Join(dir, "no-such-nod"))
	m := newBridgeModel(t)
	m.remote = &remote{m: m, linkCh: make(chan remoteLink, 1)}
	before := len(m.blocks)
	cmd := m.handleRemote("/remote-control")
	if cmd == nil {
		t.Fatal("the start did not run beside the work")
	}
	if len(m.blocks) != before {
		t.Fatal("the start wrote before it knew the outcome")
	}
	if _, next := m.Update(cmd()); next != nil {
		t.Fatal("a failed start returned a command")
	}
	if len(m.blocks) != before+1 {
		t.Fatalf("blocks grew by %d, want exactly one notice", len(m.blocks)-before)
	}
	b := lastBlock(m)
	if b.body != "Nod is off (the program NOD_BIN names is not there). Mr. Code works as normal." {
		t.Fatalf("failure line = %q", b.body)
	}
	if m.remote.connected() {
		t.Fatal("a failed start left a connection")
	}
	// The session still works: a normal notice can still be added.
	m.addBlock("assistant", "Mr. Code", "still here")
	if lastBlock(m).body != "still here" {
		t.Fatalf("session changed after a failed start")
	}
}

// --- mirroring blocks and status -------------------------------------------

func TestRemoteMirrorsBlocksAndStatus(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	// Count from the blocks and status sent while connecting.
	b0, s0 := h.nod.settled("blocks"), h.nod.settled("status")

	// Streaming reply: marked streaming while it is the last block.
	h.m.busy = true
	h.m.status = "Writing · Esc cancels"
	h.m.Update(streamMsg{kind: "text", text: "Hello from Mr. Code"})
	blocks := h.nod.waitSent("blocks", b0+1)
	last := blocks[len(blocks)-1]["blocks"].([]any)
	top := last[len(last)-1].(map[string]any)
	if top["kind"] != "assistant" || top["body"] != "Hello from Mr. Code" || top["streaming"] != true {
		t.Fatalf("streaming block = %v", top)
	}
	statuses := h.nod.waitSent("status", s0+1)
	st := statuses[len(statuses)-1]
	if st["busy"] != true || st["status"] != "Writing · Esc cancels" {
		t.Fatalf("status = %v", st)
	}

	// ANSI is stripped from block text (the next Update mirrors the change).
	h.m.addBlock("notice", "Notice", "\x1b[31mred text\x1b[0m")
	h.m.Update(tea.BlurMsg{})
	blocks = h.nod.waitSent("blocks", b0+2)
	all := blocks[len(blocks)-1]["blocks"].([]any)
	b := all[len(all)-1].(map[string]any)
	if strings.Contains(b["body"].(string), "\x1b") || b["body"] != "red text" {
		t.Fatalf("ANSI not stripped: %q", b["body"])
	}

	// The snapshot is capped: last 200 blocks, 8 KB per body.
	for i := 0; i < 210; i++ {
		h.m.blocks = append(h.m.blocks, transcriptBlock{kind: "assistant", title: "Mr. Code", body: strings.Repeat("x", 9000)})
	}
	h.m.Update(tea.BlurMsg{})
	blocks = h.nod.waitSent("blocks", b0+3)
	got := blocks[len(blocks)-1]["blocks"].([]any)
	if len(got) != 200 {
		t.Fatalf("mirrored %d blocks, want 200", len(got))
	}
	body := got[len(got)-1].(map[string]any)["body"].(string)
	if len(body) != 8<<10 {
		t.Fatalf("mirrored body length = %d, want 8192", len(body))
	}

	// Nothing changed: no new lines are sent.
	nBlocks := len(h.nod.sent("blocks"))
	nStatus := len(h.nod.sent("status"))
	h.m.Update(tea.BlurMsg{})
	time.Sleep(50 * time.Millisecond)
	if len(h.nod.sent("blocks")) != nBlocks || len(h.nod.sent("status")) != nStatus {
		t.Fatalf("lines resent without a change: blocks %d->%d status %d->%d", nBlocks, len(h.nod.sent("blocks")), nStatus, len(h.nod.sent("status")))
	}
}

func TestRemoteMirrorsTaskAndBoard(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	s0 := h.nod.settled("status")
	h.m.blueprintLocked = true
	h.m.board = taskBoard{
		Total:    3,
		Built:    2,
		NextID:   "3",
		NextName: "Build pairing",
		Pending:  true,
		Rows: []taskRow{
			{ID: "1", Name: "Daemon", State: "built"},
			{ID: "2", Name: "Bridge", State: "built"},
			{ID: "3", Name: "Build pairing", State: "open"},
		},
	}
	h.m.Update(streamMsg{kind: "result"})
	statuses := h.nod.waitSent("status", s0+1)
	st := statuses[len(statuses)-1]
	task := st["task"].(map[string]any)
	if task["n"].(float64) != 3 || task["title"] != "Build pairing" || task["total"].(float64) != 3 {
		t.Fatalf("task = %v, want 3 Build pairing of 3", task)
	}
}

// --- the daemon's lines reach Update ----------------------------------------

func TestRemoteLinesDispatchThroughUpdate(t *testing.T) {
	h := connectRemote(t, linkFor(t, testLinkReply))
	answer := make(chan bool, 1)
	h.m.Update(approvalMsg{prompt: "run command\nCommand: go test", answer: answer, tool: "run command"})
	id := h.nod.waitSent("ask", 1)[0]["id"].(string)

	// The daemon sends answer; readLoop delivers remoteAnswerMsg; Update handles it.
	h.nod.push(`{"type":"answer","id":"` + id + `","value":"allow"}`)
	h.drain(300 * time.Millisecond)
	select {
	case got := <-answer:
		if !got {
			t.Fatal("answer channel got false")
		}
	default:
		t.Fatal("answer line from the daemon did not reach the pending card")
	}
	if h.m.pending != nil {
		t.Fatal("pending not cleared by the daemon's answer line")
	}

	// The daemon sends message; Update holds it while nothing is pending and
	// runs it through queueEnter.
	h.nod.push(`{"type":"message","text":"hello from the phone"}`)
	h.drain(300 * time.Millisecond)
	reached := len(h.m.queued) > 0 && h.m.queued[0] == "hello from the phone"
	for _, b := range h.m.blocks {
		reached = reached || (b.kind == "user" && b.body == "hello from the phone")
	}
	// With no model connected it goes back to the phone's box.
	reached = reached || h.m.phoneBack.Text == "hello from the phone"
	if !reached {
		t.Fatal("message line from the daemon did not reach the window")
	}
}

func TestRemoteAfterUpdateIdleWithoutNodDoesNothing(t *testing.T) {
	// A plain model with no remote at all: Update must not panic or add
	// blocks from the mirror hook.
	m := testModel()
	m.Update(streamMsg{kind: "result"})
	if m.remote != nil {
		t.Fatal("a plain model grew a remote")
	}
	// A model with a remote value but no connection stays silent too.
	m.remote = &remote{m: &m, linkCh: make(chan remoteLink, 1)}
	before := len(m.blocks)
	m.Update(streamMsg{kind: "text", text: "x"})
	if len(m.blocks) == before {
		t.Fatal("the stream text did not add a block")
	}
	for _, b := range m.blocks {
		if b.title == "From your phone" || strings.HasPrefix(b.body, "Nod is off") {
			t.Fatalf("idle remote hook wrote a block: %+v", b)
		}
	}
}

func TestRemoteRejoinsByItselfAfterTheLinkDrops(t *testing.T) {
	prev := remoteRejoinWaits
	remoteRejoinWaits = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { remoteRejoinWaits = prev })
	h := connectRemote(t, linkFor(t, `{"type":"link","url":"https://m.ts.net","code":"123456","expiresIn":600,"mode":"ready"}`))
	h.nod.waitSent("hello", 1)
	// An approval waits when the link drops.
	h.m.Update(approvalMsg{prompt: "run command\nCommand: go test ./...", answer: make(chan bool, 1), tool: "run command", rules: []string{"go test"}})
	h.nod.waitSent("ask", 1)
	before := len(h.m.blocks)

	// The daemon drops the window (a newer one took over, say).
	h.nod.mu.Lock()
	h.nod.conn.Close()
	h.nod.mu.Unlock()
	select {
	case msg := <-h.inbox:
		if _, ok := msg.(remoteClosedMsg); !ok {
			t.Fatalf("first message after the drop = %T", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the drop was not noticed")
	}
	cmd := h.m.remoteLost()
	if cmd == nil {
		t.Fatal("a wanted link was not joined again")
	}
	if len(h.m.blocks) != before {
		t.Fatalf("rejoining printed %q", lastBlock(h.m).body)
	}
	rejoin, ok := cmd().(remoteRejoinMsg)
	if !ok || rejoin.conn == nil {
		t.Fatalf("rejoin = %+v", rejoin)
	}
	blocksBefore := len(h.nod.sent("blocks"))
	h.deliver(rejoin) // through Update, as the program does
	h.nod.waitSent("hello", 2)
	// The chat and the waiting approval go to the phone again at once,
	// without a keypress.
	h.nod.waitSent("blocks", blocksBefore+1)
	h.nod.waitSent("ask", 2)
	if !h.remote.connected() || len(h.m.blocks) != before {
		t.Fatalf("after rejoin: connected=%v, new blocks=%d", h.remote.connected(), len(h.m.blocks)-before)
	}

	// When every try fails, Nod says it is off, once.
	h.remote.close()
	for i := 0; i < len(remoteRejoinWaits); i++ {
		h.m.remoteRejoined(remoteRejoinMsg{reason: "nod did not start"})
	}
	if b := lastBlock(h.m); !strings.Contains(b.body, "Nod is off (nod did not start)") || h.remote.wanted {
		t.Fatalf("after failed tries: wanted=%v last=%q", h.remote.wanted, b.body)
	}
}

func TestRemoteOffDoesNotRejoin(t *testing.T) {
	h := connectRemote(t, linkFor(t, `{"type":"link","url":"https://m.ts.net","code":"123456","expiresIn":600,"mode":"ready"}`))
	h.m.handleRemote("/remote-control off")
	if cmd := h.m.remoteLost(); cmd != nil {
		t.Fatal("a link turned off was joined again")
	}
}

// /remote-control typed while Mr. Code is working runs at once beside the
// work: the turn is not stopped, nothing is queued for the model, and the
// phone card shows.
func TestRemoteControlDuringWorkKeepsTheWorkGoing(t *testing.T) {
	nod := newFakeNod(t, linkFor(t, testLinkReply))
	t.Setenv("NOD_DIR", nod.dir)
	h := &remoteHarness{m: newBridgeModel(t), nod: nod, inbox: make(chan tea.Msg, 64)}
	h.remote = &remote{m: h.m, linkCh: make(chan remoteLink, 1)}
	h.remote.onMsg = func(msg tea.Msg) {
		select {
		case h.inbox <- msg:
		default:
		}
	}
	h.m.remote = h.remote
	stopped := false
	h.m.busy = true
	h.m.cancelTurn = func() { stopped = true }
	h.m.input.SetValue("/remote-control")
	_, cmd := h.m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("/remote-control during work started nothing")
	}
	if h.remote.connected() {
		t.Fatal("the link was dialed in the screen's loop, not beside the work")
	}
	h.run(cmd)
	if stopped || !h.m.busy {
		t.Fatalf("the work was interrupted: stopped=%v busy=%v", stopped, h.m.busy)
	}
	if len(h.m.waiting) != 0 {
		t.Fatalf("the command was queued for the model: %v", h.m.waiting)
	}
	if _, ok := findBlock(h.m, "Nod · phone remote is on"); !ok {
		t.Fatalf("no phone card: %v", h.m.blocks)
	}
}

// A window that moved into a project with the phone link on rejoins it from
// the new project, so the phone lists it under the project's own name.
func TestOpenedProjectRejoinsThePhone(t *testing.T) {
	nod := newFakeNod(t, linkFor(t, testLinkReply))
	t.Setenv("NOD_DIR", nod.dir)
	m := newBridgeModel(t)
	m.rejoinPhone = true
	cmds, _ := m.Init()().(tea.BatchMsg)
	if m.rejoinPhone || m.remote == nil {
		t.Fatalf("rejoinPhone=%v remote=%v, want the link started once", m.rejoinPhone, m.remote)
	}
	started := false
	for _, cmd := range cmds[len(cmds)-1:] { // the phone's comes last
		msg, ok := cmd().(remoteStartedMsg)
		if started = ok; ok {
			m.Update(msg)
		}
	}
	if !started {
		t.Fatal("the link was not started")
	}
	nod.waitSent("hello", 1)
	plain := newBridgeModel(t)
	plain.Init()
	if plain.remote != nil {
		t.Fatal("a window that never had the link joined it by itself")
	}
}

// The phone gets the runs of steps the terminal folds, as one line each, and
// what each step did: the command, or Main's words to the Coder.
func TestThePhoneFoldsStepsAndShowsWhatEachDid(t *testing.T) {
	m := testModel()
	at := time.Now()
	m.blocks = []transcriptBlock{
		{kind: "user", body: "Fix it.", at: at},
		{kind: "tool", title: "Read a.go", toolName: "read_file", toolState: "Done", at: at},
		{kind: "tool", title: "Search Total(", toolName: "search_files", toolState: "Done", detail: "query: Total(", at: at},
		{kind: "tool", title: "Coder · task 1", toolName: "delegate_task", toolState: "Done", actor: "Coder · qwen", detail: "Write corrected to a.txt.", at: at},
		{kind: "tool", title: "Run go test", toolName: "run_command", toolState: "Done", detail: "$ go test ./...", body: "one\ntwo\nthree\nfour\n(exit 0)", at: at},
		{kind: "assistant", title: "Mr. Code", body: "Done.", at: at},
	}
	got := m.remoteBlocksPayload().Blocks
	if got[1].GroupSize != 3 || !strings.Contains(got[1].Group, "1 read") || strings.Contains(got[1].Group, "Ctrl+O") {
		t.Fatalf("fold: %q size %d", got[1].Group, got[1].GroupSize)
	}
	if got[2].Group != "" || got[2].Detail != "query: Total(" || got[3].Detail != "Coder · qwen\nWrite corrected to a.txt." {
		t.Fatalf("details: %q %q", got[2].Detail, got[3].Detail)
	}
	if got[4].Group != "" || got[4].Detail != "$ go test ./..." || got[4].Fold != "two\nthree\nfour" {
		t.Fatalf("a command keeps its last lines: %q %q", got[4].Detail, got[4].Fold)
	}
}

// While he works, a chat that is slow to send waits for its turn, and the end
// of the work sends what is left.
func TestThePhoneIsNotSentEachWord(t *testing.T) {
	h := connectRemote(t, map[string]any{"type": "link", "url": "https://mac.tail.ts.net", "code": "123456", "paired": true, "mode": "ready"})
	h.m.remoteAfterUpdate()
	h.nod.waitSent("blocks", 1)
	n := h.nod.settled("blocks")
	h.m.busy, h.remote.sent = true, pace{at: time.Now(), cost: time.Hour}
	h.m.addBlock("assistant", "Mr. Code", "new words")
	h.m.remoteAfterUpdate()
	if got := h.nod.settled("blocks"); got != n {
		t.Fatalf("sent %d times at once", got-n)
	}
	h.m.busy = false
	h.m.remoteAfterUpdate()
	h.nod.waitSent("blocks", n+1)
}

// Turning it off says so to the phone.
func TestThePhoneHearsThatItIsOff(t *testing.T) {
	h := connectRemote(t, map[string]any{"type": "link", "url": "https://mac.tail.ts.net", "code": "123456", "paired": true, "mode": "ready"})
	h.m.handleRemote("/remote-control off")
	h.nod.waitSent("off", 1)
}
