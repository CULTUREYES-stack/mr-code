//go:build darwin || linux

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

func lockWorkFile(fd uintptr) error {
	return unix.Flock(int(fd), unix.LOCK_EX|unix.LOCK_NB)
}

// unlockWorkFile lets go of the lock and closes the file. Closing alone is not
// enough: a command that starts at that moment holds the lock a little longer.
func unlockWorkFile(file *os.File) {
	_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
	_ = file.Close()
}
