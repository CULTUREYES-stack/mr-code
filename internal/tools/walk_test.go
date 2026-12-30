package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Without Git the fingerprint still notices an edit, names the file that
// changed, and leaves generated folders out.
func TestFingerprintWithoutGitNamesChangedFiles(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("main.go", "package main\n")
	write("node_modules/x/index.js", "ignored\n")
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.StateDir = filepath.Join(root, ".state")
	ctx := context.Background()
	before, err := p.FileSums(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := before["node_modules/x/index.js"]; ok {
		t.Fatal("a dependency folder was fingerprinted")
	}
	first := p.Workspace(ctx)
	if again := p.Workspace(ctx); again != first || first == "" {
		t.Fatalf("an unchanged project changed fingerprint: %q then %q", first, again)
	}
	write("node_modules/x/index.js", "still ignored\n")
	if p.Workspace(ctx) != first {
		t.Fatal("a change in a dependency folder changed the fingerprint")
	}
	time.Sleep(10 * time.Millisecond)
	write("main.go", "package main\n\nfunc main() {}\n")
	after, _ := p.FileSums(ctx)
	if changed := ChangedFiles(before, after); len(changed) != 1 || changed[0] != "main.go" {
		t.Fatalf("changed files = %v, want [main.go]", changed)
	}
	if p.Workspace(ctx) == first {
		t.Fatal("an edit did not change the fingerprint")
	}
	// A fresh start agrees with the last one.
	fresh, _ := NewProject(root, nil)
	fresh.StateDir = p.StateDir
	if fresh.Workspace(ctx) != p.Workspace(ctx) {
		t.Fatal("a restart disagreed with the saved fingerprint")
	}
}

// Without Git the project's .gitignore counts too: what an app writes there
// while it runs is no change to the project.
func TestIgnoredFilesWithoutGit(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		path := filepath.Join(root, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(body), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "data\n*.log\n!keep.log\n")
	write("main.js", "one\n")
	write("keep.log", "one\n")
	write("data/store.json", "{}\n")
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	files, err := p.Files(t.Context())
	if got := strings.Join(files, " "); err != nil || got != ".gitignore keep.log main.js" {
		t.Fatalf("files = %s, %v", got, err)
	}
	first := p.Workspace(t.Context())
	write("data/store.json", "{\"opened\": true}\n")
	write("run.log", "started\n")
	if p.Workspace(t.Context()) != first {
		t.Error("what the app wrote counts as a change")
	}
	write("main.js", "two, changed\n")
	if p.Workspace(t.Context()) == first {
		t.Error("a change to the app was missed")
	}
	// Rules that would hide everything hide nothing.
	write(".gitignore", "*\n")
	if files, err := p.Files(t.Context()); err != nil || len(files) == 0 {
		t.Errorf("no file is left: %v", err)
	}
}

// A big folder is summarized by sub-folder, and it says so.
func TestBigListingSaysWhatItLeftOut(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < Limits.ListShown+20; i++ {
		dir := filepath.Join(root, "src", fmt.Sprintf("pkg%d", i%3))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d.go", i)), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p, _ := NewProject(root, nil)
	result, err := p.list(context.Background(), json.RawMessage(`{"path":"src"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, "src/pkg0/  (") || !strings.Contains(result.Content, fmt.Sprintf("%d files in total", Limits.ListShown+20)) {
		t.Fatalf("big listing did not summarize:\n%s", result.Content)
	}
}

// Started in the home folder, listing goes one level and marks projects,
// searching needs a folder, and nothing can be edited.
func TestLaunchFolderIsOnlyAPlaceToStart(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "shop", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "notes", "deep"), 0o700); err != nil {
		t.Fatal(err)
	}
	p, _ := NewProject(root, nil)
	p.Launch = true
	ctx := context.Background()
	result, _ := p.list(ctx, json.RawMessage(`{"path":"."}`))
	if !strings.Contains(result.Content, "shop/  (project)") || strings.Contains(result.Content, "notes/deep") {
		t.Fatalf("launch listing:\n%s", result.Content)
	}
	if result, _ := p.search(ctx, json.RawMessage(`{"query":"x"}`)); !result.IsError {
		t.Fatal("a search across the whole home folder ran")
	}
	if result, _ := p.edit(ctx, json.RawMessage(`{"path":"a.txt","content":"x"}`)); !result.IsError {
		t.Fatal("the home folder was edited")
	}
	if p.Workspace(ctx) != "" {
		t.Fatal("the home folder was fingerprinted")
	}
}

// The cases from the 14 Dec review: what Git alone would hide or flood.
func TestOneFileListSeesWhatGitHides(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	git := func(dir string, args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	write := func(path, text string) {
		os.MkdirAll(filepath.Dir(path), 0o700)
		os.WriteFile(path, []byte(text), 0o600)
	}
	ctx := context.Background()

	// A project inside a parent repository that ignores it.
	parent := t.TempDir()
	git(parent, "init", "-q")
	write(filepath.Join(parent, ".gitignore"), "inner/\n")
	inner := filepath.Join(parent, "inner")
	write(filepath.Join(inner, "main.go"), "package main\n")
	p := &Project{Root: inner}
	if files, _ := p.projectFiles(ctx, ""); len(files) != 1 || files[0] != "main.go" {
		t.Fatalf("an ignored project folder lists %v", files)
	}
	before := p.Workspace(ctx)
	write(filepath.Join(inner, "main.go"), "package main // edit\n")
	if p.Workspace(ctx) == before {
		t.Fatal("an edit in an ignored project folder did not change the fingerprint")
	}

	// A nested repository, and node_modules with no .gitignore.
	root := t.TempDir()
	git(root, "init", "-q")
	write(filepath.Join(root, "a.go"), "package a\n")
	write(filepath.Join(root, "node_modules", "x", "index.js"), "x\n")
	nested := filepath.Join(root, "lib")
	write(filepath.Join(nested, "b.go"), "package b\n")
	git(nested, "init", "-q")
	q := &Project{Root: root}
	files, _ := q.projectFiles(ctx, "")
	if strings.Join(files, ",") != "a.go,lib/b.go" {
		t.Fatalf("listing = %v", files)
	}
	before = q.Workspace(ctx)
	write(filepath.Join(nested, "b.go"), "package b // edit\n")
	if q.Workspace(ctx) == before {
		t.Fatal("an edit inside a nested repository did not change the fingerprint")
	}
}

// A same-size edit with the same time is still seen, and an unreadable file
// never stops the fingerprint.
func TestFingerprintIsNotFooledOrBlocked(t *testing.T) {
	root := t.TempDir()
	p := &Project{Root: root, StateDir: t.TempDir()}
	ctx := context.Background()
	// A file edited again within the same moment, to the same size and time,
	// right after it was hashed (cp -p, rsync -t, coarse clocks).
	fresh := filepath.Join(root, "b.txt")
	os.WriteFile(fresh, []byte("cccc\n"), 0o600)
	info, _ := os.Stat(fresh)
	mid := p.Workspace(ctx)
	os.WriteFile(fresh, []byte("dddd\n"), 0o600)
	os.Chtimes(fresh, info.ModTime(), info.ModTime())
	if p.Workspace(ctx) == mid {
		t.Fatal("a same-size, same-time edit right after hashing was missed")
	}
	locked := filepath.Join(root, "locked.txt")
	os.WriteFile(locked, []byte("x"), 0o000)
	defer os.Chmod(locked, 0o600)
	if p.Workspace(ctx) == "" {
		t.Fatal("one unreadable file stopped the fingerprint")
	}
}

// A search takes the words as a model writes them, in any style, and never
// says "no matches" for words that are there.
func TestASearchTakesAnyStyle(t *testing.T) {
	root := t.TempDir()
	putText := func(name, text string) {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(full), 0o700), os.WriteFile(full, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	putText("public/app.js", "function showTour() {}\nconst greeting = 'مرحبا'\n")
	putText("server.mjs", "const UI_LANGS = 1\n")
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{
		`{"query":"[\\u0600-\\u06FF]+","pattern":true}`:               "app.js:2:",
		`{"query":"[\\u{0600}-\\u{06FF}]+","pattern":true}`:           "app.js:2:",
		`{"query":"showTour(","pattern":true,"path":"public/app.js"}`: "app.js:1:",
		`{"query":"showTour("}`:                                       "app.js:1:",
		`{"query":"UI_LANGS|invalid_language"}`:                       "server.mjs:1:",
		`{"query":"(?=show)Tour","pattern":true}`:                     "Look-ahead, look-behind and back-references are not taken",
		`{"query":"alpha\\|showTour"}`:                                "app.js:1:",
		`{"query":"/showtour/i","pattern":true}`:                      "app.js:1:",
		`{"query":"\\<showTour\\>","pattern":true}`:                   "app.js:1:",
		`{"query":"nowhere|absent"}`:                                  "No matches",
		`{"pattern":false,"path":"public/app.js"}`:                    "function showTour",
		`{"path":"public"}`:                                           "app.js",
		`{"path":"public","query":"gone|showTour","files":"*.js"}`:    "app.js:1:",
	} {
		got, err := p.search(t.Context(), json.RawMessage(args))
		if err != nil || got.IsError || !strings.Contains(got.Content, want) {
			t.Errorf("%s: %v %+v", args, err, got)
		}
	}
}

// A file filter means what a person reads in it, wherever it is written.
func TestFileFiltersInEveryStyle(t *testing.T) {
	p := &Project{Root: "/work/app"}
	names := []string{"a.ts", "src/b.ts", "src/deep/c.go", "app/[id]/page.tsx", "README.md"}
	for filter, want := range map[string]string{
		"*.ts": "a.ts src/b.ts", "*.{ts,go}": "a.ts src/b.ts src/deep/c.go", "*.ts,*.md": "a.ts src/b.ts README.md",
		"./src/**/*.ts": "src/b.ts", "src/": "src/b.ts src/deep/c.go", "src": "src/b.ts src/deep/c.go",
		"/work/app/src/*.ts": "src/b.ts", "app/[id]/page.tsx": "app/[id]/page.tsx", "src/{b.ts,deep/*.{go,rs}}": "src/b.ts src/deep/c.go", "*.py": "",
	} {
		like, got := p.filesLike(filter), []string{}
		for _, name := range names {
			if like(name) {
				got = append(got, name)
			}
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %q, want %q", filter, got, want)
		}
	}
	if got := splitWords(`--format="%h %s" -n 1 -m ''`); strings.Join(got, "|") != "--format=%h %s|-n|1|-m|" {
		t.Errorf("words: %q", got)
	}
}

func TestAWindowsFileIsEditedAcrossLines(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, "a.txt")
	_ = os.WriteFile(name, []byte("one\r\ntwo\r\nthree\r\n"), 0o600)
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.edit(t.Context(), json.RawMessage(`{"path":"a.txt","old":"one\ntwo","new":"1\n2"}`)); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(name); string(got) != "1\r\n2\r\nthree\r\n" {
		t.Fatalf("%q", got)
	}
	for _, step := range []struct{ held, call, want string }{
		{"one\r\ntwo\r\n", `{"path":"a.txt","old":"two","new":"2\n2b"}`, "one\r\n2\r\n2b\r\n"},
		{"a\r\nb\nc\n", `{"path":"a.txt","old":"a\nb\nc","new":"x"}`, "x\n"},
		{"a\r\nb\r\na\nb\n", `{"path":"a.txt","old":"a\nb","new":"x","all":true}`, "x\r\nx\n"},
	} {
		_ = os.WriteFile(name, []byte(step.held), 0o600)
		if _, err := p.edit(t.Context(), json.RawMessage(step.call)); err != nil {
			t.Fatalf("%q: %v", step.held, err)
		}
		if got, _ := os.ReadFile(name); string(got) != step.want {
			t.Errorf("%q became %q, want %q", step.held, got, step.want)
		}
	}
	for pattern, found := range map[string]bool{"a.t": true, "A.TX": true, "b.t": false} {
		got, err := p.findFilesTool().Call(t.Context(), json.RawMessage(`{"pattern":"`+pattern+`"}`))
		if err != nil || strings.Contains(got.Content, "a.txt") != found {
			t.Errorf("find %s: %v %+v", pattern, err, got)
		}
	}
	if got, err := p.read(t.Context(), json.RawMessage(`{"path":"."}`)); err != nil || !strings.Contains(got.Content, "a.txt") {
		t.Fatalf("a folder is listed: %v %+v", err, got)
	}
}

// Words that are not there stay not there: a line is never given as if it
// held them.
func TestAMissStaysAMiss(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.js"), []byte("const domain = 1\ntotal = x\ni = 1\nprice\n\nsmile 😀\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	search := func(query string, pattern bool) string {
		raw, _ := json.Marshal(map[string]any{"query": query, "pattern": pattern})
		got, err := p.search(t.Context(), raw)
		if err != nil {
			t.Fatal(err)
		}
		return got.Content
	}
	for _, query := range []string{"main()", "i += 1", "total += x", "price*", "a || b", "zzz||", "prices?|$"} {
		if got := search(query, false); !strings.HasPrefix(got, "No matches") {
			t.Errorf("%s: %s", query, got)
		}
	}
	if got := search("nothing|total", false); !strings.HasPrefix(got, "[The exact words are nowhere.") || !strings.Contains(got, "a.js:2:") {
		t.Errorf("said plainly: %s", got)
	}
	if got := search(`\uD83D\uDE00`, true); !strings.Contains(got, "a.js:6:") {
		t.Errorf("a sign in two halves: %s", got)
	}
}

// A file nobody touched is not read again; one changed to the same size and the
// same time is, also long after it was read.
func TestOnlyATouchedFileIsReadAgain(t *testing.T) {
	root := t.TempDir()
	p := &Project{Root: root, StateDir: t.TempDir()}
	file := filepath.Join(root, "a.txt")
	if err := os.WriteFile(file, []byte("aaaa\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if touchedAt(file, info) == 0 {
		t.Skip("this disk does not say when a file was changed: it is read each time")
	}
	time.Sleep(settledFor + 100*time.Millisecond)
	before := p.Workspace(t.Context())
	kept := p.sums.known["a.txt"]
	if kept.sum == "" {
		t.Fatal("an untouched file's fingerprint was not kept")
	}
	// A mark in the kept fingerprint shows whether the file is read.
	p.sums.known["a.txt"] = knownSum{kept.state, "kept"}
	if p.Workspace(t.Context()) == before {
		t.Fatal("an untouched file was read again")
	}
	if err := errors.Join(os.WriteFile(file, []byte("bbbb\n"), 0o600), os.Chtimes(file, info.ModTime(), info.ModTime())); err != nil {
		t.Fatal(err)
	}
	_, sums, err := p.WorkspaceFiles(t.Context())
	if err != nil || sums["a.txt"] == "kept" || sums["a.txt"] == kept.sum {
		t.Fatalf("a change that keeps size and time was missed: %v %v", sums, err)
	}
}
