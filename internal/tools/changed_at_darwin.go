package tools

import (
	"os"
	"syscall"
)

// changedAt is when the system last saw the file change, whatever its date says.
func changedAt(info os.FileInfo) int64 {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return stat.Ctimespec.Nano()
	}
	return 0
}

func touchedAt(_ string, info os.FileInfo) int64 { return changedAt(info) }
