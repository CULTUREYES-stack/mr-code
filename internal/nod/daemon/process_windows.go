//go:build windows

package daemon

import (
	"os"
	"syscall"
)

// detachedProcess is DETACHED_PROCESS: the child gets no console window.
const detachedProcess = 0x00000008

// DetachAttr is the SysProcAttr that starts the daemon detached: in its own
// process group, without a window, so it keeps running after the command
// that spawned it exits.
func DetachAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachedProcess,
		HideWindow:    true,
	}
}

// StopSignals are the signals that ask the daemon to stop and clean up.
func StopSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}
