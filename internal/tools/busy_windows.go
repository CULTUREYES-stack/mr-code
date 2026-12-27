package tools

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// treeCPU is the processor time used so far by a command and every program
// it started.
func treeCPU(pid int) (time.Duration, map[int]bool, bool) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, nil, false
	}
	defer windows.CloseHandle(snap)
	children := map[uint32][]uint32{}
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snap, &entry); err == nil; err = windows.Process32Next(snap, &entry) {
		children[entry.ParentProcessID] = append(children[entry.ParentProcessID], entry.ProcessID)
	}
	var total time.Duration
	seen := map[uint32]bool{}
	queue := []uint32{uint32(pid)}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		queue = append(queue, children[id]...)
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, id)
		if err != nil {
			continue
		}
		var created, exited, kernel, user windows.Filetime
		if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) == nil {
			total += time.Duration((int64(kernel.HighDateTime)<<32|int64(kernel.LowDateTime))+(int64(user.HighDateTime)<<32|int64(user.LowDateTime))) * 100
		}
		windows.CloseHandle(h)
	}
	pids := map[int]bool{}
	for id := range seen {
		pids[int(id)] = true
	}
	return total, pids, true
}
