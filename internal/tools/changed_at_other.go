//go:build !darwin && !linux

package tools

import "os"

func changedAt(os.FileInfo) int64 { return 0 }
