//go:build windows

package daemon

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestBridgeTCPFallbackWritesBridgeJSONAndNeedsTheToken: when AF_UNIX is not
// available, the daemon listens on a loopback TCP port, writes the address
// and a 64-hex token into the state folder's bridge.json (mode 0600), and
// refuses a bridge line that does not carry the token.
func TestBridgeTCPFallbackWritesBridgeJSONAndNeedsTheToken(t *testing.T) {
	dir := shortTempDir(t)
	ln, tr, err := listenBridgeTCP(dir)
	if err != nil {
		t.Fatalf("listenBridgeTCP: %v", err)
	}
	defer func() {
		ln.Close()
		_ = cleanupBridge(dir, tr)
	}()
	if tr.Network != "tcp" || !strings.HasPrefix(tr.Address, "127.0.0.1:") || len(tr.Token) != 64 {
		t.Fatalf("transport = %+v, want tcp 127.0.0.1:port and a 64-hex token", tr)
	}
	path := filepath.Join(dir, "bridge.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read bridge.json: %v", err)
	}
	var got bridgeTransport
	if err := json.Unmarshal(raw, &got); err != nil || got != tr {
		t.Fatalf("bridge.json = %+v (%v), want %+v", got, err, tr)
	}
	if again := bridgeAddr(dir); again != tr {
		t.Fatalf("bridgeAddr = %+v, want the bridge.json transport %+v", again, tr)
	}

	// A line without the token is closed without a reply.
	go (&Daemon{}).acceptLoop(ln, tr.Token)
	conn, err := net.Dial("tcp", tr.Address)
	if err != nil {
		t.Fatalf("dial bridge: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte(`{"type":"ping"}` + "\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var in bridgeMsg
	err = json.NewDecoder(conn).Decode(&in)
	if err == nil {
		t.Fatalf("got a reply %+v to an unauthenticated bridge line", in)
	}
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("the bridge kept an unauthenticated connection open instead of closing it")
	}
}
