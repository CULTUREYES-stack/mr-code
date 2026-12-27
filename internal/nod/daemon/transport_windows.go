//go:build windows

package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// bridgeTransport says how Mr. Code's bridge reaches the daemon for one
// state folder: the unix socket nod.sock in the state folder where Windows supports
// AF_UNIX (Windows 10 1803+), else a loopback TCP port guarded by a
// per-user random token kept in the state folder's bridge.json (mode 0600).
type bridgeTransport struct {
	Network string `json:"network"`
	Address string `json:"address"`
	Token   string `json:"token,omitempty"`
}

// bridgeFileName is where the daemon records the TCP fallback address and
// token: the state folder's bridge.json, mode 0600.
const bridgeFileName = "bridge.json"

// bridgeAddr is the transport the bridge uses for the state folder dir:
// bridge.json when the daemon fell back to loopback TCP, else the unix
// socket nod.sock in the state folder.
func bridgeAddr(dir string) bridgeTransport {
	if t, ok := readBridgeFile(dir); ok {
		return t
	}
	return bridgeTransport{Network: "unix", Address: filepath.Join(dir, socketFileName)}
}

// DialBridge opens the bridge connection for the state folder dir and
// returns the token the first line must carry (empty for the unix socket).
func DialBridge(dir string) (net.Conn, string, error) {
	return dialBridgeAt(bridgeAddr(dir).Address)
}

// dialBridgeAt opens the bridge connection at sockPath (the exact socket
// file) and returns the token the first line must carry. When sockPath is
// the daemon's nod.sock and bridge.json names a loopback TCP port, it dials
// that instead (the Windows without AF_UNIX fallback).
func dialBridgeAt(sockPath string) (net.Conn, string, error) {
	if filepath.Base(sockPath) == socketFileName {
		if t, ok := readBridgeFile(filepath.Dir(sockPath)); ok {
			c, err := net.DialTimeout(t.Network, t.Address, 2*time.Second)
			return c, t.Token, err
		}
	}
	c, err := net.DialTimeout("unix", sockPath, 2*time.Second)
	return c, "", err
}

// listenBridge binds the bridge listener: the unix socket when AF_UNIX works
// on this Windows, else a loopback TCP port with a token in bridge.json.
// Chmod is not called on the socket: Windows has no socket mode bits.
func listenBridge(dir string) (net.Listener, bridgeTransport, error) {
	sock := filepath.Join(dir, socketFileName)
	// One that still answers belongs to a running daemon: never remove it.
	if PingSocket(sock) {
		return nil, bridgeTransport{}, fmt.Errorf("listen %s: a phone link already runs there", sock)
	}
	if ln, ok := listenUnix(sock); ok {
		// A bridge.json left by an earlier TCP fallback must not send the
		// bridge to a dead loopback port now that the socket works.
		_ = os.Remove(filepath.Join(dir, bridgeFileName))
		return ln, bridgeTransport{Network: "unix", Address: sock}, nil
	}
	return listenBridgeTCP(dir)
}

// listenUnix tries the unix socket; false means this Windows cannot bind it
// (no AF_UNIX, or the socket path is not usable) and the caller falls back
// to TCP.
func listenUnix(sock string) (net.Listener, bool) {
	if err := removeStaleSocket(sock); err != nil {
		return nil, false
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return nil, false
	}
	return ln, true
}

// listenBridgeTCP binds 127.0.0.1:0 and writes the state folder's bridge.json (mode 0600)
// with the address and the token a bridge must send on its first line.
func listenBridgeTCP(dir string) (net.Listener, bridgeTransport, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, bridgeTransport{}, fmt.Errorf("listen bridge: %w", err)
	}
	tok, err := newBridgeToken()
	if err != nil {
		ln.Close()
		return nil, bridgeTransport{}, err
	}
	t := bridgeTransport{Network: "tcp", Address: ln.Addr().String(), Token: tok}
	if err := writeBridgeFile(dir, t); err != nil {
		ln.Close()
		return nil, bridgeTransport{}, err
	}
	return ln, t, nil
}

// cleanupBridge removes what the daemon wrote for its bridge transport once
// the listener is closed: the socket file, or bridge.json for the TCP
// fallback.
func cleanupBridge(dir string, t bridgeTransport) error {
	if t.Network == "tcp" {
		if err := os.Remove(filepath.Join(dir, bridgeFileName)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if t.Address != "" {
		if err := os.Remove(t.Address); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// newBridgeToken returns 64 hex characters of cryptographic randomness: the
// per-user secret a TCP bridge must carry on its first line.
func newBridgeToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("bridge token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// readBridgeFile reads the state folder's bridge.json. ok is false when the file is
// missing or unreadable, so the caller uses the unix socket.
func readBridgeFile(dir string) (bridgeTransport, bool) {
	data, err := os.ReadFile(filepath.Join(dir, bridgeFileName))
	if err != nil {
		return bridgeTransport{}, false
	}
	var t bridgeTransport
	if err := json.Unmarshal(data, &t); err != nil || t.Network == "" || t.Address == "" {
		return bridgeTransport{}, false
	}
	return t, true
}

// writeBridgeFile writes the state folder's bridge.json atomically, mode 0600.
func writeBridgeFile(dir string, t bridgeTransport) error {
	data, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, bridgeFileName+".tmp-*")
	if err != nil {
		return fmt.Errorf("write %s: %w", bridgeFileName, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(fileMode); err != nil {
		tmp.Close()
		return fmt.Errorf("protect %s: %w", bridgeFileName, err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", bridgeFileName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", bridgeFileName, err)
	}
	if err := os.Rename(tmpName, filepath.Join(dir, bridgeFileName)); err != nil {
		return fmt.Errorf("write %s: %w", bridgeFileName, err)
	}
	return nil
}
