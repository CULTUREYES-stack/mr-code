package tools

import (
	"os"
	"os/exec"
)

func sandboxCommand(cmd *exec.Cmd) {
	if cmd == nil || os.Getuid() == 0 || os.Getenv("MRCODE_SANDBOX") == "" {
		return
	}
	home, _ := os.UserHomeDir()
	_, err := exec.LookPath("sandbox-exec")
	if err != nil || home == "" {
		return
	}
	profile := `(version 1)
(deny default)
(allow file-read* (subpath "` + home + `"))
(allow file-read* (subpath "/usr"))
(allow file-read* (subpath "/bin"))
(allow file-read* (subpath "/etc"))
(allow file-read* (subpath "/var"))
(allow file-read* (subpath "/dev"))
(allow file-read* (subpath "/tmp"))
(allow file-read* (subpath "/private/tmp"))
(allow file-read* (subpath "/System/Library"))
(allow file-read* (subpath "/Library/Developer/CommandLineTools"))
(allow file-read* (subpath "/opt/homebrew"))
(allow file-write* (subpath "` + home + `"))
(allow file-write* (subpath "/tmp"))
(allow file-write* (subpath "/private/tmp"))
(allow process-exec (subpath "/bin") (subpath "/usr/bin") (subpath "/opt/homebrew/bin") (subpath "/usr/local/bin"))
(allow process-fork)
(allow signal)
(allow sysctl-read)
`
	args := append([]string{"-p", profile}, cmd.Path)
	args = append(args, cmd.Args[1:]...)
	cmd.Path = "/usr/bin/sandbox-exec"
	cmd.Args = append([]string{"sandbox-exec"}, args...)
}
