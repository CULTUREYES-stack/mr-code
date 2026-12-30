package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The owner's rules stay locked; a package that ships documents by the same
// names installs, and the owner's existing environment file is never rewritten.
func TestPackagesInstallWhileTheOwnersFilesStayLocked(t *testing.T) {
	if sandboxAvailableForTest() == SandboxNone {
		t.Skip("no sandbox on this system")
	}
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "node_modules", "pkg"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "app"), 0o755)
	for rel, text := range map[string]string{"MRCODE.md": "owner rule\n", "app/.env": "KEY=1\n"} {
		_ = os.WriteFile(filepath.Join(root, rel), []byte(text), 0o644)
	}
	p := &Project{Root: root, ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	result, err := p.RunCommand(context.Background(), "echo a > node_modules/pkg/AGENTS.md; echo b > node_modules/pkg/CLAUDE.md; echo c > .env.example; echo x >> MRCODE.md; cd app; n=.e; echo x >> ${n}nv; exit 1", 30*time.Second)
	if result.Execution == nil || result.Execution.ExitCode == nil || *result.Execution.ExitCode != 1 {
		t.Fatalf("the command did not run to its end: %v %s", err, result.Content)
	}
	for _, rel := range []string{"node_modules/pkg/AGENTS.md", "node_modules/pkg/CLAUDE.md", ".env.example"} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Errorf("%s was refused: %s", rel, result.Content)
		}
	}
	for rel, want := range map[string]string{"MRCODE.md": "owner rule\n", "app/.env": "KEY=1\n"} {
		if data, _ := os.ReadFile(filepath.Join(root, rel)); string(data) != want {
			t.Errorf("a command changed %s: %q", rel, data)
		}
	}
	if !strings.Contains(result.Content, "The sandbox refused a step") || !strings.Contains(result.Content, "permissions are fine") {
		t.Errorf("the block is not said plainly: %s", result.Content)
	}
}

func TestAClosedNetworkIsSaidFirst(t *testing.T) {
	for output, want := range map[string]string{
		"npm error code ENOTFOUND\nnpm error network":         "network was closed for this command",
		"Error: listen EPERM: operation not permitted ::3000": "network was closed for this command",
		"EPERM: operation not permitted, mkdir '/Users/a/.x'": "sandbox refused a step",
		"expected 3, got 4": "",
	} {
		if got := sandboxBlocked(output, false); want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("%q: %q", output, got)
		}
	}
	if got := sandboxBlocked("ENOTFOUND", true); got != "" {
		t.Errorf("the network was open: %q", got)
	}
	env := strings.Join(sandboxEnv([]string{"PIP_RETRIES=3"}, false), " ")
	if !strings.Contains(env, "npm_config_fetch_retries=0") || !strings.Contains(env, "PIP_RETRIES=3") || strings.Contains(env, "PIP_RETRIES=0") || !strings.Contains(env, "MRCODE_TOOL_CACHE=") {
		t.Error(env)
	}
	if strings.Contains(strings.Join(sandboxEnv(nil, true), " "), "retries") {
		t.Error("retries are off though the network is open")
	}
}

// A test that opens a port and is piped into tail ends with exit 0: the model
// still reads that the network was closed, not that the tests cannot run.
func TestAClosedNetworkIsSaidWhenThePipeHidesIt(t *testing.T) {
	if sandboxAvailableForTest() == SandboxNone {
		t.Skip("no sandbox on this system")
	}
	root := t.TempDir()
	report := "Error: listen EPERM: operation not permitted /tmp/a.pipe\n    at Server.listen\n  code: 'EPERM',\n  errno: -1,\n  syscall: 'listen',\n  port: -1\n}\n"
	_ = os.WriteFile(filepath.Join(root, "report"), []byte(report), 0o644)
	_ = os.WriteFile(filepath.Join(root, "fine"), []byte("handles EPERM on listen: ok\n"), 0o644)
	// An app that runs on this computer is not down because a closed command
	// could not reach it.
	app := httptest.NewServer(http.NotFoundHandler())
	defer app.Close()
	p := &Project{Root: root, ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	const said = "network was closed for this command"
	for command, want := range map[string]bool{"curl -sS -m 3 " + app.URL + " || echo down": true, "cat report | tail -5": true, "cat report; echo exit 1": true, "cat fine": false} {
		result, err := p.RunCommand(context.Background(), command, 30*time.Second)
		if err != nil || strings.Contains(result.Content, said) != want {
			t.Errorf("%s: said %v, want %v (%v)\n%s", command, !want, want, err, result.Content)
		}
	}
	open := context.WithValue(context.Background(), networkKey{}, true)
	if result, _ := p.RunCommand(open, "cat report", 30*time.Second); strings.Contains(result.Content, said) {
		t.Errorf("the network was open: %s", result.Content)
	}
}

// A key the owner types reaches the program, and nothing anyone reads.
func TestATypedKeyReachesCommandsAndNothingElse(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	const key = "sk-live-0123456789"
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	var live, asked string
	p.OnCommandOutput = func(s string) { live += s }
	p.AskSecret = func(_ context.Context, name, why string) (string, error) { asked = name + ": " + why; return key, nil }
	call := func(tool string, args map[string]any) string {
		for _, candidate := range p.Tools() {
			if candidate.Spec().Name == tool {
				raw, _ := json.Marshal(args)
				result, err := candidate.Call(context.Background(), raw)
				if err != nil {
					return result.Content + err.Error()
				}
				return result.Content
			}
		}
		t.Fatalf("no tool %s", tool)
		return ""
	}
	if got := call("ask_secret", map[string]any{"name": "PATH", "why": "x"}); !strings.Contains(got, "already used") {
		t.Fatal(got)
	}
	said := call("ask_secret", map[string]any{"name": "SHOP_API_KEY", "why": "Connects your shop."})
	ran := call("run_command", map[string]any{"command": `test ${#SHOP_API_KEY} = 18 && echo "got $SHOP_API_KEY" | tee kept.txt`})
	read := call("read_file", map[string]any{"path": "kept.txt"})
	if asked != "SHOP_API_KEY: Connects your shop." || !strings.Contains(ran, "got [SHOP_API_KEY]") || !strings.Contains(read, "[SHOP_API_KEY]") {
		t.Fatalf("asked %q ran %q read %q", asked, ran, read)
	}
	if strings.Contains(said+ran+read+live, key) {
		t.Fatal("the key was shown")
	}
}

// Another agent's chats open only with the owner's yes, whichever way they
// are reached, and one yes covers that agent for the session.
func TestAnotherAgentsChatsAlwaysAsk(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Cleanup(func() { allowedChats.Delete("Claude Code") })
	chat := filepath.Join(home, ".claude", "projects", "shop", "a.jsonl")
	_ = os.MkdirAll(filepath.Dir(chat), 0o755)
	_ = os.WriteFile(chat, []byte("private words\n"), 0o644)
	_ = os.WriteFile(filepath.Join(home, ".claude", "notes.md"), []byte("private notes\n"), 0o644)
	root := filepath.Join(home, "shop")
	_ = os.MkdirAll(root, 0o755)
	answer := false
	var asked []string
	p, err := NewProject(root, func(_ context.Context, action, _ string) (bool, error) {
		asked = append(asked, action)
		return action != ReadChatsAction || answer, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	call := func(tool string, args map[string]any) string { return use(t, p, tool, args) }
	for name, got := range map[string]string{
		"read":   call("read_file", map[string]any{"path": chat}),
		"batch":  call("batch_read", map[string]any{"paths": []string{"~/.claude/projects/shop/a.jsonl"}}),
		"shell":  call("run_command", map[string]any{"command": "cat ~/.claude/projects/shop/a.jsonl"}),
		"above":  call("search_files", map[string]any{"query": "private", "path": filepath.Join(home, ".claude")}),
		"hidden": call("run_command", map[string]any{"command": "cd ~/.claude && cat proj*/shop/a.jsonl"}),
	} {
		if strings.Contains(got, "private words") && (name != "hidden" || sandboxAvailableForTest() != SandboxNone) {
			t.Errorf("%s read the chats without a yes: %s", name, got)
		}
	}
	answer, asked = true, nil
	if got := call("read_file", map[string]any{"path": chat}); !strings.Contains(got, "private words") {
		t.Fatalf("a yes did not open them: %s", got)
	}
	call("run_command", map[string]any{"command": "cat ~/.claude/projects/shop/a.jsonl"})
	n := 0
	for _, action := range asked {
		if action == ReadChatsAction {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("asked %d times: %v", n, asked)
	}
}

// A browser started by a command fails in the sandbox; the answer names the
// tool that does it, so nobody hunts for another browser.
func TestABrowserInACommandPointsToTheLook(t *testing.T) {
	said := sandboxBlocked("browserType.launch: Failed to create a ProcessSingleton for your profile directory", true)
	if !strings.Contains(said, "look_at_app") || !strings.Contains(said, "your own tool browser") || !strings.Contains(said, "outside_sandbox") {
		t.Fatal(said)
	}
	unix := sandboxBlocked(`0 [main] grep (1700) C:\Program Files\Git\usr\bin\grep.exe: *** fatal error - NtCreateDirectoryObject(\BaseNamedObjects\msys-2.0S5-1888ae32e00d56aa): 0xC0000022`, true)
	if !strings.Contains(unix, "PowerShell") || !strings.Contains(unix, "outside_sandbox") {
		t.Fatal(unix)
	}
	// A pipe hides the failure, not its words; a file that names them is no failure.
	for output, hidden := range map[string]bool{
		"browserType.launch: Target page, context or browser has been closed":                           true,
		"bootstrap_check_in com.google.Chrome.MachPortRendezvousServer.16088: Permission denied (1100)": true,
		"const browser = await browserType.launch({ headless: true })":                                  false,
	} {
		if hidBrowser.MatchString(output) != hidden {
			t.Errorf("%q: hidden %v", output, !hidden)
		}
	}
}

// A command that hides the refused browser behind a pipe still says why.
func TestAHiddenBrowserFailureIsStillSaid(t *testing.T) {
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	result, err := p.RunCommand(t.Context(), "echo 'browserType.launch: Target page, context or browser has been closed' | "+byShell("head -5", "Select-Object -First 5"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if sandboxAvailableForTest() == SandboxNone {
		t.Skip("no sandbox on this computer")
	}
	if !strings.Contains(result.Content, "stopped the browser this command started") {
		t.Fatal(result.Content)
	}
}
