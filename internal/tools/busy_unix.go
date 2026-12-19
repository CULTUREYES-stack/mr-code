//go:build !windows

package tools

import (
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// treeCPU is the processor time used so far by a command and every program
// it started: they share its process group (stopWhole gives it its own).
func treeCPU(pid int) (time.Duration, bool) {
	out, err := exec.Command("ps", "-A", "-o", "pgid=,time=").Output()
	if err != nil {
		return 0, false
	}
	var total time.Duration
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != strconv.Itoa(pid) {
			continue
		}
		total += psTime(fields[1])
	}
	return total, true
}

// psTime reads ps's time: [[dd-]hh:]mm:ss with optional hundredths.
func psTime(s string) time.Duration {
	var days float64
	if d, rest, ok := strings.Cut(s, "-"); ok {
		days, _ = strconv.ParseFloat(d, 64)
		s = rest
	}
	var seconds float64
	for _, part := range strings.Split(s, ":") {
		n, _ := strconv.ParseFloat(part, 64)
		seconds = seconds*60 + n
	}
	return time.Duration((days*86400 + seconds) * float64(time.Second))
}
