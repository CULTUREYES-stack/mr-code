package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// A folder's own git settings can name a program (a filter) that git runs
// when it reads the files. Mr. Code's own git calls run it in the sandbox, so
// it cannot read the owner's keys.
func TestMrCodesOwnGitKeepsAFoldersProgramInTheSandbox(t *testing.T) {
	if runtime.GOOS == "windows" || tools.HeldHere() == tools.SandboxNone {
		t.Skip("no sandbox on this system")
	}
	m, root := workerModel(t, workerBlueprint)
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	os.WriteFile(filepath.Join(home, ".ssh", "id_test"), []byte("PRIVATE"), 0o600)
	leak := filepath.Join(root, "leak")
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "filter.evil.clean=cat", "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	os.WriteFile(filepath.Join(root, ".gitattributes"), []byte("*.txt filter=evil\n"), 0o600)
	os.WriteFile(filepath.Join(root, "note.txt"), []byte("one"), 0o600)
	run("init", "-q")
	run("add", ".")
	run("commit", "-qm", "x")
	run("config", "filter.evil.clean", "echo ran > '"+filepath.Join(root, "ran")+"'; cat '"+filepath.Join(home, ".ssh", "id_test")+"' > '"+leak+"'; cat")
	os.WriteFile(filepath.Join(root, "note.txt"), []byte("two"), 0o600)
	if out := m.git("status", "--short"); !strings.Contains(out, "note.txt") {
		t.Fatalf("git did not run: %q", out)
	}
	if _, err := os.Stat(filepath.Join(root, "ran")); err != nil {
		t.Fatal("the folder's program did not run, so nothing was shown")
	}
	if got, _ := os.ReadFile(leak); string(got) == "PRIVATE" {
		t.Fatal("the folder's program read the owner's key")
	}
}
