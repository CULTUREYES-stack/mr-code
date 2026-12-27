package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A sandbox the owner turned off is told, never counted as passed.
func TestVerifySaysTheSandboxIsOff(t *testing.T) {
	t.Setenv("MRCODE_SANDBOX", "off")
	r := checkSandboxBlocksNetwork()
	if r.State != checkSkipped {
		t.Fatal("the network check counted with the sandbox turned off")
	}
	if !strings.Contains(r.Detail, "turned the sandbox off") {
		t.Fatalf("the failure does not say why: %q", r.Detail)
	}
}

// TestVerifyReportsInWords covers the other half: every result carries a line an
// owner can read, not a code.
func TestVerifyReportsInWords(t *testing.T) {
	r := checkBinaryStarts(binFor(t))
	if r.Detail == "" {
		t.Fatal("a check reported no words at all")
	}
	if len(r.Name) < 5 {
		t.Fatalf("a check has no readable name: %q", r.Name)
	}
}

// The whole journey runs through the real program and leaves the owner's home
// as it was; a program that does not do the work fails it.
func TestVerifyJourney(t *testing.T) {
	home, config := os.Getenv("HOME"), os.Getenv("XDG_CONFIG_HOME")
	exe, err := builtProgram()
	if err != nil {
		t.Fatal(err)
	}
	results := checkJourney(exe, t.TempDir())
	if len(results) != 4 {
		t.Errorf("%d steps ran: %+v", len(results), results)
	}
	for _, r := range results {
		if r.State != checkPassed {
			t.Errorf("%s: %s", r.Name, r.Detail)
		}
	}
	if os.Getenv("HOME") != home || os.Getenv("XDG_CONFIG_HOME") != config {
		t.Error("the home folder was not put back")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if results := checkJourney(git, t.TempDir()); len(results) != 1 || results[0].State != checkFailed {
		t.Errorf("another program passed: %+v", results)
	}
}

// binFor builds the real binary once so the check runs it, not a stub.
func binFor(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "mrcode")
	cmd := exec.Command("go", "build", "-o", out, ".")
	cmd.Dir = "."
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, b)
	}
	return out
}
