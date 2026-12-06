package main

import "golang.org/x/sys/windows"

func lockWorkFile(fd uintptr) error {
	var region windows.Overlapped
	return windows.LockFileEx(windows.Handle(fd), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &region)
}
