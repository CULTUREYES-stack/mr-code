package daemon

import (
	"os"
	"os/exec"
)

// SpawnDetached starts path with args in the background, detached from this
// terminal (DetachAttr), with stdin, stdout and stderr on os.DevNull and env
// as given. A nil error means the process was started; the caller waits for
// the daemon to answer on its transport instead of waiting for the process.
func SpawnDetached(path string, args []string, env []string) error {
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	cmd := exec.Command(path, args...)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devNull, devNull, devNull
	cmd.SysProcAttr = DetachAttr()
	if err := cmd.Start(); err != nil {
		devNull.Close()
		return err
	}
	devNull.Close()
	go func() { _ = cmd.Wait() }()
	return nil
}
