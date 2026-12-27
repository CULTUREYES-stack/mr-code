//go:build !windows && !linux

package tools

import (
	"testing"
	"time"
)

// ps writes processor time differently on each system.
func TestPsTime(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"0:00.12":    120 * time.Millisecond,
		"00:01:02":   62 * time.Second,
		"1-02:03:04": 26*time.Hour + 3*time.Minute + 4*time.Second,
		"12:34.50":   12*time.Minute + 34500*time.Millisecond,
	} {
		if got := psTime(in); got != want {
			t.Errorf("%s: %v, want %v", in, got, want)
		}
	}
	if used, _, ok := treeCPU(1 << 30); !ok || used != 0 {
		t.Fatalf("a group that does not exist: %v %v", used, ok)
	}
}
