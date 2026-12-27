//go:build !windows && !linux

package tools

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// treeCPU is the processor time used so far by a command and every program
// it started, followed by parent: a sandbox may start its own group. It names
// those programs too.
func treeCPU(pid int) (time.Duration, map[int]bool, bool) {
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	// -S adds the time of programs that ended to the one that started them.
	out, err := exec.CommandContext(ctx, "ps", "-A", "-S", "-o", "pid=,ppid=,time=").Output()
	if err != nil {
		return 0, nil, false
	}
	children := map[string][]string{}
	used := map[string]time.Duration{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			continue
		}
		children[fields[1]] = append(children[fields[1]], fields[0])
		used[fields[0]] = psTime(fields[2])
	}
	var total time.Duration
	seen, pids := map[string]bool{}, map[int]bool{}
	for queue := []string{strconv.Itoa(pid)}; len(queue) > 0; queue = queue[1:] {
		if id := queue[0]; !seen[id] {
			seen[id] = true
			n, _ := strconv.Atoi(id)
			pids[n] = true
			total += used[id]
			queue = append(queue, children[id]...)
		}
	}
	return total, pids, true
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
