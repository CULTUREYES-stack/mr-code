//go:build darwin

package tools

import (
	"os"
	"os/exec"
	"path/filepath"
)

// wrapNative applies macOS's own sandbox. Reads stay broad because a build needs
// the toolchain. Writes are limited to the project and the real temp folders —
// and macOS puts temp files under /var/folders, not /tmp, which is why a build
// failed inside an earlier version of this profile.
func wrapNative(cmd *exec.Cmd, projectRoot string) SandboxMode {
	exe, err := exec.LookPath("sandbox-exec")
	if err != nil {
		return SandboxNone
	}
	profile := `(version 1)
(deny default)
(allow file-read*)
(allow file-write* (subpath "/dev") (subpath "/tmp") (subpath "/private/tmp") (subpath "/private/var/folders") (subpath "/var/folders"))
(allow process-exec)
(allow process-fork)
(allow signal)
(allow sysctl-read)
(allow mach-lookup)
(allow ipc-posix-shm)
`
	// The per-user temp folder, which is where compilers actually write.
	if tmp := os.TempDir(); tmp != "" {
		profile += `(allow file-write* (subpath "` + tmp + `"))
`
		if parent := filepath.Dir(tmp); parent != "" && parent != "/" {
			profile += `(allow file-write* (subpath "` + parent + `"))
`
		}
	}
	if projectRoot != "" {
		profile += `(allow file-write* (subpath "` + projectRoot + `"))
`
	}
	// A build writes its cache under the user's home; that is the last place it
	// needs, and it is the user's own area.
	if home, herr := os.UserHomeDir(); herr == nil && home != "" {
		for _, dir := range []string{"/Library/Caches", "/.cache", "/.cache/go-build", "/go", "/.cargo", "/.npm"} {
			profile += `(allow file-write* (subpath "` + home + dir + `"))
`
		}
	}
	// The rule that makes this worth having: no outbound network.
	profile += `(deny network*)
`
	args := append([]string{"-p", profile, cmd.Path}, cmd.Args[1:]...)
	cmd.Path = exe
	cmd.Args = append([]string{"sandbox-exec"}, args...)
	return SandboxSeatbelt
}
