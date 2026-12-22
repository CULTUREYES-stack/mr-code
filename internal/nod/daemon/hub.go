package daemon

import (
	"context"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	// DefaultHeartbeat is how often the daemon pings the phone over the WebSocket.
	DefaultHeartbeat = 15 * time.Second
	// DefaultDeadAfter is how long the phone may stay silent before the link is dropped.
	DefaultDeadAfter = 30 * time.Second
	// pongWait is how long one ping waits for its pong: with a ping every
	// heartbeat, two unanswered pings mean deadAfter of silence.
	pongWait = 15 * time.Second
)

// hub tells every connected phone WebSocket that something changed. Each
// phone connection has its own writer goroutine: on a change it builds the
// snapshot for the session that phone is viewing (changes that land while
// it is still writing fold into one) and pings the phone so a dead link is
// noticed within deadAfter.
type hub struct {
	mu        sync.Mutex
	conns     map[*wsConn]struct{}
	heartbeat time.Duration
	deadAfter time.Duration
}

type wsConn struct {
	c    *websocket.Conn
	hash string // the hash of the phone's device token
	kick chan struct{}
	done chan struct{}
	once sync.Once
}

func newHub() *hub {
	return &hub{
		conns:     make(map[*wsConn]struct{}),
		heartbeat: DefaultHeartbeat,
		deadAfter: DefaultDeadAfter,
	}
}

func (h *hub) add(w *wsConn) {
	h.mu.Lock()
	h.conns[w] = struct{}{}
	h.mu.Unlock()
}

func (h *hub) remove(w *wsConn) {
	h.mu.Lock()
	delete(h.conns, w)
	h.mu.Unlock()
}

// notify wakes every connected phone's writer to send a fresh snapshot.
func (h *hub) notify() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for w := range h.conns {
		select {
		case w.kick <- struct{}{}:
		default:
		}
	}
}

func (w *wsConn) close() {
	w.once.Do(func() { close(w.done) })
}

// closeAll asks every phone writer to close its connection (used on unlink
// and on daemon shutdown).
func (h *hub) closeAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for w := range h.conns {
		w.close()
	}
}

// closeDevices closes the open connections of the phones whose token hashes
// are given, so a forgotten phone stops seeing the session at once.
func (h *hub) closeDevices(hashes ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for w := range h.conns {
		for _, hash := range hashes {
			if w.hash == hash {
				w.close()
			}
		}
	}
}

// count reports how many phones are connected (used by tests).
func (h *hub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.conns)
}

// serve runs one authenticated phone WebSocket (build gives the snapshot it
// shows) until it closes, goes silent
// past deadAfter, or the daemon closes it.
func (h *hub) serve(c *websocket.Conn, hash string, build func() Snapshot) {
	// CloseRead keeps a reader running so control frames (pongs, close) are
	// processed; its context is cancelled when the phone goes away.
	rctx := c.CloseRead(context.Background())

	wc := &wsConn{
		c:    c,
		hash: hash,
		kick: make(chan struct{}, 1),
		done: make(chan struct{}),
	}
	h.add(wc)
	defer h.remove(wc)

	{
		wctx, cancel := context.WithTimeout(rctx, pongWait)
		err := wsjson.Write(wctx, c, build())
		cancel()
		if err != nil {
			c.CloseNow()
			return
		}
	}

	ticker := time.NewTicker(h.heartbeat)
	defer ticker.Stop()

	for {
		select {
		case <-rctx.Done():
			c.CloseNow()
			return
		case <-wc.done:
			_ = c.Close(websocket.StatusGoingAway, "unlinked")
			return
		case <-wc.kick:
			wctx, cancel := context.WithTimeout(rctx, pongWait)
			err := wsjson.Write(wctx, c, build())
			cancel()
			if err != nil {
				c.CloseNow()
				return
			}
		case <-ticker.C:
			// Ping waits for the pong; on failure the link has been silent
			// for at least one heartbeat and is treated as dead. The page
			// cannot see pings, so a small beat tells it the link is alive
			// while the session is quiet.
			pctx, cancel := context.WithTimeout(rctx, pongWait)
			err := c.Ping(pctx)
			if err == nil {
				err = wsjson.Write(pctx, c, map[string]string{"type": "beat"})
			}
			cancel()
			if err != nil {
				c.CloseNow()
				return
			}
		}
	}
}
