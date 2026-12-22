//go:build !darwin && !linux

package daemon

import (
	"errors"
	"net"
)

// peerPID is unknown here; a daemon too old to quit when asked is reported
// as ErrOldDaemon instead.
func peerPID(net.Conn) int { return 0 }

func stopProcess(int) error { return errors.New("not supported") }
