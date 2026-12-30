package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Another folder is a permission, not a wall: the owner is asked with the
// folder named, and a yes does it.
func TestAnotherFolderIsReadAndChangedOnceTheOwnerSaysYes(t *testing.T) {
	root, other := t.TempDir(), realPath(t.TempDir())
	if err := os.MkdirAll(filepath.Join(other, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(other, "docs"), 0755); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(other, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("docs/guide.md", "the guide\n")
	write(".env", "KEY=hidden")
	write("private.txt", "hidden words")
	write(IgnoreFile, "private.txt\n")
	yes := true
	var asked []string
	p, err := NewProject(root, func(_ context.Context, action, detail string) (bool, error) {
		asked = append(asked, action+"\n"+detail)
		return yes, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	args := func(v map[string]any) json.RawMessage { raw, _ := json.Marshal(v); return raw }

	got, err := p.read(ctx, args(map[string]any{"path": filepath.Join(other, "docs", "guide.md")}))
	if err != nil || got.IsError || !strings.Contains(got.Content, "the guide") {
		t.Fatalf("read: %+v %v", got, err)
	}
	if len(asked) != 1 || asked[0] != ReadFolderAction+"\nFolder: "+other {
		t.Fatalf("the owner was asked %q, want the project folder %s", asked, other)
	}
	if got, _ = p.list(ctx, args(map[string]any{"path": other})); !strings.Contains(got.Content, "docs/guide.md") || strings.Contains(got.Content, "private.txt\n") {
		t.Fatalf("list: %+v", got)
	}
	if got, _ = p.search(ctx, args(map[string]any{"path": other, "query": "guide"})); !strings.Contains(got.Content, "docs/guide.md:1") {
		t.Fatalf("search: %+v", got)
	}
	for _, name := range []string{".env", "private.txt"} {
		if got, _ = p.read(ctx, args(map[string]any{"path": filepath.Join(other, name)})); !got.IsError || strings.Contains(got.Content, "hidden") {
			t.Fatalf("%s was read in another folder: %+v", name, got)
		}
	}

	asked = nil
	file := filepath.Join(other, "docs", "new.md")
	if got, err = p.edit(ctx, args(map[string]any{"path": file, "content": "new\n"})); err != nil || got.IsError {
		t.Fatalf("edit: %+v %v", got, err)
	}
	if len(asked) != 1 || !strings.HasPrefix(asked[0], "Edit file\nPath: "+file+"\n"+OutsideLine+other+"\n") {
		t.Fatalf("the card must name the full path and the folder: %q", asked)
	}
	yes = false
	if got, _ = p.edit(ctx, args(map[string]any{"path": file, "content": "changed\n"})); !got.IsError {
		t.Fatalf("a declined edit: %+v", got)
	}
	if data, _ := os.ReadFile(file); string(data) != "new\n" {
		t.Fatalf("a declined edit changed the file: %q", data)
	}
}

func TestKeysAndLoginsAreNeverReadInAnotherFolder(t *testing.T) {
	home := realPath(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("Host private"), 0600); err != nil {
		t.Fatal(err)
	}
	p, _ := NewProject(t.TempDir(), approveAll)
	for _, path := range []string{"~/.ssh/config", filepath.Join(home, ".ssh", "config"), "~/.SSH/config"} {
		raw, _ := json.Marshal(map[string]string{"path": path})
		if got, _ := p.read(context.Background(), raw); !got.IsError || strings.Contains(got.Content, "Host private") {
			t.Fatalf("%s was read: %+v", path, got)
		}
	}
}

// Nor are they shown by a search in the folder above them.
func TestASearchElsewhereLeavesOutKeysAndLogins(t *testing.T) {
	home := realPath(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for name, text := range map[string]string{".config/gh/hosts.yml": "login needle one", ".config/tool/notes.txt": "plain needle two"} {
		full := filepath.Join(home, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(full), 0o755), os.WriteFile(full, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"query": "needle", "path": filepath.Join(home, ".config")})
	got, err := p.search(t.Context(), args)
	if err != nil || !strings.Contains(got.Content, "needle two") || strings.Contains(got.Content, "needle one") {
		t.Fatalf("%q %v", got.Content, err)
	}
}

// "Move it to the new folder" is one command: it names the other folder, the
// owner sees it, and the sandbox opens that folder and nothing more.
func TestCommandMovesFilesToAnotherFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX command runner")
	}
	// Outside the temp folders, which every sandboxed command may write.
	base, err := os.MkdirTemp(".", "outside-")
	if err != nil {
		t.Fatal(err)
	}
	base, _ = filepath.Abs(base)
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	for _, temp := range []string{"/tmp/", "/private/tmp/", "/var/folders/", "/private/var/folders/"} {
		if strings.HasPrefix(base, temp) {
			t.Skip("this copy of the source is in a temp folder")
		}
	}
	root, target, third := filepath.Join(base, "old"), filepath.Join(base, "new"), filepath.Join(base, "third")
	for _, dir := range []string{filepath.Join(root, "app"), filepath.Join(target, ".git"), third} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "app", "main.txt"), []byte("app"), 0600); err != nil {
		t.Fatal(err)
	}
	var asked string
	p, err := NewProject(root, func(_ context.Context, _, detail string) (bool, error) { asked = detail; return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	run := func(command string, folders ...string) error {
		raw, _ := json.Marshal(map[string]any{"command": command, "folders": folders})
		result, err := p.runCommand(context.Background(), raw)
		t.Log(result.Content)
		return err
	}
	// A temp "folder" whose own .git is found first would be the test's repo:
	// the folder named is the one opened, never the repository above it.
	if err := run("mv app '"+target+"/app'", target); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(asked, OutsideLine+target+"\n") {
		t.Fatalf("the card does not name the other folder: %s", asked)
	}
	if _, err := os.Stat(filepath.Join(target, "app", "main.txt")); err != nil {
		t.Fatal("the files did not move")
	}
	if _, err := os.Stat(filepath.Join(root, "app")); err == nil {
		t.Fatal("something was left behind")
	}
	if sandboxAvailableForTest() != SandboxNone {
		if run("echo x > '"+third+"/x'", target) == nil {
			t.Fatal("a folder the card did not name was written")
		}
		if run("mkdir -p '"+target+"/.git/hooks' && echo x > '"+target+"/.git/hooks/pre-commit'", target) == nil {
			// Where the sandbox closes only what is there, a hook made there is set aside when the command ends.
			if _, err := os.Stat(filepath.Join(target, ".git", "hooks", "pre-commit")); err == nil {
				t.Fatal("a git hook was planted in the other folder")
			}
		}
	}
	home, _ := os.UserHomeDir()
	raw, _ := json.Marshal(map[string]any{"command": "true", "folders": []string{home}})
	if result, _ := p.runCommand(context.Background(), raw); !result.IsError || !strings.Contains(result.Content, "home folder") {
		t.Fatalf("the whole home folder was opened to a command: %+v", result)
	}
}

func TestAFailedCommandSaysTheNetworkWasClosed(t *testing.T) {
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	if SandboxAvailable() == SandboxNone {
		t.Skip("no sandbox here")
	}
	for args, want := range map[string]bool{`{"command":"exit 1"}`: true, `{"command":"exit 1","network":true}`: false, `{"command":"exit 0"}`: false} {
		got, _ := p.runCommand(context.Background(), json.RawMessage(args))
		if strings.Contains(got.Content, "network true") != want {
			t.Errorf("%s: %s", args, got.Content)
		}
	}
}

func TestStoppingACommandStopsWhatItStarted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a Unix shell")
	}
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	_, _ = p.runCommand(ctx, json.RawMessage(`{"command":"echo began > began.txt; (sleep 3; echo late > late.txt) | cat; true"}`))
	time.Sleep(3 * time.Second)
	if _, err := os.Stat(filepath.Join(p.Root, "began.txt")); err != nil {
		t.Fatalf("the command never began: %v", err)
	}
	if _, err := os.Stat(filepath.Join(p.Root, "late.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a program went on after the owner stopped the command: %v", err)
	}
}

func TestAFileInANewFolderElsewhereIsOneStep(t *testing.T) {
	other, asked := realPath(t.TempDir()), 0
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { asked++; return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(other, "family", "deep", "note.md")
	args, _ := json.Marshal(map[string]string{"path": file, "content": "hi"})
	if got, err := p.edit(context.Background(), args); err != nil || got.IsError || asked != 1 {
		t.Fatalf("%+v %v asked=%d", got, err, asked)
	}
	if data, _ := os.ReadFile(file); string(data) != "hi" {
		t.Fatalf("not written: %q", data)
	}
}
