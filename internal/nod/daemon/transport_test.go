package daemon

import (
	"bufio"
	"encoding/json"
	"net"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestBridgeAddrIsTheUnixSocketOnUnix: macOS and Linux keep the unix socket
// at the state folder's nod.sock, and DialBridge returns an empty token
// (the socket's 0600 mode is the guard).
func TestBridgeAddrIsTheUnixSocketOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows may fall back to loopback TCP; see transport_windows_test.go")
	}
	dir := shortTempDir(t)
	tr := bridgeAddr(dir)
	if tr.Network != "unix" || tr.Address != filepath.Join(dir, "nod.sock") || tr.Token != "" {
		t.Fatalf("bridgeAddr = %+v, want unix %s with no token", tr, filepath.Join(dir, "nod.sock"))
	}
	d := startTestDaemon(t, nil)
	conn, token, err := DialBridge(d.Dir())
	if err != nil {
		t.Fatalf("DialBridge: %v", err)
	}
	conn.Close()
	if token != "" {
		t.Fatalf("token on unix = %q, want empty", token)
	}
}

// TestServeBridgeRequiresTokenOnTCPTransport: when the transport carries a
// token (loopback TCP on Windows without AF_UNIX), the first bridge line
// must carry it. A first line without the token, or with a wrong one, closes
// the connection without a reply; the right token gets the normal answers.
// net.Pipe exercises the same serveBridge code on every system.
func TestServeBridgeRequiresTokenOnTCPTransport(t *testing.T) {
	const want = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	d := &Daemon{done: make(chan struct{}), now: time.Now}
	cases := []struct {
		name string
		line string
	}{
		{"no token", `{"type":"ping"}`},
		{"wrong token", `{"type":"ping","token":"ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			go d.serveBridge(server, want)
			_ = client.SetDeadline(time.Now().Add(2 * time.Second))
			if _, err := client.Write([]byte(tc.line + "\n")); err != nil {
				t.Fatalf("write: %v", err)
			}
			// A refused first line closes the connection without a reply.
			buf := make([]byte, 64)
			if n, err := client.Read(buf); err == nil {
				t.Fatalf("got a reply %q to an unauthenticated first line, want a closed connection", buf[:n])
			}
		})
	}

	t.Run("right token", func(t *testing.T) {
		client, server := net.Pipe()
		defer client.Close()
		go d.serveBridge(server, want)
		_ = client.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := client.Write([]byte(`{"type":"ping","token":"` + want + `"}` + "\n")); err != nil {
			t.Fatalf("write: %v", err)
		}
		line, err := bufio.NewReader(client).ReadBytes('\n')
		if err != nil {
			t.Fatalf("read pong: %v", err)
		}
		var msg struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(line, &msg); err != nil || msg.Type != "pong" {
			t.Fatalf("reply = %q, want a pong", line)
		}
	})
}
