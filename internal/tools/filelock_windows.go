package tools

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// LockFile takes a file for this window alone, or fails at once when another
// window has it.
func LockFile(fd uintptr) error {
	var region windows.Overlapped
	err := windows.LockFileEx(windows.Handle(fd), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &region)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return ErrInUse
	}
	return err
}

// UnlockFile lets go of the lock and closes the file.
func UnlockFile(file *os.File) {
	var region windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &region)
	_ = file.Close()
}
