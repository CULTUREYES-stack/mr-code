package main

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/nod/daemon"
	"github.com/CULTUREYES-stack/mr-code/internal/nod/tailscale"
)

// captureStdout runs fn with os.Stdout redirected to a pipe and returns what
// it printed.
func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = w
	done := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(r)
		done <- string(data)
	}()
	runErr := fn()
	_ = w.Close()
	os.Stdout = old
	out := <-done
	_ = r.Close()
	return out, runErr
}

// TestNodDaemonVersionLine: `mrcode nod-daemon --version` prints one line,
// the daemon's name and version, and returns nil.
func TestNodDaemonVersionLine(t *testing.T) {
	out, err := captureStdout(t, func() error {
		return run([]string{"mrcode", "nod-daemon", "--version"})
	})
	if err != nil {
		t.Fatalf("run nod-daemon --version: %v", err)
	}
	if out != "mrcode nod 0.2.8\n" {
		t.Fatalf("--version printed %q, want %q", out, "mrcode nod 0.2.8\n")
	}
}

// TestNodDaemonIsHiddenFromHelp: --help never mentions the hidden mode.
func TestNodDaemonIsHiddenFromHelp(t *testing.T) {
	out, err := captureStdout(t, func() error {
		return run([]string{"mrcode", "--help"})
	})
	if err != nil {
		t.Fatalf("run --help: %v", err)
	}
	if !strings.Contains(out, "Usage: mrcode") {
		t.Fatalf("--help lacks \"Usage: mrcode\": %q", out)
	}
	if strings.Contains(out, "nod-daemon") {
		t.Fatalf("--help lists the hidden nod-daemon mode:\n%s", out)
	}
}

// TestNodBinaryDefaultsToRunningExecutable: Nod is built into mrcode, so by
// default the bridge starts this very executable. NOD_BIN still overrides,
// and a missing NOD_BIN means no companion.
func TestNodBinaryDefaultsToRunningExecutable(t *testing.T) {
	t.Setenv("NOD_BIN", "")
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	got := nodBinary()
	if got == "" {
		t.Fatal("nodBinary() = empty, want the running executable")
	}
	if got != self {
		t.Fatalf("nodBinary() = %q, want the running executable %q", got, self)
	}
	t.Setenv("NOD_BIN", filepath.Join(t.TempDir(), "no-such-nod"))
	if got := nodBinary(); got != "" {
		t.Fatalf("nodBinary() with a missing NOD_BIN = %q, want empty", got)
	}
	// An existing NOD_BIN wins over the running executable.
	override := filepath.Join(t.TempDir(), "nod")
	if err := os.WriteFile(override, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NOD_BIN", override)
	if got := nodBinary(); got != override {
		t.Fatalf("nodBinary() with NOD_BIN = %q, want %q", got, override)
	}
}

// TestNodDaemonEnsureExitZeroWhenRunning: --ensure finds a healthy daemon
// already answering and returns nil at once, without starting another.
func TestNodDaemonEnsureExitZeroWhenRunning(t *testing.T) {
	base := ""
	if runtime.GOOS != "windows" {
		base = "/tmp"
	}
	dir, err := os.MkdirTemp(base, "mnod-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv(tailscale.BinEnv, "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	d, err := daemon.Start(daemon.Options{Dir: dir, Port: port})
	if err != nil {
		t.Fatalf("daemon.Start: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if !daemon.PingSocket(filepath.Join(dir, "nod.sock")) {
		t.Fatal("PingSocket on the live daemon = false, want true")
	}
	out, err := captureStdout(t, func() error {
		return runNodDaemon([]string{"--ensure", "--dir", dir})
	})
	if err != nil {
		t.Fatalf("runNodDaemon --ensure with a live daemon: %v", err)
	}
	if strings.TrimSpace(out) != "" {
		t.Fatalf("--ensure with a live daemon printed %q, want silence", out)
	}
	// The same daemon is still the one answering (no second one replaced it).
	if !daemon.PingSocket(d.SocketPath()) {
		t.Fatal("the live daemon stopped answering after --ensure")
	}
	if snap := d.Snapshot(); snap.Paired {
		t.Fatalf("a fresh daemon was paired unexpectedly: %+v", snap)
	}
}

// TestNodDaemonUnknownSubcommandIsAnError: a stray word is refused, not
// treated as a start.
func TestNodDaemonUnknownSubcommandIsAnError(t *testing.T) {
	err := runNodDaemon([]string{"bogus"})
	if err == nil {
		t.Fatal("runNodDaemon(\"bogus\") = nil, want an error")
	}
	if !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("error %q does not name the unknown subcommand", err)
	}
}

// TestNodDaemonRejectsExtraArguments: setup takes no positional arguments.
func TestNodDaemonRejectsExtraArguments(t *testing.T) {
	if err := runNodDaemon([]string{"setup", "extra"}); err == nil {
		t.Fatal("runNodDaemon(setup extra) = nil, want an error")
	}
	if err := runNodDaemon([]string{"--ensure", "extra"}); err == nil {
		t.Fatal("runNodDaemon(--ensure extra) = nil, want an error")
	}
}
