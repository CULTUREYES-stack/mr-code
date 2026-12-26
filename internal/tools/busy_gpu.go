package tools

import (
	"context"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// gpuUse says whether any of these programs works on an NVIDIA card now, and
// whether the card said anything about them at all.
// shortcut: other makers' cards, and programs a container hides behind other
// ids, are not seen; the owner is told so.
func gpuUse(pids map[int]bool) (working, seen bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nvidia-smi", "pmon", "-c", "1", "-s", "u").Output()
	if err != nil {
		return false, false
	}
	return gpuRows(string(out), pids)
}

// gpuRows reads nvidia-smi pmon's table by the names in its first line: what
// stands between type and command is the use of each part of the card, "-"
// where it gives none.
func gpuRows(table string, pids map[int]bool) (working, seen bool) {
	pidAt, from, to := -1, -1, -1
	for _, line := range strings.Split(table, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && strings.HasPrefix(fields[0], "#") {
			names := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "#"))
			if at := slices.Index(names, "pid"); at >= 0 {
				pidAt, from, to = at, slices.Index(names, "type")+1, slices.Index(names, "command")
			}
			continue
		}
		if pidAt < 0 || from <= 0 || to < from || len(fields) <= max(pidAt, to) {
			continue
		}
		if pid, err := strconv.Atoi(fields[pidAt]); err != nil || !pids[pid] {
			continue
		}
		for _, field := range fields[from:to] {
			if use, err := strconv.Atoi(field); err == nil {
				seen = true
				working = working || use > 0
			}
		}
	}
	return working, seen
}
