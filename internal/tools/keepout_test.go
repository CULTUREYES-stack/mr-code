package tools

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A file others work on can be read by a command and changed by none, in the
// sandbox or outside it. The rest of the project, and the owner, are free.
func TestFilesOthersWorkOnAreClosedToACommand(t *testing.T) {
	if sandboxAvailableForTest() == SandboxNone {
		t.Skip("no sandbox here")
	}
	for _, outside := range []bool{false, true} {
		root := t.TempDir()
		write := func(name string) {
			path := filepath.Join(root, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("theirs\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range []string{"a.txt", "deep/in/b.txt", "area/c.txt", "free.txt"} {
			write(name)
		}
		p := &Project{Root: root, StateDir: t.TempDir(), ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
		base := t.Context()
		if outside {
			base = context.WithValue(base, outsideKey{}, "a test")
		}
		ctx := KeepOut(base, []string{"a.txt", "deep/in/b.txt", "area/", "new.txt", ".", "../x"})
		tries := []string{"echo x > a.txt", "rm a.txt", "echo x > t && mv -f t a.txt", "echo x > area/c.txt", "echo x > area/n.txt", "rm -rf area"}
		if runtime.GOOS == "darwin" {
			tries = append(tries, "mv deep/in deep/out", "mv deep gone", "echo x > new.txt", "echo x > A.TXT")
		}
		for _, command := range tries {
			got, err := p.RunCommand(ctx, command, 20*time.Second)
			if err == nil || got.Execution == nil || got.Execution.Status != "failed" {
				t.Errorf("outside %t, %s: %v\n%s", outside, command, err, got.Content)
			}
			if command == "echo x > a.txt" && (!strings.Contains(got.Content, "A Coder holds a.txt") || strings.Contains(got.Content, "outside_sandbox true")) {
				t.Errorf("outside %t: %s", outside, got.Content)
			}
		}
		for _, name := range []string{"a.txt", "deep/in/b.txt", "area/c.txt"} {
			if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != "theirs\n" {
				t.Errorf("outside %t, %s: %q %v", outside, name, got, err)
			}
		}
		fine := []string{"cat a.txt area/c.txt", "echo x > free.txt", "echo x > deep/in/other.txt"}
		if outside && runtime.GOOS == "darwin" {
			fine = append(fine, "/bin/ps -p 1", `/usr/bin/sandbox-exec -p "(version 1)(allow default)" /usr/bin/true`)
		}
		for _, command := range fine {
			if got, err := p.RunCommand(ctx, command, 20*time.Second); err != nil || got.Execution.Status != "passed" {
				t.Errorf("outside %t, %s: %v\n%s", outside, command, err, got.Content)
			}
		}
		if got, err := p.RunCommand(OwnerCommand(ctx), "echo mine > a.txt", 20*time.Second); err != nil || got.Execution.Status != "passed" {
			t.Errorf("the owner's own command: %v\n%s", err, got.Content)
		}
	}
}

// Only a refusal that names a closed file is blamed on the lock.
func TestOnlyAClosedFileIsBlamedOnTheLock(t *testing.T) {
	files := []string{"src/a.txt"}
	for output, want := range map[string]bool{
		"sh: src/a.txt: Operation not permitted":               true,
		"mv: rename src to gone: Operation not permitted":      true,
		"touch: a.txt: Read-only file system":                  true,
		"ls: /Users/me/Desktop: Operation not permitted":       false,
		"src/a.txt is odd\nls: /Desk: Operation not permitted": false,
		"src/a.txt: no such file or directory":                 false,
		"sh: src/other.txt: Operation not permitted":           false,
		"rm: /tmp/p/src/a.txt: Operation not permitted":        true,
		"mv: rename /tmp/p/src to x: Operation not permitted":  true,
	} {
		if got := keptOutWords(output, files) != ""; got != want {
			t.Errorf("%q: %t", output, got)
		}
	}
	if keptOutWords("sh: a.txt: Operation not permitted", nil) != "" {
		t.Error("nothing was closed")
	}
}
