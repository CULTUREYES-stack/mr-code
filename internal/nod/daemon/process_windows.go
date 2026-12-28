//go:build windows

package daemon

import "os"

// StopSignals are the signals that ask the daemon to stop and clean up.
func StopSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}
