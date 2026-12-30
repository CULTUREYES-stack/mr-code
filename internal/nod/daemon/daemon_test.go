package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/CULTUREYES-stack/mr-code/internal/nod/tailscale"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// shortTempDir makes a temp folder with a short path: macOS caps unix socket
// paths at about 104 bytes and /var/folders/... is too long for the test
// names used here. The folder is removed when the test ends.
func shortTempDir(t *testing.T) string {
	t.Helper()
	// macOS caps unix socket paths at about 104 bytes, so /tmp with a short
	// prefix is used there; Windows has no such cap and no /tmp.
	base := ""
	if runtime.GOOS != "windows" {
		base = "/tmp"
	}
	dir, err := os.MkdirTemp(base, "nod-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// startTestDaemon starts a real daemon in a fresh temp folder on a free
// loopback port. Options passed in are honoured (Dir and Port are always
// overridden). The daemon is closed when the test ends.
func startTestDaemon(t *testing.T, opt *Options) *Daemon {
	t.Helper()
	dir := shortTempDir(t)
	o := Options{}
	if opt != nil {
		o = *opt
	}
	o.Dir = dir
	// A spare loopback port, never the real 8790 a running phone link uses.
	o.Port = freePort(t)
	// No test may reach the computer's real Tailscale.
	t.Setenv(tailscale.BinEnv, "")
	d, err := Start(o)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return d
}

// fakeBridge is a real bridge-protocol client speaking the NDJSON bridge
// protocol, standing in for Mr. Code. It dials the daemon's transport (the
// unix socket, or loopback TCP with the bridge.json token on Windows without
// AF_UNIX) and sends the token on its first line when there is one.
type fakeBridge struct {
	t      *testing.T
	conn   net.Conn
	token  string
	sent   bool
	lines  chan bridgeMsg
	closed chan struct{}
	once   sync.Once
}

// dialBridge connects to the daemon's bridge transport and starts reading
// replies.
func dialBridge(t *testing.T, d *Daemon) *fakeBridge {
	t.Helper()
	conn, token, err := DialBridge(d.Dir())
	if err != nil {
		t.Fatalf("dial %s: %v", d.SocketPath(), err)
	}
	fb := &fakeBridge{
		t:      t,
		conn:   conn,
		token:  token,
		lines:  make(chan bridgeMsg, 64),
		closed: make(chan struct{}),
	}
	go func() {
		defer close(fb.closed)
		sc := bufio.NewScanner(conn)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var msg bridgeMsg
			if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
				continue
			}
			fb.lines <- msg
		}
	}()
	t.Cleanup(func() { fb.close() })
	return fb
}

// bridgeWriter writes NDJSON lines like cmd/mrcode's bridge does, adding the
// transport token to the first line when the transport has one (loopback TCP
// on Windows without AF_UNIX).
type bridgeWriter struct {
	c     net.Conn
	token string
	sent  bool
}

func (w *bridgeWriter) write(line string) error {
	if w.token != "" && !w.sent {
		w.sent = true
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil {
			m["token"] = w.token
			if data, err := json.Marshal(m); err == nil {
				line = string(data)
			}
		}
	}
	_, err := w.c.Write([]byte(line + "\n"))
	return err
}

func (fb *fakeBridge) attach(v any) map[string]any {
	if fb.token == "" || fb.sent {
		return nil
	}
	fb.sent = true
	if m, ok := v.(map[string]any); ok {
		m["token"] = fb.token
		return m
	}
	return nil
}

func (fb *fakeBridge) send(v any) {
	fb.t.Helper()
	if m := fb.attach(v); m != nil {
		v = m
	}
	data, err := json.Marshal(v)
	if err != nil {
		fb.t.Fatalf("marshal %v: %v", v, err)
	}
	if _, err := fb.conn.Write(append(data, '\n')); err != nil {
		fb.t.Fatalf("bridge write: %v", err)
	}
}

// next waits for the next line from the daemon.
func (fb *fakeBridge) next(timeout time.Duration) (bridgeMsg, bool) {
	fb.t.Helper()
	select {
	case m := <-fb.lines:
		return m, true
	case <-time.After(timeout):
		return bridgeMsg{}, false
	}
}

// expect waits for a line of the given type, skipping others.
func (fb *fakeBridge) expect(typ string, timeout time.Duration) bridgeMsg {
	fb.t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case m := <-fb.lines:
			if m.Type == typ {
				return m
			}
		case <-deadline:
			fb.t.Fatalf("timed out waiting for bridge line type %q", typ)
		}
	}
}

func (fb *fakeBridge) close() {
	fb.once.Do(func() {
		fb.conn.Close()
		<-fb.closed
	})
}

// phoneWS is a connected phone WebSocket with helpers to read snapshots.
type phoneWS struct {
	t    *testing.T
	conn *websocket.Conn
}

func dialPhone(t *testing.T, srv *httptest.Server, token string) *phoneWS {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, srv.URL+"/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Cookie": {CookieName + "=" + token}},
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("WS dial: %v (status %d)", err, status)
	}
	c.SetReadLimit(8 << 20) // a capped transcript snapshot can exceed the 32 KB dial default
	p := &phoneWS{t: t, conn: c}
	t.Cleanup(func() { c.CloseNow() })
	return p
}

func (p *phoneWS) read(timeout time.Duration) (Snapshot, bool) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var snap Snapshot
	if err := wsjson.Read(ctx, p.conn, &snap); err != nil {
		return Snapshot{}, false
	}
	return snap, true
}

// waitFor reads snapshots until cond holds or the timeout passes.
func (p *phoneWS) waitFor(what string, timeout time.Duration, cond func(Snapshot) bool) Snapshot {
	p.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			p.t.Fatalf("timed out waiting for snapshot: %s", what)
		}
		snap, ok := p.read(left)
		if !ok {
			p.t.Fatalf("WS closed while waiting for: %s", what)
		}
		if cond(snap) {
			return snap
		}
	}
}

// freePort is a loopback port nothing listens on right now.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("free port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// onlySession is the id of the one session on the link ("" when none).
func onlySession(t *testing.T, d *Daemon) string {
	t.Helper()
	return d.Snapshot().SessionID
}

// cookieClient returns an HTTP client that sends the given device token.
func cookieClient(token string) *http.Client {
	return &http.Client{Transport: cookieTransport{token: token}}
}

type cookieTransport struct{ token string }

func (c cookieTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	r2.AddCookie(&http.Cookie{Name: CookieName, Value: c.token})
	return http.DefaultTransport.RoundTrip(r2)
}

func postJSON(t *testing.T, client *http.Client, url, body string) (int, map[string]any) {
	t.Helper()
	resp, err := client.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func getJSON(t *testing.T, client *http.Client, url string) (int, map[string]any) {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// getRaw returns the response status and the body exactly as the daemon
// wrote it (so a test can assert a JSON key is truly absent, not zero).
func getRaw(t *testing.T, client *http.Client, url string) (int, string) {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	var buf strings.Builder
	if _, err := io.Copy(&buf, resp.Body); err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	return resp.StatusCode, buf.String()
}

func TestWSInitialSnapshotAndBridgeUpdates(t *testing.T) {
	d, srv, token, _ := pairedDaemon(t)
	phone := dialPhone(t, srv, token)

	// The first message is a full snapshot: paired, link not alive yet.
	first, ok := phone.read(3 * time.Second)
	if !ok {
		t.Fatalf("no initial snapshot on WS connect")
	}
	if !first.Paired || first.LinkAlive || first.Pill != "Phone link lost" {
		t.Fatalf("initial snapshot = paired:%v linkAlive:%v pill:%q, want true/false/Phone link lost",
			first.Paired, first.LinkAlive, first.Pill)
	}
	if first.Blocks == nil || len(first.Blocks) != 0 {
		t.Fatalf("initial blocks = %v, want empty array not null", first.Blocks)
	}

	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "agent-phone", "window": "1", "version": "0.4.0"})

	snap := phone.waitFor("hello applied", 3*time.Second, func(s Snapshot) bool {
		return s.LinkAlive && s.Project == "agent-phone"
	})
	if snap.Pill != "Ready" {
		t.Fatalf("pill after hello = %q, want Ready", snap.Pill)
	}

	bridge.send(map[string]any{"type": "status", "busy": true, "status": "Running tests…",
		"task": map[string]any{"n": 3, "title": "Build pairing", "total": 7}, "board": "2/7"})
	snap = phone.waitFor("status applied", 3*time.Second, func(s Snapshot) bool {
		return s.Busy && s.Status == "Running tests…"
	})
	if snap.Pill != "Working" {
		t.Fatalf("pill while running = %q, want Working", snap.Pill)
	}
	if snap.Project != "agent-phone" {
		t.Fatalf("status update wiped project: %q", snap.Project)
	}
	if snap.Task.N != 3 || snap.Task.Title != "Build pairing" || snap.Task.Total != 7 {
		t.Fatalf("task = %+v, want 3 Build pairing of 7", snap.Task)
	}

	// Mr. Code's header and footer facts reach the page as sent; when
	// they are too big to carry it shows none, not old ones.
	bridge.send(map[string]any{"type": "facts", "connection": map[string]any{"text": "Connected", "tone": "ok"}, "model": "test-model", "planWaiting": true})
	snap = phone.waitFor("facts applied", 3*time.Second, func(s Snapshot) bool { return len(s.Facts) > 0 })
	var facts struct {
		Connection struct{ Text, Tone string }
		Model      string
		PlanWait   bool `json:"planWaiting"`
	}
	if err := json.Unmarshal(snap.Facts, &facts); err != nil || facts.Connection.Tone != "ok" || facts.Model != "test-model" || !facts.PlanWait {
		t.Fatalf("facts = %s (%v)", snap.Facts, err)
	}
	bridge.send(map[string]any{"type": "facts", "model": strings.Repeat("x", maxFacts)})
	bridge.send(map[string]any{"type": "status", "busy": true, "status": "After the big line", "task": map[string]any{"n": 3, "title": "Build pairing", "total": 7}, "board": "2/7"})
	snap = phone.waitFor("status after a big line", 3*time.Second, func(s Snapshot) bool { return s.Status == "After the big line" })
	if len(snap.Facts) != 0 {
		t.Fatalf("old facts stayed: %d bytes", len(snap.Facts))
	}
	if !snap.Busy || snap.Task.N != 3 {
		t.Fatal("the facts wiped the status")
	}

	bridge.send(map[string]any{"type": "blocks", "blocks": []map[string]any{
		{"kind": "user", "title": "You", "body": "Create hello.txt"},
		{"kind": "assistant", "title": "Mr. Code", "body": "Working on it", "streaming": true},
		{"kind": "tool", "title": "Write file", "body": "hello.txt", "toolState": "running", "clock": "done at 14:32", "detail": "$ go test", "group": "Activity · 1 change", "groupSize": 1, "fold": "Is this safe?"},
	}})
	snap = phone.waitFor("blocks applied", 3*time.Second, func(s Snapshot) bool {
		return len(s.Blocks) == 3
	})
	if snap.Blocks[1].Kind != "assistant" || !snap.Blocks[1].Streaming || snap.Blocks[1].Body != "Working on it" {
		t.Fatalf("assistant block = %+v", snap.Blocks[1])
	}
	// Every field the window sends reaches the phone: the time, what a step
	// did, and the fold the terminal shows.
	if b := snap.Blocks[2]; b.Clock != "done at 14:32" || b.Detail != "$ go test" || b.Group != "Activity · 1 change" || b.GroupSize != 1 || b.Fold != "Is this safe?" {
		t.Fatalf("tool block lost fields: %+v", b)
	}
	if snap.Blocks[2].Kind != "tool" || snap.Blocks[2].ToolState != "running" || snap.Blocks[2].Title != "Write file" {
		t.Fatalf("tool block = %+v", snap.Blocks[2])
	}
	if snap.Task.N != 3 || snap.Status != "After the big line" {
		t.Fatalf("blocks update wiped status/task: %+v %q", snap.Task, snap.Status)
	}

	// A blocks snapshot is capped: last 200 blocks, 8 KB per body.
	big := strings.Repeat("x", 9000)
	blocks := make([]map[string]any, 0, 210)
	for i := 0; i < 210; i++ {
		blocks = append(blocks, map[string]any{"kind": "assistant", "body": fmt.Sprintf("%d:%s", i, big)})
	}
	bridge.send(map[string]any{"type": "blocks", "blocks": blocks})
	snap = phone.waitFor("capped blocks", 3*time.Second, func(s Snapshot) bool {
		return len(s.Blocks) == 200
	})
	if len(snap.Blocks[199].Body) != 8*1024 {
		t.Fatalf("capped body length = %d, want 8192", len(snap.Blocks[199].Body))
	}
	if !strings.HasPrefix(snap.Blocks[0].Body, "10:") {
		t.Fatalf("first kept block = %.8q, want block 10 (last 200)", snap.Blocks[0].Body)
	}

	// GET /api/session returns the same snapshot.
	status, out := getJSON(t, cookieClient(token), srv.URL+"/api/session")
	if status != http.StatusOK {
		t.Fatalf("GET /api/session = %d", status)
	}
	if out["project"] != "agent-phone" || out["pill"] != "Working" || out["linkAlive"] != true {
		t.Fatalf("session snapshot = %v", out)
	}
}

func TestBridgeAskAndPhoneAnswerFirstWins(t *testing.T) {
	d, srv, token, _ := pairedDaemon(t)
	phone := dialPhone(t, srv, token)
	phone.read(3 * time.Second) // initial

	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "agent-phone"})
	phone.waitFor("hello", 3*time.Second, func(s Snapshot) bool { return s.Project == "agent-phone" })

	bridge.send(map[string]any{
		"type":         "ask",
		"id":           "ask-1",
		"kind":         "approve",
		"title":        "Run a command",
		"question":     "Go ahead?",
		"prompt":       "run command\nCommand: go test ./...",
		"body":         []map[string]string{{"kind": "command", "text": "$ go test ./..."}},
		"where":        []string{"in agent-phone"},
		"options":      []map[string]string{{"label": "Yes, once", "value": "allow"}, {"label": "No, and tell Mr. Code what to do instead", "value": "decline"}},
		"highlighted":  "allow",
		"irreversible": false,
		"scope":        "project",
		"tag":          "can be undone",
		"tool":         "bash",
	})
	snap := phone.waitFor("ask visible", 3*time.Second, func(s Snapshot) bool { return s.Ask != nil })
	if snap.Ask.ID != "ask-1" || snap.Ask.Kind != "approve" || snap.Ask.Title != "Run a command" ||
		snap.Ask.Question != "Go ahead?" || snap.Ask.Prompt != "run command\nCommand: go test ./..." ||
		snap.Ask.Highlighted != "allow" || snap.Ask.Irreversible ||
		snap.Ask.Tag != "can be undone" || snap.Ask.Tool != "bash" {
		t.Fatalf("ask in snapshot = %+v", snap.Ask)
	}
	if len(snap.Ask.Options) != 2 || snap.Ask.Options[0].Label != "Yes, once" || snap.Ask.Options[0].Value != "allow" ||
		snap.Ask.Options[1].Value != "decline" {
		t.Fatalf("ask options = %+v", snap.Ask.Options)
	}
	if len(snap.Ask.Body) != 1 || snap.Ask.Body[0] != (AskLine{Kind: "command", Text: "$ go test ./..."}) {
		t.Fatalf("ask body = %+v, want one command line", snap.Ask.Body)
	}
	if len(snap.Ask.Where) != 1 || snap.Ask.Where[0] != "in agent-phone" {
		t.Fatalf("ask where = %+v, want [in agent-phone]", snap.Ask.Where)
	}
	// moreChoices is retired: the snapshot JSON never carries it.
	if _, raw := getRaw(t, cookieClient(token), srv.URL+"/api/session"); strings.Contains(raw, "moreChoices") {
		t.Fatalf("snapshot JSON still carries moreChoices: %s", raw)
	}

	client := cookieClient(token)
	status, out := postJSON(t, client, srv.URL+"/api/answer", `{"session":"`+onlySession(t, d)+`","id":"ask-1","value":"allow"}`)
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("first answer: status=%d body=%v, want 200 ok", status, out)
	}
	reply := bridge.expect("answer", 3*time.Second)
	if reply.ID != "ask-1" || reply.Value != "allow" {
		t.Fatalf("bridge got answer %+v, want id ask-1 value allow", reply)
	}

	// The pending ask is cleared and the phone sees it go.
	phone.waitFor("ask cleared", 3*time.Second, func(s Snapshot) bool { return s.Ask == nil })

	// Second answer loses: already_answered, and nothing more reaches the bridge.
	status, out = postJSON(t, client, srv.URL+"/api/answer", `{"session":"`+onlySession(t, d)+`","id":"ask-1","value":"decline"}`)
	if status != http.StatusConflict || out["error"] != "already_answered" {
		t.Fatalf("second answer: status=%d body=%v, want 409 already_answered", status, out)
	}
	if m, ok := bridge.next(200 * time.Millisecond); ok {
		t.Fatalf("bridge got unexpected line after second answer: %+v", m)
	}

	// Decline routes the decline value.
	bridge.send(map[string]any{
		"type": "ask", "id": "ask-2", "kind": "approve", "title": "Change a file",
		"question": "Go ahead?", "prompt": "write hello.txt", "irreversible": true,
		"options":     []map[string]string{{"label": "Yes, once", "value": "allow"}, {"label": "No, and tell Mr. Code what to do instead", "value": "decline"}},
		"highlighted": "decline", "tag": "⚠ cannot be undone",
	})
	phone.waitFor("ask-2 visible", 3*time.Second, func(s Snapshot) bool { return s.Ask != nil && s.Ask.ID == "ask-2" })
	status, out = postJSON(t, client, srv.URL+"/api/answer", `{"session":"`+onlySession(t, d)+`","id":"ask-2","value":"decline"}`)
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("decline answer: status=%d body=%v", status, out)
	}
	reply = bridge.expect("answer", 3*time.Second)
	if reply.ID != "ask-2" || reply.Value != "decline" {
		t.Fatalf("bridge got %+v, want ask-2 decline", reply)
	}

	// A wrong id while an ask is pending does not clear it.
	bridge.send(map[string]any{"type": "ask", "id": "ask-3", "kind": "approve", "title": "Run a command"})
	phone.waitFor("ask-3 visible", 3*time.Second, func(s Snapshot) bool { return s.Ask != nil && s.Ask.ID == "ask-3" })
	status, out = postJSON(t, client, srv.URL+"/api/answer", `{"session":"`+onlySession(t, d)+`","id":"other","value":"allow"}`)
	if status != http.StatusConflict || out["error"] != "already_answered" {
		t.Fatalf("wrong-id answer: status=%d body=%v, want 409 already_answered", status, out)
	}
	snap = d.Snapshot()
	if snap.Ask == nil || snap.Ask.ID != "ask-3" {
		t.Fatalf("wrong-id answer cleared the pending ask: %+v", snap.Ask)
	}

	// ask_closed clears the ask and the phone hears about it.
	bridge.send(map[string]any{"type": "ask_closed", "id": "ask-3", "why": "terminal"})
	phone.waitFor("ask_closed applied", 3*time.Second, func(s Snapshot) bool { return s.Ask == nil })
}

func TestBridgeQuestionAndSecret(t *testing.T) {
	d, srv, token, _ := pairedDaemon(t)
	phone := dialPhone(t, srv, token)
	phone.read(3 * time.Second)

	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "demo"})
	phone.waitFor("hello", 3*time.Second, func(s Snapshot) bool { return s.Project == "demo" })
	client := cookieClient(token)

	// A question with choices accepts a typed answer.
	bridge.send(map[string]any{
		"type": "ask", "id": "q-1", "kind": "question", "title": "Mr. Code asks",
		"question": "Which colour?",
		"options":  []map[string]string{{"label": "Blue", "value": "Blue"}, {"label": "Green", "value": "Green"}},
	})
	phone.waitFor("question visible", 3*time.Second, func(s Snapshot) bool { return s.Ask != nil && s.Ask.ID == "q-1" })
	status, out := postJSON(t, client, srv.URL+"/api/answer", `{"session":"`+onlySession(t, d)+`","id":"q-1","value":"Green"}`)
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("question answer: status=%d body=%v", status, out)
	}
	reply := bridge.expect("answer", 3*time.Second)
	if reply.ID != "q-1" || reply.Value != "Green" {
		t.Fatalf("bridge got %+v, want q-1 Green", reply)
	}

	// A secret ask carries the key's name and why text only, no options, no
	// body or where line, and accepts no answer.
	bridge.send(map[string]any{
		"type": "ask", "id": "s-1", "kind": "secret", "secret": "OPENAI_API_KEY", "phoneKey": true,
		"title":   "A key is needed · OPENAI_API_KEY",
		"prompt":  "Enter your API key",
		"body":    []map[string]string{{"kind": "text", "text": "should not reach the phone"}},
		"where":   []string{"should not reach the phone"},
		"options": []map[string]string{{"label": "should not reach the phone", "value": "allow"}},
	})
	snap := phone.waitFor("secret visible", 3*time.Second, func(s Snapshot) bool { return s.Ask != nil && s.Ask.ID == "s-1" })
	if snap.Ask.Kind != "secret" || snap.Ask.Secret != "OPENAI_API_KEY" ||
		snap.Ask.Title != "A key is needed · OPENAI_API_KEY" || snap.Ask.Prompt != "Enter your API key" ||
		len(snap.Ask.Options) != 0 || len(snap.Ask.Body) != 0 || len(snap.Ask.Where) != 0 {
		t.Fatalf("secret ask = %+v, want kind secret, key name, why text, no options/body/where", snap.Ask)
	}
	// The key typed on the phone goes to the window, which alone uses it.
	status, out = postJSON(t, client, srv.URL+"/api/answer", `{"session":"`+onlySession(t, d)+`","id":"s-1","value":"sk-phone-typed"}`)
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("key from the phone: status=%d body=%v, want 200 ok", status, out)
	}
	m, ok := bridge.next(time.Second)
	if !ok || m.Type != "answer" || m.ID != "s-1" || m.Value != "sk-phone-typed" {
		t.Fatalf("the window got %+v, want the key as the answer to s-1", m)
	}
	if d.Snapshot().Ask != nil {
		t.Fatalf("the key request is still open after the phone gave the key")
	}
}

// A card stays answerable for as long as the terminal waits on it.
func TestAnAskStaysWhileTheTerminalWaits(t *testing.T) {
	var ahead atomic.Int64
	d := startTestDaemon(t, &Options{Now: func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }})
	srv := httptest.NewServer(d.Handler(nil))
	t.Cleanup(srv.Close)

	// Pair through the real endpoint.
	code, _ := d.PairManager().Issue()
	resp, err := http.Post(srv.URL+"/api/pair", "application/json", strings.NewReader(`{"code":"`+code+`"}`))
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	resp.Body.Close()
	token := ""
	for _, c := range resp.Cookies() {
		if c.Name == CookieName {
			token = c.Value
		}
	}
	if token == "" {
		t.Fatalf("no cookie from pairing")
	}
	client := cookieClient(token)

	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "ask", "id": "old-1", "kind": "approve", "title": "Run a command", "question": "Go ahead?"})
	deadline := time.Now().Add(3 * time.Second)
	for d.Snapshot().Ask == nil {
		if time.Now().After(deadline) {
			t.Fatalf("ask never appeared")
		}
		time.Sleep(10 * time.Millisecond)
	}

	ahead.Store(int64(3 * time.Hour))
	status, out := postJSON(t, client, srv.URL+"/api/answer", `{"session":"`+onlySession(t, d)+`","id":"old-1","value":"allow"}`)
	if status != http.StatusOK {
		t.Fatalf("answered after hours: status=%d body=%v, want 200", status, out)
	}
	if got := bridge.expect("answer", 3*time.Second); got.ID != "old-1" || got.Value != "allow" {
		t.Fatalf("the terminal got %+v", got)
	}
}

func TestPhoneMessageRoutesToBridge(t *testing.T) {
	d, srv, token, _ := pairedDaemon(t)
	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "agent-phone"})
	// Wait until the hello is processed so the bridge is attached.
	deadline := time.Now().Add(3 * time.Second)
	for !d.Snapshot().LinkAlive {
		if time.Now().After(deadline) {
			t.Fatalf("bridge never attached")
		}
		time.Sleep(10 * time.Millisecond)
	}

	client := cookieClient(token)
	sid := onlySession(t, d)
	status, out := postJSON(t, client, srv.URL+"/api/message", `{"session":"`+sid+`","text":"check the mobile layout next"}`)
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("POST /api/message: status=%d body=%v", status, out)
	}
	msg := bridge.expect("message", 3*time.Second)
	if msg.Text != "check the mobile layout next" {
		t.Fatalf("bridge got message %+v, want text in the text field", msg)
	}

	// Empty text is refused and never reaches the bridge.
	status, _ = postJSON(t, client, srv.URL+"/api/message", `{"session":"`+sid+`","text":"   "}`)
	if status != http.StatusBadRequest {
		t.Fatalf("empty message status = %d, want 400", status)
	}
	if m, ok := bridge.next(150 * time.Millisecond); ok {
		t.Fatalf("empty message reached the bridge: %+v", m)
	}

	// With no bridge, a message reports link down.
	bridge.close()
	deadline = time.Now().Add(3 * time.Second)
	for d.Snapshot().LinkAlive {
		if time.Now().After(deadline) {
			t.Fatalf("bridge drop never noticed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	status, out = postJSON(t, client, srv.URL+"/api/message", `{"session":"`+sid+`","text":"hello?"}`)
	if status != http.StatusConflict || out["error"] != "link_down" {
		t.Fatalf("message to a closed window: status=%d body=%v, want 409 link_down", status, out)
	}

	// A message that names no session is refused, never sent to some window.
	status, _ = postJSON(t, client, srv.URL+"/api/message", `{"text":"hello?"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("message without a session = %d, want 400", status)
	}
}

func TestBridgeDropClearsAskAndBroadcastsLinkLost(t *testing.T) {
	d, srv, token, _ := pairedDaemon(t)
	phone := dialPhone(t, srv, token)
	phone.read(3 * time.Second)

	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "agent-phone"})
	bridge.send(map[string]any{"type": "status", "busy": true, "status": "Waiting for your approval"})
	bridge.send(map[string]any{"type": "ask", "id": "ask-1", "kind": "approve", "title": "Run a command", "question": "Go ahead?"})
	snap := phone.waitFor("waiting with ask", 3*time.Second, func(s Snapshot) bool {
		return s.Ask != nil && s.Pill == "Waiting for you"
	})
	sid := snap.SessionID
	if !snap.LinkAlive {
		t.Fatalf("linkAlive = false while bridge connected")
	}

	// Drop the bridge: session and pending ask clear (fail closed).
	bridge.close()
	snap = phone.waitFor("link lost", 3*time.Second, func(s Snapshot) bool { return !s.LinkAlive })
	if snap.Pill != "Phone link lost" {
		t.Fatalf("pill after drop = %q, want Phone link lost", snap.Pill)
	}
	if snap.Ask != nil || len(snap.Blocks) != 0 || snap.Project != "" || snap.Busy || snap.Status != "" {
		t.Fatalf("session not cleared on drop: %+v", snap)
	}
	if !snap.Paired {
		t.Fatalf("pairing was cleared by a bridge drop")
	}

	// Answering the vanished ask finds the window gone: link down.
	status, out := postJSON(t, cookieClient(token), srv.URL+"/api/answer", `{"session":"`+sid+`","id":"ask-1","value":"allow"}`)
	if status != http.StatusConflict || out["error"] != "link_down" {
		t.Fatalf("answer after drop: status=%d body=%v", status, out)
	}

	// Two windows are on the link at once; the same window connecting
	// again replaces only its own old connection.
	b2 := dialBridge(t, d)
	b2.send(map[string]any{"type": "hello", "project": "second", "window": "200"})
	phone.waitFor("window 200", 3*time.Second, func(s Snapshot) bool { return len(s.Sessions) == 1 })
	b3 := dialBridge(t, d)
	b3.send(map[string]any{"type": "hello", "project": "third", "window": "300"})
	both := phone.waitFor("two windows", 3*time.Second, func(s Snapshot) bool { return len(s.Sessions) == 2 })
	if both.SessionID != "" {
		t.Fatalf("with two windows and none chosen, snapshot picked %q", both.SessionID)
	}
	if both.Sessions[0].Project != "second" || both.Sessions[1].Project != "third" {
		t.Fatalf("session list = %+v, want second then third", both.Sessions)
	}
	b3.send(map[string]any{"type": "ask", "id": "q3", "kind": "approve", "title": "Run", "question": "Go?"})
	deadline := time.Now().Add(3 * time.Second)
	for {
		third := d.SnapshotFor("w300")
		if third.Ask != nil && third.Project == "third" {
			if d.SnapshotFor("w200").Ask != nil {
				t.Fatalf("the ask of window 300 shows on window 200")
			}
			list := third.Sessions
			if list[0].Waiting || !list[1].Waiting {
				t.Fatalf("waiting marks = %+v, want only window 300", list)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ask of window 300 never arrived")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// An answer for window 200 cannot take window 300's ask.
	client := cookieClient(token)
	status, out = postJSON(t, client, srv.URL+"/api/answer", `{"session":"w200","id":"q3","value":"allow"}`)
	if status != http.StatusConflict || out["error"] != "already_answered" {
		t.Fatalf("cross-window answer: status=%d body=%v", status, out)
	}
	if status, out = postJSON(t, client, srv.URL+"/api/answer", `{"session":"w300","id":"q3","value":"allow"}`); status != http.StatusOK {
		t.Fatalf("answer for window 300: status=%d body=%v", status, out)
	}
	if msg := b3.expect("answer", 3*time.Second); msg.ID != "q3" || msg.Value != "allow" {
		t.Fatalf("window 300 got %+v", msg)
	}
	if m, ok := b2.next(150 * time.Millisecond); ok {
		t.Fatalf("window 200 got %+v", m)
	}
	// Window 300 reconnects: its old connection closes, window 200 stays.
	b4 := dialBridge(t, d)
	b4.send(map[string]any{"type": "hello", "project": "third", "window": "300"})
	select {
	case <-b3.closed:
	case <-time.After(3 * time.Second):
		t.Fatalf("the old connection of window 300 was not closed")
	}
	if got := len(d.Snapshot().Sessions); got != 2 {
		t.Fatalf("sessions after reconnect = %d, want 2", got)
	}
	// Window 200 closes: only window 300 is left, and it is chosen.
	b2.close()
	phone.waitFor("one window left", 3*time.Second, func(s Snapshot) bool {
		return len(s.Sessions) == 1 && s.SessionID == "w300"
	})
}

func TestUnlinkDeletesHashAndBroadcasts(t *testing.T) {
	d, srv, token, _ := pairedDaemon(t)
	phone := dialPhone(t, srv, token)
	phone.read(3 * time.Second)

	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "agent-phone"})
	phone.waitFor("hello", 3*time.Second, func(s Snapshot) bool { return s.Project == "agent-phone" })
	client := cookieClient(token)

	// Unlink over HTTP (also exercised over the socket below).
	status, out := postJSON(t, client, srv.URL+"/api/unlink", `{}`)
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("POST /api/unlink: status=%d body=%v", status, out)
	}
	if d.Store().Paired() {
		t.Fatalf("still paired after unlink")
	}
	if len(d.Store().state.Devices) != 0 {
		t.Fatalf("token hash still in state after unlink")
	}
	var st State
	raw, err := os.ReadFile(d.Store().StatePath())
	if err != nil {
		t.Fatalf("read state.json: %v", err)
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("state.json: %v", err)
	}
	if st.TokenHash != "" || len(st.Devices) != 0 {
		t.Fatalf("state.json still holds a phone after unlink: %+v", st)
	}
	// The phone's own unlink forgets that phone only: the window stays on
	// the link for the other phones.
	if !d.Snapshot().LinkAlive {
		t.Fatalf("window left the link after one phone unlinked")
	}
	// The phone's next request gets 401.
	status, out = getJSON(t, client, srv.URL+"/api/session")
	if status != http.StatusUnauthorized || out["error"] != "unauthorized" {
		t.Fatalf("GET /api/session after unlink: status=%d body=%v, want 401 unauthorized", status, out)
	}
	// And the phone WebSocket is closed / sees paired=false.
	snap, ok := phone.read(3 * time.Second)
	if ok && snap.Paired {
		t.Fatalf("phone still sees paired=true after unlink")
	}
}

func TestUnlinkOverSocket(t *testing.T) {
	d, srv, token, _ := pairedDaemon(t)
	client := cookieClient(token)
	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "agent-phone"})
	deadline := time.Now().Add(3 * time.Second)
	for !d.Snapshot().LinkAlive {
		if time.Now().After(deadline) {
			t.Fatalf("bridge never attached")
		}
		time.Sleep(10 * time.Millisecond)
	}
	bridge.send(map[string]any{"type": "unlink"})
	deadline = time.Now().Add(3 * time.Second)
	for d.Store().Paired() {
		if time.Now().After(deadline) {
			t.Fatalf("unlink over socket did not clear pairing")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if msg := bridge.expect("unlinked", 3*time.Second); msg.Type != "unlinked" {
		t.Fatalf("bridge got %+v, want unlinked", msg)
	}
	status, _ := getJSON(t, client, srv.URL+"/api/session")
	if status != http.StatusUnauthorized {
		t.Fatalf("session after socket unlink = %d, want 401", status)
	}
}

func TestEnsureLinkRawReply(t *testing.T) {
	d := startTestDaemon(t, &Options{})
	srv := httptest.NewServer(d.Handler(nil))
	t.Cleanup(srv.Close)
	if err := d.Store().SetPublicURL("https://machine.example.com"); err != nil {
		t.Fatalf("SetPublicURL: %v", err)
	}

	// Raw bridge client to read the exact link reply JSON.
	conn, bt, err := DialBridge(d.Dir())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if err := (&bridgeWriter{c: conn, token: bt}).write(`{"type":"ensure-link"}`); err != nil {
		t.Fatalf("write: %v", err)
	}
	sc := bufio.NewScanner(conn)
	if !sc.Scan() {
		t.Fatalf("no link reply: %v", sc.Err())
	}
	var link struct {
		Type      string `json:"type"`
		URL       string `json:"url"`
		Code      string `json:"code"`
		ExpiresIn int    `json:"expiresIn"`
		Paired    bool   `json:"paired"`
		Mode      string `json:"mode"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(sc.Bytes(), &link); err != nil {
		t.Fatalf("link reply %q: %v", sc.Text(), err)
	}
	if link.Type != "link" {
		t.Fatalf("type = %q, want link", link.Type)
	}
	if link.URL != "https://machine.example.com" {
		t.Fatalf("url = %q, want config public_url", link.URL)
	}
	if link.Paired {
		t.Fatalf("paired = true, want false")
	}
	if link.ExpiresIn != 600 {
		t.Fatalf("expiresIn = %d, want 600", link.ExpiresIn)
	}
	if link.Mode != "ready" {
		t.Fatalf("mode = %q, want ready (a saved public_url, no Tailscale here)", link.Mode)
	}
	if link.Reason != "" {
		t.Fatalf("reason = %q, want empty when ready", link.Reason)
	}
	if len(link.Code) != 6 {
		t.Fatalf("code = %q, want 6 digits", link.Code)
	}

	// The code from ensure-link pairs a phone through the real endpoint.
	body, _ := json.Marshal(map[string]string{"code": link.Code})
	resp, err := http.Post(srv.URL+"/api/pair", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pair with ensure-link code = %d, want 200", resp.StatusCode)
	}

	// Asking again while paired returns paired=true and no new code.
	if _, err := conn.Write([]byte(`{"type":"ensure-link"}` + "\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if !sc.Scan() {
		t.Fatalf("no second link reply")
	}
	if err := json.Unmarshal(sc.Bytes(), &link); err != nil {
		t.Fatalf("second link reply: %v", err)
	}
	if !link.Paired {
		t.Fatalf("second ensure-link paired = false, want true")
	}
	if link.Code == "" {
		t.Fatalf("second ensure-link gave no code while paired; one more phone could not pair")
	}
}

func TestPingLeavesTheWindowAlone(t *testing.T) {
	d := startTestDaemon(t, nil)
	if !PingSocket(d.SocketPath()) {
		t.Fatalf("PingSocket on a live daemon = false, want true")
	}
	if PingSocket(d.Dir() + "/missing.sock") {
		t.Fatalf("PingSocket on a missing socket = true, want false")
	}

	// A ping probe must not attach as the bridge or disturb a live bridge.
	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "agent-phone"})
	deadline := time.Now().Add(3 * time.Second)
	for d.Snapshot().Project != "agent-phone" {
		if time.Now().After(deadline) {
			t.Fatalf("bridge never attached")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !PingSocket(d.SocketPath()) {
		t.Fatalf("PingSocket with a live bridge = false, want true")
	}
	if snap := d.Snapshot(); !snap.LinkAlive || snap.Project != "agent-phone" {
		t.Fatalf("ping probe disturbed the live bridge: %+v", snap)
	}
}

func TestPillMapping(t *testing.T) {
	cases := []struct {
		status string
		busy   bool
		alive  bool
		want   string
	}{
		{"Ready", false, true, "Ready"},
		{"", false, true, "Ready"},
		{"", false, false, "Phone link lost"},
		{"Thinking…", true, false, "Phone link lost"},
		{"Waiting for your approval", true, true, "Waiting for you"},
		{"Waiting for your answer", true, true, "Waiting for you"},
		{"Waiting for model…", true, true, "Working"},
		{"Thinking…", true, true, "Working"},
		{"Writing main.go", true, true, "Working"},
		{"Running go test", false, true, "Working"},
		{"Working", false, true, "Working"},
		{"Reviewing diff", true, true, "Working"},
		{"Summarizing", true, true, "Working"},
		{"Ready", true, true, "Working"},
		{"Something else", false, true, "Ready"},
	}
	for _, c := range cases {
		if got := Pill(c.status, c.busy, c.alive); got != c.want {
			t.Errorf("Pill(%q, %v, %v) = %q, want %q", c.status, c.busy, c.alive, got, c.want)
		}
	}
}

func TestConcurrentSnapshotsRaceFree(t *testing.T) {
	d := startTestDaemon(t, nil)
	fb := dialBridge(t, d)
	write := func(v map[string]any) {
		line, _ := json.Marshal(v)
		if err := (&bridgeWriter{c: fb.conn, token: fb.token}).write(string(line)); err != nil {
			t.Error(err)
		}
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			write(map[string]any{"type": "blocks", "blocks": []map[string]any{{"kind": "assistant", "body": "x"}}})
			write(map[string]any{"type": "status", "busy": i%2 == 0, "status": "Working"})
			write(map[string]any{"type": "ask", "id": fmt.Sprintf("a%d", i), "kind": "approve", "title": "T"})
			write(map[string]any{"type": "ask_closed", "id": fmt.Sprintf("a%d", i)})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			_ = d.Snapshot()
			resp, err := http.Get("http://127.0.0.1:" + fmt.Sprint(d.Port()) + "/")
			if err != nil {
				t.Error(err)
				return
			}
			resp.Body.Close()
			_ = d.SubmitAnswer("", fmt.Sprintf("a%d", i/2), "allow", "")
		}
	}()
	wg.Wait()
	write(map[string]any{"type": "status", "status": "last"})
	for end := time.Now().Add(3 * time.Second); d.Snapshot().Status != "last" || d.Snapshot().Ask != nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("after it all: %+v", d.Snapshot())
		}
	}
}

// TestAskBodyAndWhereReachSnapshot: the phone receives the cleaned body
// lines and the where line exactly as Mr. Code sent them, in order, and the snapshot JSON never carries the retired moreChoices field.
func TestAskBodyAndWhereReachSnapshot(t *testing.T) {
	d, srv, token, _ := pairedDaemon(t)
	phone := dialPhone(t, srv, token)
	phone.read(3 * time.Second) // initial

	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "agent-phone"})
	phone.waitFor("hello", 3*time.Second, func(s Snapshot) bool { return s.Project == "agent-phone" })

	bridge.send(map[string]any{
		"type":         "ask",
		"id":           "ask-body",
		"kind":         "approve",
		"title":        "Change a file",
		"question":     "Go ahead?",
		"prompt":       "edit file\nPath: hello.txt\n+hello from nod",
		"body":         []map[string]string{{"kind": "command", "text": "$ go test ./..."}, {"kind": "path", "text": "✎ hello.txt"}, {"kind": "add", "text": "+hello from nod"}, {"kind": "del", "text": "-old"}, {"kind": "hunk", "text": "@@ -1 +1 @@"}, {"kind": "text", "text": "plain"}},
		"where":        []string{"in agent-phone", "touches hello.txt", "/undo takes it back"},
		"options":      []map[string]string{{"label": "Yes, once", "value": "allow"}, {"label": "Yes, and allow hello.txt for this session", "value": "session"}, {"label": "Yes, and always allow hello.txt in this project", "value": "always"}, {"label": "No, and tell Mr. Code what to do instead", "value": "decline"}},
		"highlighted":  "allow",
		"irreversible": false,
		"scope":        "hello.txt",
		"tag":          "can be undone",
		"tool":         "edit file",
	})
	snap := phone.waitFor("ask with body and where", 3*time.Second, func(s Snapshot) bool {
		return s.Ask != nil && s.Ask.ID == "ask-body"
	})
	wantBody := []AskLine{
		{Kind: "command", Text: "$ go test ./..."},
		{Kind: "path", Text: "✎ hello.txt"},
		{Kind: "add", Text: "+hello from nod"},
		{Kind: "del", Text: "-old"},
		{Kind: "hunk", Text: "@@ -1 +1 @@"},
		{Kind: "text", Text: "plain"},
	}
	if len(snap.Ask.Body) != len(wantBody) {
		t.Fatalf("body = %+v, want %+v", snap.Ask.Body, wantBody)
	}
	for i := range wantBody {
		if snap.Ask.Body[i] != wantBody[i] {
			t.Fatalf("body[%d] = %+v, want %+v", i, snap.Ask.Body[i], wantBody[i])
		}
	}
	wantWhere := []string{"in agent-phone", "touches hello.txt", "/undo takes it back"}
	if len(snap.Ask.Where) != len(wantWhere) {
		t.Fatalf("where = %+v, want %+v", snap.Ask.Where, wantWhere)
	}
	for i := range wantWhere {
		if snap.Ask.Where[i] != wantWhere[i] {
			t.Fatalf("where[%d] = %q, want %q", i, snap.Ask.Where[i], wantWhere[i])
		}
	}
	// All four options in the terminal's order with their values.
	wantOpts := []AskOption{
		{"Yes, once", "allow"},
		{"Yes, and allow hello.txt for this session", "session"},
		{"Yes, and always allow hello.txt in this project", "always"},
		{"No, and tell Mr. Code what to do instead", "decline"},
	}
	if len(snap.Ask.Options) != len(wantOpts) {
		t.Fatalf("options = %+v, want %+v", snap.Ask.Options, wantOpts)
	}
	for i := range wantOpts {
		if snap.Ask.Options[i] != wantOpts[i] {
			t.Fatalf("option %d = %+v, want %+v", i, snap.Ask.Options[i], wantOpts[i])
		}
	}
	if snap.Ask.Tag != "can be undone" || snap.Ask.Secret != "" {
		t.Fatalf("tag=%q secret=%q, want plain tag and no secret", snap.Ask.Tag, snap.Ask.Secret)
	}

	// The raw snapshot JSON (GET /api/session) carries the new fields and
	// never the retired moreChoices key.
	status, raw := getRaw(t, cookieClient(token), srv.URL+"/api/session")
	if status != http.StatusOK {
		t.Fatalf("GET /api/session = %d", status)
	}
	if strings.Contains(raw, "moreChoices") {
		t.Fatalf("snapshot JSON still carries moreChoices: %s", raw)
	}
	var decoded struct {
		Ask struct {
			Body   []AskLine   `json:"body"`
			Where  []string    `json:"where"`
			Secret string      `json:"secret"`
			Tag    string      `json:"tag"`
			Title  string      `json:"title"`
			Option []AskOption `json:"options"`
		} `json:"ask"`
	}
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("snapshot JSON: %v\n%s", err, raw)
	}
	if len(decoded.Ask.Body) != len(wantBody) || decoded.Ask.Body[0] != wantBody[0] || decoded.Ask.Body[2] != wantBody[2] {
		t.Fatalf("decoded body = %+v, want %+v", decoded.Ask.Body, wantBody)
	}
	if strings.Join(decoded.Ask.Where, "|") != strings.Join(wantWhere, "|") {
		t.Fatalf("decoded where = %+v, want %+v", decoded.Ask.Where, wantWhere)
	}
	if decoded.Ask.Tag != "can be undone" || decoded.Ask.Title != "Change a file" {
		t.Fatalf("decoded tag/title = %q / %q", decoded.Ask.Tag, decoded.Ask.Title)
	}
}

// TestAskSecretNameOnly: a secret ask carries the key's name and why text
// (never the value), and from a window that takes no key from the phone, any
// answer is refused with already_answered without reaching the bridge.
func TestAskSecretNameOnly(t *testing.T) {
	d, srv, token, _ := pairedDaemon(t)
	phone := dialPhone(t, srv, token)
	phone.read(3 * time.Second)

	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "agent-phone"})
	phone.waitFor("hello", 3*time.Second, func(s Snapshot) bool { return s.Project == "agent-phone" })

	bridge.send(map[string]any{
		"type":   "ask",
		"id":     "secret-1",
		"kind":   "secret",
		"secret": "OPENAI_API_KEY",
		"title":  "A key is needed · OPENAI_API_KEY",
		"prompt": "why text",
		// A bridge should never send these for a secret; if it does, they are
		// dropped and nothing reaches the phone as choices or body.
		"body":    []map[string]string{{"kind": "text", "text": "nope"}},
		"where":   []string{"nope"},
		"options": []map[string]string{{"label": "nope", "value": "allow"}},
	})
	snap := phone.waitFor("secret ask visible", 3*time.Second, func(s Snapshot) bool {
		return s.Ask != nil && s.Ask.ID == "secret-1"
	})
	if snap.Ask.Kind != "secret" || snap.Ask.Secret != "OPENAI_API_KEY" ||
		snap.Ask.Title != "A key is needed · OPENAI_API_KEY" || snap.Ask.Prompt != "why text" {
		t.Fatalf("secret ask = %+v, want kind secret, name OPENAI_API_KEY, title and why text as sent", snap.Ask)
	}
	if len(snap.Ask.Options) != 0 || len(snap.Ask.Body) != 0 || len(snap.Ask.Where) != 0 {
		t.Fatalf("secret ask carried options/body/where: %+v", snap.Ask)
	}

	// This window did not say it takes a key from the phone: refused, and
	// nothing reaches it.
	status, out := postJSON(t, cookieClient(token), srv.URL+"/api/answer", `{"session":"`+onlySession(t, d)+`","id":"secret-1","value":"sk-typed"}`)
	if status != http.StatusConflict || out["error"] != "already_answered" {
		t.Fatalf("key to a window that takes none from the phone: status=%d body=%v, want 409", status, out)
	}
	if m, ok := bridge.next(150 * time.Millisecond); ok {
		t.Fatalf("a key reached a window that takes none from the phone: %+v", m)
	}
	// A key request counts as waiting for the owner in the session list.
	if list := d.Snapshot().Sessions; len(list) != 1 || !list[0].Waiting {
		t.Fatalf("session list = %+v, want the window waiting", list)
	}
}

// TestSubmitAnswerForwardsSessionAndAlways: the phone's session and always
// choices reach the bridge verbatim as the answer value, exactly three JSON
// keys (type, id, value), and a typed question answer forwards unchanged.
func TestSubmitAnswerForwardsSessionAndAlways(t *testing.T) {
	d, srv, token, _ := pairedDaemon(t)
	client := cookieClient(token)

	// A raw bridge client so the test sees the exact JSON line.
	conn, bt, err := DialBridge(d.Dir())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	if err := (&bridgeWriter{c: conn, token: bt}).write(`{"type":"hello","project":"agent-phone"}`); err != nil {
		t.Fatalf("hello: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for !d.Snapshot().LinkAlive {
		if time.Now().After(deadline) {
			t.Fatalf("bridge never attached")
		}
		time.Sleep(10 * time.Millisecond)
	}
	readLine := func() map[string]any {
		t.Helper()
		conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		if !sc.Scan() {
			t.Fatalf("no bridge line: %v", sc.Err())
		}
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("bridge line %q: %v", sc.Text(), err)
		}
		return m
	}
	sendAsk := func(id, kind string) {
		t.Helper()
		line := `{"type":"ask","id":"` + id + `","kind":"` + kind + `","title":"T","question":"Go ahead?"}`
		if kind == "question" {
			line = `{"type":"ask","id":"` + id + `","kind":"question","title":"Mr. Code asks","question":"Which?"}`
		}
		if _, err := conn.Write([]byte(line + "\n")); err != nil {
			t.Fatalf("ask: %v", err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for {
			if snap := d.Snapshot(); snap.Ask != nil && snap.Ask.ID == id {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("ask %s never became pending", id)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	expectAnswer := func(id, value string) {
		t.Helper()
		m := readLine()
		if len(m) != 3 || m["type"] != "answer" || m["id"] != id || m["value"] != value {
			t.Fatalf("bridge line = %v, want exactly {type:answer, id:%s, value:%s}", m, id, value)
		}
	}

	for _, tc := range []struct{ id, value string }{
		{"a1", "session"},
		{"a2", "always"},
		{"a3", "allow"},
		{"a4", "decline"},
	} {
		sendAsk(tc.id, "approve")
		status, out := postJSON(t, client, srv.URL+"/api/answer", `{"session":"`+onlySession(t, d)+`","id":"`+tc.id+`","value":"`+tc.value+`"}`)
		if status != http.StatusOK || out["ok"] != true {
			t.Fatalf("answer %s=%s: status=%d body=%v, want 200 ok", tc.id, tc.value, status, out)
		}
		expectAnswer(tc.id, tc.value)
		if d.Snapshot().Ask != nil {
			t.Fatalf("ask %s stayed pending after the answer", tc.id)
		}
	}

	// A question's typed answer forwards unchanged as the value.
	sendAsk("q1", "question")
	status, out := postJSON(t, client, srv.URL+"/api/answer", `{"session":"`+onlySession(t, d)+`","id":"q1","value":"Option B"}`)
	if status != http.StatusOK || out["ok"] != true {
		t.Fatalf("question answer: status=%d body=%v, want 200 ok", status, out)
	}
	expectAnswer("q1", "Option B")
}

// TestAskWithoutBodyOrWhereHasNoKeys: an ask that sends no body, where or
// secret decodes cleanly and its snapshot JSON omits those keys (omitempty),
// with no nil-slice panic anywhere.
func TestAskWithoutBodyOrWhereHasNoKeys(t *testing.T) {
	d, srv, token, _ := pairedDaemon(t)
	client := cookieClient(token)

	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "agent-phone"})
	bridge.send(map[string]any{"type": "ask", "id": "plain-1", "kind": "approve", "title": "Run a command", "question": "Go ahead?"})
	deadline := time.Now().Add(3 * time.Second)
	for {
		if snap := d.Snapshot(); snap.Ask != nil && snap.Ask.ID == "plain-1" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("ask never appeared")
		}
		time.Sleep(10 * time.Millisecond)
	}
	snap := d.Snapshot()
	if len(snap.Ask.Body) != 0 || len(snap.Ask.Where) != 0 || snap.Ask.Secret != "" {
		t.Fatalf("ask with no body/where/secret = %+v", snap.Ask)
	}
	if snap.Ask.Options == nil || len(snap.Ask.Options) != 0 {
		t.Fatalf("options = %+v, want an empty array not nil", snap.Ask.Options)
	}

	status, raw := getRaw(t, client, srv.URL+"/api/session")
	if status != http.StatusOK {
		t.Fatalf("GET /api/session = %d", status)
	}
	var decoded struct {
		Ask map[string]any `json:"ask"`
	}
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("snapshot JSON does not decode: %v\n%s", err, raw)
	}
	for _, key := range []string{"body", "where", "secret", "moreChoices"} {
		if _, ok := decoded.Ask[key]; ok {
			t.Fatalf("snapshot ask JSON has %q when it should be omitted: %s", key, raw)
		}
	}
	if decoded.Ask["id"] != "plain-1" || decoded.Ask["title"] != "Run a command" {
		t.Fatalf("decoded ask = %v", decoded.Ask)
	}

	// A direct Ask with nil slices snapshots and encodes cleanly too.
	d.mu.Lock()
	for _, ss := range d.sessions {
		ss.ask = &Ask{ID: "nil-1", Kind: "approve"}
	}
	snap2 := d.snapshotForLocked("")
	d.mu.Unlock()
	if snap2.Ask == nil || snap2.Ask.Body != nil || snap2.Ask.Where != nil {
		t.Fatalf("nil-slice ask snapshot = %+v", snap2.Ask)
	}
	if _, err := json.Marshal(snap2); err != nil {
		t.Fatalf("nil-slice snapshot did not marshal: %v", err)
	}
}

// A screen the terminal shows (a list, the plan card) does not expire and
// stays after a tap: the window sends it again as it stands, or closes it.
func TestLastingAskStaysAndCarriesRows(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	d := startTestDaemon(t, &Options{Now: clock})
	srv := httptest.NewServer(d.Handler(nil))
	t.Cleanup(srv.Close)
	code, _ := d.PairManager().Issue()
	resp, err := http.Post(srv.URL+"/api/pair", "application/json", strings.NewReader(`{"code":"`+code+`"}`))
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	resp.Body.Close()
	token := ""
	for _, c := range resp.Cookies() {
		if c.Name == CookieName {
			token = c.Value
		}
	}
	client := cookieClient(token)

	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "p", "window": "7", "commands": []map[string]string{{"name": "status", "description": "Card"}}})
	bridge.send(map[string]any{"type": "ask", "id": "scr-1", "kind": "menu", "title": "Theme", "lasting": true,
		"rows":  []map[string]any{{"label": "Dark", "current": true}, {"label": "Light"}},
		"field": map[string]any{"placeholder": "Type to search", "send": "Search", "live": true}})
	deadline := time.Now().Add(3 * time.Second)
	for d.Snapshot().Ask == nil {
		if time.Now().After(deadline) {
			t.Fatalf("screen never appeared")
		}
		time.Sleep(10 * time.Millisecond)
	}
	snap := d.Snapshot()
	if a := snap.Ask; !a.Lasting || len(a.Rows) != 2 || a.Rows[0].Label != "Dark" || a.Field == nil || !a.Field.Live {
		t.Fatalf("screen = %+v", a)
	}
	if len(snap.Commands) != 1 || snap.Commands[0].Name != "status" {
		t.Fatalf("commands = %+v, want the window's commands", snap.Commands)
	}

	mu.Lock()
	now = now.Add(time.Hour)
	mu.Unlock()
	status, out := postJSON(t, client, srv.URL+"/api/answer", `{"session":"`+onlySession(t, d)+`","id":"scr-1","value":"pick:1"}`)
	if status != http.StatusOK {
		t.Fatalf("tap after an hour: status=%d body=%v, want 200", status, out)
	}
	if m, ok := bridge.next(time.Second); !ok || m.Value != "pick:1" {
		t.Fatalf("bridge got %+v ok=%v, want the tap", m, ok)
	}
	if d.Snapshot().Ask == nil {
		t.Fatal("a tap cleared the screen; it stays until the window closes it")
	}
	bridge.send(map[string]any{"type": "ask_closed", "id": "scr-1"})
	deadline = time.Now().Add(3 * time.Second)
	for d.Snapshot().Ask != nil {
		if time.Now().After(deadline) {
			t.Fatal("ask_closed did not close the screen")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A picture from the phone goes to the window with its name; a broken one
// is refused.
func TestMessageCarriesAPicture(t *testing.T) {
	d := startTestDaemon(t, nil)
	srv := httptest.NewServer(d.Handler(nil))
	t.Cleanup(srv.Close)
	code, _ := d.PairManager().Issue()
	resp, err := http.Post(srv.URL+"/api/pair", "application/json", strings.NewReader(`{"code":"`+code+`"}`))
	if err != nil {
		t.Fatalf("pair: %v", err)
	}
	resp.Body.Close()
	token := ""
	for _, c := range resp.Cookies() {
		if c.Name == CookieName {
			token = c.Value
		}
	}
	client := cookieClient(token)
	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "p", "window": "8"})
	deadline := time.Now().Add(3 * time.Second)
	for len(d.Snapshot().Sessions) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no session")
		}
		time.Sleep(10 * time.Millisecond)
	}
	sid := onlySession(t, d)
	big := strings.Repeat("A", 200*1024) // over the plain message limit
	status, out := postJSON(t, client, srv.URL+"/api/message", `{"session":"`+sid+`","text":"","image":"`+big+`","name":"../shot.jpg"}`)
	if status != http.StatusOK {
		t.Fatalf("picture message: status=%d body=%v", status, out)
	}
	m, ok := bridge.next(time.Second)
	if !ok || m.Type != "message" || m.Name != "shot.jpg" || m.Image != big {
		t.Fatalf("bridge got type=%v name=%v ok=%v", m.Type, m.Name, ok)
	}
	status, _ = postJSON(t, client, srv.URL+"/api/message", `{"session":"`+sid+`","text":"hi","image":"not base64!"}`)
	if status != http.StatusBadRequest {
		t.Fatalf("broken picture: status=%d, want 400", status)
	}
}

// A quiet session still tells the phone, in a message the page can read,
// that the link is alive: the page counts only messages, not pings, and
// would otherwise drop and reopen a working link every 30 seconds.
func TestQuietLinkSendsABeat(t *testing.T) {
	_, srv, token, _ := pairedDaemonWith(t, &Options{Heartbeat: 100 * time.Millisecond})
	p := dialPhone(t, srv, token)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for {
		var msg map[string]any
		if err := wsjson.Read(ctx, p.conn, &msg); err != nil {
			t.Fatalf("no beat on a quiet link: %v", err)
		}
		if msg["type"] == "beat" {
			return
		}
	}
}

// The internet address closes when the last window leaves or the phones are
// forgotten, not while another window is still on the link.
func TestTheAddressClosesWithTheLastWindow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	d := startTestDaemon(t, nil)
	folder := t.TempDir()
	log, bin := filepath.Join(folder, "log"), filepath.Join(folder, "tailscale")
	script := fmt.Sprintf(`#!/bin/sh
echo "$*" >> '%s'
echo '{"Web":{"a:443":{"Handlers":{"/":{"Proxy":"http://127.0.0.1:%d"}}}}}'
`, log, d.Port())
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(tailscale.BinEnv, bin)
	closes := func() int {
		data, _ := os.ReadFile(log)
		return strings.Count(string(data), "--https=443 off")
	}
	open := func() int {
		d.mu.Lock()
		defer d.mu.Unlock()
		return len(d.sessions)
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(what)
			}
		}
	}
	one, two := dialBridge(t, d), dialBridge(t, d)
	one.send(map[string]any{"type": "hello", "project": "a", "window": "1"})
	two.send(map[string]any{"type": "hello", "project": "b", "window": "2"})
	until("both did not join", func() bool { return open() == 2 })
	one.send(map[string]any{"type": "off"})
	until("one did not leave", func() bool { return open() == 1 })
	time.Sleep(200 * time.Millisecond)
	if closes() != 0 {
		t.Fatal("closed while a window was still on")
	}
	two.send(map[string]any{"type": "off"})
	until("not closed with the last window", func() bool { return closes() == 1 })
	dialBridge(t, d).send(map[string]any{"type": "unlink"})
	until("not closed when the phones were forgotten", func() bool { return closes() == 2 })

	// A window that is killed says nothing. One that comes back keeps it open.
	defer func(was time.Duration) { backWithin = was }(backWithin)
	backWithin = 300 * time.Millisecond
	three := dialBridge(t, d)
	three.send(map[string]any{"type": "hello", "project": "c", "window": "3"})
	until("three did not join", func() bool { return open() == 1 })
	three.conn.Close()
	until("three is still on", func() bool { return open() == 0 })
	back := dialBridge(t, d)
	back.send(map[string]any{"type": "hello", "project": "c", "window": "3"})
	until("three did not come back", func() bool { return open() == 1 })
	time.Sleep(500 * time.Millisecond)
	if closes() != 2 {
		t.Fatal("closed on a window that came back")
	}
	back.conn.Close()
	until("not closed after a killed window", func() bool { return closes() == 3 })
}

// What the phone is not shown is said, and what is too much to carry is left
// out rather than kept old.
func TestWhatIsCutIsSaid(t *testing.T) {
	long := strings.Repeat("م", maxBlockBody)
	if got := capBlocks([]Block{{Body: long}})[0].Body; len(got) > maxBlockBody || !strings.HasSuffix(got, cutMark) || !utf8.ValidString(got) {
		t.Errorf("a long message: %d bytes, ends %q", len(got), got[len(got)-60:])
	}
	rows := []TableRow{{Label: "a"}, {Label: strings.Repeat("b", maxScreenText)}, {Label: "c"}}
	if got := capTable(rows); len(got) != 2 || got[1].Label != "…" || rows[1].Label == "…" {
		t.Errorf("a long table: %d rows", len(got))
	}
	d := startTestDaemon(t, &Options{})
	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "p", "window": "7"})
	seen := func(want bool) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); (len(d.Snapshot().Facts) > 0) != want; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("facts there: %t", !want)
			}
		}
	}
	bridge.send(map[string]any{"type": "facts", "x": "y"})
	seen(true)
	bridge.send(map[string]any{"type": "facts", "x": strings.Repeat("y", maxFacts)})
	seen(false)

	// An open list waits for nobody; a plan does.
	for kind, waits := range map[string]bool{"menu": false, "plan": true} {
		bridge.send(map[string]any{"type": "ask", "id": kind, "kind": kind, "lasting": true})
		for end := time.Now().Add(3 * time.Second); d.Snapshot().Ask == nil || d.Snapshot().Ask.ID != kind; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("no card")
			}
		}
		if got := d.Snapshot().Sessions[0].Waiting; got != waits {
			t.Errorf("%s waits: %t", kind, got)
		}
	}
}

// A plan that waits for the owner says so in the label; an open list does not.
func TestAWaitingPlanSaysSoInTheLabel(t *testing.T) {
	d := startTestDaemon(t, &Options{})
	bridge := dialBridge(t, d)
	bridge.send(map[string]any{"type": "hello", "project": "p", "window": "7"})
	for _, c := range []struct{ kind, want string }{{"menu", "Ready"}, {"plan", "Waiting for you"}} {
		bridge.send(map[string]any{"type": "ask", "id": c.kind, "kind": c.kind, "title": "T", "lasting": true, "rows": []map[string]any{{"label": "One"}}})
		deadline := time.Now().Add(3 * time.Second)
		snap := d.Snapshot()
		for snap.Ask == nil || snap.Ask.Kind != c.kind {
			if time.Now().After(deadline) {
				t.Fatalf("the %s never appeared", c.kind)
			}
			time.Sleep(10 * time.Millisecond)
			snap = d.Snapshot()
		}
		if snap.Pill != c.want {
			t.Errorf("%s: the label says %q, want %q", c.kind, snap.Pill, c.want)
		}
	}
}
