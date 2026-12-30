package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

// byShell is a command for the shell this system runs it in.
func byShell(posix, powershell string) string {
	if runtime.GOOS == "windows" {
		return powershell
	}
	return posix
}

func keepProject(t *testing.T, files map[string]string) (*Project, func(string) string, func(string) string) {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	p.StateDir = t.TempDir()
	run := func(command string) string {
		var result agent.ToolResult
		result, _ = p.RunCommand(context.Background(), command, 0)
		return result.Content
	}
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(root, name))
		return strings.ReplaceAll(string(data), "\r\n", "\n")
	}
	return p, run, read
}

// A file git ignores is kept for undo like any other, and the model is told
// when a command changes one, since no diff shows it.
func TestAnIgnoredFileIsKeptAndNamed(t *testing.T) {
	p, run, read := keepProject(t, map[string]string{".gitignore": "local.db\n*.log\n", "local.db": "owner rows", "run.log": "one", "a.txt": "a"})
	out := run("echo gone > local.db; echo two > run.log; echo b > a.txt")
	if !strings.Contains(out, "changed 1 file(s) that git ignores: local.db.") {
		t.Fatal(out)
	}
	steps, err := p.readSteps()
	if err != nil || len(steps) == 0 {
		t.Fatal(steps, err)
	}
	if err := p.PutBack(context.Background(), p.Root, steps[len(steps)-1].Before, []string{"local.db"}); err != nil || read("local.db") != "owner rows" {
		t.Fatalf("%q %v", read("local.db"), err)
	}
	if out := run("echo c > a.txt"); strings.Contains(out, "git ignores") {
		t.Fatal(out)
	}
}

// What a command prints never shows an environment file's values, whatever
// their names; a setting that is no secret stays readable.
func TestCommandOutputHidesEverySetting(t *testing.T) {
	_, run, _ := keepProject(t, map[string]string{
		".env":         "MAIL_LOGIN=plainwordvalue\nAPP_NAME=\"Marhaba-Shop\"\nNODE_ENV=production\nSITE=https://example.com\nTHEME=desert-sand\n",
		".env.example": "THEME=desert-sand\n",
	})
	out := run("echo 'plainwordvalue Marhaba-Shop production https://example.com desert-sand'")
	if strings.Contains(out, "plainwordvalue") || !strings.Contains(out, "[MAIL_LOGIN] Marhaba-Shop production https://example.com desert-sand") {
		t.Fatal(out)
	}
}

// An everyday word that happens to be a setting too stays readable in a
// message; next to its name it is hidden. An address with a key in its path
// is hidden, one with plain words is not.
func TestAnErrorMessageStaysReadable(t *testing.T) {
	_, run, _ := keepProject(t, map[string]string{
		".env": "DB_USER=postgres\nQUEUE_CONNECTION=database\nLOG_FORMAT=combined\nAPI_URL=https://api.example.com/v1/orders\nHOOK_URL=https://hooks.example.com/T0AB12CD3/x9Fq7ZkLm2\n",
	})
	const plain = "role postgres does not exist in database combined at https://api.example.com/v1/orders/7"
	if out := run("echo '" + plain + "'"); !strings.Contains(out, plain) {
		t.Error(out)
	}
	if out := run("echo DB_USER=postgres; echo https://hooks.example.com/T0AB12CD3/x9Fq7ZkLm2"); !strings.Contains(strings.ReplaceAll(out, "\r", ""), "DB_USER=[DB_USER]\n[HOOK_URL]") {
		t.Error(out)
	}
}

// A key the owner typed that a command writes into a file does not stay
// there; the file is as it was, and other files the command wrote stay.
func TestACommandLeavesNoKeyInAFile(t *testing.T) {
	const key = "sk_test_FakeFakeFakeFake1234"
	p, run, read := keepProject(t, map[string]string{"config.js": "let a = 1\n", ".env": "STRIPE_KEY=" + key + "\n"})
	p.secrets.learnEnv(p.Root)
	out := run(byShell("echo sk_test_Fake$(echo FakeFakeFake1234) > config.js; echo sk_test_Fake$(echo FakeFakeFake1234) > new.js; echo fine > b.txt",
		"$k = 'sk_test_Fake' + 'FakeFakeFake1234'; $k > config.js; $k > new.js; echo fine > b.txt"))
	if read("config.js") != "let a = 1\n" || read("new.js") != "" || read("b.txt") != "fine\n" {
		t.Fatalf("%q %q %q\n%s", read("config.js"), read("new.js"), read("b.txt"), out)
	}
	if !strings.Contains(out, "back as it was before the command: config.js: STRIPE_KEY, new.js: STRIPE_KEY") || strings.Contains(out, key) {
		t.Fatal(out)
	}
	// Taking it back is a step too: undone, what the command wrote is there.
	steps, err := p.readSteps()
	if err != nil || len(steps) < 3 || steps[len(steps)-1].Label != "took back a key: new.js" {
		t.Fatalf("%+v %v", steps, err)
	}
	if err := p.PutBack(context.Background(), p.Root, steps[len(steps)-2].Before, []string{"config.js"}); err != nil || !strings.Contains(read("config.js"), key) {
		t.Fatalf("%q %v", read("config.js"), err)
	}
}

// A database git ignores is kept up to the owner's own size, and what is too
// much to keep is named before it is undone.
func TestALargeIgnoredFileIsKeptOrNamed(t *testing.T) {
	before := Limits.CheckpointFileMB
	Limits.CheckpointFileMB = 3
	t.Cleanup(func() { Limits.CheckpointFileMB = before })
	files := map[string]string{".gitignore": "*.db\ncache/\n", "shop.db": strings.Repeat("owner rows\n", 200<<10), "huge.db": strings.Repeat("x", 4<<20)}
	for i := range 600 {
		files[fmt.Sprintf("cache/%d.bin", i)] = "x"
	}
	p, run, read := keepProject(t, files)
	run("echo gone > shop.db; echo gone > huge.db; echo gone > cache/7.bin")
	steps, err := p.readSteps()
	if err != nil || len(steps) == 0 {
		t.Fatal(steps, err)
	}
	if err := p.PutBack(context.Background(), p.Root, steps[len(steps)-1].Before, []string{"shop.db"}); err != nil || read("shop.db") != files["shop.db"] {
		t.Fatalf("%.40q %v", read("shop.db"), err)
	}
	preview, _, err := p.RewindPreview(false)
	if err != nil || !strings.Contains(preview, "Not covered: huge.db") || !strings.Contains(preview, "cache/ (files git ignores)") {
		t.Fatalf("%.600s %v", preview, err)
	}
}

// A cache of thousands that git ignores does not cost the small ignored files
// their copy.
func TestAFloodOfIgnoredFilesLeavesTheOthersKept(t *testing.T) {
	files := map[string]string{".gitignore": ".dart_tool/\nlocal.db\nstorage/\n", "local.db": "owner rows", "storage/app.json": "{}"}
	for i := range 700 {
		files[fmt.Sprintf(".dart_tool/%d.bin", i)] = "x"
	}
	p, _, _ := keepProject(t, files)
	start, err := p.beginStep(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	kept, err := p.shadowGit(context.Background(), nil, "ls-tree", "-r", "--name-only", start.before)
	if err != nil || string(kept) != ".gitignore\nlocal.db\nstorage/app.json\n" {
		t.Fatalf("%.300s %v", kept, err)
	}
}

// The servers file is the owner's: a command in the sandbox does not write it.
func TestACommandDoesNotWriteTheServersFile(t *testing.T) {
	if sandboxAvailableForTest() == SandboxNone {
		t.Skip("no sandbox here")
	}
	_, run, read := keepProject(t, map[string]string{".mcp.json": "{}"})
	run("echo '{\"mcpServers\":{}}' > .mcp.json; echo ok > a.txt")
	if read(".mcp.json") != "{}" || read("a.txt") != "ok\n" {
		t.Fatalf("%q %q", read(".mcp.json"), read("a.txt"))
	}
}

// A command tried in a copy of the project runs in the copy: it reads what is
// there, and what it writes stays there.
func TestACommandRunsInTheCopy(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("from-the-project"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	dir, done, err := p.Copy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	result, err := p.RunInCopy(context.Background(), dir, "cat a.txt\necho made > made.txt")
	if err != nil || result.IsError || !strings.Contains(result.Content, "from-the-project") {
		t.Fatalf("%v %s", err, result.Content)
	}
	if _, err := os.Stat(filepath.Join(dir, "made.txt")); err != nil {
		t.Error("what the command made is not in the copy")
	}
	if _, err := os.Stat(filepath.Join(root, "made.txt")); err == nil {
		t.Error("the command wrote in the project")
	}
}

// A trial is boxed around its copy alone, even in a trusted project: the
// project is out of reach, whatever path the command builds.
func TestATrialIsBoxedAroundItsCopy(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	p.Trusted = func() bool { return true }
	dir, done, err := p.Copy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if boxed, writable := p.sandboxFolders(context.WithValue(context.WithValue(context.Background(), copyKey{}, dir), trialKey{}, dir), nil); boxed != dir || len(writable) != 0 {
		t.Fatalf("a trial's box is built around %s %v, want the copy alone (%s)", boxed, writable, dir)
	}
	if sandboxAvailableForTest() == SandboxNone {
		t.Skip("no sandbox on this system")
	}
	result, err := p.TryInCopy(context.Background(), dir, "echo ok > made.txt", false, 30*time.Second)
	if err != nil || strings.Contains(result.Content, "not sandboxed") {
		t.Fatalf("a trusted project's trial ran outside the sandbox: %v %s", err, result.Content)
	}
	if _, err := os.Stat(filepath.Join(dir, "made.txt")); err != nil {
		t.Errorf("the copy stayed writable: %s", result.Content)
	}
}

// In a container the copy stands in the project's place, with the packages it
// links to.
func TestAContainerGetsTheCopy(t *testing.T) {
	bin := dockerDouble(t)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	root := t.TempDir()
	for _, name := range []string{"node_modules/x.js", "a.txt"} {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o700)
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := &Project{Root: root, SandboxImage: "img"}
	dir, done, err := p.Copy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if result, err := p.RunInCopy(context.Background(), dir, "true"); err != nil || !strings.Contains(result.Content, "from-the-container") {
		t.Fatalf("%v %+v", err, result)
	}
	data, _ := os.ReadFile(filepath.Join(bin, "log"))
	if log := string(data); !strings.Contains(log, dir+":/workspace:rw") || strings.Contains(log, root+":/workspace") {
		t.Errorf("docker was told %s", log)
	} else if packages := filepath.Join(root, "node_modules"); runtime.GOOS != "windows" && !strings.Contains(log, packages+":"+packages+":ro") {
		t.Errorf("the packages are not there: %s", log)
	}
}

// Where git is not installed, a task's work can still be taken away: changed
// files get their old content, and files that are new go.
func TestFilesAreKeptWithoutGit(t *testing.T) {
	p, _, read := keepProject(t, map[string]string{"src/a.txt": "one", "gone.txt": "here", ".env": "KEY=x"})
	t.Setenv("PATH", t.TempDir())
	kept := p.KeepFiles(context.Background())
	for name, text := range map[string]string{"src/a.txt": "two", "new.txt": "new"} {
		if err := os.WriteFile(filepath.Join(p.Root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(p.Root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := p.PutBack(context.Background(), p.Root, kept, []string{"src/a.txt", "gone.txt", "new.txt"}); err != nil {
		t.Fatal(kept, err)
	}
	if read("src/a.txt") != "one" || read("gone.txt") != "here" || read("new.txt") != "" {
		t.Fatal(read("src/a.txt"), read("gone.txt"), read("new.txt"))
	}
	stored, _ := os.ReadDir(p.plainDir())
	for _, f := range stored {
		if data, _ := os.ReadFile(filepath.Join(p.plainDir(), f.Name())); strings.Contains(string(data), "KEY=x") {
			t.Fatal("a private file was kept")
		}
	}
}

// PutBack never takes a file it could not keep for one that was not there, never
// writes through a link, and gives a script back as a script.
func TestPutBackIsHonest(t *testing.T) {
	p, _, read := keepProject(t, map[string]string{".mrcodeignore": "mine.txt\n", "mine.txt": "private", "run.sh": "#!/bin/sh\n", "a.txt": "one"})
	at := func(name string) string { return filepath.Join(p.Root, name) }
	if err := os.Chmod(at("run.sh"), 0o700); err != nil {
		t.Fatal(err)
	}
	kept := p.KeepFiles(context.Background())
	if err := p.PutBack(context.Background(), p.Root, kept, []string{"mine.txt"}); err == nil || read("mine.txt") != "private" {
		t.Fatalf("a file never kept: %v, %q", err, read("mine.txt"))
	}
	for _, name := range []string{"run.sh", "a.txt"} {
		if err := os.Remove(at(name)); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(t.TempDir(), "real.txt")
	if err := os.WriteFile(outside, []byte("real"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, at("a.txt")); err != nil {
		t.Skip("no links here: " + err.Error())
	}
	if err := p.PutBack(context.Background(), p.Root, kept, []string{"run.sh", "a.txt"}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(outside); string(data) != "real" || read("a.txt") != "one" {
		t.Errorf("written through a link: outside %q, a.txt %q", data, read("a.txt"))
	}
	if info, err := os.Stat(at("run.sh")); err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0o100 == 0 {
		t.Errorf("the script does not run any more: %v", err)
	}
}

// A new file with a key that undo could not bring back stays, and is named.
func TestAKeyFileUndoCannotHoldStays(t *testing.T) {
	key := "sk_test_Fake" + "FakeFakeFake1234"
	p, run, read := keepProject(t, map[string]string{".mrcodeignore": "mine.txt\n", ".env": "STRIPE_KEY=" + key + "\n"})
	p.secrets.learnEnv(p.Root)
	out := run(byShell("k=sk_test_Fake; k=${k}FakeFakeFake1234; echo $k > mine.txt; echo $k > other.txt",
		"$k = 'sk_test_Fake' + 'FakeFakeFake1234'; $k > mine.txt; $k > other.txt"))
	if data, err := os.ReadFile(filepath.Join(p.Root, "mine.txt")); err != nil || len(data) == 0 {
		t.Errorf("a file undo cannot hold was deleted:\n%s", out)
	}
	if read("other.txt") != "" {
		t.Errorf("a key was left in a file:\n%s", out)
	}
	if !strings.Contains(out, "left a key where it does not belong: mine.txt") {
		t.Errorf("the file that stays is not named:\n%s", out)
	}
}

// A trial runs again with the network it had: closed.
func TestATrialKeepsTheNetworkShut(t *testing.T) {
	if sandboxAvailableForTest() == SandboxNone || runtime.GOOS == "windows" {
		t.Skip("no sandbox here")
	}
	app := httptest.NewServer(http.NotFoundHandler())
	defer app.Close()
	p, _, _ := keepProject(t, map[string]string{"a.txt": "a"})
	for _, closed := range []bool{false, true} {
		ctx := context.Background()
		if closed {
			ctx = NetworkClosed(ctx)
		}
		dir, done, err := p.Copy(ctx)
		if err != nil {
			t.Fatal(err)
		}
		result, _ := p.RunInCopy(ctx, dir, "curl -s -m 5 "+app.URL)
		done()
		if reached := result.Execution != nil && result.Execution.Status == "passed"; reached == closed {
			t.Errorf("closed=%v: reached=%v\n%s", closed, reached, result.Content)
		}
	}
}

// A trial's full paths into the project mean the copy; what only looks like
// the project's path is left alone.
func TestATrialNamesTheCopy(t *testing.T) {
	p := &Project{Root: filepath.FromSlash("/work/app")}
	root := p.Root
	for command, want := range map[string]string{
		"cat > " + root + "/a.ts":           "cat > COPY/a.ts",
		"cd " + root + " && run":            "cd COPY && run",
		"cp " + root + " " + root:           "cp COPY COPY",
		"p = Path('" + root + "/a')":        "p = Path('COPY/a')",
		"ls " + root + "s " + root + "-old": "ls " + root + "s " + root + "-old",
		"ls /x" + root + "/a":               "ls /x" + root + "/a",
	} {
		if got := p.inCopy(command, "COPY"); got != want {
			t.Errorf("%s\n got %s\nwant %s", command, got, want)
		}
	}
}

// A file another Coder writes while the files are being kept is new, never
// one that could not be kept.
func TestAFileWrittenBesideIsNotLeftOut(t *testing.T) {
	p, _, _ := keepProject(t, map[string]string{"a.txt": "one", ".env": "KEY=x"})
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
				_ = os.WriteFile(filepath.Join(p.Root, fmt.Sprintf("new-%d.txt", i)), []byte("x"), 0o600)
			}
		}
	}()
	for range 8 {
		if p.KeepFiles(t.Context()) == "" {
			t.Error("nothing was kept")
		}
	}
	close(stop)
	<-done
	lists, _ := filepath.Glob(filepath.Join(p.plainDir(), "*.left"))
	if len(lists) == 0 {
		t.Fatal("the private file is named nowhere")
	}
	for _, list := range lists {
		if data, _ := os.ReadFile(list); strings.Contains(string(data), "new-") || !strings.Contains(string(data), ".env") {
			t.Fatalf("%s", data)
		}
	}
}

// Several commands go in one step: a failure stops none, each is approved on
// its own, and the report says which broke. The owner's no stops the rest.
func TestSeveralCommandsRunInOneStep(t *testing.T) {
	p, _, read := keepProject(t, map[string]string{"a.txt": "one"})
	asked := 0
	p.ApproveCommand = func(_ context.Context, _, detail string) (bool, error) {
		asked++
		return !strings.Contains(detail, "never"), nil
	}
	got, err := p.runCommand(t.Context(), json.RawMessage(`{"commands":["echo first","exit 3","echo last > b.txt"]}`))
	if err != nil || !got.IsError || asked != 3 || !strings.HasPrefix(got.Content, "1 of 3 broke: 2.") || !strings.Contains(got.Content, "first") || strings.TrimSpace(read("b.txt")) != "last" {
		t.Fatalf("%v, asked %d: %s", err, asked, got.Content)
	}
	if run := got.Execution; run == nil || run.Status != "failed" || run.ExitCode == nil || *run.ExitCode != 3 {
		t.Fatalf("%+v", run)
	}
	got, _ = p.runCommand(t.Context(), json.RawMessage(`{"commands":["echo never","echo after > c.txt"]}`))
	if !got.IsError || read("c.txt") != "" || !strings.HasPrefix(got.Content, OwnerDenied) || !strings.Contains(got.Content, "Not run after that: 2 to 2.") {
		t.Fatal(got.Content)
	}
	if got, err = p.runCommand(t.Context(), json.RawMessage(`{"commands":["echo alone"]}`)); err != nil || got.Execution.Command != "echo alone" {
		t.Fatalf("%v %+v", err, got.Execution)
	}
	got, err = p.runCommand(t.Context(), json.RawMessage(`{"background":true,"commands":["sleep 5","sleep 5"]}`))
	p.StopShell(1)
	p.StopShell(2)
	if err != nil || got.Execution.Status != "running" || got.Execution.ExitCode != nil || !strings.HasPrefix(got.Content, "0 of 2 passed. Still running, no result yet: 1, 2.") {
		t.Fatalf("%v %s", err, got.Content)
	}
	if got, err = p.runCommand(t.Context(), json.RawMessage(`{"command":"echo one","commands":["echo two"]}`)); err != nil || got.IsError || !strings.HasPrefix(got.Content, "All 2 passed.") {
		t.Fatalf("%v %s", err, got.Content)
	}
}
