//go:build !windows

package daemon

import (
	"bufio"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestReplaceOldLeavesCurrentDaemon(t *testing.T) {
	d := startTestDaemon(t, nil)
	if err := ReplaceOld(d.Dir()); err != nil {
		t.Fatalf("ReplaceOld on a current daemon: %v", err)
	}
	if !PingSocket(d.SocketPath()) {
		t.Fatalf("a current daemon was stopped")
	}
}

func TestReplaceOldAsksAnOlderDaemonToQuit(t *testing.T) {
	dir := shortTempDir(t)
	sock := filepath.Join(dir, socketFileName)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	// An older daemon: its pong carries no proto, and it stops on shutdown.
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					switch {
					case strings.Contains(sc.Text(), `"ping"`):
						_, _ = c.Write([]byte(`{"type":"pong"}` + "\n"))
					case strings.Contains(sc.Text(), `"shutdown"`):
						ln.Close()
						return
					}
				}
			}(c)
		}
	}()
	if proto, ok := PingProto(sock); !ok || proto != 0 {
		t.Fatalf("fake old daemon: proto=%d ok=%v", proto, ok)
	}
	if err := ReplaceOld(dir); err != nil {
		t.Fatalf("ReplaceOld: %v", err)
	}
	if PingSocket(sock) {
		t.Fatalf("the older daemon still answers")
	}
}

// fakeDaemon answers ping with pong and quits on shutdown, like a daemon.
func fakeDaemon(t *testing.T, pong string) string {
	t.Helper()
	dir := shortTempDir(t)
	sock := filepath.Join(dir, socketFileName)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					switch {
					case strings.Contains(sc.Text(), `"ping"`):
						_, _ = c.Write([]byte(pong + "\n"))
					case strings.Contains(sc.Text(), `"shutdown"`):
						ln.Close()
						return
					}
				}
			}(c)
		}
	}()
	return dir
}

// A link of the same protocol but an older version serves an older phone
// page, so it makes way; a newer one is left alone.
func TestReplaceOldGoesByVersionWithinAProtocol(t *testing.T) {
	older := fakeDaemon(t, `{"type":"pong","proto":`+strconv.Itoa(Proto)+`,"version":"0.0.1"}`)
	if err := ReplaceOld(older); err != nil {
		t.Fatalf("ReplaceOld: %v", err)
	}
	if PingSocket(filepath.Join(older, socketFileName)) {
		t.Fatalf("a link at an older version still answers")
	}
	newer := fakeDaemon(t, `{"type":"pong","proto":`+strconv.Itoa(Proto)+`,"version":"99.0.0"}`)
	if err := ReplaceOld(newer); err != nil {
		t.Fatalf("ReplaceOld: %v", err)
	}
	if !PingSocket(filepath.Join(newer, socketFileName)) {
		t.Fatalf("a newer link was stopped")
	}
	if versionOlder("0.2.1", "0.2.1") || !versionOlder("0.2.0", "0.2.1") || versionOlder("0.10.0", "0.9.9") {
		t.Fatalf("versionOlder compares wrongly")
	}
}
