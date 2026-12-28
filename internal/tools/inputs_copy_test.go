package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestApprovedDataComesBackFromItsCopy(t *testing.T) {
	for _, shared := range []bool{true, false} {
		if !shared {
			old := shareFile
			t.Cleanup(func() { shareFile = old })
			shareFile = func(string, string) error { return errors.ErrUnsupported }
		}
		root, dir, aside := t.TempDir(), filepath.Join(t.TempDir(), "copies"), t.TempDir()
		outside := filepath.Join(t.TempDir(), "far.csv")
		put := func(path, text string) {
			t.Helper()
			if err := os.WriteFile(path, []byte(text), 0o640); err != nil {
				t.Fatal(err)
			}
		}
		a, b := filepath.Join(root, "a.csv"), filepath.Join(root, "b.csv")
		put(a, "1,2")
		put(b, "3,4")
		put(outside, "5,6")
		p, ctx := &Project{Root: root}, context.Background()
		names := []string{"*.csv", filepath.ToSlash(outside)}
		was, err := p.Inputs(ctx, names, nil)
		if err != nil || len(was) != 3 {
			t.Fatal(was, err)
		}
		if !shared {
			if err := p.KeepInputs(ctx, dir, was, 6); err == nil || !strings.Contains(err.Error(), "data_copy_mb") {
				t.Fatalf("more was copied than allowed: %v", err)
			}
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Fatalf("%d files were copied for nothing", len(left))
			}
		}
		twice := map[string]Input{"a.csv": was["a.csv"], "same.csv": was["a.csv"]}
		if err := p.KeepInputs(ctx, t.TempDir(), twice, 3); !shared && err != nil {
			t.Fatalf("the same content was counted twice: %v", err)
		}
		if err := p.KeepInputs(ctx, dir, was, 1<<20); err != nil {
			t.Fatal(err)
		}
		// The copy is its own: a write to the data does not reach it.
		put(a, "9,9")
		put(outside, "8,8")
		other := filepath.Join(t.TempDir(), "other.csv")
		put(other, "not data")
		if err := os.Remove(b); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, b); err != nil && runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		now, err := p.Inputs(ctx, names, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.PutBackInputs(ctx, dir, aside, was, now); err != nil {
			t.Fatal(err)
		}
		back, err := p.Inputs(ctx, names, nil)
		if err != nil || len(back) != 3 {
			t.Fatal(back, err)
		}
		for name, file := range was {
			if back[name].Sum != file.Sum || back[name].Rights != file.Rights {
				t.Errorf("shared %v: %s is %+v, was %+v", shared, name, back[name], file)
			}
		}
		if got, _ := os.ReadFile(other); string(got) != "not data" {
			t.Errorf("it was written through a link: %q", got)
		}
		if got, _ := os.ReadFile(filepath.Join(aside, asideName(filepath.ToSlash(outside)))); string(got) != "8,8" {
			t.Errorf("what was replaced outside the project is not kept: %q", got)
		}
		// A file added since is set aside, and changed rights come back.
		added := filepath.Join(root, "added.csv")
		put(added, "7,7")
		if err := os.Chmod(a, 0o600); err != nil {
			t.Fatal(err)
		}
		if now, err = p.Inputs(ctx, names, nil); err != nil {
			t.Fatal(err)
		}
		if err := p.PutBackInputs(ctx, dir, aside, was, now); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(added); !os.IsNotExist(err) {
			t.Error("a file added since is still among the data")
		}
		if got, _ := os.ReadFile(filepath.Join(aside, asideName("added.csv"))); string(got) != "7,7" {
			t.Errorf("a file added since is lost: %q", got)
		}
		if back, err = p.Inputs(ctx, names, nil); err != nil || back["a.csv"].Rights != was["a.csv"].Rights {
			t.Errorf("rights: %+v, were %+v %v", back["a.csv"], was["a.csv"], err)
		}
		// One that changes between the reading and the copy is refused.
		put(a, "4,4")
		if err := p.KeepInputs(ctx, t.TempDir(), was, 1<<20); err == nil || !strings.Contains(err.Error(), "changed while") {
			t.Errorf("a file that changed was kept as approved: %v", err)
		}
		// A spoiled copy is never put back, and nothing is touched.
		put(a, "9,9")
		put(filepath.Join(dir, was["a.csv"].Sum), "spoiled")
		if now, err = p.Inputs(ctx, names, nil); err != nil {
			t.Fatal(err)
		}
		if err := p.PutBackInputs(ctx, dir, t.TempDir(), was, now); err == nil {
			t.Error("a spoiled copy was put back")
		}
		if got, _ := os.ReadFile(a); string(got) != "9,9" {
			t.Errorf("the data was touched: %q", got)
		}
	}
}
