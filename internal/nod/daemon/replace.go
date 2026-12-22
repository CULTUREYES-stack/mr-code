package daemon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ErrOldDaemon says a phone link from an older Mr. Code still runs and could
// not be stopped, so the new one cannot take its place.
var ErrOldDaemon = errors.New("an older phone link is still running; restart the computer to update it")

// PingProto asks the daemon on sockPath for its pong and reports the bridge
// protocol it speaks (0 for a daemon from before protocols were sent).
func PingProto(sockPath string) (int, bool) {
	proto, _, ok := pingInfo(sockPath)
	return proto, ok
}

// pingInfo is the running daemon's protocol and version, from its pong.
func pingInfo(sockPath string) (int, string, bool) {
	c, token, err := dialBridgeAt(sockPath)
	if err != nil {
		return 0, "", false
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return 0, "", false
	}
	ping, err := json.Marshal(bridgeMsg{Type: "ping", Token: token})
	if err != nil {
		return 0, "", false
	}
	if _, err := c.Write(append(ping, '\n')); err != nil {
		return 0, "", false
	}
	line, err := bufio.NewReader(c).ReadBytes('\n')
	if err != nil {
		return 0, "", false
	}
	var msg struct {
		Type    string `json:"type"`
		Proto   int    `json:"proto"`
		Version string `json:"version"`
	}
	if json.Unmarshal(bytes.TrimSpace(line), &msg) != nil || msg.Type != "pong" {
		return 0, "", false
	}
	return msg.Proto, msg.Version, true
}

// versionOlder reports whether dotted version a is older than b.
func versionOlder(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// ReplaceOld stops the daemon in state folder dir when it is older than this
// build (an older bridge protocol, or the same one at an older version, which
// serves an older phone page), so the caller can start the new one. A daemon
// as new as this build, or none at all, is left alone. An older
// daemon is asked to quit; one too old to understand that is stopped
// through the process on the other end of its socket.
func ReplaceOld(dir string) error {
	sock := filepath.Join(dir, socketFileName)
	proto, version, ok := pingInfo(sock)
	if !ok || proto > Proto || proto == Proto && !versionOlder(version, Version) {
		return nil
	}
	if c, token, err := dialBridgeAt(sock); err == nil {
		line, _ := json.Marshal(bridgeMsg{Type: "shutdown", Token: token})
		_ = c.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_, _ = c.Write(append(line, '\n'))
		_ = c.Close()
	}
	if waitGone(sock, 3*time.Second) {
		return nil
	}
	if c, _, err := dialBridgeAt(sock); err == nil {
		pid := peerPID(c)
		_ = c.Close()
		if pid > 0 && pid != os.Getpid() && stopProcess(pid) == nil && waitGone(sock, 5*time.Second) {
			return nil
		}
	}
	return ErrOldDaemon
}

func waitGone(sock string, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if !PingSocket(sock) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return !PingSocket(sock)
}
