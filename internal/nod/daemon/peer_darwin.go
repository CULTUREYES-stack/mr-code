package daemon

import (
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// peerPID is the process id on the other end of a unix socket connection.
func peerPID(c net.Conn) int {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0
	}
	pid := 0
	_ = raw.Control(func(fd uintptr) {
		if v, err := unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID); err == nil {
			pid = v
		}
	})
	return pid
}

func stopProcess(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }
