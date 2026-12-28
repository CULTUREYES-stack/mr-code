package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// pairAnother pairs one more phone on d through srv and returns its token.
func pairAnother(t *testing.T, d *Daemon, srvURL string) string {
	t.Helper()
	code, err := d.PairManager().Issue()
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	resp, err := http.Post(srvURL+"/api/pair", "application/json", strings.NewReader(`{"code":"`+code+`"}`))
	if err != nil {
		t.Fatalf("POST /api/pair: %v", err)
	}
	defer resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Name == CookieName {
			return c.Value
		}
	}
	t.Fatalf("pair status %d set no cookie", resp.StatusCode)
	return ""
}

func TestSeveralPhonesStayPairedAndUnlinkOne(t *testing.T) {
	d, srv, first, _ := pairedDaemon(t)
	second := pairAnother(t, d, srv.URL)
	for name, tok := range map[string]string{"first": first, "second": second} {
		if status, _ := getJSON(t, cookieClient(tok), srv.URL+"/api/session"); status != http.StatusOK {
			t.Fatalf("%s phone after the second pairing: status %d, want 200", name, status)
		}
	}
	// The second phone unlinks itself; the first stays paired, and the
	// second's open page stops getting the session at once.
	secondWS := dialPhone(t, srv, second)
	secondWS.read(3 * time.Second)
	if status, out := postJSON(t, cookieClient(second), srv.URL+"/api/unlink", `{}`); status != http.StatusOK {
		t.Fatalf("unlink: %d %v", status, out)
	}
	if status, _ := getJSON(t, cookieClient(second), srv.URL+"/api/session"); status != http.StatusUnauthorized {
		t.Fatalf("unlinked phone: status %d, want 401", status)
	}
	closed := false
	for i := 0; i < 3 && !closed; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		var snap Snapshot
		err := wsjson.Read(ctx, secondWS.conn, &snap)
		cancel()
		if err != nil {
			if websocket.CloseStatus(err) == -1 {
				t.Fatalf("the unlinked phone's page was not closed by the server: %v", err)
			}
			closed = true
		}
	}
	if !closed {
		t.Fatalf("the unlinked phone's page still gets the session")
	}
	if status, _ := getJSON(t, cookieClient(first), srv.URL+"/api/session"); status != http.StatusOK {
		t.Fatalf("other phone after one unlinked: status %d, want 200", status)
	}
	// /remote-control unlink at the terminal forgets every phone.
	if err := d.unlink(); err != nil {
		t.Fatalf("Unlink: %v", err)
	}
	if status, _ := getJSON(t, cookieClient(first), srv.URL+"/api/session"); status != http.StatusUnauthorized {
		t.Fatalf("phone after terminal unlink: status %d, want 401", status)
	}
}

func TestOldSinglePhoneStateStaysPaired(t *testing.T) {
	dir := shortTempDir(t)
	token := "old-phone-token"
	old := map[string]string{"tokenHash": HashToken(token), "deviceLabel": "iPhone", "pairedAt": "2026-12-21T18:44:00Z"}
	raw, _ := json.Marshal(old)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	if !s.Paired() || !s.VerifyToken(token) {
		t.Fatalf("the phone paired by an earlier version is no longer paired")
	}
	if err := s.AddDevice(HashToken("new-phone"), "Home Screen", time.Now()); err != nil {
		t.Fatal(err)
	}
	if !s.VerifyToken(token) || !s.VerifyToken("new-phone") {
		t.Fatalf("pairing a new phone dropped the old one")
	}
	data, _ := os.ReadFile(s.StatePath())
	var st State
	_ = json.Unmarshal(data, &st)
	if st.TokenHash != "" || len(st.Devices) != 2 {
		t.Fatalf("state.json = %s, want two devices and no old tokenHash", data)
	}
}

func TestPongCarriesProtoAndShutdownQuits(t *testing.T) {
	d := startTestDaemon(t, nil)
	b := dialBridge(t, d)
	b.send(map[string]any{"type": "ping"})
	conn, tok, err := DialBridge(d.Dir())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if proto := daemonProto(t, conn, tok); proto != Proto {
		t.Fatalf("pong proto = %d, want %d", proto, Proto)
	}
	b.send(map[string]any{"type": "shutdown"})
	select {
	case <-d.Quit():
	case <-time.After(3 * time.Second):
		t.Fatalf("shutdown did not ask the daemon to quit")
	}
}

func daemonProto(t *testing.T, conn interface {
	Write([]byte) (int, error)
	Read([]byte) (int, error)
}, tok string) int {
	t.Helper()
	line, _ := json.Marshal(map[string]any{"type": "ping", "token": tok})
	if _, err := conn.Write(append(line, '\n')); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 256)
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	var pong struct {
		Type  string `json:"type"`
		Proto int    `json:"proto"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(buf[:n]))), &pong); err != nil || pong.Type != "pong" {
		t.Fatalf("pong %q: %v", buf[:n], err)
	}
	return pong.Proto
}

func TestAPhoneIsNeverMovedToAnotherWindow(t *testing.T) {
	d := startTestDaemon(t, nil)
	b1 := dialBridge(t, d)
	b1.send(map[string]any{"type": "hello", "project": "one", "window": "1"})
	b2 := dialBridge(t, d)
	b2.send(map[string]any{"type": "hello", "project": "two", "window": "2"})
	deadline := time.Now().Add(3 * time.Second)
	for len(d.Snapshot().Sessions) != 2 {
		if time.Now().After(deadline) {
			t.Fatal("two windows never joined")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The phone views window 2; window 2 goes away (closed, or rejoining).
	b2.close()
	for len(d.Snapshot().Sessions) != 1 {
		if time.Now().After(deadline) {
			t.Fatal("window 2 never left")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := d.SnapshotFor("w2"); got.SessionID != "" || got.Project != "" {
		t.Fatalf("a phone on window 2 was moved to %q", got.SessionID)
	}
	// Window 2 comes back under the same id: the phone sees it again.
	b3 := dialBridge(t, d)
	b3.send(map[string]any{"type": "hello", "project": "two", "window": "2"})
	for d.SnapshotFor("w2").Project != "two" {
		if time.Now().After(deadline) {
			t.Fatal("window 2 never came back for the phone on it")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// A phone that chose nothing is given none while there are two.
	if got := d.SnapshotFor(""); got.SessionID != "" {
		t.Fatalf("with two windows a phone that chose none was given %q", got.SessionID)
	}
}

func TestManyStartsAtOnceLeaveOneReachableDaemon(t *testing.T) {
	dir := shortTempDir(t)
	port := freePort(t)
	type result struct {
		d   *Daemon
		err error
	}
	out := make(chan result, 6)
	for i := 0; i < 6; i++ {
		go func() {
			d, err := Start(Options{Dir: dir, Port: port})
			out <- result{d, err}
		}()
	}
	var winners []*Daemon
	for i := 0; i < 6; i++ {
		if r := <-out; r.err == nil {
			winners = append(winners, r.d)
		}
	}
	for _, d := range winners {
		t.Cleanup(func() { _ = d.Close() })
	}
	if len(winners) != 1 {
		t.Fatalf("%d daemons started, want exactly 1", len(winners))
	}
	if !PingSocket(winners[0].SocketPath()) {
		t.Fatalf("the daemon that started cannot be reached: another start removed its socket")
	}
}
