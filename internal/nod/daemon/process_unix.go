//go:build !windows

package daemon

import (
	"os"
	"syscall"
)

// DetachAttr is the SysProcAttr that starts the daemon detached: in its own
// session, so it keeps running after the command that spawned it exits and
// never holds the caller's terminal or pipes open.
func DetachAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// StopSignals are the signals that ask the daemon to stop and clean up: the
// terminal's Ctrl+C and the system's polite stop.
func StopSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM}
}
