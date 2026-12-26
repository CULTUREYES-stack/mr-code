//go:build !windows

package daemon

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// bridgeTransport says how Mr. Code's bridge reaches the daemon for one
// state folder: on macOS and Linux the unix socket nod.sock in the state folder, guarded by
// the socket's 0600 mode. Token is empty here.
type bridgeTransport struct {
	Network string `json:"network"`
	Address string `json:"address"`
	Token   string `json:"token,omitempty"`
}

// bridgeAddr is the transport the bridge uses for the state folder dir: the
// unix socket nod.sock in the state folder.
func bridgeAddr(dir string) bridgeTransport {
	return bridgeTransport{Network: "unix", Address: filepath.Join(dir, socketFileName)}
}

// DialBridge opens the bridge connection for the state folder dir and
// returns the token the first line must carry (empty on unix: the socket's
// 0600 mode is the guard).
func DialBridge(dir string) (net.Conn, string, error) {
	return dialBridgeAt(bridgeAddr(dir).Address)
}

// dialBridgeAt opens the bridge connection at sockPath (the exact socket
// file) and returns the token the first line must carry. On unix the token
// is empty.
func dialBridgeAt(sockPath string) (net.Conn, string, error) {
	c, err := net.DialTimeout("unix", sockPath, 2*time.Second)
	return c, "", err
}

// listenBridge binds the bridge listener: the unix socket, mode 0600.
func listenBridge(dir string) (net.Listener, bridgeTransport, error) {
	t := bridgeAddr(dir)
	// A socket that still answers belongs to a running daemon: never
	// remove it.
	if PingSocket(t.Address) {
		return nil, t, fmt.Errorf("listen %s: a phone link already runs there", t.Address)
	}
	if err := removeStaleSocket(t.Address); err != nil {
		return nil, t, err
	}
	ln, err := net.Listen(t.Network, t.Address)
	if err != nil {
		return nil, t, fmt.Errorf("listen %s: %w", t.Address, err)
	}
	if err := os.Chmod(t.Address, fileMode); err != nil {
		ln.Close()
		os.Remove(t.Address)
		return nil, t, fmt.Errorf("protect %s: %w", t.Address, err)
	}
	return ln, t, nil
}

// cleanupBridge removes what the daemon wrote for its bridge transport once
// the listener is closed: on unix the socket file.
func cleanupBridge(dir string, t bridgeTransport) error {
	if t.Network == "unix" && t.Address != "" {
		if err := os.Remove(t.Address); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
