package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A folder without Git history must still produce a workspace fingerprint, and
// that fingerprint must change when a file changes. Without it no evidence can
// be verified in a new project.
func TestWorkspaceWithoutGit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(path, []byte("one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, 9<<20); err != nil {
		t.Fatal(err)
	}
	p := &Project{Root: dir}
	first := p.Workspace(context.Background())
	if first == "" {
		t.Fatal("no fingerprint without Git: evidence can never be verified here")
	}
	if again := p.Workspace(context.Background()); again != first {
		t.Fatal("fingerprint is not stable across identical states")
	}
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteAt([]byte("two\n"), (9<<20)-4)
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	if changed := p.Workspace(context.Background()); changed == "" || changed == first {
		t.Fatal("fingerprint did not change after a file changed")
	}
}

// Proof follows what a file holds and who may use it, never its size and
// time: an old file changed in place is seen, however large, and after a
// restart.
func TestProofTracksContentAndMode(t *testing.T) {
	ctx := context.Background()
	root, state := t.TempDir(), t.TempDir()
	project := func() *Project { return &Project{Root: root, StateDir: state} }
	old := time.Now().Add(-time.Hour)
	for name, size := range map[string]int64{"small.txt": 64, "large.bin": 64<<20 + 1} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	// look gives the fingerprint twice, so anything kept between two is used.
	look := func(p *Project) (string, map[string]string) {
		t.Helper()
		digest := p.Workspace(ctx)
		sums, err := p.FileSums(ctx)
		if err != nil || digest == "" || p.Workspace(ctx) != digest {
			t.Fatalf("the fingerprint is not steady: %q %v", digest, err)
		}
		return digest, sums
	}
	p := project()
	digest, sums := look(p)
	changed := func(how, name string, restart bool) {
		t.Helper()
		if restart {
			p = project()
		}
		now, after := look(p)
		if files := ChangedFiles(sums, after); now == digest || len(files) != 1 || files[0] != name {
			t.Errorf("%s of %s (restart=%t) was missed: %v", how, name, restart, files)
		}
		digest, sums = now, after
	}
	for _, restart := range []bool{false, true} {
		for _, name := range []string{"small.txt", "large.bin"} {
			path := filepath.Join(root, name)
			file, err := os.OpenFile(path, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			var first [1]byte
			_, _ = file.ReadAt(first[:], 0)
			first[0]++
			_, err = file.WriteAt(first[:], 0)
			file.Close()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, old, old); err != nil {
				t.Fatal(err)
			}
			changed("a change in place", name, restart)

			if err := os.Chmod(path, 0o400); err != nil {
				t.Fatal(err)
			}
			changed("a change of permissions", name, restart)
			if err := os.Chmod(path, 0o600); err != nil {
				t.Fatal(err)
			}
			digest, sums = look(p)
			_ = os.Chtimes(path, old, old)
		}
	}
	if now, after := look(project()); now != digest || len(ChangedFiles(sums, after)) != 0 {
		t.Error("files nobody changed look changed after a restart")
	}
}
