//go:build !windows

package daemon

import (
	"os"
	"syscall"
)

// StopSignals are the signals that ask the daemon to stop and clean up: the
// terminal's Ctrl+C, its window closing, and the system's polite stop.
func StopSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
}
