package tools

import "golang.org/x/sys/unix"

// cloneFile makes a copy that takes no room until one of the two changes.
func cloneFile(from, to string) error { return unix.Clonefile(from, to, 0) }
