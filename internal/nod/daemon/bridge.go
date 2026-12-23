package daemon

import (
	"bufio"
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"net"
	"strconv"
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
	Project  string    `json:"project"`
	Window   string    `json:"window"`
	Version  string    `json:"version"`
	Commands []Command `json:"commands"`

	// ask
	ID           string      `json:"id"`
	Kind         string      `json:"kind"`
	Title        string      `json:"title"`
	Question     string      `json:"question"`
	Prompt       string      `json:"prompt"`
	Body         []AskLine   `json:"body"`
	Where        []string    `json:"where"`
	Secret       string      `json:"secret"`
	PhoneKey     bool        `json:"phoneKey"`
	Options      []AskOption `json:"options"`
	Highlighted  string      `json:"highlighted"`
	Irreversible bool        `json:"irreversible"`
	Scope        string      `json:"scope"`
	Tag          string      `json:"tag"`
	Tool         string      `json:"tool"`
	Mono         bool        `json:"mono"`
	Table        []TableRow  `json:"table"`
	Rows         []AskRow    `json:"rows"`
	Field        *AskField   `json:"field"`
	Index        int         `json:"index"`
	Lasting      bool        `json:"lasting"`

	// ask_closed / already_answered
	Why string `json:"why"`

	// blocks
	Blocks []Block `json:"blocks"`

	// status
	Busy   bool   `json:"busy"`
	Status string `json:"status"`
	Task   Task   `json:"task"`
	Board  string `json:"board"`
	Back   Back   `json:"back"`

	// facts: what Mr. Code's header and footer say, kept as sent (the
	// window's own line), for the page to draw its own way
	facts json.RawMessage

	// Replies the daemon writes back to the bridge (also decoded by the
	// tests through this same shape).
	Value string `json:"value"`
	Text  string `json:"text"`
	// message to the window: a picture from the phone and its file name
	Image     string `json:"image"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	Code      string `json:"code"`
	ExpiresIn int    `json:"expiresIn"`
	Mode      string `json:"mode"`
	Reason    string `json:"reason"`
}

// bridgeConn is one accepted unix socket connection (one Mr. Code window); wmu serialises writes so a ping probe and a broadcast never
// interleave inside one line.
type bridgeConn struct {
	conn net.Conn
	wmu  sync.Mutex
	sess *session // the session this window joined; guarded by Daemon.mu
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
		if msg.Type == "facts" {
			msg.facts = append(json.RawMessage(nil), line...)
		}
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
		// Answered without joining, so a health probe never shows up as a
		// session. proto lets a newer Mr. Code tell an older daemon apart.
		_ = b.write(map[string]any{"type": "pong", "proto": Proto, "version": Version})
		return true

	case "shutdown":
		// A newer Mr. Code replaces this daemon. Only a local process that
		// can open the bridge socket can ask.
		d.quitOnce.Do(func() { close(d.quit) })
		return false

	case "hello":
		d.mu.Lock()
		old := d.joinLocked(b, msg.Project, msg.Window, msg.Version)
		if b.sess != nil && msg.Commands != nil {
			b.sess.commands = msg.Commands
		}
		d.mu.Unlock()
		if old != nil {
			old.conn.Close()
		}
		d.hub.notify()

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
			PhoneKey:     msg.PhoneKey,
			Options:      msg.Options,
			Highlighted:  msg.Highlighted,
			Irreversible: msg.Irreversible,
			Scope:        msg.Scope,
			Tag:          msg.Tag,
			Tool:         msg.Tool,
			Text:         capScreen(msg.Text),
			Mono:         msg.Mono,
			Table:        capTable(msg.Table),
			Rows:         msg.Rows,
			Field:        msg.Field,
			Index:        msg.Index,
			Lasting:      msg.Lasting,
		}
		if ask.Options == nil {
			ask.Options = []AskOption{}
		}
		if ask.Kind == "secret" {
			// Only the key's name and why text reach the phone, no choices,
			// body or where line; PhoneKey says the window takes the key
			// typed there.
			ask.Options = []AskOption{}
			ask.Body = nil
			ask.Where = nil
		}

		d.mu.Lock()
		s, old := d.sessionOfLocked(b)
		s.stopAskTimer()
		s.ask = ask
		if !ask.Lasting {
			// A request for an answer expires; a screen (a list, the plan
			// card) stays as long as the terminal shows it.
			ttl := d.askTTL
			ask.expiresAt = d.now().Add(ttl)
			sid, id := s.id, ask.ID
			s.askTimer = time.AfterFunc(ttl, func() { d.expireAsk(sid, id) })
		}
		d.mu.Unlock()
		if old != nil {
			old.conn.Close()
		}
		d.hub.notify()

	case "ask_closed", "already_answered":
		d.mu.Lock()
		s := b.sess
		if s != nil && s.ask != nil && s.ask.ID == msg.ID {
			s.ask = nil
			s.stopAskTimer()
			d.mu.Unlock()
			d.hub.notify()
			return true
		}
		d.mu.Unlock()

	case "blocks":
		blocks := capBlocks(msg.Blocks)
		d.mu.Lock()
		s, old := d.sessionOfLocked(b)
		s.blocks = blocks
		d.mu.Unlock()
		if old != nil {
			old.conn.Close()
		}
		d.hub.notify()

	case "facts":
		if len(msg.facts) > maxFacts {
			break
		}
		d.mu.Lock()
		s, old := d.sessionOfLocked(b)
		s.facts = msg.facts
		d.mu.Unlock()
		if old != nil {
			old.conn.Close()
		}
		d.hub.notify()

	case "status":
		d.mu.Lock()
		s, old := d.sessionOfLocked(b)
		s.busy = msg.Busy
		s.status = msg.Status
		s.task = msg.Task
		s.board = msg.Board
		s.back = msg.Back
		d.mu.Unlock()
		if old != nil {
			old.conn.Close()
		}
		d.hub.notify()

	case "ensure-link":
		url, mode, reason := d.linkAddress()
		paired := d.store.Paired()
		// A fresh single-use code every time, so one more phone (or the
		// Home Screen app, which keeps its own cookies) can pair while the
		// phones already paired stay paired.
		code, err := d.pairs.Issue()
		if err != nil {
			_ = b.write(map[string]any{"type": "link", "error": "code_failed"})
			return true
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

// joinLocked puts window b on the link as a session, or updates the session
// it already joined. A window keeps its id ("w" + its process id) across
// reconnects, so a phone viewing it stays on it; a second connection for the
// same window replaces the first, which is returned for the caller to close
// after unlocking.
func (d *Daemon) joinLocked(b *bridgeConn, project, window, version string) *bridgeConn {
	id := ""
	if window != "" {
		id = "w" + window
	}
	if s := b.sess; s != nil && (id == "" || s.id == id) {
		s.project, s.window, s.version = project, window, version
		return nil
	}
	if b.sess != nil {
		d.removeLocked(b.sess)
	}
	if id == "" {
		id = "s" + strconv.Itoa(d.seq+1)
	}
	var old *bridgeConn
	if prev := d.sessions[id]; prev != nil {
		old = prev.bridge
		d.removeLocked(prev)
	}
	d.seq++
	s := &session{id: id, seq: d.seq, bridge: b, project: project, window: window, version: version}
	d.sessions[id] = s
	b.sess = s
	return old
}

// sessionOfLocked returns the session window b joined, joining it without a
// name when it sent no hello first.
func (d *Daemon) sessionOfLocked(b *bridgeConn) (*session, *bridgeConn) {
	if b.sess != nil {
		return b.sess, nil
	}
	old := d.joinLocked(b, "", "", "")
	return b.sess, old
}

// removeLocked takes s off the link and drops its pending ask (fail closed).
func (d *Daemon) removeLocked(s *session) {
	s.stopAskTimer()
	s.ask = nil
	if d.sessions[s.id] == s {
		delete(d.sessions, s.id)
	}
	if s.bridge != nil && s.bridge.sess == s {
		s.bridge.sess = nil
	}
}

// dropBridge takes the window's session off the link when its connection
// closes, then tells the phones. A ping probe never joined, so nothing
// changes for it.
func (d *Daemon) dropBridge(b *bridgeConn) {
	d.mu.Lock()
	s := b.sess
	if s == nil {
		d.mu.Unlock()
		return
	}
	d.removeLocked(s)
	d.mu.Unlock()
	d.hub.notify()
}

// expireAsk clears session sid's pending ask when its 10-minute life ends,
// so the phone stops showing a card nothing will wait for.
func (d *Daemon) expireAsk(sid, id string) {
	d.mu.Lock()
	s := d.sessions[sid]
	if s == nil || s.ask == nil || s.ask.ID != id {
		d.mu.Unlock()
		return
	}
	s.ask = nil
	s.askTimer = nil
	d.mu.Unlock()
	d.hub.notify()
}

// maxFacts bounds the header and footer facts a window sends.
const maxFacts = 8 << 10

// capTable keeps an info card's rows within the screen text's size.
func capTable(rows []TableRow) []TableRow {
	size := 0
	for i, row := range rows {
		size += len(row.Label)
		for _, line := range row.Value {
			for _, seg := range line {
				size += len(seg.T)
			}
		}
		if size > maxScreenText {
			return rows[:i]
		}
	}
	return rows
}

// capScreen bounds a screen's text (a whole plan); the window already cuts
// it with a mark well below this.
func capScreen(s string) string {
	if len(s) <= maxScreenText {
		return s
	}
	cut := maxScreenText
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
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
// sends {"type":"ping"} and waits for {"type":"pong"}; a ping never joins
// as a session, so probing does not disturb a live Mr. Code window. On
// Windows without AF_UNIX (loopback TCP transport) it dials the address in
// the state folder's bridge.json and carries that file's token on the ping
// line.
func PingSocket(sockPath string) bool {
	_, ok := PingProto(sockPath)
	return ok
}
