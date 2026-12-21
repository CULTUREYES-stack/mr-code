// Package daemon runs the Nod companion: pairing, device-token auth, the
// in-memory mirror of Mr. Code's session, the unix socket bridge that Mr.
// Code dials, and the loopback HTTP+WebSocket server the phone uses.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/nod/tailscale"
)

const (
	// Version is the nod daemon version.
	Version = "0.1.0"

	maxBlocks    = 200
	maxBlockBody = 8 * 1024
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

// AskLine is one line of an approval card's body, already cleaned by Mr. Code:
// Kind is "command" ($ …), "path" (✎ …), "add" (+…), "del" (-…), "hunk"
// (@@…) or "text", and Text carries its prefix.
type AskLine struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// Ask is the card Mr. Code is waiting on, exactly as the terminal shows it.
type Ask struct {
	ID           string      `json:"id"`
	Kind         string      `json:"kind"`
	Title        string      `json:"title"`
	Question     string      `json:"question"`
	Prompt       string      `json:"prompt"`
	Body         []AskLine   `json:"body,omitempty"`
	Where        []string    `json:"where,omitempty"`
	Secret       string      `json:"secret,omitempty"`
	Options      []AskOption `json:"options"`
	Highlighted  string      `json:"highlighted"`
	Irreversible bool        `json:"irreversible"`
	Scope        string      `json:"scope"`
	Tag          string      `json:"tag"`
	Tool         string      `json:"tool"`

	expiresAt time.Time
}

// Block is one transcript block mirrored from Mr. Code.
type Block struct {
	Kind      string `json:"kind"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	ToolState string `json:"toolState"`
	Streaming bool   `json:"streaming"`
}

// Task is the current plan task, as the phone's task line shows it.
type Task struct {
	N     int    `json:"n"`
	Title string `json:"title"`
	Total int    `json:"total"`
}

// Snapshot is the full state of the session sent to the phone on WebSocket
// connect and on every change.
type Snapshot struct {
	Paired    bool    `json:"paired"`
	Project   string  `json:"project"`
	Status    string  `json:"status"`
	Pill      string  `json:"pill"`
	Busy      bool    `json:"busy"`
	Task      Task    `json:"task"`
	Board     string  `json:"board"`
	Blocks    []Block `json:"blocks"`
	Ask       *Ask    `json:"ask"`
	LinkAlive bool    `json:"linkAlive"`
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

	mu       sync.Mutex
	bridge   *bridgeConn
	project  string
	window   string
	version  string
	status   string
	busy     bool
	task     Task
	board    string
	blocks   []Block
	ask      *Ask
	askTimer *time.Timer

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

	// The bridge transport: the unix socket (state folder's nod.sock) on
	// macOS and Linux; on Windows AF_UNIX when it works, else loopback TCP
	// guarded by the token in the state folder's bridge.json (see
	// transport_unix.go and transport_windows.go).
	bridgeLn, bridgeT, err := listenBridge(store.Dir())
	if err != nil {
		return nil, err
	}
	d.bridgeLn = bridgeLn
	d.bridgeT = bridgeT
	// SocketPath keeps reporting the nod.sock path on every system; on
	// Windows with the TCP fallback it is not a file on disk (bridge.json is).
	d.unixPath = store.SocketPath()

	httpLn, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", store.Port()))
	if err != nil {
		bridgeLn.Close()
		_ = cleanupBridge(store.Dir(), bridgeT)
		return nil, fmt.Errorf("listen 127.0.0.1:%d: %w", store.Port(), err)
	}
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
		br := d.bridge
		d.bridge = nil
		if br != nil {
			br.conn.Close()
		}
		if d.askTimer != nil {
			d.askTimer.Stop()
			d.askTimer = nil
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

// Snapshot returns the current session snapshot (the same JSON the phone
// receives over WebSocket and from GET /api/session).
func (d *Daemon) Snapshot() Snapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.snapshotLocked()
}

func (d *Daemon) snapshotLocked() Snapshot {
	linkAlive := d.bridge != nil
	blocks := make([]Block, len(d.blocks))
	copy(blocks, d.blocks)
	var ask *Ask
	if d.ask != nil {
		a := *d.ask
		a.Options = make([]AskOption, len(d.ask.Options))
		copy(a.Options, d.ask.Options)
		if d.ask.Body != nil {
			a.Body = make([]AskLine, len(d.ask.Body))
			copy(a.Body, d.ask.Body)
		}
		if d.ask.Where != nil {
			a.Where = make([]string, len(d.ask.Where))
			copy(a.Where, d.ask.Where)
		}
		ask = &a
	}
	return Snapshot{
		Paired:    d.store.Paired(),
		Project:   d.project,
		Status:    d.status,
		Pill:      Pill(d.status, d.busy, linkAlive),
		Busy:      d.busy,
		Task:      d.task,
		Board:     d.board,
		Blocks:    blocks,
		Ask:       ask,
		LinkAlive: linkAlive,
	}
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

// SubmitAnswer routes a phone answer to the bridge. First answer wins: the
// pending ask is cleared before the answer is sent, so a second answer gets
// AnswerAlreadyAnswered. An ask older than askTTL is expired (cleared and
// broadcast) and treated as already answered. Secret asks accept no answer.
func (d *Daemon) SubmitAnswer(id, value string) error {
	if value == "" {
		return AnswerAlreadyAnswered
	}
	now := d.now()
	d.mu.Lock()
	if d.ask == nil {
		d.mu.Unlock()
		return AnswerAlreadyAnswered
	}
	if !now.Before(d.ask.expiresAt) {
		// The ask outlived its 10 minutes: drop it (fail closed), tell the
		// phone, and refuse the answer.
		d.ask = nil
		if d.askTimer != nil {
			d.askTimer.Stop()
			d.askTimer = nil
		}
		snap := d.snapshotLocked()
		d.mu.Unlock()
		d.hub.broadcast(snap)
		return AnswerAlreadyAnswered
	}
	if d.ask.ID != id || d.ask.Kind == "secret" {
		d.mu.Unlock()
		return AnswerAlreadyAnswered
	}
	b := d.bridge
	if b == nil {
		d.mu.Unlock()
		return AnswerNoBridge
	}
	d.ask = nil
	if d.askTimer != nil {
		d.askTimer.Stop()
		d.askTimer = nil
	}
	snap := d.snapshotLocked()
	d.mu.Unlock()

	if err := b.write(map[string]any{"type": "answer", "id": id, "value": value}); err != nil {
		// The bridge dropped between check and write; dropBridge will clear
		// the session and broadcast link lost.
		d.mu.Lock()
		s2 := d.snapshotLocked()
		d.mu.Unlock()
		d.hub.broadcast(s2)
		return AnswerNoBridge
	}
	d.hub.broadcast(snap)
	return nil
}

// SendMessage routes a phone chat message to the bridge.
func (d *Daemon) SendMessage(text string) error {
	d.mu.Lock()
	b := d.bridge
	d.mu.Unlock()
	if b == nil {
		return AnswerNoBridge
	}
	return b.write(map[string]any{"type": "message", "text": text})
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

// Unlink forgets the paired phone: removes the token hash from state.json,
// sends {"type":"unlinked"} to the bridge, closes phone WebSocket
// connections and broadcasts paired=false.
func (d *Daemon) Unlink() error { return d.unlink() }

func (d *Daemon) unlink() error {
	if err := d.store.ClearPair(); err != nil {
		return err
	}
	d.pairs.Clear()
	d.mu.Lock()
	b := d.bridge
	snap := d.snapshotLocked()
	d.mu.Unlock()
	if b != nil {
		_ = b.write(map[string]any{"type": "unlinked"})
	}
	d.hub.broadcast(snap)
	d.hub.closeAll()
	return nil
}
