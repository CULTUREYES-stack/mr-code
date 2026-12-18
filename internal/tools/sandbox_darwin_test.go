package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A command does not write what runs later outside the sandbox (cargo's home,
// ~/go/bin, npx's packages); it writes the download caches, and npm uses
// Mr. Code's own.
func TestTheSandboxKeepsWhatRunsLater(t *testing.T) {
	cmd := exec.Command("/bin/true")
	if mode, _ := sandbox(cmd, t.TempDir(), "", false); mode != SandboxSeatbelt {
		t.Skip("no sandbox here")
	}
	rules := strings.Join(cmd.Args, " ")
	home, _ := os.UserHomeDir()
	for _, place := range []string{".cargo", "go", ".npm"} {
		if strings.Contains(rules, sbplString(filepath.Join(home, place))+")") {
			t.Errorf("commands may write %s", place)
		}
	}
	for _, cache := range []string{"go/pkg", ".cargo/registry", "Library/pnpm/store"} {
		if !strings.Contains(rules, sbplString(filepath.Join(home, cache))) {
			t.Errorf("the download cache %s is closed", cache)
		}
	}
	env := strings.Join(sandboxEnv(nil, false), " ")
	if !strings.Contains(env, "npm_config_cache="+toolCache()) || strings.Contains(env, "CARGO_HOME=") {
		t.Errorf("npm does not use Mr. Code's own cache, or cargo lost its home: %s", env)
	}
}
