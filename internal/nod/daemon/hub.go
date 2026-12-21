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

// hub fans snapshots out to every connected phone WebSocket. Each phone
// connection has its own writer goroutine: it sends the latest snapshot
// (older queued snapshots are replaced by newer ones) and pings the phone so
// a dead link is noticed within deadAfter.
type hub struct {
	mu        sync.Mutex
	conns     map[*wsConn]struct{}
	heartbeat time.Duration
	deadAfter time.Duration
}

type wsConn struct {
	c    *websocket.Conn
	send chan Snapshot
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

// broadcast queues snap on every connected phone; a phone that has not yet
// sent the previous snapshot gets the newest one instead.
func (h *hub) broadcast(snap Snapshot) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for w := range h.conns {
		w.push(snap)
	}
}

func (w *wsConn) push(snap Snapshot) {
	select {
	case w.send <- snap:
		return
	default:
	}
	select {
	case <-w.send:
	default:
	}
	select {
	case w.send <- snap:
	default:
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

// count reports how many phones are connected (used by tests).
func (h *hub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.conns)
}

// serve runs one authenticated phone WebSocket until it closes, goes silent
// past deadAfter, or the daemon closes it.
func (h *hub) serve(c *websocket.Conn, initial Snapshot) {
	// CloseRead keeps a reader running so control frames (pongs, close) are
	// processed; its context is cancelled when the phone goes away.
	rctx := c.CloseRead(context.Background())

	wc := &wsConn{
		c:    c,
		send: make(chan Snapshot, 1),
		done: make(chan struct{}),
	}
	h.add(wc)
	defer h.remove(wc)

	{
		wctx, cancel := context.WithTimeout(rctx, pongWait)
		err := wsjson.Write(wctx, c, initial)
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
		case snap := <-wc.send:
			wctx, cancel := context.WithTimeout(rctx, pongWait)
			err := wsjson.Write(wctx, c, snap)
			cancel()
			if err != nil {
				c.CloseNow()
				return
			}
		case <-ticker.C:
			// Ping waits for the pong; on failure the link has been silent
			// for at least one heartbeat and is treated as dead.
			pctx, cancel := context.WithTimeout(rctx, pongWait)
			err := c.Ping(pctx)
			cancel()
			if err != nil {
				c.CloseNow()
				return
			}
		}
	}
}
