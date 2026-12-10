package main

import (
	"runtime"
	"testing"
)

// TestSelfCheckRender covers the 2.6 check: the screen can decide its colour,
// draw a frame without a terminal, and does not capture the mouse.
func TestSelfCheckRender(t *testing.T) {
	if err := selfCheck("render"); err != nil {
		t.Fatal(err)
	}
}

// TestSelfCheckThemes covers 5.3's theme check: no two themes are the same.
func TestSelfCheckThemes(t *testing.T) {
	if err := selfCheck("themes"); err != nil {
		t.Fatal(err)
	}
}

// TestSelfCheckRefusesAWrongPlatform covers the rule that a claim about a
// platform is made only after it ran there.
func TestSelfCheckRefusesAWrongPlatform(t *testing.T) {
	other := "linux"
	if runtime.GOOS == "linux" {
		other = "windows"
	}
	if err := selfCheck("platform-" + other); err == nil {
		t.Fatalf("a claim about %s was accepted while running on %s", other, runtime.GOOS)
	}
	if err := selfCheck("platform-" + runtime.GOOS); err != nil {
		t.Fatalf("this platform was not accepted: %v", err)
	}
}

// TestSelfCheckUnknown is a guard: an unknown check must fail loudly rather than
// pass silently.
func TestSelfCheckUnknown(t *testing.T) {
	if err := selfCheck("nothing-of-the-sort"); err == nil {
		t.Fatal("an unknown self-check passed")
	}
}
