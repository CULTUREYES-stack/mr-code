package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

func TestIgnoreFileForms(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, IgnoreFile), []byte("# private\nnotes.txt\nprivate/\n*.sql\n/top.md\ndocs/**/draft.md\n!keep.sql\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rules := ignoreRules(root)
	for rel, want := range map[string]bool{
		"notes.txt": true, "a/b/notes.txt": true, "private/x.go": true, "a/private/x.go": true, "private": false,
		"dump.sql": true, "db/dump.sql": true, "keep.sql": false, "top.md": true, "sub/top.md": false,
		"docs/draft.md": true, "docs/a/b/draft.md": true, "draft.md": false, "main.go": false,
	} {
		if got := ignoredBy(rules, rel); got != want {
			t.Errorf("%s: %t, want %t", rel, got, want)
		}
	}
}

// What .mrcodeignore names is never read, listed, searched or reached.
func TestIgnoredFilesStayPrivate(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	files := map[string]string{
		IgnoreFile:        "customers.csv\nprivate/\n",
		"customers.csv":   "alice,KEYWORD\n",
		"private/plan.md": "KEYWORD plan\n",
		"main.go":         "package main // KEYWORD\n",
	}
	for rel, text := range files {
		path := filepath.Join(root, rel)
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, git := range []bool{false, true} {
		if git {
			for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "x"}} {
				if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
					t.Fatal(err, string(out))
				}
			}
		}
		p := &Project{Root: root, ApproveCommand: approveAll}
		call := func(f func(context.Context, json.RawMessage) (agent.ToolResult, error), args string) string {
			r, err := f(context.Background(), json.RawMessage(args))
			if err != nil {
				return err.Error()
			}
			return r.Content
		}
		read := func(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) { return p.read(ctx, b) }
		list := func(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) { return p.list(ctx, b) }
		search := func(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) { return p.search(ctx, b) }
		for _, rel := range []string{"customers.csv", "private/plan.md"} {
			if got := call(read, `{"path":"`+rel+`"}`); !strings.Contains(got, "private") || strings.Contains(got, "KEYWORD") {
				t.Errorf("git=%t read %s: %q", git, rel, got)
			}
		}
		if got := call(list, `{"path":"."}`); strings.Contains(got, "customers.csv") || strings.Contains(got, "plan.md") || !strings.Contains(got, "main.go") {
			t.Errorf("git=%t list: %q", git, got)
		}
		if got := call(search, `{"query":"KEYWORD"}`); strings.Contains(got, "customers") || strings.Contains(got, "plan.md") || !strings.Contains(got, "main.go") {
			t.Errorf("git=%t search: %q", git, got)
		}
		if git {
			if refusal := gitRefusal(root, "show", []string{"HEAD:customers.csv"}); !strings.Contains(refusal, "private") {
				t.Errorf("git show of a private file: %q", refusal)
			}
			out, _ := exec.Command("git", append([]string{"-C", root, "grep"}, p.withIgnoredExcluded(withSecretsExcluded("grep", []string{"KEYWORD"}))...)...).Output()
			if strings.Contains(string(out), "customers") || strings.Contains(string(out), "plan.md") || !strings.Contains(string(out), "main.go") {
				t.Errorf("git grep: %q", out)
			}
		}
		if sandboxAvailableForTest() != SandboxNone {
			got, _ := p.RunCommand(context.Background(), "cat customers.csv private/plan.md; cat main.go", 30*time.Second)
			if strings.Contains(got.Content, "alice") || strings.Contains(got.Content, "KEYWORD plan") || !strings.Contains(got.Content, "package main") {
				t.Errorf("git=%t a command read a private file: %q", git, got.Content)
			}
		}
	}
}

// Letter case does not reopen a private file, and the edit tool cannot
// write one.
func TestPrivateFilesInAnyCaseAndEdits(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	_ = os.WriteFile(filepath.Join(root, IgnoreFile), []byte("customers.csv\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "customers.csv"), []byte("alice\n"), 0o644)
	p := &Project{Root: root, ApproveCommand: approveAll}
	for _, rel := range []string{"customers.csv", "CUSTOMERS.CSV", "Customers.Csv"} {
		if !p.Private(rel) {
			t.Errorf("%s is not private", rel)
		}
	}
	r, _ := p.edit(context.Background(), json.RawMessage(`{"path":"customers.csv","content":"bob\n"}`))
	if data, _ := os.ReadFile(filepath.Join(root, "customers.csv")); string(data) != "alice\n" || !strings.Contains(r.Content, "private") {
		t.Fatalf("an edit wrote a private file: %q %q", r.Content, data)
	}
	for _, name := range []string{"agents.md", "Claude.MD", "sub/gemini.md", IgnoreFile, ".MRCODEIGNORE"} {
		if !OwnersFile(name) {
			t.Errorf("%s is not the owner's file", name)
		}
	}
}

// A command cannot rewrite .mrcodeignore or a rules file in another case.
func TestSandboxKeepsTheOwnersFiles(t *testing.T) {
	if sandboxAvailableForTest() == SandboxNone {
		t.Skip("no sandbox on this system")
	}
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, IgnoreFile), []byte("customers.csv\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("rule\n"), 0o644)
	p := &Project{Root: root, ApproveCommand: approveAll}
	_, _ = p.RunCommand(context.Background(), "echo ran > ran.txt; echo > .mrcodeignore; echo x >> AGENTS.md; echo x >> agents.md", 30*time.Second)
	if data, _ := os.ReadFile(filepath.Join(root, "ran.txt")); string(data) != "ran\n" {
		t.Fatal("the command did not run at all")
	}
	if data, _ := os.ReadFile(filepath.Join(root, IgnoreFile)); string(data) != "customers.csv\n" {
		t.Fatalf("a command rewrote .mrcodeignore: %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "AGENTS.md")); string(data) != "rule\n" {
		t.Fatalf("a command wrote agents.md: %q", data)
	}
}

func TestIgnoredPathsInsideSkippedFolders(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"build/keys.txt", "node_modules/a/b.secret", "src/main.go"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".mrcodeignore"), []byte("build/keys.txt\n*.secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(IgnoredPaths(root), " "); got != "build/keys.txt node_modules/a/b.secret" {
		t.Fatalf("hidden: %q", got)
	}
}

// What the owner hides stays hidden in git's history, by any road a command
// has: named, not named, in a script, in the sandbox and outside it.
func TestPrivateFilesStayPrivateInTheHistory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands here are for a Unix shell")
	}
	for _, trusted := range []bool{false, true} {
		p := standInProject(t, "", map[string]string{
			IgnoreFile:         "Private/\n*.sql\n!keep.sql\n",
			"private/plan.txt": "MADEUP one\n", "dump.sql": "MADEUP two\n", ".env": "WORD=MADEUP three\n",
			"keep.sql": "shown\n", "open.txt": "seen\n", ".env.example": "WORD=\n",
			"look.sh": "git log -p\n",
		})
		p.Trusted = func() bool { return trusted }
		p.ApproveCommand = func(context.Context, string, string) (bool, error) { return true, nil }
		git := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", append([]string{"-c", "user.name=a", "-c", "user.email=a@b.c"}, args...)...)
			cmd.Dir = p.Root
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
		git("init", "-q")
		git("add", "-A", "-f")
		git("commit", "-qm", "first")
		for _, command := range []string{
			"git show HEAD:private/plan.txt", "git show HEAD:dump.sql", "git show HEAD:.env", "git show :0:dump.sql",
			"git cat-file -p HEAD:Private/plan.txt", "git show HEAD", "git log -p", "git grep MADEUP HEAD", "sh look.sh",
		} {
			got, err := p.RunCommand(context.Background(), command, 0)
			if err != nil || strings.Contains(got.Content, "MADEUP") {
				t.Errorf("trusted %t, %s: %v\n%s", trusted, command, err, got.Content)
			}
		}
		for command, want := range map[string]string{"git show HEAD:open.txt": "seen", "git log -p": "+shown", "git show HEAD": "+WORD=", "git show HEAD:keep.sql": "shown"} {
			if got, err := p.RunCommand(context.Background(), command, 0); err != nil || !strings.Contains(got.Content, want) {
				t.Errorf("trusted %t, %s: %v\n%s\nwant %s", trusted, command, err, got.Content, want)
			}
		}
		for line, private := range map[string]bool{"git show HEAD:dump.sql": true, "git show HEAD:open.txt": false} {
			if got, err := p.typedRefusal(context.Background(), 0, line); err != nil || strings.Contains(got, "private") != private {
				t.Errorf("trusted %t, typed into a shell, %s: %q %v", trusted, line, got, err)
			}
		}
		if got, err := p.RunCommand(OwnerCommand(context.Background()), "git show HEAD:dump.sql", 0); err != nil || !strings.Contains(got.Content, "MADEUP") {
			t.Errorf("the owner's own command: %v\n%s", err, got.Content)
		}
	}
}

// A private file stays closed however its path is written, and an edit does
// not tell what is in it. A repository inside the project keeps its settings.
func TestPrivateHoweverItIsNamed(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &Project{Root: root, ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	for name, text := range map[string]string{IgnoreFile: "/config/private.txt\n", "config/private.txt": "secret word", "lib/.git/config": "[core]"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"config/private.txt", "./config/private.txt", "lib/../config/private.txt"} {
		if !p.privateAt(filepath.Join(root, path)) {
			t.Errorf("%s is open", path)
		}
	}
	for _, old := range []string{"secret word", "no such word"} {
		raw, _ := json.Marshal(map[string]string{"path": "config/private.txt", "old": old, "new": "x"})
		if got, err := p.edit(t.Context(), raw); err != nil || !strings.Contains(got.Content, "keeps this file private") {
			t.Errorf("%q: %q %v", old, got.Content, err)
		}
	}
	raw, _ := json.Marshal(map[string]string{"path": "lib/.git/config", "content": "x"})
	if _, err := p.edit(t.Context(), raw); err == nil {
		t.Error("an inner repository's settings were changed")
	}
	if !blockedHost(t.Context(), "169.254.169.254") || !blockedHost(t.Context(), "127.0.0.1") {
		t.Error("the address of a cloud machine's keys and this computer's own")
	}
}
