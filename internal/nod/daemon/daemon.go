// Package daemon runs the Nod companion: pairing, device-token auth, the
// in-memory mirror of Mr. Code's session, the unix socket bridge that Mr.
// Code dials, and the loopback HTTP+WebSocket server the phone uses.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/nod/tailscale"
)

const (
	// Version is the nod daemon version.
	Version = "0.2.7"
	// Proto is the bridge protocol a daemon speaks, sent in its pong. 2 is
	// the first with several sessions and phones; a daemon that answers
	// without it (older) is replaced by a newer Mr. Code.
	Proto = 2

	maxBlocks    = 200
	maxBlockBody = 8 * 1024
	// maxScreenText bounds a screen card's text, such as a whole plan.
	maxScreenText = 512 * 1024
	// maxBridgeLine bounds one NDJSON line from the bridge (a full blocks
	// snapshot of 200 x 8 KB blocks fits comfortably).
	maxBridgeLine = 8 * 1024 * 1024
	// askTTL is how long a pending ask stays answerable from the phone.
	askTTL = 10 * time.Minute
)

// AskOption is one choice on an approval or question card, with the exact
// terminal label and the value sent back to Mr. Code.
type AskOption struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// AskRow is one row of a screen the phone can tap.
type AskRow struct {
	Label   string `json:"label"`
	Detail  string `json:"detail,omitempty"`
	Group   string `json:"group,omitempty"`
	State   string `json:"state,omitempty"`
	Current bool   `json:"current,omitempty"`
}

// AskField is the box a screen takes typed words in; Secret shows only dots.
type AskField struct {
	Placeholder string `json:"placeholder"`
	Value       string `json:"value,omitempty"`
	Secret      bool   `json:"secret,omitempty"`
	Send        string `json:"send"`
	Live        bool   `json:"live,omitempty"`
}

// AskLine is one line of an approval card's body, already cleaned by Mr. Code:
// Kind is "command" ($ …), "path" (✎ …), "add" (+…), "del" (-…), "hunk"
// (@@…) or "text", and Text carries its prefix.
type AskLine struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// Ask is the card Mr. Code is waiting on, exactly as the terminal shows it.
type Ask struct {
	ID       string      `json:"id"`
	Kind     string      `json:"kind"`
	Title    string      `json:"title"`
	Question string      `json:"question"`
	Prompt   string      `json:"prompt"`
	Body     []AskLine   `json:"body,omitempty"`
	Where    []string    `json:"where,omitempty"`
	Secret   string      `json:"secret,omitempty"`
	PhoneKey bool        `json:"phoneKey,omitempty"`
	Options  []AskOption `json:"options"`
	// A screen the terminal shows beside the chat carries these: its text,
	// the rows to tap, a box to type in, the highlighted row. Lasting: it
	// does not expire and stays after an answer until the window closes it.
	Text         string     `json:"text,omitempty"`
	Mono         bool       `json:"mono,omitempty"`
	Table        []TableRow `json:"table,omitempty"`
	Rows         []AskRow   `json:"rows,omitempty"`
	Field        *AskField  `json:"field,omitempty"`
	Index        int        `json:"index,omitempty"`
	Lasting      bool       `json:"lasting,omitempty"`
	Highlighted  string     `json:"highlighted"`
	Irreversible bool       `json:"irreversible"`
	Scope        string     `json:"scope"`
	Tag          string     `json:"tag"`
	Tool         string     `json:"tool"`

	expiresAt time.Time
}

// Block is one transcript block mirrored from Mr. Code.
type Block struct {
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	ToolState string `json:"toolState"`
	Streaming bool   `json:"streaming"`
	// Clock is when it was written, or how and when a step ended.
	Clock string `json:"clock,omitempty"`
	// Detail is what a step did; Group and GroupSize fold a run of steps
	// into one line, as the terminal does.
	Detail    string `json:"detail,omitempty"`
	Group     string `json:"group,omitempty"`
	GroupSize int    `json:"groupSize,omitempty"`
	// Fold is what shows of a long message until it is opened.
	Fold string `json:"fold,omitempty"`
}

// Task is the current plan task, as the phone's task line shows it.
type Task struct {
	N     int    `json:"n"`
	Title string `json:"title"`
	Total int    `json:"total"`
}

// Snapshot is the full state of the session sent to the phone on WebSocket
// connect and on every change.
//
// Sessions lists every Mr. Code window on the link; the other fields
// describe the one session SessionID names (empty when none is chosen).
type Snapshot struct {
	Paired    bool            `json:"paired"`
	Sessions  []SessionInfo   `json:"sessions"`
	SessionID string          `json:"sessionId"`
	Project   string          `json:"project"`
	Status    string          `json:"status"`
	Pill      string          `json:"pill"`
	Busy      bool            `json:"busy"`
	Task      Task            `json:"task"`
	Board     string          `json:"board"`
	Back      Back            `json:"back"`
	Commands  []Command       `json:"commands,omitempty"`
	Facts     json.RawMessage `json:"facts,omitempty"`
	Blocks    []Block         `json:"blocks"`
	Ask       *Ask            `json:"ask"`
	LinkAlive bool            `json:"linkAlive"`
}

// Back is what the phone wrote and the window did not take. It returns to the
// phone's box, once for each N.
type Back struct {
	N    int64  `json:"n"`
	Text string `json:"text"`
}

// TableRow is one row of a Status, Usage or State card: its label and its
// value's lines.
type TableRow struct {
	Label string  `json:"label"`
	Value [][]Seg `json:"value"`
}

// Seg is a piece of a value: its words, the meaning of its colour (ok, warn,
// bad, accent, dim, tool, blue, violet, line) and bold.
type Seg struct {
	T string `json:"t"`
	R string `json:"r,omitempty"`
	B bool   `json:"b,omitempty"`
}

// Command is one slash command the window takes, offered as the phone types.
type Command struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Pill maps Mr. Code's own status words to the phone's four status words.
// linkAlive=false always maps to "Phone link lost".
func Pill(status string, busy, linkAlive bool) string {
	if !linkAlive {
		return "Phone link lost"
	}
	switch status {
	case "Waiting for your approval", "Waiting for your answer":
		return "Waiting for you"
	}
	for _, word := range []string{"Waiting for model", "Thinking", "Writing", "Running", "Working", "Reviewing", "Summarizing"} {
		if strings.Contains(status, word) {
			return "Working"
		}
	}
	if busy {
		return "Working"
	}
	return "Ready"
}

// Options are the knobs of a Daemon; zero values give the real defaults.
type Options struct {
	Dir       string
	Port      int
	Now       func() time.Time
	Heartbeat time.Duration
	DeadAfter time.Duration
	AskTTL    time.Duration
	// WebFS is the phone app files; nil uses the embedded web app.
	WebFS fs.FS
}

// Daemon is the Nod companion daemon.
type Daemon struct {
	store  *Store
	pairs  *PairManager
	hub    *hub
	now    func() time.Time
	askTTL time.Duration

	// mu guards sessions, seq and every bridgeConn.sess.
	mu       sync.Mutex
	sessions map[string]*session
	seq      int
	quit     chan struct{}
	quitOnce sync.Once

	// tsMu serializes Tailscale Funnel runs requested over the socket.
	tsMu sync.Mutex

	bridgeLn net.Listener
	bridgeT  bridgeTransport
	unixPath string
	httpLn   net.Listener
	httpSrv  *http.Server
	port     int

	stopOnce sync.Once
	done     chan struct{}
	wg       sync.WaitGroup
}

// Start opens the state folder, starts the unix socket bridge server and
// the loopback HTTP+WebSocket server, and returns the running daemon.
// Closing the daemon (Close) removes the socket and stops both servers.
func Start(opt Options) (*Daemon, error) {
	store, err := OpenStore(opt.Dir)
	if err != nil {
		return nil, err
	}
	if opt.Port > 0 {
		if err := store.SetPort(opt.Port); err != nil {
			return nil, err
		}
	}
	d := &Daemon{
		store:  store,
		pairs:  NewPairManager(opt.Now),
		hub:    newHub(),
		now:    opt.Now,
		askTTL: opt.AskTTL,
		done:   make(chan struct{}),
		quit:   make(chan struct{}),

		sessions: make(map[string]*session),
	}
	if d.now == nil {
		d.now = time.Now
	}
	if d.askTTL <= 0 {
		d.askTTL = askTTL
	}
	if opt.Heartbeat > 0 {
		d.hub.heartbeat = opt.Heartbeat
	}
	if opt.DeadAfter > 0 {
		d.hub.deadAfter = opt.DeadAfter
	}

	// The loopback port first: only one daemon can hold it, so when several
	// Mr. Code windows start the link at the same moment the others stop
	// here, before they could touch the winner's socket.
	httpLn, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", store.Port()))
	if err != nil {
		return nil, fmt.Errorf("listen 127.0.0.1:%d: %w", store.Port(), err)
	}

	// The bridge transport: the unix socket (state folder's nod.sock) on
	// macOS and Linux; on Windows AF_UNIX when it works, else loopback TCP
	// guarded by the token in the state folder's bridge.json (see
	// transport_unix.go and transport_windows.go).
	bridgeLn, bridgeT, err := listenBridge(store.Dir())
	if err != nil {
		httpLn.Close()
		return nil, err
	}
	d.bridgeLn = bridgeLn
	d.bridgeT = bridgeT
	// SocketPath keeps reporting the nod.sock path on every system; on
	// Windows with the TCP fallback it is not a file on disk (bridge.json is).
	d.unixPath = store.SocketPath()
	d.httpLn = httpLn
	d.port = httpLn.Addr().(*net.TCPAddr).Port
	d.httpSrv = &http.Server{
		Handler:           d.Handler(opt.WebFS),
		ReadHeaderTimeout: 10 * time.Second,
	}

	d.wg.Add(2)
	go func() {
		defer d.wg.Done()
		d.acceptLoop(bridgeLn, bridgeT.Token)
	}()
	go func() {
		defer d.wg.Done()
		_ = d.httpSrv.Serve(httpLn)
	}()
	return d, nil
}

// removeStaleSocket removes a leftover socket file, refusing to touch
// anything that is not a socket.
func removeStaleSocket(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if fi.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%s exists and is not a socket", path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Dir returns the state folder this daemon uses.
func (d *Daemon) Dir() string { return d.store.Dir() }

// SocketPath returns the bridge socket path (state folder's nod.sock). On
// Windows with the loopback TCP fallback (no AF_UNIX) that path is not a
// file on disk; the transport then lives in the state folder's bridge.json.
func (d *Daemon) SocketPath() string { return d.unixPath }

// Port returns the loopback HTTP port actually bound (useful when 0 was
// requested for tests).
func (d *Daemon) Port() int { return d.port }

// Store returns the persistent store (used by tests and setup).
func (d *Daemon) Store() *Store { return d.store }

// PairManager returns the pairing manager (used by setup and tests).
func (d *Daemon) PairManager() *PairManager { return d.pairs }

// Close stops the HTTP server, the unix socket server and removes the socket.
func (d *Daemon) Close() error {
	var firstErr error
	d.stopOnce.Do(func() {
		close(d.done)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := d.httpSrv.Shutdown(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
		if err := d.bridgeLn.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		d.mu.Lock()
		for id, s := range d.sessions {
			s.stopAskTimer()
			s.bridge.sess = nil
			s.bridge.conn.Close()
			delete(d.sessions, id)
		}
		d.mu.Unlock()
		d.hub.closeAll()
		d.wg.Wait()
		if err := cleanupBridge(d.store.Dir(), d.bridgeT); err != nil && firstErr == nil {
			firstErr = err
		}
	})
	return firstErr
}

// Snapshot returns what a phone that chose no session sees (the same JSON
// GET /api/session gives without ?s=): the session list, and the one
// session's details when exactly one is on the link.
func (d *Daemon) Snapshot() Snapshot { return d.SnapshotFor("") }

// SnapshotFor returns the snapshot a phone viewing session sel receives.
func (d *Daemon) SnapshotFor(sel string) Snapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.snapshotForLocked(sel)
}

func (d *Daemon) snapshotForLocked(sel string) Snapshot {
	list := d.sessionListLocked()
	snap := Snapshot{Paired: d.store.Paired(), Sessions: list, Blocks: []Block{}, Pill: Pill("", false, false)}
	// The only window is shown when the phone chose none; a phone whose
	// window is away (closed, or rejoining after a restart) is never moved
	// to another project by itself.
	s := d.sessions[sel]
	if sel == "" && len(list) == 1 {
		s = d.sessions[list[0].ID]
	}
	if s == nil {
		return snap
	}
	blocks := make([]Block, len(s.blocks))
	copy(blocks, s.blocks)
	var ask *Ask
	if s.ask != nil {
		a := *s.ask
		a.Options = make([]AskOption, len(s.ask.Options))
		copy(a.Options, s.ask.Options)
		if s.ask.Body != nil {
			a.Body = make([]AskLine, len(s.ask.Body))
			copy(a.Body, s.ask.Body)
		}
		if s.ask.Where != nil {
			a.Where = make([]string, len(s.ask.Where))
			copy(a.Where, s.ask.Where)
		}
		ask = &a
	}
	snap.SessionID = s.id
	snap.Project = s.project
	snap.Status = s.status
	snap.Pill = Pill(s.status, s.busy, true)
	snap.Busy = s.busy
	snap.Task = s.task
	snap.Board = s.board
	snap.Back = s.back
	snap.Commands = s.commands
	snap.Facts = s.facts
	snap.Blocks = blocks
	snap.Ask = ask
	snap.LinkAlive = true
	return snap
}

// AnswerError distinguishes why an answer was not delivered.
type AnswerError string

const (
	// AnswerAlreadyAnswered means there is no matching live pending ask.
	AnswerAlreadyAnswered AnswerError = "already_answered"
	// AnswerNoBridge means the ask exists but no bridge is connected.
	AnswerNoBridge AnswerError = "no_bridge"
)

func (e AnswerError) Error() string { return string(e) }

// SubmitAnswer routes a phone answer to the Mr. Code window of session sid. First answer wins: the
// pending ask is cleared before the answer is sent, so a second answer gets
// AnswerAlreadyAnswered. An ask older than askTTL is expired (cleared and
// broadcast) and treated as already answered. Secret asks accept no answer.
func (d *Daemon) SubmitAnswer(sid, id, value, text string) error {
	if value == "" {
		return AnswerAlreadyAnswered
	}
	now := d.now()
	d.mu.Lock()
	s := d.sessions[sid]
	if s == nil {
		d.mu.Unlock()
		return AnswerNoBridge
	}
	if s.ask == nil {
		d.mu.Unlock()
		return AnswerAlreadyAnswered
	}
	if !s.ask.Lasting && !now.Before(s.ask.expiresAt) {
		// The ask outlived its 10 minutes: drop it (fail closed), tell the
		// phone, and refuse the answer.
		s.ask = nil
		s.stopAskTimer()
		d.mu.Unlock()
		d.hub.notify()
		return AnswerAlreadyAnswered
	}
	// A key goes only to a window that says it takes one from the phone.
	if s.ask.ID != id || s.ask.Kind == "secret" && !s.ask.PhoneKey {
		d.mu.Unlock()
		return AnswerAlreadyAnswered
	}
	b := s.bridge
	line := map[string]any{"type": "answer", "id": id, "value": value}
	if text = strings.TrimSpace(text); text != "" && s.ask.Kind != "secret" {
		line["text"] = text
	}
	if !s.ask.Lasting {
		s.ask = nil
		s.stopAskTimer()
	}
	d.mu.Unlock()

	err := b.write(line)
	d.hub.notify()
	if err != nil {
		// The window dropped between check and write; dropBridge clears it.
		return AnswerNoBridge
	}
	return nil
}

// SendMessage routes a phone chat message to the Mr. Code window of session sid.
// image, when set, is a base64 picture with its file name.
func (d *Daemon) SendMessage(sid, text, image, name string) error {
	d.mu.Lock()
	var b *bridgeConn
	if s := d.sessions[sid]; s != nil {
		b = s.bridge
	}
	d.mu.Unlock()
	if b == nil {
		return AnswerNoBridge
	}
	msg := map[string]any{"type": "message", "text": text}
	if image != "" {
		msg["image"], msg["name"] = image, filepath.Base(name)
	}
	return b.write(msg)
}

// linkAddress is the public address the phone should open, checked fresh
// for an ensure-link request, and how it stands: mode is "ready" (url is
// the https address), "missing" (Tailscale is not installed and no address
// was ever saved) or "funnel_failed" (Tailscale is installed but Funnel
// could not be turned on; reason is the one plain line Tailscale gave).
//
// When the daemon listens on the port config.json names and the Tailscale
// CLI is found, it turns Funnel on for that port and saves the resulting
// https address in config.json. Otherwise it keeps a saved public address
// when one is known (an earlier setup).
//
// Funnel is run only for the configured port: a daemon bound to another port
// (a test's ephemeral port, say) never publishes that random port. The
// Funnel run is bounded (a few seconds) and serialized, so the socket read
// loop pauses only for this one request.
func (d *Daemon) linkAddress() (url string, mode string, reason string) {
	d.tsMu.Lock()
	defer d.tsMu.Unlock()
	if configured := d.store.Port(); d.Port() == configured {
		if _, ok := tailscale.Detect(); !ok {
			if saved := d.store.PublicURL(); saved != "" {
				return saved, "ready", ""
			}
			return "", "missing", ""
		}
		u, err := tailscale.EnableFunnel(configured)
		if err == nil {
			u = strings.TrimRight(u, "/")
			_ = d.store.SetPublicURL(u)
			return u, "ready", ""
		}
		return "", "funnel_failed", oneLine(err.Error())
	}
	if saved := d.store.PublicURL(); saved != "" {
		return saved, "ready", ""
	}
	if _, ok := tailscale.Detect(); ok {
		return "", "funnel_failed", "the daemon is not listening on its configured port"
	}
	return "", "missing", ""
}

// oneLine collapses whitespace and caps a command's message so it reads
// plainly in the terminal and the T1 card.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const limit = 240
	if len(s) > limit {
		cut := limit
		for cut > 0 && s[cut]&0xC0 == 0x80 {
			cut--
		}
		s = s[:cut] + "…"
	}
	return s
}

// unlink forgets every paired phone: clears the device tokens in
// state.json, sends {"type":"unlinked"} to every Mr. Code window on the link,
// closes phone WebSocket connections and broadcasts paired=false.
func (d *Daemon) unlink() error {
	if err := d.store.ClearPair(); err != nil {
		return err
	}
	d.pairs.Clear()
	d.mu.Lock()
	var bridges []*bridgeConn
	for _, s := range d.sessions {
		bridges = append(bridges, s.bridge)
	}
	d.mu.Unlock()
	for _, b := range bridges {
		_ = b.write(map[string]any{"type": "unlinked"})
	}
	d.hub.notify()
	d.hub.closeAll()
	return nil
}

// forgetDevice unlinks one phone (the one holding token): the other paired
// phones and the Mr. Code windows on the link stay as they are.
func (d *Daemon) forgetDevice(token string) error {
	hash := HashToken(token)
	if _, err := d.store.RemoveDevice(hash); err != nil {
		return err
	}
	d.hub.closeDevices(hash)
	d.hub.notify()
	return nil
}

// Quit is closed when a Mr. Code window asks this daemon to stop so a newer
// one can take its place.
func (d *Daemon) Quit() <-chan struct{} { return d.quit }
