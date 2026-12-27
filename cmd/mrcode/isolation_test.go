package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// fileURL is a local folder or file as a file:// address.
func fileURL(path string) string {
	return (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(path), "/")}).String()
}

// byShell is one step written for the shell that runs it here.
func byShell(posix, powershell string) string {
	if runtime.GOOS == "windows" {
		return powershell
	}
	return posix
}

// ownGoCache gives the Go builds of a test a cache its sandbox may write: the
// one of the tests' own home folder.
func ownGoCache(t *testing.T) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOCACHE", filepath.Join(home, ".cache", "go-build"))
}

// holdsCorrected passes when a.txt holds the line "corrected".
var holdsCorrected = byShell("grep -qx corrected a.txt", "if (-not (Select-String -Quiet '^corrected$' a.txt)) { exit 1 }")

// testHome is the home all tests share, there until the last one ends.
var testHome string

// Tests never read or write the owner's real Mr. Code folders: every test in
// this package runs with a throwaway home and config folder.
func TestMain(m *testing.M) {
	// A test MCP server started by a test is this program again; it runs in
	// the home its parent made and is stopped from outside, so it makes none.
	if os.Getenv("MR_CODE_TEST_STDIO") != "" && slices.Contains(os.Args[1:], "stdio") {
		stdioFixture()
	}
	// Go keeps its module and build caches under HOME, and makes modules
	// read-only. A test that runs go would fill the temporary home with
	// them and the cleanup below would fail, leaving every run on disk.
	// The real caches are kept instead.
	for _, name := range []string{"GOMODCACHE", "GOCACHE"} {
		if out, err := exec.Command("go", "env", name).Output(); err == nil && os.Getenv(name) == "" {
			os.Setenv(name, strings.TrimSpace(string(out)))
		}
	}
	home, err := os.MkdirTemp("", "mrcode-test-home-")
	if err != nil {
		panic(err)
	}
	testHome = home
	useHome(func(name, value string) { os.Setenv(name, value) }, home)
	keychainOn = false
	// Nor is a model, a key or a setting of the owner's terminal ever used,
	// but in a live run. A mark one test copy leaves for the next one stays.
	for _, set := range os.Environ() {
		name, _, _ := strings.Cut(set, "=")
		if !strings.HasPrefix(name, "MR_CODE_TEST_") && os.Getenv("MRCODE_LIVE") == "" && (strings.HasPrefix(name, "MR_CODE_") || strings.HasPrefix(name, "OPENAI_") || strings.HasPrefix(name, "AWS_") || strings.HasSuffix(name, "_API_KEY") || name == "OLLAMA_BASE_URL") {
			os.Unsetenv(name)
		}
	}
	// No test starts a language server this machine happens to have (on
	// Windows, one installed there can start).
	if runtime.GOOS != "windows" {
		none := filepath.Join(home, "no-servers")
		err := os.Mkdir(none, 0700)
		for _, name := range []string{"gopls", "pyright-langserver", "typescript-language-server", "rust-analyzer"} {
			err = errors.Join(err, os.WriteFile(filepath.Join(none, name), []byte("#!/bin/sh\nexit 1\n"), 0700))
		}
		if err != nil {
			panic(err)
		}
		os.Setenv("PATH", none+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	code := m.Run()
	if err := os.RemoveAll(home); err != nil {
		fmt.Fprintln(os.Stderr, "the test home was not removed:", err)
		code = 1
	}
	os.Exit(code)
}

// ownSettings gives a test a home of its own, so settings it saves for every
// project never reach another test.
func ownSettings(t *testing.T) {
	useHome(t.Setenv, t.TempDir())
	clear(chosen)
	t.Cleanup(func() { clear(chosen) })
}
