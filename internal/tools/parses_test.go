package tools

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A command the shell cannot read is named without running any of it.
func TestACommandIsReadWithoutRunning(t *testing.T) {
	p := &Project{Root: t.TempDir()}
	mark := filepath.Join(p.Root, "ran")
	good, bad := []string{"echo x > '" + mark + "'", "no-such-program 'a b'"}, []string{"echo 'x", "echo x > '" + mark + "'; echo 'y"}
	if runtime.GOOS != "windows" {
		good = append(good, "set -e\ncat <<'E' > '"+mark+"'\n'\nE")
		bad = append(bad, "if true; then echo", "node -e \"a('b\")\"")
	}
	for _, command := range good {
		if why := p.Unreadable(t.Context(), command); why != "" {
			t.Errorf("%q: %s", command, why)
		}
	}
	for _, command := range bad {
		if p.Unreadable(t.Context(), command) == "" {
			t.Errorf("%q is read", command)
		}
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("a command ran")
	}
}
