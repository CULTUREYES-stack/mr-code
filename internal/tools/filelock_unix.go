//go:build darwin || linux

package tools

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// LockFile takes a file for this window alone, or fails at once when another
// window has it.
func LockFile(fd uintptr) error {
	err := unix.Flock(int(fd), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return ErrInUse
	}
	return err
}

// UnlockFile lets go of the lock and closes the file. Closing alone is not
// enough: a command that starts at that moment holds the lock a little longer.
func UnlockFile(file *os.File) {
	_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
	_ = file.Close()
}
