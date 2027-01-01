package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A command in the background returns at once, says when it ends, and is
// stopped whole; one in a turn can be moved there by the owner, and stops
// with its turn until then.
func TestCommandsInTheBackground(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer p.CloseShells()
	ended := make(chan ShellView, 4)
	p.OnShellEnd = func(v ShellView) { ended <- v }

	began := time.Now()
	result, err := p.runCommand(context.Background(), json.RawMessage(`{"command":"echo started; sleep 1; echo finished","background":true}`))
	if err != nil || time.Since(began) > 900*time.Millisecond || !strings.Contains(result.Content, "Shell 1 goes on in the background") || result.Execution.Status != "running" {
		t.Fatalf("not started in the background: %+v %v", result, err)
	}
	select {
	case v := <-ended:
		if v.ID != 1 || v.Running || v.Exit != 0 || !strings.Contains(v.Output, "finished") {
			t.Fatalf("%+v", v)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("its end was never told")
	}

	if _, err := p.runCommand(context.Background(), json.RawMessage(`{"command":"sleep 30 & sleep 30","background":true}`)); err != nil {
		t.Fatal(err)
	}
	if got, _ := p.stopShell(context.Background(), json.RawMessage(`{"id":2}`)); got.IsError {
		t.Fatal(got.Content)
	}
	select {
	case v := <-ended:
		if v.ID != 2 || v.Running {
			t.Fatalf("%+v", v)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not stop the whole shell")
	}

	moved := make(chan string, 1)
	go func() {
		r, _ := p.RunCommand(context.Background(), "sleep 1; echo deployed", 0)
		moved <- r.Content
	}()
	for !p.CommandRunning() {
		time.Sleep(10 * time.Millisecond)
	}
	if !p.ToBackground() {
		t.Fatal("nothing was moved")
	}
	select {
	case text := <-moved:
		if !strings.Contains(text, "Shell 3 goes on in the background") {
			t.Fatal(text)
		}
	case <-time.After(900 * time.Millisecond):
		t.Fatal("the turn still waited for the command")
	}
	if v := <-ended; v.ID != 3 || !strings.Contains(v.Output, "deployed") {
		t.Fatalf("%+v", v)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for !p.CommandRunning() {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	began = time.Now()
	if _, err := p.RunCommand(ctx, "sleep 30", 0); err == nil || time.Since(began) > 5*time.Second {
		t.Fatalf("a stopped turn left its command running: %v", err)
	}
	if res, _ := p.runCommand(ProofCommand(context.Background()), json.RawMessage(`{"command":"true","background":true}`)); !res.IsError {
		t.Fatal("a check went to the background")
	}
	checked := make(chan string, 1)
	go func() {
		r, _ := p.RunCommand(ProofCommand(context.Background()), "sleep 0.5; echo checked", 0)
		checked <- r.Content
	}()
	time.Sleep(100 * time.Millisecond)
	if p.ToBackground() || !strings.Contains(<-checked, "checked") {
		t.Fatal("a check was moved to the background")
	}
}

// A command in one project reads its own chats, never another project's.
func TestOneProjectNeverReadsAnothersChats(t *testing.T) {
	state := t.TempDir()
	if runtime.GOOS == "linux" {
		// On Linux the sandbox's /tmp is the project's own, so Mr. Code's
		// folder is put where it really lives, under the home folder.
		cache, _ := os.UserCacheDir()
		dir, err := os.MkdirTemp(cache, "mrcode-test-state")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		state = dir
	}
	old := mrcodeState
	mrcodeState = func() string { return state }
	defer func() { mrcodeState = old }()
	root := t.TempDir()
	_, own := otherProjects(root)
	other := filepath.Join(state, "projects", "another")
	for _, dir := range []string{own, other} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "chat.json"), []byte("secret talk"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(dir string) string {
		cmd := exec.Command("/bin/cat", filepath.Join(dir, "chat.json"))
		if mode, _ := sandbox(cmd, root, "", false); mode != SandboxSeatbelt && mode != SandboxBubblewrap {
			t.Skip("no sandbox here")
		}
		out, _ := cmd.Output()
		return string(out)
	}
	if read(own) != "secret talk" {
		t.Fatal("the project could not read its own chats")
	}
	// Its own saved key is never read.
	if err := os.WriteFile(filepath.Join(own, "provider.json"), []byte("saved key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _ := exec.Command("/bin/cat", filepath.Join(own, "provider.json")).Output(); string(out) != "saved key" {
		t.Fatal("the test file was not written")
	}
	cmd := exec.Command("/bin/cat", filepath.Join(own, "provider.json"))
	sandbox(cmd, root, "", false)
	if out, _ := cmd.Output(); len(out) != 0 {
		t.Fatal("a command read the project's own saved key")
	}
	if read(other) != "" {
		t.Fatal("a command read another project's chats")
	}
	// Nor the keys and sign-ins Mr. Code keeps for the owner; a plugin's own
	// scripts stay readable.
	for dir, want := range map[string]string{"providers/default": "", "mcp-sign-in/a": "", "mcps": "", "plugins/p": "secret talk"} {
		place := filepath.Join(state, dir)
		if err := os.MkdirAll(place, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(place, "chat.json"), []byte("secret talk"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := read(place); got != want {
			t.Errorf("%s: read %q, want %q", dir, got, want)
		}
	}
}

// A long output keeps its start and its end, where a build says how it ended.
func TestALongOutputKeepsItsEnd(t *testing.T) {
	output := limitedBuffer{max: 1000}
	tail := &tailBuffer{max: 1000}
	both := io.MultiWriter(&output, tail)
	fmt.Fprint(both, "START\n"+strings.Repeat("compiling...\n", 400)+"FAIL: TestCheckout\n")
	kept := keptOutput(&output, tail)
	if !strings.HasPrefix(kept, "START") || !strings.HasSuffix(kept, "FAIL: TestCheckout\n") || len(kept) > 1100 {
		t.Fatalf("%d bytes: %q", len(kept), kept)
	}
}

// The owner's own command runs as in their terminal: it reads .env and keeps
// their logins; the model's command does neither.
func TestTheOwnersCommandRunsAsThem(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("PORT=8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEPLOY_TOKEN", "token-fixture")
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	own, _ := p.RunCommand(OwnerCommand(context.Background()), "cat .env; echo $DEPLOY_TOKEN", 0)
	if !strings.Contains(own.Content, "PORT=8080") || !strings.Contains(own.Content, "token-fixture") {
		t.Fatalf("the owner's command was held back: %s", own.Content)
	}
	model, _ := p.RunCommand(context.Background(), "cat .env", 0)
	if strings.Contains(model.Content, "PORT=8080") {
		t.Fatal("the model read .env")
	}
	model, _ = p.RunCommand(context.Background(), "echo token=$DEPLOY_TOKEN", 0)
	if strings.Contains(model.Content, "token-fixture") || !strings.Contains(model.Content, "token=") {
		t.Fatalf("the model's command got the owner's token, or did not run: %s", model.Content)
	}
}

// Search takes a pattern and keeps to the files named.
func TestSearchTakesAPatternAndFiles(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{"a.go": "func Pay(total int) {}\n", "web/b.ts": "function pay(total) {}\n", "notes.md": "pay the invoice\n"} {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755)
		_ = os.WriteFile(filepath.Join(root, name), []byte(text), 0o644)
	}
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	got, _ := p.search(context.Background(), json.RawMessage(`{"query":"func(tion)? pay\\(","pattern":true}`))
	if !strings.Contains(got.Content, "a.go:1") || !strings.Contains(got.Content, "web/b.ts:1") || strings.Contains(got.Content, "notes.md") {
		t.Fatalf("pattern: %s", got.Content)
	}
	got, _ = p.search(context.Background(), json.RawMessage(`{"query":"pay","files":"*.ts"}`))
	if !strings.Contains(got.Content, "web/b.ts") || strings.Contains(got.Content, "a.go") || strings.Contains(got.Content, "notes.md") {
		t.Fatalf("files: %s", got.Content)
	}
	if bad, _ := p.search(context.Background(), json.RawMessage(`{"query":"(","pattern":true}`)); bad.IsError || !strings.Contains(bad.Content, "a.go:1") || !strings.Contains(bad.Content, "Searched as plain words") {
		t.Fatalf("a broken pattern is searched as plain words, and said: %+v", bad)
	}
}

// One edit can rename a name in every place it appears.
func TestAnEditCanReplaceEveryPlace(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "a.go"), []byte("total := 1\ntotal++\nreturn total\n"), 0o644)
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.edit(context.Background(), json.RawMessage(`{"path":"a.go","old":"total","new":"sum"}`)); err == nil || !strings.Contains(err.Error(), "3 times") {
		t.Fatalf("a passage that is there 3 times was taken: %v", err)
	}
	if _, err := p.edit(context.Background(), json.RawMessage(`{"path":"a.go","old":"total","new":"sum","all":true}`)); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "a.go")); string(data) != "sum := 1\nsum++\nreturn sum\n" {
		t.Fatalf("%s", data)
	}
}

// On Linux a command sees only its own processes, so not Mr. Code's
// environment, and the project's /tmp stays between its commands.
func TestTheLinuxSandboxKeepsMrCodeApart(t *testing.T) {
	root := t.TempDir()
	run := func(script string) string {
		cmd := exec.Command("/bin/sh", "-c", script)
		if mode, _ := sandbox(cmd, root, "", false); mode != SandboxBubblewrap {
			t.Skip("no bubblewrap here")
		}
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	t.Setenv("FIXTURE_PROVIDER_KEY", "provider-fixture")
	if out := run(fmt.Sprintf("cat /proc/%d/environ", os.Getpid())); strings.Contains(out, "provider-fixture") {
		t.Fatal("a command read Mr. Code's environment")
	}
	run("echo kept > /tmp/mrcode-test-keep")
	if out := run("cat /tmp/mrcode-test-keep"); !strings.Contains(out, "kept") {
		t.Fatalf("/tmp did not stay: %s", out)
	}
}

// Stopping a sandboxed command ends what it started, also on Linux, where it
// runs in its own session.
func TestAStoppedCommandLeavesNothingRunning(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the session is Linux's")
	}
	root := t.TempDir()
	if mode, _ := sandbox(exec.Command("true"), root, "", false); mode != SandboxBubblewrap {
		t.Skip("no bubblewrap here")
	}
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	// A length no other program on this computer waits for.
	marker := fmt.Sprintf("317.%d", os.Getpid())
	p.RunCommand(context.Background(), "sleep "+marker+" & sleep "+marker, time.Second)
	time.Sleep(500 * time.Millisecond)
	out, _ := exec.Command("pgrep", "-f", "sleep "+marker).Output()
	if strings.TrimSpace(string(out)) != "" {
		_ = exec.Command("pkill", "-f", "sleep "+marker).Run()
		t.Fatalf("still running after the stop: %s", out)
	}
}

// At the owner's trusted level a command runs as their own do, outside the
// sandbox; below it the sandbox holds.
func TestTrustedCommandsRunOutsideTheSandbox(t *testing.T) {
	if runtime.GOOS == "windows" || sandboxAvailableForTest() == SandboxNone {
		t.Skip("no sandbox here")
	}
	var asked []string
	p, err := NewProject(t.TempDir(), func(_ context.Context, action, _ string) (bool, error) {
		asked = append(asked, action)
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	trusted := true
	p.Trusted = func() bool { return trusted }
	for _, want := range []string{OutsideSandboxAction, "run command"} {
		asked = nil
		result, err := p.runCommand(context.Background(), json.RawMessage(`{"command":"echo hi"}`))
		if err != nil || result.IsError || len(asked) != 1 || asked[0] != want {
			t.Fatalf("trusted=%t: %+v %v %v", trusted, result, err, asked)
		}
		trusted = false
	}
}

// A command still running after the set time moves to the background by
// itself; one the model gave a timeout is waited for.
func TestALongCommandMovesToTheBackgroundByItself(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer p.CloseShells()
	p.AutoBackground = 200 * time.Millisecond
	began := time.Now()
	result, err := p.runCommand(context.Background(), json.RawMessage(`{"command":"sleep 3; echo served"}`))
	if err != nil || time.Since(began) > 2*time.Second || !strings.Contains(result.Content, "goes on in the background") || !strings.Contains(result.Content, "do not start it again") {
		t.Fatalf("not moved: %+v %v", result, err)
	}
	result, err = p.runCommand(context.Background(), json.RawMessage(`{"command":"sleep 1; echo built","timeout_seconds":20}`))
	if err != nil || strings.Contains(result.Content, "goes on in the background") || !strings.Contains(result.Content, "built") {
		t.Fatalf("a command with its own timeout was not waited for: %+v %v", result, err)
	}
}

// A command in the background can be answered: a line typed into it reaches
// it, and the model can wait for it to end instead of asking again and again.
// One in the turn reads nothing, so a command that reads its input still ends.
func TestAShellInTheBackgroundCanBeAnswered(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer p.CloseShells()
	first, err := p.shellOutput(t.Context(), json.RawMessage(`{"id":123}`))
	second, secondErr := p.shellOutput(t.Context(), json.RawMessage(`{"id":456}`))
	if err != nil || secondErr != nil || !first.IsError || !second.IsError || first.Content != second.Content {
		t.Fatal("missing shell IDs should report the same problem", first, second, err, secondErr)
	}
	if _, err := p.runCommand(context.Background(), json.RawMessage(`{"command":"printf 'Ok to proceed? '; read answer; echo \"got $answer\"","background":true}`)); err != nil {
		t.Fatal(err)
	}
	got, _ := p.shellOutput(context.Background(), json.RawMessage(`{"id":1,"input":"y","wait_seconds":10}`))
	if !strings.Contains(got.Content, "got y") || strings.Contains(got.Content, "running") {
		t.Fatalf("the answer did not reach it: %s", got.Content)
	}
	if got, _ := p.shellOutput(context.Background(), json.RawMessage(`{"id":1,"input":"again"}`)); !got.IsError {
		t.Fatalf("an ended shell took input: %s", got.Content)
	}
	// An ended shell says its output is final, so the model does not read it again.
	if got, _ := p.shellOutput(context.Background(), json.RawMessage(`{"id":1}`)); !strings.Contains(got.Content, "this output is final") {
		t.Fatalf("an ended shell did not say its output is final: %s", got.Content)
	}
	began := time.Now()
	result, _ := p.runCommand(context.Background(), json.RawMessage(`{"command":"cat; echo read-all"}`))
	if time.Since(began) > 5*time.Second || !strings.Contains(result.Content, "read-all") {
		t.Fatalf("a command in the turn waited for input: %s", result.Content)
	}
}

// A command has no terminal: nothing it starts can write over Mr. Code's
// screen or wait there for typing.
func TestACommandHasNoTerminal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX terminals")
	}
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	result, _ := p.runCommand(context.Background(), json.RawMessage(`{"command":"(echo over-the-screen > /dev/tty) 2>/dev/null && echo reached || echo no-terminal"}`))
	if !strings.Contains(result.Content, "no-terminal") {
		t.Fatalf("a command reached the terminal: %s", result.Content)
	}
}

// A command that ends in the background is recorded for undo when it ends,
// with only its own files: a file another step changed meanwhile stays out,
// so undoing the command never takes back that step's work.
func TestUndoCoversACommandThatEndedInTheBackground(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer p.CloseShells()
	p.StateDir = t.TempDir()
	p.AutoBackground = 200 * time.Millisecond
	result, err := p.runCommand(context.Background(), json.RawMessage(`{"command":"sleep 1; echo built > out.txt; echo cmd >> b.txt"}`))
	if err != nil || !strings.Contains(result.Content, "/undo can then take back") {
		t.Fatalf("not moved: %+v %v", result, err)
	}
	if _, err := p.edit(context.Background(), []byte(`{"path":"b.txt","content":"edited\n"}`)); err != nil {
		t.Fatal(err)
	}
	var preview, confirm string
	for start := time.Now(); time.Since(start) < 10*time.Second; time.Sleep(50 * time.Millisecond) {
		if preview, confirm, _ = p.RewindPreview(false); strings.Contains(preview, "command: sleep") {
			break
		}
	}
	if !strings.Contains(preview, "1. \"out.txt\"\n") {
		t.Fatalf("the command's step: %s", preview)
	}
	if _, err := p.Rewind(false, confirm+".1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "out.txt")); err == nil {
		t.Fatal("undo did not take back the command's file")
	}
	if data, _ := os.ReadFile(filepath.Join(root, "b.txt")); string(data) != "edited\ncmd\n" {
		t.Fatalf("undo touched a file another step changed: %q", data)
	}
}

// A check Mr. Code runs to its end is waited for as long as it works:
// printing or using the processor. One with neither for stuck_check_minutes
// is told to the owner once, and keeps running.
func TestAQuietCheckIsToldNeverStopped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	defer func(look, unit time.Duration, n int) { checkLook, stuckUnit, Limits.StuckMinutes = look, unit, n }(checkLook, stuckUnit, Limits.StuckMinutes)
	checkLook, stuckUnit, Limits.StuckMinutes = 100*time.Millisecond, 500*time.Millisecond, 1
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer p.CloseShells()
	var mu sync.Mutex
	var told []string
	p.OnCheckStuck = func(command string, _ time.Duration, _ bool) { mu.Lock(); told = append(told, command); mu.Unlock() }
	for _, c := range []struct {
		command string
		stuck   bool
	}{
		{"sleep 2; echo ended", true},
		{"for i in 1 2 3 4 5 6 7 8; do echo working; sleep 0.25; done", false},
		{`i=0; while [ $i -lt 1000000 ]; do i=$((i+1)); done; echo ended`, false},
	} {
		told = nil
		args, _ := json.Marshal(map[string]string{"command": c.command})
		result, err := p.runCommand(PlanCheck(context.Background()), args)
		if err != nil || !strings.Contains(result.Content, "ended") && !strings.Contains(result.Content, "working") {
			t.Fatalf("%s: not run to its end: %+v %v", c.command, result, err)
		}
		mu.Lock()
		got := len(told)
		mu.Unlock()
		if c.stuck && got != 1 || !c.stuck && got != 0 {
			t.Fatalf("%s: told %d times", c.command, got)
		}
	}
}

// A check that stood still and works again is told so (quiet zero), so a
// note about it that says it stands still stops being said.
func TestACheckWorkingAgainIsToldSo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	defer func(look, unit time.Duration, n int) { checkLook, stuckUnit, Limits.StuckMinutes = look, unit, n }(checkLook, stuckUnit, Limits.StuckMinutes)
	checkLook, stuckUnit, Limits.StuckMinutes = 50*time.Millisecond, 200*time.Millisecond, 1
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer p.CloseShells()
	var mu sync.Mutex
	var told []time.Duration
	p.OnCheckStuck = func(_ string, quiet time.Duration, _ bool) { mu.Lock(); told = append(told, quiet); mu.Unlock() }
	if _, err := p.runCommand(PlanCheck(context.Background()), json.RawMessage(`{"command":"sleep 0.6; echo working; sleep 0.6"}`)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(told) < 2 || told[0] <= 0 || told[1] != 0 {
		t.Fatalf("told %v, want stood still then works again", told)
	}
}

// With no command in the background, shell_output says so.
func TestNoShellsSaysSo(t *testing.T) {
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{`{}`, `{"id":7}`} {
		result, err := p.shellOutput(context.Background(), json.RawMessage(args))
		if err != nil || !strings.Contains(result.Content, "No command") {
			t.Fatalf("%s: %+v %v", args, result, err)
		}
	}
}

// A check that only works on the graphics card is working. A stand-in for
// NVIDIA's own program answers here; its table is as pmon prints it.
func TestACheckWorkingOnTheCardIsNotQuiet(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	defer func(look, unit time.Duration, n int) { checkLook, stuckUnit, Limits.StuckMinutes = look, unit, n }(checkLook, stuckUnit, Limits.StuckMinutes)
	checkLook, stuckUnit, Limits.StuckMinutes = 100*time.Millisecond, 700*time.Millisecond, 1
	path := os.Getenv("PATH")
	for name, c := range map[string]struct {
		row        string
		told, seen bool
	}{
		"working":          {"0 $p C 87 40 - - - - python", false, false},
		"idle":             {"0 $p C 0 0 - - - - python", true, true},
		"another's job":    {"0 1 C 99 40 - - - - python", true, false},
		"it gives nothing": {"0 $p C - - - - - - python", true, false},
	} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			script := "#!/bin/sh\necho '# gpu pid type sm mem enc dec jpg ofa command'\necho '# Idx # C/G % % % % % % name'\nfor p in $(pgrep -f 'sleep 2\\.417$'); do echo \"" + c.row + "\"; done\n"
			if err := os.WriteFile(filepath.Join(bin, "nvidia-smi"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
			p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
			if err != nil {
				t.Fatal(err)
			}
			defer p.CloseShells()
			var mu sync.Mutex
			told, seen := 0, false
			p.OnCheckStuck = func(_ string, _ time.Duration, card bool) { mu.Lock(); told++; seen = card; mu.Unlock() }
			if _, err := p.runCommand(PlanCheck(context.Background()), json.RawMessage(`{"command":"sleep 2.417"}`)); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if (told > 0) != c.told || seen != c.seen {
				t.Fatalf("told %d times, card seen %t", told, seen)
			}
		})
	}
}

// Live output goes on past what is kept, and a first line cut in the middle is
// left out, for it may be the end of a secret.
func TestLiveOutputGoesOnPastWhatIsKept(t *testing.T) {
	defer func(kb int) { Limits.CommandKB = kb }(Limits.CommandKB)
	Limits.CommandKB = 1
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	var live string
	p.OnCommandOutput = func(s string) { live = s }
	command := `{"command":"i=0; while [ $i -lt 400 ]; do echo line-$i-end; i=$((i+1)); done; sleep 0.3; echo the-last"}`
	if runtime.GOOS == "windows" {
		command = `{"command":"for ($i = 0; $i -lt 400; $i++) { Write-Output \"line-$i-end\" }; Start-Sleep -Milliseconds 300; Write-Output \"the-last\""}`
	}
	if _, err := p.runCommand(t.Context(), []byte(command)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(live, "the-last") {
		t.Errorf("the live output stopped: %q", live)
	}
	for _, line := range strings.Split(strings.TrimSpace(live), "\n")[1:] {
		line = strings.TrimRight(line, "\r")
		if !strings.HasPrefix(line, "line-") && line != "the-last" {
			t.Errorf("a cut line is shown: %q", line)
		}
	}
}

// Showing a command's output never holds the command, and nothing is shown
// after its result.
func TestShowingOutputNeverHoldsTheCommand(t *testing.T) {
	var shows atomic.Int32
	w := &limitedBuffer{max: 1 << 10}
	w.onWrite = func() { time.Sleep(200 * time.Millisecond); shows.Add(1) }
	began := time.Now()
	for range 1000 {
		if _, err := w.Write([]byte("line\n")); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(began); took > 150*time.Millisecond {
		t.Fatalf("writing waited for the screen: %s", took)
	}
	w.quiet()
	shown := shows.Load()
	_, _ = w.Write([]byte("late\n"))
	time.Sleep(250 * time.Millisecond)
	if shown != 1 || shows.Load() != shown {
		t.Fatalf("shown %d times, then %d", shown, shows.Load())
	}
}

// A command that ended well has passed, also when a program it started holds
// its output open; that one is named. Linux's sandbox ends it with the command.
func TestACommandThatLeavesAProgramRunningPassed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a Unix shell")
	}
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := p.runCommand(t.Context(), json.RawMessage(`{"command":"sleep 2 & echo ready"}`)); got.Execution == nil || got.Execution.Status != "passed" || !strings.Contains(got.Content, "ready") || strings.Contains(got.Content, leftRunning) == (runtime.GOOS == "linux" && strings.Contains(got.Content, "sandboxed:")) {
		t.Fatalf("%+v", got)
	}
	if got, _ := p.runCommand(t.Context(), json.RawMessage(`{"command":"sleep 2 & exit 3"}`)); got.Execution == nil || got.Execution.Status != "failed" {
		t.Fatalf("%+v", got)
	}
}

// A background command that goes quiet is told of once, and runs on.
func TestAQuietShellIsToldOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	defer func(look, unit time.Duration, n int) { checkLook, stuckUnit, Limits.StuckMinutes = look, unit, n }(checkLook, stuckUnit, Limits.StuckMinutes)
	checkLook, stuckUnit, Limits.StuckMinutes = 100*time.Millisecond, 500*time.Millisecond, 1
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	told, ended := make(chan ShellView, 9), make(chan ShellView, 1)
	p.OnShellQuiet = func(v ShellView) { told <- v }
	p.OnShellEnd = func(v ShellView) { ended <- v }
	if _, err := p.RunCommand(Background(FromCoder(context.Background(), "1")), "sleep 3", 0); err != nil {
		t.Fatal(err)
	}
	<-ended
	if len(told) != 1 {
		t.Fatalf("told %d times", len(told))
	}
	if v := <-told; !v.Running || v.Task != "1" {
		t.Fatalf("%+v", v)
	}
}
