package main

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestVerifyCatchesAFailure is the point of the self-check: if it passed when
// something was broken, it would be worse than nothing. A human cannot test
// everything, so the machine must fail loudly instead.
func TestVerifyCatchesAFailure(t *testing.T) {
	t.Setenv("MRCODE_SANDBOX", "off")
	r := checkSandboxBlocksNetwork()
	if r.Passed {
		t.Fatal("the network check passed with the sandbox turned off")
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

func TestVerifyJourneyThroughBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture uses the POSIX shell")
	}
	binary := binFor(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	for _, result := range checkWholeJourney(binary, t.TempDir()) {
		if !result.Passed {
			t.Errorf("%s: %s", result.Name, result.Detail)
		}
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
