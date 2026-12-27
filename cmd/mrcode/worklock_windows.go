package main

import (
	"os"

	"golang.org/x/sys/windows"
)

func lockWorkFile(fd uintptr) error {
	var region windows.Overlapped
	return windows.LockFileEx(windows.Handle(fd), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &region)
}

// unlockWorkFile lets go of the lock and closes the file.
func unlockWorkFile(file *os.File) {
	var region windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &region)
	_ = file.Close()
}
