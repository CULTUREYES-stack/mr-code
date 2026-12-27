package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return string(out)
}

func checkpointProject(t *testing.T, withGit bool) *Project {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	for rel, text := range map[string]string{"main.py": "print(1)\n", "lib/util.py": "x = 1\n", "secret.env": "", ".env": "KEY=1\n"} {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755)
		if err := os.WriteFile(filepath.Join(root, rel), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if withGit {
		gitIn(t, root, "init", "-q")
		gitIn(t, root, "config", "core.autocrlf", "false")
		gitIn(t, root, "add", "-A")
		gitIn(t, root, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "init")
	}
	return &Project{Root: root, StateDir: t.TempDir(), ApproveCommand: approveAll}
}

func readText(t *testing.T, p *Project, rel string) string {
	data, err := os.ReadFile(filepath.Join(p.Root, rel))
	if err != nil {
		return "<missing>"
	}
	return string(data)
}

// A command's changes come back with undo, and redo puts them again.
func TestCheckpointUndoesACommand(t *testing.T) {
	change := "printf 'print(2)\\n' > main.py; rm lib/util.py; mkdir -p gen; echo made > gen/new.py"
	if runtime.GOOS == "windows" {
		change = "[IO.File]::WriteAllText(\"$PWD/main.py\", \"print(2)`n\"); Remove-Item lib/util.py; $null = mkdir gen; [IO.File]::WriteAllText(\"$PWD/gen/new.py\", \"made`n\")"
	}
	for _, withGit := range []bool{false, true} {
		p := checkpointProject(t, withGit)
		var gitBefore string
		if withGit {
			gitBefore = gitIn(t, p.Root, "rev-parse", "HEAD") + gitIn(t, p.Root, "status", "--porcelain") + gitIn(t, p.Root, "stash", "list")
		}
		p.RunCommand(context.Background(), change, 30*time.Second)
		preview, err := p.Rewind(false, "")
		if err != nil || !strings.Contains(preview, "command: "+change[:6]) || !strings.Contains(preview, "main.py") || !strings.Contains(preview, "gen/new.py") {
			t.Fatalf("git=%t preview: %v\n%s", withGit, err, preview)
		}
		_, id, _ := p.RewindPreview(false)
		if _, err := p.Rewind(false, id+".all"); err != nil {
			t.Fatal(err)
		}
		if readText(t, p, "main.py") != "print(1)\n" || readText(t, p, "lib/util.py") != "x = 1\n" || readText(t, p, "gen/new.py") != "<missing>" {
			t.Fatalf("git=%t undo did not put the files back", withGit)
		}
		_, id, _ = p.RewindPreview(true)
		if _, err := p.Rewind(true, id); err != nil {
			t.Fatal(err)
		}
		if readText(t, p, "main.py") != "print(2)\n" || readText(t, p, "gen/new.py") != "made\n" {
			t.Fatalf("git=%t redo did not put the change again", withGit)
		}
		if withGit {
			head := gitIn(t, p.Root, "rev-parse", "HEAD")
			if !strings.HasPrefix(gitBefore, head) || gitIn(t, p.Root, "stash", "list") != "" || gitIn(t, p.Root, "diff", "--cached", "--name-only") != "" {
				t.Fatalf("the project's own git changed")
			}
		}
	}
}

// A file changed by hand after the step is never overwritten.
func TestCheckpointLeavesHandEdits(t *testing.T) {
	p := checkpointProject(t, true)
	p.RunCommand(context.Background(), "echo a > main.py; echo b > lib/util.py", 30*time.Second)
	_ = os.WriteFile(filepath.Join(p.Root, "main.py"), []byte("mine\n"), 0o644)
	preview, id, _ := p.RewindPreview(false)
	if !strings.Contains(preview, "Changed by hand since, left as they are: main.py") {
		t.Fatalf("preview: %s", preview)
	}
	if _, err := p.Rewind(false, id+".all"); err != nil {
		t.Fatal(err)
	}
	if readText(t, p, "main.py") != "mine\n" || readText(t, p, "lib/util.py") != "x = 1\n" {
		t.Fatal("undo overwrote a hand edit or missed a file")
	}
}

// An edit is a step like a command; private files and the project's own
// git are never stored; a step that changes nothing is not recorded.
func TestCheckpointStoresWhatItShould(t *testing.T) {
	p := checkpointProject(t, true)
	_ = os.WriteFile(filepath.Join(p.Root, IgnoreFile), []byte("private/\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(p.Root, "private"), 0o755)
	_ = os.WriteFile(filepath.Join(p.Root, "private", "notes.txt"), []byte("hidden\n"), 0o644)
	nested := filepath.Join(p.Root, "vendored")
	_ = os.MkdirAll(nested, 0o755)
	gitIn(t, nested, "init", "-q")
	_ = os.WriteFile(filepath.Join(nested, "a.go"), []byte("package a\n"), 0o644)
	p.edit(context.Background(), json.RawMessage(`{"path":"main.py","content":"print(3)\n"}`))
	p.RunCommand(context.Background(), "cd .", 30*time.Second)
	steps := p.checkpointSteps()
	if len(steps) != 1 || steps[0].Label != "edit: main.py" {
		t.Fatalf("steps: %+v", steps)
	}
	files, _ := p.shadowGit(context.Background(), nil, "ls-tree", "-r", "--name-only", steps[0].After)
	list := string(files)
	if strings.Contains("\n"+list, "\n.env\n") || strings.Contains(list, "private/") || strings.Contains(list, ".git/") || !strings.Contains(list, "vendored/a.go") || !strings.Contains(list, "main.py") {
		t.Fatalf("stored files:\n%s", list)
	}
	objects := func() int {
		n := 0
		_ = filepath.WalkDir(filepath.Join(p.checkpointDir(), "objects"), func(_ string, d os.DirEntry, _ error) error {
			if d != nil && !d.IsDir() {
				n++
			}
			return nil
		})
		return n
	}
	before := objects()
	if _, _, err := p.snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	if objects() != before {
		t.Fatal("a snapshot with no change wrote objects")
	}
}

// Old steps go after the retention setting.
func TestCheckpointRetention(t *testing.T) {
	p := checkpointProject(t, false)
	p.RunCommand(context.Background(), "echo a > main.py", 30*time.Second)
	steps := p.checkpointSteps()
	steps[0].Time = time.Now().AddDate(0, 0, -30)
	_ = p.saveSteps(steps)
	p.RunCommand(context.Background(), "echo b > main.py", 30*time.Second)
	if steps := p.checkpointSteps(); len(steps) != 1 || !strings.Contains(steps[0].Label, "echo b") {
		t.Fatalf("steps: %+v", steps)
	}
}

// loseObject makes one stored version of a file unreadable and returns a way
// to bring it back.
func loseObject(t *testing.T, p *Project, tree, rel string) func() {
	t.Helper()
	out, err := p.shadowGit(context.Background(), nil, "rev-parse", tree+":"+rel)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(string(out))
	path := filepath.Join(p.checkpointDir(), "objects", id[:2], id[2:])
	if err := os.Rename(path, path+".lost"); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Rename(path+".lost", path); err != nil {
			t.Fatal(err)
		}
	}
}

// undoID is the step a preview offers to put back.
func undoID(t *testing.T, p *Project, redo bool) string {
	t.Helper()
	preview, err := p.Rewind(redo, "")
	if err != nil {
		t.Fatal(err)
	}
	word := "/undo "
	if redo {
		word = "/redo "
	}
	_, after, ok := strings.Cut(preview, word)
	if !ok {
		t.Fatalf("no step offered: %s", preview)
	}
	return strings.Fields(after)[0] + ".all"
}

// changeFiles records one step that changes files, without a shell.
func changeFiles(t *testing.T, p *Project, change func()) {
	t.Helper()
	if err, lost := p.recordStep(context.Background(), "a step", func() error { change(); return nil }); err != nil || lost != nil {
		t.Fatal(err, lost)
	}
}

func putText(t *testing.T, p *Project, rel, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(p.Root, rel), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// When a stored version cannot be read, undo and redo stop before any file
// changes and keep the history.
func TestCheckpointMissingObject(t *testing.T) {
	for _, redo := range []bool{false, true} {
		for _, side := range []string{"before", "after"} {
			for _, late := range []bool{false, true} {
				p := checkpointProject(t, false)
				changeFiles(t, p, func() { putText(t, p, "lib/util.py", "x = 2\n"); putText(t, p, "main.py", "print(2)\n") })
				if redo {
					if _, err := p.Rewind(false, undoID(t, p, false)); err != nil {
						t.Fatal(err)
					}
				}
				step := p.checkpointSteps()[0]
				tree := step.Before
				if side == "after" {
					tree = step.After
				}
				main, util := readText(t, p, "main.py"), readText(t, p, "lib/util.py")
				id := step.ID
				var restore func()
				if late {
					id = undoID(t, p, redo)
					restore = loseObject(t, p, tree, "main.py")
				} else {
					restore = loseObject(t, p, tree, "main.py")
					if _, err := p.Rewind(redo, ""); err == nil || !strings.Contains(err.Error(), "main.py") {
						t.Fatalf("redo=%t %s: the preview hid the damage: %v", redo, side, err)
					}
				}
				if _, err := p.Rewind(redo, id); err == nil || !strings.Contains(err.Error(), "main.py") {
					t.Fatalf("redo=%t %s late=%t: %v", redo, side, late, err)
				}
				if readText(t, p, "main.py") != main || readText(t, p, "lib/util.py") != util {
					t.Fatalf("redo=%t %s late=%t: files changed", redo, side, late)
				}
				if now := p.checkpointSteps()[0]; now.Undone != redo {
					t.Fatalf("redo=%t %s late=%t: history moved", redo, side, late)
				}
				restore()
				if _, err := p.Rewind(redo, undoID(t, p, redo)); err != nil {
					t.Fatalf("redo=%t %s late=%t: after repair: %v", redo, side, late, err)
				}
			}
		}
	}

	// A file that was really created or deleted goes both ways.
	p := checkpointProject(t, false)
	changeFiles(t, p, func() {
		putText(t, p, "new.py", "made\n")
		if err := os.Remove(filepath.Join(p.Root, "main.py")); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := p.Rewind(false, undoID(t, p, false)); err != nil || readText(t, p, "new.py") != "<missing>" || readText(t, p, "main.py") != "print(1)\n" {
		t.Fatalf("undo: %v", err)
	}
	if _, err := p.Rewind(true, undoID(t, p, true)); err != nil || readText(t, p, "new.py") != "made\n" || readText(t, p, "main.py") != "<missing>" {
		t.Fatalf("redo: %v", err)
	}
}

func permOf(t *testing.T, p *Project, rel string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(filepath.Join(p.Root, rel))
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// Undo and redo touch only the files they name, and each comes back with the
// permissions it had.
func TestCheckpointRestoreSafety(t *testing.T) {
	there := func(p *Project, redo bool) error {
		_, err := p.Rewind(redo, undoID(t, p, redo))
		return err
	}
	// chmod sets a mode and returns what this system made of it.
	chmod := func(p *Project, rel string, mode os.FileMode) os.FileMode {
		if err := os.Chmod(filepath.Join(p.Root, rel), mode); err != nil {
			t.Fatal(err)
		}
		return permOf(t, p, rel)
	}

	p := checkpointProject(t, false)
	putText(t, p, "main.py.mrcode-restore", "mine\n")
	changeFiles(t, p, func() { putText(t, p, "main.py", "print(2)\n") })
	for _, redo := range []bool{false, true} {
		if err := there(p, redo); err != nil || readText(t, p, "main.py.mrcode-restore") != "mine\n" {
			t.Fatalf("redo=%t: a file beside it was touched: %v", redo, err)
		}
	}
	entries, _ := os.ReadDir(p.Root)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".mrcode-") {
			t.Fatalf("left behind: %s", entry.Name())
		}
	}

	for _, mode := range []os.FileMode{0o600, 0o640, 0o750} {
		p := checkpointProject(t, false)
		before := chmod(p, "main.py", mode)
		gone := chmod(p, "lib/util.py", mode)
		var after os.FileMode
		changeFiles(t, p, func() {
			putText(t, p, "main.py", "print(2)\n")
			after = chmod(p, "main.py", 0o644)
			if err := os.Remove(filepath.Join(p.Root, "lib/util.py")); err != nil {
				t.Fatal(err)
			}
		})
		if err := there(p, false); err != nil {
			t.Fatal(err)
		}
		if got := permOf(t, p, "main.py"); got != before || readText(t, p, "main.py") != "print(1)\n" {
			t.Fatalf("%o: undo left %o", before, got)
		}
		if got := permOf(t, p, "lib/util.py"); got != gone {
			t.Fatalf("%o: a deleted file came back as %o", gone, got)
		}
		if err := there(p, true); err != nil {
			t.Fatal(err)
		}
		if got := permOf(t, p, "main.py"); got != after {
			t.Fatalf("%o: redo left %o", after, got)
		}
		// Permissions the owner changed since are the owner's.
		if chmod(p, "main.py", 0o400) != after {
			if err := there(p, false); readText(t, p, "main.py") != "print(2)\n" {
				t.Fatalf("undo replaced a file the owner had protected: %v", err)
			}
		}
	}

	// History written before permissions were kept never opens a file up.
	p = checkpointProject(t, false)
	private := chmod(p, "main.py", 0o600)
	changeFiles(t, p, func() {
		putText(t, p, "main.py", "print(2)\n")
		if err := os.Remove(filepath.Join(p.Root, "lib/util.py")); err != nil {
			t.Fatal(err)
		}
	})
	steps := p.checkpointSteps()
	steps[0].Modes = nil
	if err := p.saveSteps(steps); err != nil {
		t.Fatal(err)
	}
	if err := there(p, false); err != nil {
		t.Fatal(err)
	}
	if got := permOf(t, p, "main.py"); got != private || readText(t, p, "main.py") != "print(1)\n" {
		t.Fatalf("older history: %o", got)
	}
	if got, want := permOf(t, p, "lib/util.py"), private; got != want {
		t.Fatalf("older history: a deleted file came back as %o", got)
	}

	// A file the history may hold is put back even when it is too large to edit.
	p = checkpointProject(t, false)
	large := strings.Repeat("x", Limits.EditKB<<10+1)
	putText(t, p, "big.txt", large)
	changeFiles(t, p, func() { putText(t, p, "big.txt", "small") })
	if err := there(p, false); err != nil || readText(t, p, "big.txt") != large {
		t.Fatalf("a large file: %v", err)
	}
}

// A step is never called recorded when it was not: without its first record
// it does not run, and without its last one the result says undo is missing.
func TestCheckpointFailureReporting(t *testing.T) {
	added := "x\n"
	if runtime.GOOS == "windows" {
		added = "x\r\n"
	}
	appends := "echo x >> log.txt"
	if runtime.GOOS == "windows" {
		appends = "Add-Content log.txt x"
	}
	blockPath := func(p *Project, parts ...string) {
		t.Helper()
		path := filepath.Join(append([]string{p.checkpointDir()}, parts...)...)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// blockText stops the store from keeping a file with this text.
	blockText := func(p *Project, text string) {
		t.Helper()
		out, err := p.shadowGit(context.Background(), []byte(text), "hash-object", "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		blockPath(p, "objects", strings.TrimSpace(string(out))[:2])
	}
	failures := map[string]func(p *Project, text string){
		"snapshot": blockText,
		"ref":      func(p *Project, _ string) { blockPath(p, "refs", "mrcode") },
		"history":  func(p *Project, _ string) { blockPath(p, "steps.jsonl.tmp", "x") },
	}
	// Each action changes one file once and reports what its tool said.
	type outcome struct {
		result agent.ToolResult
		err    error
	}
	ctx := context.Background()
	actions := map[string]struct {
		rel, after string
		run        func(p *Project) outcome
	}{
		"edit": {"main.py", "print(2)\n", func(p *Project) outcome {
			result, err := p.edit(ctx, json.RawMessage(`{"path":"main.py","content":"print(2)\n"}`))
			return outcome{result, err}
		}},
		"command": {"log.txt", added, func(p *Project) outcome {
			result, err := p.RunCommand(ctx, appends, time.Minute)
			return outcome{result, err}
		}},
		"failing command": {"log.txt", added, func(p *Project) outcome {
			result, err := p.RunCommand(ctx, appends+"; exit 3", time.Minute)
			return outcome{result, err}
		}},
		"git": {"main.py", "print(1)\n", func(p *Project) outcome {
			result, err := p.gitTool().Call(ctx, json.RawMessage(`{"action":"checkout","args":["--","main.py"]}`))
			return outcome{result, err}
		}},
	}
	for name, action := range actions {
		ready := func() (*Project, string) {
			p := checkpointProject(t, true)
			if name == "git" {
				putText(t, p, "main.py", "print(0)\n")
			}
			return p, readText(t, p, action.rel)
		}
		said := func(got outcome) string {
			text := got.result.Content
			if got.err != nil {
				text += "\n" + got.err.Error()
			}
			return text
		}

		p, before := ready()
		if err := os.WriteFile(p.checkpointDir(), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		got := action.run(p)
		if readText(t, p, action.rel) != before {
			t.Errorf("%s ran without its first record", name)
		}
		if got.err == nil && !got.result.IsError || !strings.Contains(said(got), "nothing was run") {
			t.Errorf("%s: no first record: %+v", name, got)
		}
		if run := got.result.Execution; run != nil && (run.Status != "not run" || run.ExitCode != nil) {
			t.Errorf("%s: no first record: %+v", name, run)
		}

		for kind, fail := range failures {
			p, _ := ready()
			if _, _, err := p.snapshot(ctx); err != nil {
				t.Fatal(err)
			}
			fail(p, action.after)
			got := action.run(p)
			if text := readText(t, p, action.rel); text != action.after {
				t.Errorf("%s, %s: the step ran other than once: %q", name, kind, text)
			}
			if got.err == nil && !got.result.IsError || !strings.Contains(said(got), "may have changed files") || !strings.Contains(said(got), "/undo") {
				t.Errorf("%s, %s: the lost record is hidden: %+v", name, kind, got)
			}
			if run := got.result.Execution; run != nil {
				status, code := "unverified", 0
				if name == "failing command" {
					status, code = "failed", 3
				}
				if run.Status != status || run.ExitCode == nil || *run.ExitCode != code {
					t.Errorf("%s, %s: %+v", name, kind, run)
				}
			}
			if name == "failing command" && !strings.Contains(got.err.Error(), "exit status 3") {
				t.Errorf("%s, %s: the command's own error is lost: %v", name, kind, got.err)
			}
		}
	}

	// Without git the edit keeps its own record, as before.
	p := checkpointProject(t, false)
	t.Setenv("PATH", t.TempDir())
	if result, err := p.edit(ctx, json.RawMessage(`{"path":"main.py","content":"print(2)\n"}`)); err != nil || result.IsError {
		t.Fatalf("without git: %+v %v", result, err)
	}
	if _, id, err := p.RewindPreview(false); err != nil {
		t.Fatal(err)
	} else if _, err := p.Rewind(false, id); err != nil || readText(t, p, "main.py") != "print(1)\n" {
		t.Fatalf("without git the edit was not undone: %v", err)
	}
}

// A file the history did not hold before a step is never removed or replaced
// by undo, whatever made it look new; a file the step created is removed.
func TestUndoLeavesFilesItNeverHeld(t *testing.T) {
	defer func(v int) { Limits.CheckpointFileMB = v }(Limits.CheckpointFileMB)
	Limits.CheckpointFileMB = 2
	big := strings.Repeat("a line of a large file\n", 120_000)
	// more files that git ignores in one folder than a step keeps
	crowd := func(ignore, file string) map[string]string {
		files := map[string]string{".gitignore": ignore, file: "mine\n"}
		for i := range 510 {
			files[strings.Replace(file, "my.", fmt.Sprintf("my%d.", i), 1)] = "x\n"
		}
		return files
	}
	for name, c := range map[string]struct {
		before map[string]string
		step   map[string]string // "" removes the file
		file   string
	}{
		"too large, then small":           {map[string]string{"data.csv": big}, map[string]string{"data.csv": "small\n"}, "data.csv"},
		"left out by .gitignore":          {crowd("*.local\n", "my.local"), map[string]string{".gitignore": ""}, "my.local"},
		"in a folder .gitignore left out": {crowd("/data/\n", "data/a/my.txt"), map[string]string{".gitignore": ""}, "data/a/my.txt"},
		"left out by .mrcodeignore":       {map[string]string{IgnoreFile: "private/\n", "private/a.txt": "mine\n"}, map[string]string{IgnoreFile: ""}, "private/a.txt"},
		"held once, then too large":       {map[string]string{"main.py": big}, map[string]string{"main.py": "small\n"}, "main.py"},
	} {
		p := checkpointProject(t, true)
		ctx := context.Background()
		write := func(files map[string]string) {
			t.Helper()
			for rel, text := range files {
				path := filepath.Join(p.Root, filepath.FromSlash(rel))
				if text == "" {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
					continue
				}
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err, lost := p.recordStep(ctx, "first", func() error { write(map[string]string{"first.txt": "1"}); return nil }); err != nil || lost != nil {
			t.Fatal(err, lost)
		}
		write(c.before)
		if err := os.MkdirAll(filepath.Join(p.Root, "empty"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err, lost := p.recordStep(ctx, "a step", func() error {
			write(c.step)
			write(map[string]string{"empty/new.txt": "new\n"})
			return nil
		}); err != nil || lost != nil {
			t.Fatal(err, lost)
		}
		want := readText(t, p, c.file)
		preview, id, _ := p.RewindPreview(false)
		if _, notes, _ := strings.Cut(preview, "Not covered: "); !strings.Contains(notes, c.file) {
			t.Errorf("%s: the preview does not name it: %.600s", name, preview)
		}
		if result, err := p.Rewind(false, id+".all"); err != nil || !strings.Contains(result, c.file) {
			t.Errorf("%s: undo: %q %v", name, result, err)
		}
		if got := readText(t, p, c.file); got != want {
			t.Errorf("%s: undo left %.40q, want %.40q", name, got, want)
		}
		if got := readText(t, p, "empty/new.txt"); got != "<missing>" {
			t.Errorf("%s: undo left the file the step created", name)
		}
		_, id, _ = p.RewindPreview(true)
		if _, err := p.Rewind(true, id); err != nil {
			t.Errorf("%s: redo: %v", name, err)
		}
		if readText(t, p, c.file) != want || readText(t, p, "empty/new.txt") != "new\n" {
			t.Errorf("%s: redo did not put the step again", name)
		}
	}
}

func TestUndoBindsThePreviewAndSelection(t *testing.T) {
	for _, late := range []bool{false, true} {
		p := checkpointProject(t, false)
		ctx := t.Context()
		start, err := p.beginStep(ctx)
		if err != nil {
			t.Fatal(err)
		}
		putText(t, p, "notes.txt", "my notes")
		putText(t, p, "main.py", "changed")
		if late {
			err = p.keepLateStep(ctx, "command: build", start)
		} else {
			err = p.keepStep(ctx, "command: build", start)
		}
		if err != nil {
			t.Fatal(err)
		}
		putText(t, p, "notes.txt", "newer notes")
		_, stale, err := p.RewindPreview(false)
		if err != nil {
			t.Fatal(err)
		}
		putText(t, p, "notes.txt", "my notes")
		if _, err = p.Rewind(false, stale+".all"); err == nil || readText(t, p, "main.py") != "changed" {
			t.Fatal("a file rejoined after preview")
		}
		var choices []string
		_, id, err := p.RewindPreview(false, &choices)
		if err != nil || len(choices) != 2 || choices[0] != "main.py" {
			t.Fatal(choices, err)
		}
		if _, err = p.Rewind(false, id); err == nil {
			t.Fatal("no file chosen")
		}
		if _, err = p.Rewind(false, id+".1"); err != nil || readText(t, p, "main.py") != "print(1)\n" || readText(t, p, "notes.txt") != "my notes" {
			t.Fatal("wrong selection", err)
		}
		preview, redo, err := p.RewindPreview(true)
		if err != nil || strings.Contains(preview, "notes.txt") {
			t.Fatal(preview, err)
		}
		if _, err = p.Rewind(true, redo); err != nil || readText(t, p, "main.py") != "changed" {
			t.Fatal("redo", err)
		}
	}
}

func TestUndoKeepsCRLFAndNamesUncoveredEdits(t *testing.T) {
	p := checkpointProject(t, false)
	putText(t, p, ".gitattributes", "*.txt text eol=crlf\n")
	putText(t, p, "a.txt", "before\r\n")
	if _, err := p.edit(t.Context(), []byte(`{"path":"a.txt","old":"before","new":"after"}`)); err != nil {
		t.Fatal(err)
	}
	var card string
	p.ApproveCommand = func(_ context.Context, _, detail string) (bool, error) { card = detail; return true, nil }
	r, err := p.edit(t.Context(), []byte(`{"path":"build/local.txt","content":"local"}`))
	if err != nil || r.IsError || !strings.Contains(card, UncoveredEdit) || !strings.Contains(r.Content, UncoveredEdit) {
		t.Fatal(card, r, err)
	}
	preview, id, err := p.RewindPreview(false)
	if err != nil || !strings.Contains(preview, "build/local.txt was not covered") || !strings.Contains(preview, "earlier step") {
		t.Fatal(preview, err)
	}
	if _, err := p.Rewind(false, id); err != nil || readText(t, p, "a.txt") != "before\r\n" || readText(t, p, "build/local.txt") != "local" {
		t.Fatal(preview, err)
	}
	if _, err := p.Rewind(true, undoID(t, p, true)); err != nil || readText(t, p, "a.txt") != "after\r\n" {
		t.Fatal("redo", err)
	}
}

// Undoing one file of a step leaves the others to undo later, and a step the
// owner keeps is passed over.
func TestUndoTakesAStepFileByFile(t *testing.T) {
	p := checkpointProject(t, false)
	step := func(label string, change func()) {
		t.Helper()
		if err, lost := p.recordStep(t.Context(), label, func() error { change(); return nil }); err != nil || lost != nil {
			t.Fatal(err, lost)
		}
	}
	undo := func(redo bool, pick string) {
		t.Helper()
		_, id, err := p.RewindPreview(redo)
		if err == nil {
			_, err = p.Rewind(redo, id+pick)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	step("command: first", func() { putText(t, p, "main.py", "first") })
	step("command: second", func() { putText(t, p, "main.py", "second"); putText(t, p, "notes.txt", "second") })
	undo(false, ".1")
	if readText(t, p, "main.py") != "first" || readText(t, p, "notes.txt") != "second" {
		t.Fatal("the wrong file was undone")
	}
	undo(false, ".all")
	if readText(t, p, "notes.txt") == "second" || readText(t, p, "main.py") != "first" {
		t.Fatal("the other file could not be undone")
	}
	undo(true, "")
	undo(true, "")
	if readText(t, p, "main.py") != "second" || readText(t, p, "notes.txt") != "second" {
		t.Fatal("redo did not bring both back")
	}
	undo(false, ".leave")
	undo(false, ".leave")
	if preview, _, err := p.RewindPreview(false); err != nil || !strings.Contains(preview, "command: first") {
		t.Fatalf("a kept step stops undo: %s %v", preview, err)
	}
}

// A folder that becomes a file is recorded; a file that becomes private is
// held no longer; what undo cannot hold is named only when it changed.
func TestUndoHoldsWhatItSays(t *testing.T) {
	p := checkpointProject(t, false)
	run := func(change func()) []checkpointStep {
		t.Helper()
		if err, lost := p.recordStep(t.Context(), "command: x", func() error { change(); return nil }); err != nil || lost != nil {
			t.Fatal(err, lost)
		}
		return p.checkpointSteps()
	}
	if err := os.Mkdir(filepath.Join(p.Root, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	run(func() { putText(t, p, "data/a.txt", "a") })
	run(func() {
		_ = os.RemoveAll(filepath.Join(p.Root, "data"))
		putText(t, p, "data", "now a file")
	})
	run(func() { putText(t, p, "main.py", "after") })

	old := Limits.CheckpointFileMB
	Limits.CheckpointFileMB = 1
	defer func() { Limits.CheckpointFileMB = old }()
	putText(t, p, "big.bin", strings.Repeat("x", 2<<20))
	steps := run(func() { putText(t, p, "main.py", "again") })
	if last := steps[len(steps)-1]; len(last.Skipped) != 0 {
		t.Fatalf("named without a change: %v", last.Skipped)
	}
	steps = run(func() { putText(t, p, "main.py", "more"); putText(t, p, "big.bin", strings.Repeat("y", 3<<20)) })
	if last := steps[len(steps)-1]; !slices.Equal(last.Skipped, []string{"big.bin"}) {
		t.Fatalf("a changed file was not named: %v", last.Skipped)
	}

	putText(t, p, "customers.csv", "names")
	run(func() { putText(t, p, "main.py", "with customers") })
	putText(t, p, IgnoreFile, "customers.csv\n")
	run(func() { putText(t, p, "main.py", "private now") })
	held, err := p.shadowGit(t.Context(), nil, "ls-files")
	if err != nil || strings.Contains(string(held), "customers.csv") {
		t.Fatalf("a private file is still held: %s %v", held, err)
	}
}

// Two windows on one project take turns with the undo history.
func TestTheUndoHistoryIsHeldByOneWindow(t *testing.T) {
	p := checkpointProject(t, false)
	file, err := os.OpenFile(filepath.Join(p.StateDir, "checkpoints.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil || LockFile(file.Fd()) != nil {
		t.Fatal("no lock", err)
	}
	time.AfterFunc(200*time.Millisecond, func() { UnlockFile(file) })
	began := time.Now()
	release, err := p.holdHistory()
	if err != nil {
		t.Fatal(err)
	}
	release()
	if time.Since(began) < 150*time.Millisecond {
		t.Fatal("it did not wait for the other window")
	}
}

// What a separate copy brings in is one step: undo takes all of it back, and
// nothing outside the project is written.
func TestBroughtInFilesAreOneStep(t *testing.T) {
	root := t.TempDir()
	p := &Project{Root: root, StateDir: t.TempDir()}
	for name, text := range map[string]string{"a.txt": "old a\n", "gone.txt": "was here\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(root, name))
		return string(data)
	}
	files := map[string]CopiedFile{"a.txt": {Data: []byte("new a\n"), Mode: 0o644}, "sub/b.txt": {Data: []byte("b\n"), Mode: 0o644}, "gone.txt": {Gone: true}}
	if err := p.BringIn(t.Context(), "from a copy", files); err != nil {
		t.Fatal(err)
	}
	if read("a.txt") != "new a\n" || read("sub/b.txt") != "b\n" || read("gone.txt") != "" {
		t.Fatal("not every file came in")
	}
	if steps, _ := p.CheckpointUsage(); steps != 1 {
		t.Fatalf("it is %d steps", steps)
	}
	if err := p.BringIn(t.Context(), "outside", map[string]CopiedFile{"../out.txt": {Data: []byte("x"), Mode: 0o644}}); err == nil {
		t.Fatal("a file outside the project was written")
	}
	_, id, _ := p.RewindPreview(false)
	if _, err := p.Rewind(false, id+".all"); err != nil || read("a.txt") != "old a\n" || read("sub/b.txt") != "" || read("gone.txt") != "was here\n" {
		t.Fatalf("undo left a.txt %q, sub/b.txt %q, gone.txt %q: %v", read("a.txt"), read("sub/b.txt"), read("gone.txt"), err)
	}
	if err := p.ClearCheckpoints(); err != nil {
		t.Fatal(err)
	}
	if steps, _ := p.CheckpointUsage(); steps != 0 || read("a.txt") != "old a\n" {
		t.Fatalf("after clearing: %d steps, a.txt %q", steps, read("a.txt"))
	}
}

func TestACommandIsNamedOnOneLine(t *testing.T) {
	for command, want := range map[string]string{
		"make":                         "make",
		"echo a\necho b":               "echo a …",
		strings.Repeat("x", 90):        strings.Repeat("x", 80) + " …",
		strings.Repeat("x", 79) + "éé": strings.Repeat("x", 79) + " …",
	} {
		if got := oneLineLabel(command); got != want {
			t.Errorf("%q: %q", command, got)
		}
	}
}
