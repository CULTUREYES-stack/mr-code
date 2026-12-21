package daemon

import (
	"bufio"
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"net"
	"sync"
	"time"
	"unicode/utf8"
)

// bridgeMsg is one newline-delimited JSON line from Mr. Code's bridge (or a
// ping probe) over the unix socket. It doubles as the inbound protocol shape.
type bridgeMsg struct {
	Type  string `json:"type"`
	Token string `json:"token,omitempty"`

	// hello
	Project string `json:"project"`
	Window  string `json:"window"`
	Version string `json:"version"`

	// ask
	ID           string      `json:"id"`
	Kind         string      `json:"kind"`
	Title        string      `json:"title"`
	Question     string      `json:"question"`
	Prompt       string      `json:"prompt"`
	Body         []AskLine   `json:"body"`
	Where        []string    `json:"where"`
	Secret       string      `json:"secret"`
	Options      []AskOption `json:"options"`
	Highlighted  string      `json:"highlighted"`
	Irreversible bool        `json:"irreversible"`
	Scope        string      `json:"scope"`
	Tag          string      `json:"tag"`
	Tool         string      `json:"tool"`

	// ask_closed / already_answered
	Why string `json:"why"`

	// blocks
	Blocks []Block `json:"blocks"`

	// status
	Busy   bool   `json:"busy"`
	Status string `json:"status"`
	Task   Task   `json:"task"`
	Board  string `json:"board"`

	// Replies the daemon writes back to the bridge (also decoded by the
	// tests through this same shape).
	Value     string `json:"value"`
	Text      string `json:"text"`
	URL       string `json:"url"`
	Code      string `json:"code"`
	ExpiresIn int    `json:"expiresIn"`
	Mode      string `json:"mode"`
	Reason    string `json:"reason"`
}

// bridgeConn is one accepted unix socket connection. attached is guarded by
// Daemon.mu; wmu serialises writes so a ping probe and a broadcast never
// interleave inside one line.
type bridgeConn struct {
	conn net.Conn
	wmu  sync.Mutex
}

func (b *bridgeConn) write(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	b.wmu.Lock()
	defer b.wmu.Unlock()
	_ = b.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = b.conn.Write(data)
	return err
}

// acceptLoop accepts bridge connections until the listener is closed. token
// is the per-user bridge token for a loopback TCP transport; empty for the
// unix socket, where the socket's 0600 mode is the guard.
func (d *Daemon) acceptLoop(ln net.Listener, token string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go d.serveBridge(c, token)
	}
}

// serveBridge reads NDJSON lines from one bridge connection until it closes
// or sends bye. When token is not empty (loopback TCP on Windows without
// AF_UNIX), the first line must carry it in "token"; a first line without
// it, or with a different token, closes the connection without a reply so a
// local stranger who finds the port cannot reach the session.
func (d *Daemon) serveBridge(c net.Conn, token string) {
	b := &bridgeConn{conn: c}
	defer func() {
		c.Close()
		d.dropBridge(b)
	}()

	sc := bufio.NewScanner(c)
	sc.Buffer(make([]byte, 0, 64*1024), maxBridgeLine)
	first := true
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg bridgeMsg
		if err := json.Unmarshal(line, &msg); err != nil {
			if first && token != "" {
				return
			}
			continue
		}
		if first && token != "" {
			if subtle.ConstantTimeCompare([]byte(msg.Token), []byte(token)) != 1 {
				return
			}
		}
		first = false
		if !d.handleBridgeMsg(b, &msg) {
			return
		}
	}
}

// handleBridgeMsg applies one bridge line. It returns false when the
// connection should be closed (bye).
func (d *Daemon) handleBridgeMsg(b *bridgeConn, msg *bridgeMsg) bool {
	switch msg.Type {
	case "ping":
		// Answered without attaching, so a health probe never displaces the
		// live bridge.
		_ = b.write(map[string]any{"type": "pong"})
		return true

	case "hello":
		d.mu.Lock()
		old := d.attachBridgeLocked(b)
		d.project, d.window, d.version = msg.Project, msg.Window, msg.Version
		snap := d.snapshotLocked()
		d.mu.Unlock()
		if old != nil {
			old.conn.Close()
		}
		d.hub.broadcast(snap)

	case "ask":
		if msg.ID == "" {
			return true
		}
		ask := &Ask{
			ID:           msg.ID,
			Kind:         msg.Kind,
			Title:        msg.Title,
			Question:     msg.Question,
			Prompt:       msg.Prompt,
			Body:         msg.Body,
			Where:        msg.Where,
			Secret:       msg.Secret,
			Options:      msg.Options,
			Highlighted:  msg.Highlighted,
			Irreversible: msg.Irreversible,
			Scope:        msg.Scope,
			Tag:          msg.Tag,
			Tool:         msg.Tool,
		}
		if ask.Options == nil {
			ask.Options = []AskOption{}
		}
		if ask.Kind == "secret" {
			// Secrets never reach the phone: only the key's name and why text,
			// no choices, no body or where line, no answer channel.
			ask.Options = []AskOption{}
			ask.Body = nil
			ask.Where = nil
		}

		d.mu.Lock()
		old := d.attachBridgeLocked(b)
		if d.askTimer != nil {
			d.askTimer.Stop()
			d.askTimer = nil
		}
		ttl := d.askTTL
		ask.expiresAt = d.now().Add(ttl)
		d.ask = ask
		id := ask.ID
		d.askTimer = time.AfterFunc(ttl, func() { d.expireAsk(id) })
		snap := d.snapshotLocked()
		d.mu.Unlock()
		if old != nil {
			old.conn.Close()
		}
		d.hub.broadcast(snap)

	case "ask_closed":
		d.mu.Lock()
		if d.ask != nil && d.ask.ID == msg.ID {
			d.ask = nil
			if d.askTimer != nil {
				d.askTimer.Stop()
				d.askTimer = nil
			}
			snap := d.snapshotLocked()
			d.mu.Unlock()
			d.hub.broadcast(snap)
			return true
		}
		d.mu.Unlock()

	case "already_answered":
		d.mu.Lock()
		if d.ask != nil && d.ask.ID == msg.ID {
			d.ask = nil
			if d.askTimer != nil {
				d.askTimer.Stop()
				d.askTimer = nil
			}
			snap := d.snapshotLocked()
			d.mu.Unlock()
			d.hub.broadcast(snap)
			return true
		}
		d.mu.Unlock()

	case "blocks":
		blocks := capBlocks(msg.Blocks)
		d.mu.Lock()
		old := d.attachBridgeLocked(b)
		d.blocks = blocks
		snap := d.snapshotLocked()
		d.mu.Unlock()
		if old != nil {
			old.conn.Close()
		}
		d.hub.broadcast(snap)

	case "status":
		d.mu.Lock()
		old := d.attachBridgeLocked(b)
		d.busy = msg.Busy
		d.status = msg.Status
		d.task = msg.Task
		d.board = msg.Board
		snap := d.snapshotLocked()
		d.mu.Unlock()
		if old != nil {
			old.conn.Close()
		}
		d.hub.broadcast(snap)

	case "ensure-link":
		url, mode, reason := d.linkAddress()
		paired := d.store.Paired()
		code := ""
		if !paired {
			var err error
			code, err = d.pairs.Issue()
			if err != nil {
				_ = b.write(map[string]any{"type": "link", "error": "code_failed"})
				return true
			}
		}
		_ = b.write(map[string]any{
			"type":      "link",
			"url":       url,
			"code":      code,
			"expiresIn": int(PairCodeTTL / time.Second),
			"paired":    paired,
			"mode":      mode,
			"reason":    reason,
		})

	case "unlink":
		_ = d.unlink()

	case "bye":
		return false
	}
	return true
}

// attachBridgeLocked makes b the one live bridge connection, replacing any
// previous one and clearing the previous session (fail closed). The returned
// connection, when not nil, must be closed by the caller after unlocking.
func (d *Daemon) attachBridgeLocked(b *bridgeConn) *bridgeConn {
	if d.bridge == b {
		return nil
	}
	old := d.bridge
	d.bridge = b
	d.clearSessionLocked()
	return old
}

// dropBridge forgets the bridge if it is still the current one and clears
// the session and any pending ask (fail closed), then broadcasts the
// link-lost snapshot. If the connection was already replaced or never
// attached (a ping probe), nothing changes.
func (d *Daemon) dropBridge(b *bridgeConn) {
	d.mu.Lock()
	if d.bridge != b {
		d.mu.Unlock()
		return
	}
	d.bridge = nil
	d.clearSessionLocked()
	snap := d.snapshotLocked()
	d.mu.Unlock()
	d.hub.broadcast(snap)
}

// clearSessionLocked wipes everything that came from Mr. Code's bridge.
// Pairing (in state.json) is untouched.
func (d *Daemon) clearSessionLocked() {
	d.project = ""
	d.window = ""
	d.version = ""
	d.status = ""
	d.busy = false
	d.task = Task{}
	d.board = ""
	d.blocks = nil
	d.ask = nil
	if d.askTimer != nil {
		d.askTimer.Stop()
		d.askTimer = nil
	}
}

// expireAsk clears the pending ask when its 10-minute life ends, so the
// phone stops showing a card nothing will wait for.
func (d *Daemon) expireAsk(id string) {
	d.mu.Lock()
	if d.ask == nil || d.ask.ID != id {
		d.mu.Unlock()
		return
	}
	d.ask = nil
	d.askTimer = nil
	snap := d.snapshotLocked()
	d.mu.Unlock()
	d.hub.broadcast(snap)
}

// capBlocks keeps the snapshot light: the last 200 blocks, 8 KB per body.
func capBlocks(in []Block) []Block {
	out := make([]Block, 0, len(in))
	for _, bl := range in {
		if len(bl.Body) > maxBlockBody {
			cut := maxBlockBody
			for cut > 0 && !utf8.RuneStart(bl.Body[cut]) {
				cut--
			}
			bl.Body = bl.Body[:cut]
		}
		out = append(out, bl)
	}
	if len(out) > maxBlocks {
		out = out[len(out)-maxBlocks:]
	}
	return out
}

// PingSocket reports whether a healthy nod daemon answers on sockPath. It
// sends {"type":"ping"} and waits for {"type":"pong"}; a ping never attaches
// as the bridge, so probing does not disturb a live Mr. Code session. On
// Windows without AF_UNIX (loopback TCP transport) it dials the address in
// the state folder's bridge.json and carries that file's token on the ping
// line.
func PingSocket(sockPath string) bool {
	c, token, err := dialBridgeAt(sockPath)
	if err != nil {
		return false
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return false
	}
	ping, err := json.Marshal(bridgeMsg{Type: "ping", Token: token})
	if err != nil {
		return false
	}
	if _, err := c.Write(append(ping, '\n')); err != nil {
		return false
	}
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		return false
	}
	var msg struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(line), &msg); err != nil {
		return false
	}
	return msg.Type == "pong"
}
