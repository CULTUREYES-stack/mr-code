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

// Approved data is read by content and rights; a file written over in place is
// noticed even when its size and date say nothing.
func TestInputsNoticeEveryChange(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	put := func(full, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(root, "rows", "a.csv"), "1,2")
	put(filepath.Join(root, "rows", "deep", "b.csv"), "3,4")
	put(filepath.Join(root, "rows", "notes.txt"), "no data")
	put(filepath.Join(outside, "c.csv"), "5,6")
	p := &Project{Root: root}
	for want, names := range map[int][]string{
		3: {"rows/"}, 1: {"rows/*.csv"}, 2: {"./rows/a.csv", filepath.ToSlash(outside)}, 0: {"none.csv"},
	} {
		got, err := p.Inputs(context.Background(), names, nil)
		if err != nil || len(got) != want {
			t.Errorf("%q: %v %v", names, got, err)
		}
	}
	if link := filepath.Join(root, "linked", "more"); os.MkdirAll(filepath.Dir(link), 0o755) == nil && os.Symlink(outside, link) == nil {
		if got, err := p.Inputs(context.Background(), []string{"linked"}, nil); err == nil || !strings.Contains(err.Error(), "linked/more is a link to another folder") {
			t.Errorf("a linked folder is left out in silence: %v %v", got, err)
		}
	}
	// Signs in a real name are not a pattern, and a link to nowhere is no data.
	put(filepath.Join(root, "app", "[id]", "one.csv"), "7,8")
	_ = os.Symlink(filepath.Join(root, "nowhere"), filepath.Join(root, "app", "[id]", "gone.csv"))
	if got, err := p.Inputs(context.Background(), []string{"app/[id]"}, nil); err != nil || len(got) != 1 {
		t.Errorf("app/[id]: %v %v", got, err)
	}
	put(filepath.Join(root, "rows", ".DS_Store"), "looked at")
	was, err := p.Inputs(context.Background(), []string{"rows"}, nil)
	if _, there := was["rows/.DS_Store"]; there {
		t.Error("looking at the data changes it")
	}
	if err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(root, "rows", "a.csv")
	info, err := os.Stat(full)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	put(full, "9,9")
	if err := os.Chtimes(full, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	known := was
	if runtime.GOOS == "windows" {
		known = nil // It is read again at the start and at the final proof.
	}
	now, err := p.Inputs(context.Background(), []string{"rows"}, known)
	if err != nil || now["rows/a.csv"].Sum == was["rows/a.csv"].Sum || now["rows/deep/b.csv"] != was["rows/deep/b.csv"] {
		t.Fatalf("%v\nwas %v %v", now, was, err)
	}
}
