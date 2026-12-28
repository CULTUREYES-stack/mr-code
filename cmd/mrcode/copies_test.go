package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// A separate copy carries the owner's unsaved work, keeps the project's
// settings, brings its changes back as one step /undo takes back, stops on
// a file changed in both, and is removed with /worktree drop.
func TestASeparateCopyComesBack(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("APPDATA", filepath.Join(home, "AppData"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, name := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(name, "Owner")
	}
	for _, name := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(name, "owner@example.com")
	}
	root, _ := filepath.EvalSymlinks(t.TempDir())
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	read := func(dir, name string) string { data, _ := os.ReadFile(filepath.Join(dir, name)); return string(data) }
	write := func(dir, name, text string) { _ = os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644) }
	run("init", "-q")
	write(root, "a.txt", "one\n")
	write(root, "MRCODE.md", "Be brief.\n\n"+tools.RecordStart+"\nplan A\n"+tools.RecordEnd+"\n")
	write(root, ".gitignore", "*.log\n")
	run("add", ".")
	run("commit", "-qm", "start")
	links := os.Symlink("a.txt", filepath.Join(root, "link")) == nil
	write(root, "a.txt", "two\n")     // not committed
	write(root, "new.txt", "fresh\n") // not added
	box, err := sessionDir(root)
	if err != nil {
		t.Fatal(err)
	}
	markFolder(box, root)
	_ = writeState(filepath.Join(box, "permission"), []byte("trusted"), false)
	owner := testModel()
	owner.root, owner.stateDir = root, box
	if err := owner.setTrust(true); err != nil {
		t.Fatal(err)
	}

	parent := testModel()
	parent.root, parent.stateDir = root, box
	parent.handleWorktree("/worktree new")
	dir := parent.nextProject
	if dir == "" || read(dir, "a.txt") != "two\n" || read(dir, "new.txt") != "fresh\n" {
		t.Fatalf("copy %q: %q %q · %s", dir, read(dir, "a.txt"), read(dir, "new.txt"), parent.blocks[len(parent.blocks)-1].body)
	}
	gotBox, gotParent, ok := copyParent(dir)
	if !ok || !samePath(gotBox, box) || gotParent != root {
		t.Fatalf("parent: %q %q %v", gotBox, gotParent, ok)
	}

	m := testModel()
	m.root = dir
	m.stateDir, _ = sessionDir(dir)
	m.copyBox, m.copyOf = gotBox, gotParent
	if level, set := m.savedLevel(); !set || level != "trusted" {
		t.Fatalf("the copy lost the project's permission: %q", level)
	}
	if trusted, _ := m.trustProject(); !trusted {
		t.Fatal("the copy lost the project's trust")
	}
	// The tools work in the copy, and its undo is its own.
	project, err := tools.NewProject(dir, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	project.StateDir = m.stateDir
	registry, _ := agent.NewToolRegistry(project.Tools()...)
	call := func(name string, args map[string]any) string {
		raw, _ := json.Marshal(args)
		result, err := registry.Lookup(name).Call(context.Background(), raw)
		if err != nil || result.IsError {
			t.Fatalf("%s: %v %s", name, err, result.Content)
		}
		return result.Content
	}
	if !strings.Contains(call("read_file", map[string]any{"path": "a.txt"}), "two") {
		t.Fatal("read in the copy")
	}
	call("edit_file", map[string]any{"path": "a.txt", "old": "two", "new": "edited"})
	call("run_command", map[string]any{"command": "echo made > c.txt"})
	if read(dir, "c.txt") == "" || read(root, "c.txt") != "" {
		t.Fatal("the command did not run in the copy alone")
	}
	undo := func(selection string) {
		_, confirm, err := project.RewindPreview(false)
		if err == nil {
			_, err = project.Rewind(false, confirm+selection)
		}
		if err != nil {
			t.Fatalf("undo in the copy: %v", err)
		}
	}
	undo(".1")
	undo("")
	if read(dir, "a.txt") != "two\n" || read(dir, "c.txt") != "" {
		t.Fatalf("undo in the copy: %q", read(dir, "a.txt"))
	}
	// A plan record written in the copy never replaces the project's own.
	write(dir, "MRCODE.md", "Be brief. Use tabs.\n\n"+tools.RecordStart+"\nplan B\n"+tools.RecordEnd+"\n")
	write(dir, "a.txt", "three\n")
	write(dir, "b.txt", "added\n")
	_ = os.Remove(filepath.Join(dir, "new.txt"))
	if to, _ := os.Readlink(filepath.Join(dir, "link")); links && to != "a.txt" {
		t.Fatalf("the copy has no link: %q", to)
	}
	m.handleWorktree("/worktree back")
	if m.menu == nil {
		t.Fatalf("no card: %s", m.blocks[len(m.blocks)-1].body)
	}
	if links {
		_ = os.Remove(filepath.Join(dir, "link"))
		_ = os.Symlink("b.txt", filepath.Join(dir, "link"))
	} else {
		write(dir, "b.txt", "added, later\n")
	}
	m.menu.items[0].pick(&m)
	if said := m.blocks[len(m.blocks)-1].body; !strings.Contains(said, "changed since this list opened") || read(root, "a.txt") != "two\n" {
		t.Fatalf("an old list was brought back: %s", said)
	}
	write(dir, "b.txt", "added\n")
	m.menu = nil
	m.handleWorktree("/worktree back")
	if m.menu == nil {
		t.Fatalf("no card: %s", m.blocks[len(m.blocks)-1].body)
	}
	m.menu.items[0].pick(&m)
	if got := read(root, "MRCODE.md"); !strings.Contains(got, "Use tabs.") || !strings.Contains(got, "plan A") || strings.Contains(got, "plan B") {
		t.Fatalf("MRCODE.md: %q", got)
	}
	if read(root, "a.txt") != "three\n" || read(root, "b.txt") != "added\n" || read(root, "new.txt") != "" {
		t.Fatalf("not brought back: %s", m.blocks[len(m.blocks)-1].body)
	}
	if to, _ := os.Readlink(filepath.Join(root, "link")); links && to != "b.txt" {
		t.Fatalf("a link did not come back as one: %q", to)
	}
	home2, _ := tools.NewProject(root, nil)
	home2.StateDir = box
	if preview, _, err := home2.RewindPreview(false); err != nil || !strings.Contains(preview, "copy") {
		t.Fatalf("/undo does not hold it: %q %v", preview, err)
	}

	m.menu = nil
	write(dir, "a.txt", "four\n")
	write(root, "a.txt", "theirs\n")
	m.handleWorktree("/worktree back")
	if m.menu != nil || !strings.Contains(m.blocks[len(m.blocks)-1].body, "a.txt") || read(root, "a.txt") != "theirs\n" {
		t.Fatalf("a file changed in both came back: %s", m.blocks[len(m.blocks)-1].body)
	}

	write(dir, "debug.log", "kept nowhere else")
	m.handleWorktree("/worktree drop")
	if detail := m.menu.items[0].detail; !strings.Contains(detail, "debug.log") {
		t.Fatalf("what git ignores is not named: %q", detail)
	}
	m.menu.items[0].pick(&m)
	if _, err := os.Stat(dir); !os.IsNotExist(err) || m.nextProject != root {
		t.Fatalf("not removed: %v %q", err, m.nextProject)
	}
	for _, p := range knownProjectList(10) {
		if _, _, copy := copyParent(p.folder); copy {
			t.Fatal("a copy is listed as a project")
		}
	}
}
