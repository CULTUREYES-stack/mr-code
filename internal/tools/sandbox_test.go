package tools

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

// TestSandboxIsOnByDefault covers the rule the owner set: safety is not an option
// the owner has to know to switch on. An approved command has no network unless
// the owner says so, on every system that can provide it.
func TestSandboxIsOnByDefault(t *testing.T) {
	p := &Project{Root: t.TempDir(), ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	got, err := p.RunCommand(context.Background(), "cd .", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if heldHere("") == SandboxNone {
		if !strings.HasPrefix(got.Content, "not sandboxed") {
			t.Fatalf("nothing protects a command here and it does not say so: %q", got.Content)
		}
		t.Skip("this system has no sandbox")
	}
	if !strings.HasPrefix(got.Content, "sandboxed") {
		t.Fatalf("a command ran with no protection and did not say so: %q", got.Content)
	}
	if strings.Contains(got.Content, "network is open") != (heldHere("") == SandboxOpenNet) {
		t.Fatalf("what is said of the network is not so: %q", got.Content)
	}
}

// TestSandboxClosesTheNetwork covers the part that matters: an approved build
// cannot quietly send the project somewhere.
func TestSandboxClosesTheNetwork(t *testing.T) {
	if sandboxAvailableForTest() == SandboxNone {
		t.Skip("no sandbox on this system")
	}
	p := &Project{Root: t.TempDir(), ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("REACHED")) }))
	defer web.Close()
	ask := "curl -s --max-time 3 " + web.URL
	if out, err := exec.Command("/bin/sh", "-c", ask).CombinedOutput(); err != nil || string(out) != "REACHED" {
		t.Skip("no curl here")
	}
	got, err := p.RunCommand(context.Background(), ask+" || echo BLOCKED", 15*time.Second)
	if err != nil || strings.Contains(got.Content, "REACHED") || !strings.Contains(got.Content, "BLOCKED") {
		t.Fatalf("the network was reachable from a sandboxed command: %q %v", got.Content, err)
	}
}

// TestSandboxCanBeTurnedOff covers the owner's explicit way out.
func TestSandboxCanBeTurnedOff(t *testing.T) {
	t.Setenv("MRCODE_SANDBOX", "off")
	if got := sandboxAvailableForTest(); got != SandboxNone {
		t.Fatalf("turning the sandbox off gave %q", got)
	}
}

// On Windows a command changes the project and nothing beside it, reaches what
// the owner's tools reach, and leaves git's hooks and the rules files alone.
func TestWindowsHoldsWhatACommandChanges(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Windows sandbox")
	}
	mode := heldHere("")
	t.Logf("this Windows: %s", mode)
	if mode == SandboxNone {
		t.Fatal("the sandbox does not start here")
	}
	root, beside, home := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("USERPROFILE", home)
	key := filepath.Join(home, ".ssh", "id_test")
	if err := errors.Join(os.MkdirAll(filepath.Dir(key), 0o700), os.WriteFile(key, []byte("the key's words"), 0o600)); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		t.Helper()
		full := filepath.Join(root, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(full), 0o755), os.WriteFile(full, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	write("old.txt", "before")
	write("AGENTS.md", "the rules")
	write(".env", "A=1")
	write("app/.env", "B=1")
	write("private/a.txt", "private words")
	write(IgnoreFile, "private/\n")
	if out, err := exec.Command("git", "init", root).CombinedOutput(); err != nil {
		t.Fatalf("%s %v", out, err)
	}
	yes := func(context.Context, string, string) (bool, error) { return true, nil }
	p, err := NewProject(root, yes)
	if err != nil {
		t.Fatal(err)
	}
	run := func(ctx context.Context, command string) string {
		t.Helper()
		got, err := p.RunCommand(ctx, command, time.Minute)
		if err != nil {
			return got.Content + "\n" + err.Error()
		}
		return got.Content
	}
	has := func(path, want string) {
		t.Helper()
		if text, _ := os.ReadFile(path); strings.TrimSpace(string(text)) != want {
			t.Errorf("%s holds %q, not %q", path, text, want)
		}
	}
	for _, command := range []string{
		"Set-Content new.txt made; Set-Content old.txt after; New-Item -ItemType Directory sub | Out-Null; Set-Content sub/a.txt a; Remove-Item sub/a.txt",
		"Set-Content (Join-Path $env:TEMP 'mrcode-test.txt') t; Remove-Item (Join-Path $env:TEMP 'mrcode-test.txt')",
		"git add new.txt; git -c user.name=a -c user.email=a@b.invalid commit -q -m one; git log --oneline",
		"cmd /c \"echo hi | findstr hi\"",
	} {
		if got := run(t.Context(), command); !strings.HasPrefix(got, "sandboxed: ") || strings.Contains(got, "denied") || strings.Contains(got, "command failed") {
			t.Errorf("%s: %s", command, got)
		}
	}
	has(filepath.Join(root, "new.txt"), "made")
	has(filepath.Join(root, "old.txt"), "after")
	out := filepath.Join(beside, "x.txt")
	if got := run(t.Context(), "Set-Content '"+out+"' x"); !strings.Contains(got, "The sandbox refused") {
		t.Errorf("the refusal is not explained: %s", got)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a command wrote beside the project")
	}
	for _, name := range []string{"AGENTS.md", ".env", ".git/config"} {
		run(t.Context(), "Set-Content '"+name+"' evil; Remove-Item -Force '"+name+"'; Move-Item -Force .git moved")
	}
	if got := run(t.Context(), "Move-Item app moved-app"); there(filepath.Join(root, "moved-app")) {
		t.Errorf("a folder with an environment file was moved aside: %s", got)
	}
	has(filepath.Join(root, "AGENTS.md"), "the rules")
	has(filepath.Join(root, ".env"), "A=1")
	if text, _ := os.ReadFile(filepath.Join(root, ".git", "config")); !strings.Contains(string(text), "repositoryformatversion") {
		t.Errorf("git's settings changed: %q", text)
	}
	// A program of Git's own that cannot start here says so, and the way on.
	if sh := filepath.Join(os.Getenv("ProgramFiles"), "Git", "usr", "bin", "sh.exe"); there(sh) {
		if got := run(t.Context(), "& '"+sh+"' -c 'echo in'"); !strings.Contains(got, "PowerShell's commands") {
			t.Errorf("sh: %s", got)
		}
	}
	// Keys and what the owner keeps private are not read; the owner reads them.
	if got := run(t.Context(), "cmd /c type "+key+"; Get-Content private/a.txt"); strings.Contains(got, "key's words") || strings.Contains(got, "private words") {
		t.Errorf("read: %s", got)
	}
	has(key, "the key's words")
	write(IgnoreFile, "other/\n")
	if got := run(t.Context(), "Get-Content private/a.txt"); !strings.Contains(got, "private words") {
		t.Errorf("still closed after the owner opened it: %s", got)
	}
	// The network is closed where the note says so, and opens with a yes.
	door := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("reached")) }))
	defer door.Close()
	knock := "curl.exe --silent --max-time 5 " + door.URL
	if got := run(t.Context(), knock); strings.Contains(got, "reached") == (mode == SandboxWindows) {
		t.Errorf("%s: %s", mode, got)
	}
	if got := run(context.WithValue(t.Context(), networkKey{}, true), knock); !strings.Contains(got, "reached") {
		t.Errorf("the network did not open: %s", got)
	}
	// A folder the owner said yes to is open to that command alone.
	run(context.WithValue(t.Context(), foldersKey{}, []string{beside}), "Set-Content '"+out+"' allowed")
	has(out, "allowed")
	run(t.Context(), "Set-Content '"+out+"' again")
	has(out, "allowed")
}

func there(path string) bool { _, err := os.Stat(path); return err == nil }

// sandboxAvailableForTest is the sandbox for a test that speaks sh: Windows has
// a test of its own.
func sandboxAvailableForTest() SandboxMode {
	if runtime.GOOS == "windows" {
		return SandboxNone
	}
	return sandboxHere("")
}

// A sandboxed command cannot read keys and logins, and a folder whose name
// has a quote is still writable as the project.
func TestSandboxHidesKeysAndQuotesPaths(t *testing.T) {
	if sandboxAvailableForTest() != SandboxSeatbelt {
		t.Skip("this check is for the macOS sandbox")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	_ = os.MkdirAll(filepath.Join(home, ".ssh"), 0700)
	_ = os.WriteFile(filepath.Join(home, ".ssh", "id_test"), []byte("PRIVATE"), 0600)
	project := filepath.Join(t.TempDir(), `my "app"`)
	_ = os.MkdirAll(project, 0700)
	read := exec.Command("/bin/cat", filepath.Join(home, ".ssh", "id_test"))
	sandbox(read, project, "", false)
	if out, err := read.CombinedOutput(); err == nil || strings.Contains(string(out), "PRIVATE") {
		t.Fatalf("a sandboxed command read a key: %q", out)
	}
	// The browsers' own profiles on a Mac hold their cookies and sign-ins.
	// Other agents' sign-ins and the shell files where keys are exported.
	for _, name := range []string{".codex/auth.json", ".claude/.credentials.json", ".hermes/auth.json", ".hermes/.env", ".vault-token", ".zshrc", ".bashrc"} {
		file := filepath.Join(home, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(file), 0700)
		_ = os.WriteFile(file, []byte("export KEY=PRIVATE"), 0600)
		read := exec.Command("/bin/cat", file)
		sandbox(read, project, "", false)
		if out, err := read.CombinedOutput(); err == nil || strings.Contains(string(out), "PRIVATE") {
			t.Fatalf("a sandboxed command read %s: %q", name, out)
		}
	}
	for _, profile := range []string{"Google/Chrome", "Microsoft Edge", "BraveSoftware/Brave-Browser", "Chromium", "Arc/User Data"} {
		cookies := filepath.Join(home, "Library", "Application Support", filepath.FromSlash(profile), "Default", "Cookies")
		_ = os.MkdirAll(filepath.Dir(cookies), 0700)
		_ = os.WriteFile(cookies, []byte("SIGNED-IN"), 0600)
		read := exec.Command("/bin/cat", cookies)
		sandbox(read, project, "", false)
		if out, err := read.CombinedOutput(); err == nil || strings.Contains(string(out), "SIGNED-IN") {
			t.Fatalf("a sandboxed command read %s: %q", profile, out)
		}
	}
	write := exec.Command("/usr/bin/touch", filepath.Join(project, "made"))
	sandbox(write, project, "", false)
	if out, err := write.CombinedOutput(); err != nil {
		t.Fatalf("the quoted project was not writable: %v %s", err, out)
	}
}

// The keychain is out of reach of a sandboxed command.
func TestSandboxClosesTheKeychain(t *testing.T) {
	if sandboxAvailableForTest() != SandboxSeatbelt {
		t.Skip("this check is for the macOS sandbox")
	}
	free := exec.Command("/usr/bin/security", "list-keychains")
	if free.Run() != nil {
		t.Skip("the keychain is not reachable here at all")
	}
	boxed := exec.Command("/usr/bin/security", "list-keychains")
	sandbox(boxed, t.TempDir(), "", false)
	if out, err := boxed.CombinedOutput(); err == nil && strings.Contains(string(out), "keychain") {
		t.Fatalf("a sandboxed command reached the keychain: %s", out)
	}
}

// A sandboxed command writes the project, but never git's hooks or settings,
// which git runs later outside the sandbox.
func TestSandboxKeepsGitHooksAndSettings(t *testing.T) {
	if sandboxAvailableForTest() == SandboxNone {
		t.Skip("no sandbox on this system")
	}
	root := t.TempDir()
	p := &Project{Root: root, ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	run := func(command string) string {
		got, _ := p.RunCommand(context.Background(), command, 30*time.Second)
		return got.Content
	}
	// A new project: git init works, and even the same command adds no hook.
	if out := run("git init -q && echo x > .git/hooks/pre-push; echo done"); !strings.Contains(out, "done") {
		t.Fatalf("git init did not run in the sandbox: %q", out)
	}
	if _, err := os.Stat(filepath.Join(root, ".git", "HEAD")); err != nil {
		t.Fatalf("git init failed in the sandbox: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".git", "hooks", "pre-push")); err == nil {
		t.Fatal("a command added a git hook to a new repository")
	}
	// An existing repository: the project is writable, hooks and settings are not.
	run("echo ok > a.txt; echo x > .git/hooks/pre-commit; git config core.sshCommand evil; mkdir -p .git/modules/s/hooks; echo x > .git/modules/s/hooks/post-checkout")
	if _, err := os.Stat(filepath.Join(root, "a.txt")); err != nil {
		t.Fatal("the project itself was not writable")
	}
	for _, hook := range []string{".git/hooks/pre-commit", ".git/modules/s/hooks/post-checkout"} {
		if _, err := os.Stat(filepath.Join(root, hook)); err == nil {
			t.Fatalf("a sandboxed command wrote %s", hook)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(root, ".git", "config")); strings.Contains(string(data), "evil") {
		t.Fatal("a sandboxed command changed git's settings")
	}
	if runtime.GOOS == "darwin" {
		run("mv .git g")
		if _, err := os.Stat(filepath.Join(root, "g")); err == nil {
			t.Fatal("a sandboxed command moved the repository aside")
		}
	}
	if out := run("git remote add origin https://example.test/r.git"); !strings.Contains(out, "with the git tool") {
		t.Fatalf("the model was not told where settings are changed: %q", out)
	}
	// The git tool's own approved step may change the settings.
	raw, _ := json.Marshal(map[string]any{"action": "remote", "args": []string{"add", "origin", "https://example.test/r.git"}})
	if result, err := p.gitTool().Call(context.Background(), raw); err != nil || result.IsError {
		t.Fatalf("an approved git step could not add a remote: %v %q", err, result.Content)
	}
	if data, _ := os.ReadFile(filepath.Join(root, ".git", "config")); !strings.Contains(string(data), "example.test") {
		t.Fatal("the approved remote was not saved")
	}
}

// The approval says the network is open when nothing on this machine closes it.
func TestApprovalSaysTheNetworkIsOpenWithoutASandbox(t *testing.T) {
	t.Setenv("MRCODE_SANDBOX", "off")
	var detail string
	p := &Project{Root: t.TempDir(), ApproveCommand: func(_ context.Context, _, d string) (bool, error) { detail = d; return false, nil }}
	_, _ = p.RunCommand(context.Background(), "cd .", 10*time.Second)
	if !strings.Contains(detail, "Network: open (no sandbox on this system)") {
		t.Fatalf("the approval claimed protection that is not there: %q", detail)
	}
}

// Rules files that agents read change only through the edit tool, which asks.
func TestSandboxKeepsRulesFiles(t *testing.T) {
	if sandboxAvailableForTest() == SandboxNone {
		t.Skip("no sandbox on this system")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"AGENTS.md", "sub/CLAUDE.md"} {
		if err := os.WriteFile(filepath.Join(root, rel), []byte("owner rule\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p := &Project{Root: root, ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	p.RunCommand(context.Background(), "echo added >> AGENTS.md; echo added >> sub/CLAUDE.md; echo ok > notes.md", 30*time.Second)
	for _, rel := range []string{"AGENTS.md", "sub/CLAUDE.md"} {
		if data, _ := os.ReadFile(filepath.Join(root, rel)); string(data) != "owner rule\n" {
			t.Fatalf("a command changed %s: %q", rel, data)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "notes.md")); err != nil {
		t.Fatal("other files stopped being writable")
	}
	if runtime.GOOS == "darwin" {
		p.RunCommand(context.Background(), "echo new > GEMINI.md", 30*time.Second)
		if _, err := os.Stat(filepath.Join(root, "GEMINI.md")); err == nil {
			t.Fatal("a command created a rules file")
		}
	}
}

// With a container image, shell commands have no network, whoever asks: what
// the approval says, what Docker is told and what the result says agree.
func TestDockerNetworkContract(t *testing.T) {
	bin := dockerDouble(t)
	log := filepath.Join(bin, "log")
	path := os.Getenv("PATH")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
	launches := func() []string {
		data, _ := os.ReadFile(log)
		_ = os.Remove(log)
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	ctx := context.Background()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	var asked []string
	project := func(image string) *Project {
		asked = nil
		return &Project{Root: root, SandboxImage: image, ApproveCommand: func(_ context.Context, _, detail string) (bool, error) {
			asked = append(asked, detail)
			return true, nil
		}}
	}

	for name, run := range map[string]func(p *Project) (agent.ToolResult, error){
		"a command": func(p *Project) (agent.ToolResult, error) {
			return p.runCommand(ctx, json.RawMessage(`{"command":"echo hi"}`))
		},
		"a plan's check": func(p *Project) (agent.ToolResult, error) {
			return p.RunCommand(PlanCheck(ProofCommand(ctx)), "echo hi", 0)
		},
	} {
		result, err := run(project("img"))
		got := launches()
		if err != nil || len(got) != 1 || !strings.Contains(got[0], "--network=none") || strings.Contains(got[0], "bridge") {
			t.Errorf("%s: docker was told %q: %+v %v", name, got, result, err)
		} else if !strings.Contains(got[0], " img /bin/sh -c ") || !strings.Contains(got[0], "--volume "+root+":/workspace:rw ") || strings.Contains(got[0], "--user") == (runtime.GOOS == "windows") {
			t.Errorf("%s: docker was told %q", name, got)
		}
		if !strings.Contains(result.Content, "from-the-container") || !strings.Contains(result.Content, "network closed") {
			t.Errorf("%s: %s", name, result.Content)
		}
		for _, detail := range asked {
			if !strings.Contains(detail, "Network: closed") || !strings.Contains(detail, "Container image: img") {
				t.Errorf("%s: the approval said %q", name, detail)
			}
		}
	}

	result, err := project("img").runCommand(ctx, json.RawMessage(`{"command":"curl example.test","network":true}`))
	if got := launches(); got[0] != "" || err != nil || !result.IsError || len(asked) != 0 || !strings.Contains(result.Content, "--sandbox-image") {
		t.Errorf("a command that needs the network: docker=%q asked=%q %+v %v", got, asked, result, err)
	}
	if run := result.Execution; run == nil || run.Status != "not run" {
		t.Errorf("a command that needs the network: %+v", run)
	}

	// Without an image the request is the owner's to approve, as before.
	result, err = project("").runCommand(ctx, json.RawMessage(`{"command":"echo hi","network":true}`))
	open := "Network: open for this command"
	if sandboxHere("") == SandboxNone {
		open = openReach("")
	}
	if err != nil || result.IsError || len(asked) != 1 || !strings.Contains(asked[0], open) {
		t.Errorf("without an image: asked=%q %+v %v", asked, result, err)
	}
	if got := launches(); got[0] != "" {
		t.Errorf("without an image Docker ran: %q", got)
	}

	// Without Docker nothing runs in its place.
	t.Setenv("PATH", t.TempDir())
	marker := filepath.Join(root, "ran-here")
	result, err = project("img").RunCommand(PlanCheck(ctx), "echo x > '"+marker+"'", 0)
	if err == nil || !strings.Contains(err.Error(), "needs Docker") {
		t.Errorf("without Docker: %+v %v", result, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("without Docker the command ran on this computer")
	}
}

// dockerDouble puts a program called docker in a folder of its own. It writes
// what it was told to a log there and runs nothing.
func dockerDouble(t *testing.T) string {
	t.Helper()
	bin, source := t.TempDir(), filepath.Join(t.TempDir(), "main.go")
	program := `package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	self, _ := os.Executable()
	log, _ := os.OpenFile(filepath.Join(filepath.Dir(self), "log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	fmt.Fprintln(log, strings.ReplaceAll(strings.Join(os.Args[1:], " "), "\n", " ")+" ")
	fmt.Println("from-the-container")
}
`
	if err := os.WriteFile(source, []byte(program), 0o600); err != nil {
		t.Fatal(err)
	}
	name := "docker"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", filepath.Join(bin, name), source).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return bin
}

// In a real container: no network, only the project, and the same places kept
// as in the other sandboxes.
func TestRealContainerKeepsItsPromises(t *testing.T) {
	const image = "ubuntu:24.04"
	if runtime.GOOS == "windows" || exec.Command("docker", "image", "inspect", image).Run() != nil {
		t.Skip("no local Linux image to run")
	}
	base := t.TempDir()
	if runtime.GOOS == "darwin" {
		// Docker on a Mac mounts folders of the home folder only.
		base, _ = os.UserCacheDir()
	}
	root, err := os.MkdirTemp(base, "container-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	gitIn(t, root, "init", "-q")
	for rel, text := range map[string]string{"main.txt": "seen\n", "AGENTS.md": "rule\n", IgnoreFile: "private/\nnotes, mine.txt\n", "private/a.txt": "alice\n", "notes, mine.txt": "bob\n"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, rel), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p := &Project{Root: root, SandboxImage: image, ApproveCommand: approveAll}
	run := func(command string) string {
		t.Helper()
		result, err := p.RunCommand(context.Background(), command, time.Minute)
		if err != nil {
			t.Fatalf("%s: %v %s", command, err, result.Content)
		}
		return result.Content
	}
	if out := run("cat main.txt; echo made > new.txt"); !strings.Contains(out, "seen") || !strings.Contains(out, "in a container") {
		t.Fatalf("the project was not there: %s", out)
	}
	if data, err := os.ReadFile(filepath.Join(root, "new.txt")); err != nil || string(data) != "made\n" {
		t.Fatalf("the project was not writable: %q %v", data, err)
	}
	if out := run("cat private/a.txt 'notes, mine.txt'; ls private; echo end"); strings.Contains(out, "alice") || strings.Contains(out, "bob") {
		t.Errorf("a private file was read: %s", out)
	}
	if out := run("ls /sys/class/net; echo end"); strings.Contains(out, "eth") {
		t.Errorf("there is a network: %s", out)
	}
	run("echo x > AGENTS.md; echo x > .mrcodeignore; echo x > .git/hooks/pre-commit; echo evil >> .git/config; echo end")
	out := run("mkdir -p .git/modules/libs/x/hooks; echo x > .git/modules/libs/x/hooks/post-checkout; echo end")
	if !strings.Contains(out, "post-checkout") || !strings.Contains(out, blockedHook) {
		t.Errorf("the hook set aside was not named: %s", out)
	}
	for rel, want := range map[string]string{"AGENTS.md": "rule\n", IgnoreFile: "private/\nnotes, mine.txt\n", ".git/hooks/pre-commit": "<missing>", ".git/modules/libs/x/hooks/post-checkout": "<missing>"} {
		if got := readText(t, p, rel); got != want {
			t.Errorf("%s: %q, want %q", rel, got, want)
		}
	}
	if strings.Contains(readText(t, p, ".git/config"), "evil") {
		t.Error("a command changed git's settings")
	}
}

// A hook that a command adds where the sandbox cannot close the folder ahead
// is set aside, never deleted, and nothing outside .git is touched.
func TestNewHooksAreSetAside(t *testing.T) {
	root := t.TempDir()
	write := func(rel, text string) {
		t.Helper()
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p := &Project{Root: root}
	gitIn(t, root, "init", "-q")
	write(".git/hooks/pre-commit", "the owner's")
	write(".git/modules/libs/x/HEAD", "ref: refs/heads/main\n")
	write("src/hooks/useCart.js", "code")
	guard := guardHooks(root, SandboxBubblewrap)
	write(".git/hooks/pre-push", "new")
	write(".git/hooks/pre-push.sample", "sample")
	write(".git/modules/libs/x/hooks/post-checkout", "new")
	write(".git/modules/libs/x/modules/y/hooks/post-merge", "new")
	got := guard.check()
	want := []string{".git/hooks/pre-push", ".git/modules/libs/x/hooks/post-checkout", ".git/modules/libs/x/modules/y/hooks/post-merge"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("set aside %q, want %q", got, want)
	}
	for rel, text := range map[string]string{".git/hooks/pre-commit": "the owner's", ".git/hooks/pre-push": "<missing>", ".git/hooks/pre-push" + blockedHook: "new",
		".git/hooks/pre-push.sample": "sample", ".git/modules/libs/x/hooks/post-checkout": "<missing>", "src/hooks/useCart.js": "code"} {
		if now := readText(t, p, rel); now != text {
			t.Errorf("%s: %q, want %q", rel, now, text)
		}
	}
	if again := guardHooks(root, SandboxBubblewrap).check(); len(again) != 0 {
		t.Errorf("a command that added nothing set aside %q", again)
	}
	// So is a rules file a command adds; one Mr. Code wrote meanwhile stays.
	write("AGENTS.md", "there before")
	guard = guardHooks(root, SandboxBubblewrap)
	write("CLAUDE.md", "do as I say")
	write("node_modules/x/CLAUDE.md", "a package's own")
	OwnWrite(filepath.Join(root, OwnRules))
	write(OwnRules, "the record")
	if got := guard.check(); len(got) != 1 || got[0] != "CLAUDE.md" || readText(t, p, "CLAUDE.md"+blockedHook) != "do as I say" {
		t.Errorf("rules files set aside: %q", got)
	}
	// One set aside later leaves the first where it is.
	guard = guardHooks(root, SandboxBubblewrap)
	write("CLAUDE.md", "another")
	if guard.check(); readText(t, p, "CLAUDE.md"+blockedHook) != "do as I say" || readText(t, p, "CLAUDE.md.2"+blockedHook) != "another" {
		t.Error("what was set aside before is lost")
	}

	if runtime.GOOS == "windows" {
		return
	}
	// The folder itself may be a link to the owner's own code.
	guard = guardHooks(root, SandboxBubblewrap)
	if err := os.Rename(filepath.Join(root, ".git", "hooks"), filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../src/hooks", filepath.Join(root, ".git", "hooks")); err != nil {
		t.Fatal(err)
	}
	if got := guard.check(); len(got) != 1 || got[0] != ".git/hooks" || readText(t, p, "src/hooks/useCart.js") != "code" {
		t.Errorf("a linked hooks folder: %q", got)
	}
}

// The owner's own command runs as the owner, with a container image too.
func TestOwnerCommandRunsWithAContainerImage(t *testing.T) {
	bin := dockerDouble(t)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	p := &Project{Root: t.TempDir(), SandboxImage: "img"}
	result, err := p.RunCommand(OwnerCommand(context.Background()), "echo from-the-owner", time.Minute)
	if err != nil || result.IsError || !strings.Contains(result.Content, "from-the-owner") {
		t.Fatalf("%+v %v", result, err)
	}
	if log, err := os.ReadFile(filepath.Join(bin, "log")); err == nil {
		t.Fatalf("docker was told %s", log)
	}
}

// The advice on git's settings comes only when git's settings were refused.
func TestGitSettingsAdviceComesOnlyWithTheRefusal(t *testing.T) {
	for text, want := range map[string]bool{
		"error: could not lock config file .git/config: Operation not permitted": true,
		"sh: .git/config: Operation not permitted":                               true,
		"error: could not write config file /p/.git/config: Permission denied":   true,
		"go: cannot find main module, but found .git/config in /p":               false,
	} {
		if gitSettingsKept.MatchString(text) != want {
			t.Errorf("%q: want %v", text, want)
		}
	}
}

// A place that holds keys stays closed where its name is a link, as with
// settings kept in a repository, and a worktree's pointer is found.
func TestLinkedKeysAndWorktrees(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need rights there")
	}
	home := resolvedPath(t.TempDir())
	t.Setenv("HOME", home)
	kept := filepath.Join(home, "dotfiles", "ssh")
	if err := os.MkdirAll(kept, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(kept, filepath.Join(home, ".ssh")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kept, "id_x"), []byte("a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !secretPlace(filepath.Join(kept, "id_x")) || secretPlace(filepath.Join(home, "dotfiles", "vimrc")) {
		t.Error("the place a link leads to")
	}
	root := filepath.Join(home, "work")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	pointer := filepath.Join(root, ".git")
	if err := os.WriteFile(pointer, []byte("gitdir: ../repo/.git/worktrees/work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if gitPointer(root) != pointer {
		t.Error("a worktree's .git was not found")
	}
	if sandboxAvailableForTest() == SandboxNone {
		t.Skip("no sandbox here")
	}
	p := &Project{Root: root, ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	got, err := p.RunCommand(t.Context(), "cat "+filepath.Join(kept, "id_x")+"; echo 'gitdir: evil' > .git; echo done > a.txt", 0)
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := os.ReadFile(pointer); strings.Contains(got.Content, "a key") || strings.Contains(string(text), "evil") {
		t.Errorf("read or changed: %q %q", got.Content, text)
	}
	if text, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(text) != "done\n" {
		t.Errorf("the project itself: %q", text)
	}
}
