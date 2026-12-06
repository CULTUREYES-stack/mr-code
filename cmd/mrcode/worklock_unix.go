//go:build darwin || linux

package main

import "golang.org/x/sys/unix"

func lockWorkFile(fd uintptr) error {
	return unix.Flock(int(fd), unix.LOCK_EX|unix.LOCK_NB)
}
