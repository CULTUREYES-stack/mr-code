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

// Undoing a command leaves what others changed while it ran, by an edit of
// theirs or by a command of theirs.
func TestUndoOfACommandLeavesWhatOthersDidMeanwhile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the command is sh")
	}
	root := t.TempDir()
	p := &Project{Root: root, StateDir: t.TempDir(), ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	if !p.checkpointsOn() {
		t.Skip("no git here")
	}
	for _, name := range []string{"mine.txt", "edited.txt", "ran.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("before\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() {
		ctx := NotMine(context.Background(), func(file string) bool { return file == "ran.txt" })
		_, err := p.RunCommand(ctx, "echo after > mine.txt; touch started; while ! test -e go; do sleep 0.05; done; rm started go", 30*time.Second)
		done <- err
	}()
	for until := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(root, "started")); err == nil {
			break
		} else if time.Now().After(until) {
			t.Fatal("the command did not start")
		}
	}
	edit := func() error { return os.WriteFile(filepath.Join(root, "edited.txt"), []byte("theirs\n"), 0o644) }
	if err, lost := p.recordStep(context.Background(), "edit edited.txt", edit, "edited.txt"); err != nil || lost != nil {
		t.Fatal(err, lost)
	}
	for _, name := range []string{"ran.txt", "go"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("theirs\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	preview, err := p.rewindStep(false, "", nil)
	if err != nil || !strings.Contains(preview, "mine.txt") || strings.Contains(preview, "edited.txt") || strings.Contains(preview, "ran.txt") {
		t.Fatalf("%v\n%s", err, preview)
	}
}
