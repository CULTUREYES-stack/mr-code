package tools

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// treeCPU is the processor time used so far by a command and every program
// it started, followed by parent: a sandbox may start its own group. Linux's
// own count is read, since ps there gives only whole seconds.
func treeCPU(pid int) (time.Duration, map[int]bool, bool) {
	stats, err := filepath.Glob("/proc/[0-9]*/stat")
	if err != nil || len(stats) == 0 {
		return 0, nil, false
	}
	children := map[int][]int{}
	used := map[int]time.Duration{}
	for _, path := range stats {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if id, parent, cpu, ok := parseStat(string(data)); ok {
			children[parent] = append(children[parent], id)
			used[id] = cpu
		}
	}
	var total time.Duration
	seen := map[int]bool{}
	for queue := []int{pid}; len(queue) > 0; queue = queue[1:] {
		if id := queue[0]; !seen[id] {
			seen[id] = true
			total += used[id]
			queue = append(queue, children[id]...)
		}
	}
	return total, seen, true
}

// parseStat reads a /proc/<pid>/stat line: the program's id, its parent's,
// and its user and system time.
// shortcut: counts 100 ticks a second, Linux's USER_HZ everywhere it runs.
func parseStat(line string) (id, parent int, cpu time.Duration, ok bool) {
	head, rest, found := strings.Cut(line, " (")
	end := strings.LastIndex(rest, ") ")
	if !found || end < 0 {
		return 0, 0, 0, false
	}
	fields := strings.Fields(rest[end+2:])
	if len(fields) < 13 {
		return 0, 0, 0, false
	}
	id, err1 := strconv.Atoi(head)
	parent, err2 := strconv.Atoi(fields[1])
	user, err3 := strconv.ParseInt(fields[11], 10, 64)
	system, err4 := strconv.ParseInt(fields[12], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return 0, 0, 0, false
	}
	return id, parent, time.Duration(user+system) * 10 * time.Millisecond, true
}
