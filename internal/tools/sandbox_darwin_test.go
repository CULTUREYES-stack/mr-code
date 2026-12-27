package tools

import (
	"net"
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

// A command with the network open does not reach the phone link's own door.
func TestACommandCannotReachThePhoneLink(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	home, err := os.MkdirTemp("/tmp", "mc") // a socket's path is short
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	place := filepath.Join(home, ".agent-phone", "nod.sock")
	if err := os.Mkdir(filepath.Dir(place), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", place)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	try := func(boxed bool) string {
		cmd := exec.Command("python3", "-I", "-c", "import socket,sys\nsocket.socket(socket.AF_UNIX).connect(sys.argv[1])", place)
		if boxed {
			if mode, _ := sandbox(cmd, t.TempDir(), "", true); mode != SandboxSeatbelt {
				t.Skip("no sandbox here")
			}
		}
		if cmd.Run() != nil {
			return "out"
		}
		return "in"
	}
	if plain, boxed := try(false), try(true); plain != "in" || boxed != "out" {
		t.Fatalf("without the box: %s, inside it: %s", plain, boxed)
	}
}
