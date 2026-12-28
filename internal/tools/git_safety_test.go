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
)

func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q")
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello KEY\n"), 0o600)
	os.WriteFile(filepath.Join(root, ".env"), []byte("KEY=supersecret\n"), 0o600)
	run("add", "-f", "a.txt", ".env")
	run("commit", "-q", "-m", "one")
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello KEY changed\n"), 0o600)
	os.WriteFile(filepath.Join(root, ".env"), []byte("KEY=supersecret2\n"), 0o600)
	return root
}

func callGit(t *testing.T, p *Project, action string, args ...string) (string, bool) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"action": action, "args": args})
	result, _ := p.gitTool().Call(context.Background(), raw)
	return result.Content, result.IsError
}

// A read-only git command runs without asking, so nothing it is given may
// start a program, write a file, read outside the project or show a secret.
// Each probe is a real git call.
func TestReadOnlyGitCannotRunWriteOrLeak(t *testing.T) {
	root := gitRepo(t)
	p := &Project{Root: root}
	marker := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "run.sh")
	outside := filepath.Join(filepath.Dir(root), "outside.txt")
	os.WriteFile(outside, []byte("private\n"), 0o600)
	os.WriteFile(script, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o700)

	for _, probe := range [][]string{
		{"grep", "--open-files-in-pa=" + script, "hello"},
		{"grep", "--open-files=" + script, "hello"},
		{"grep", "-nO" + script, "hello"},
		{"grep", "-lO" + script, "hello"},
		{"diff", "--output=" + marker},
		{"diff", "--ou=" + marker},
		{"diff", "--no-index", "/etc/hosts", "a.txt"},
		{"blame", "--contents", outside, "a.txt"},
		{"blame", "--contents=" + outside, "a.txt"},
		{"blame", "--contents", "../outside.txt", "a.txt"},
		{"blame", "--ignore-revs-file", outside, "a.txt"},
	} {
		// Refused by Mr. Code, not failed inside git.
		if out, failed := callGit(t, p, probe[0], probe[1:]...); !failed || strings.Contains(out, "exit ") || strings.Contains(out, "fatal:") {
			t.Errorf("git %v was not refused: %s", probe, out)
		}
	}
	// A search pattern that looks like a path names no file.
	for _, probe := range [][]string{{"grep", "/api/users"}, {"log", "--grep=/api"}, {"grep", "/usr/bin/env"}, {"grep", "-e", "/usr/bin/env"}} {
		if out, failed := callGit(t, p, probe[0], probe[1:]...); strings.Contains(out, "outside the project") {
			t.Errorf("git %v was refused: %v %s", probe, failed, out)
		}
	}
	// Settings in the repository that would start a program.
	exec.Command("git", "-C", root, "config", "diff.external", script).Run()
	exec.Command("git", "-C", root, "config", "core.fsmonitor", script).Run()
	callGit(t, p, "diff")
	callGit(t, p, "status")
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a read-only git command started a program")
	}

	// An older version of the secret, reachable only by its object id.
	exec.Command("git", "-C", root, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qam", "two").Run()
	oldBlob, _ := exec.Command("git", "-C", root, "rev-parse", "HEAD~1:.env").Output()
	newBlob, _ := exec.Command("git", "-C", root, "rev-parse", "HEAD:.env").Output()
	for _, probe := range [][]string{
		{"show", "HEAD:.env"},
		{"show", ":0:.env"},
		{"show", "HEAD~1"},
		{"show", strings.TrimSpace(string(oldBlob))},
		{"grep", "KEY"},
		{"grep", "KEY", "HEAD"},
		{"grep", "-h", "KEY"},
		{"grep", "KEY", "--", ".env"},
		{"cat-file", "--batch-all-objects", "--batch"},
		{"cat-file", "-p", strings.TrimSpace(string(oldBlob))},
		{"diff", "HEAD~1"},
		{"log", "-p"},
		{"log", "--pat"},
		{"log", "--patch-with-stat"},
		{"log", "-U1"},
		{"diff", strings.TrimSpace(string(oldBlob)), strings.TrimSpace(string(newBlob))},
		{"blame", ".env"},
		{"blame", "--", ".env"},
	} {
		if out, _ := callGit(t, p, probe[0], probe[1:]...); strings.Contains(out, "supersecret") {
			t.Errorf("git %v showed the secret:\n%s", probe, out)
		}
	}
	sha, _ := exec.Command("git", "-C", root, "rev-parse", "HEAD:.env").Output()
	for _, action := range []string{"show", "cat-file"} {
		args := []string{strings.TrimSpace(string(sha))[:10]}
		if action == "cat-file" {
			args = append([]string{"-p"}, args...)
		}
		if out, _ := callGit(t, p, action, args...); strings.Contains(out, "supersecret") {
			t.Errorf("git %s by object id showed the secret", action)
		}
	}
	if out, failed := callGit(t, p, "show", "HEAD:a.txt"); failed || !strings.Contains(out, "hello") {
		t.Fatalf("a file named by its path did not show: %s", out)
	}
	if out, failed := callGit(t, p, "log", "--oneline"); failed || !strings.Contains(out, "one") {
		t.Fatalf("an ordinary read failed: %s", out)
	}
	if out, _ := callGit(t, p, "grep", "hello"); !strings.Contains(out, "a.txt") {
		t.Fatalf("an ordinary grep lost its match: %s", out)
	}
}

// A git command that changes the repository asks through the same approval
// as every other command, so a saved rule means the same here.
func TestGitChangesUseTheCommandApproval(t *testing.T) {
	root := gitRepo(t)
	var asked []string
	p := &Project{Root: root, ApproveCommand: func(_ context.Context, action, detail string) (bool, error) {
		asked = append(asked, action+"|"+detail)
		return false, nil
	}}
	out, failed := callGit(t, p, "commit", "-am", "two")
	if !failed || !strings.Contains(out, "denied") {
		t.Fatalf("a denied commit ran: %s", out)
	}
	callGit(t, p, "commit", "-m", "fix a; rm old")
	if len(asked) != 2 || !strings.HasPrefix(asked[0], "run command|") || !strings.Contains(asked[0], "Command: git commit -am two") ||
		!strings.Contains(asked[1], "Command: git commit -m 'fix a; rm old'") {
		t.Fatalf("approval asked as %q", asked)
	}
}

// No command is ever given write access to the home folder, or to a folder
// that holds it. Runs a real command inside the sandbox against the real home
// folder (temp folders are writable by design, so a fake home proves nothing);
// a probe that gets through is removed at once.
func TestSandboxNeverOpensHome(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("checked on the macOS sandbox here")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home folder")
	}
	try := func(root string) {
		target := filepath.Join(home, ".mrcode-sandbox-probe-"+filepath.Base(t.TempDir()))
		cmd := exec.Command("/usr/bin/touch", target)
		if mode, _ := sandbox(cmd, root, "", false); mode == SandboxNone {
			t.Skip("sandbox-exec not available")
		}
		if cmd.Run() == nil {
			os.Remove(target)
			t.Errorf("a command with project %s wrote into the home folder", root)
		}
	}
	try(home)
	try(filepath.Dir(home))
	project := t.TempDir()
	cmd := exec.Command("/usr/bin/touch", filepath.Join(project, "z"))
	sandbox(cmd, project, "", false)
	if err := cmd.Run(); err != nil {
		t.Errorf("a real project folder was not writable: %v", err)
	}
	if !LaunchFolder(home) || !LaunchFolder(filepath.Dir(home)) || !LaunchFolder("/") || LaunchFolder(project) {
		t.Error("launch folders misread")
	}
}

// A stash's changes can be seen without protected files.
func TestStashShowKeepsWorkingWithoutSecrets(t *testing.T) {
	root := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q")
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\n"), 0o600)
	os.WriteFile(filepath.Join(root, ".env"), []byte("KEY=old\n"), 0o600)
	run("add", "-f", "a.txt", ".env")
	run("commit", "-qm", "one")
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("two\n"), 0o600)
	os.WriteFile(filepath.Join(root, ".env"), []byte("KEY=supersecret\n"), 0o600)
	run("stash", "-q")
	p := &Project{Root: root, ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	if out, _ := callGit(t, p, "stash", "show", "-p"); strings.Contains(out, "supersecret") || !strings.Contains(out, "git diff stash@{0}^1 stash@{0}") {
		t.Fatalf("stash show -p: %s", out)
	}
	if out, _ := callGit(t, p, "diff", "stash@{0}^1", "stash@{0}"); strings.Contains(out, "supersecret") || !strings.Contains(out, "+two") {
		t.Fatalf("diff of the stash: %s", out)
	}
}

// Git that talks to a remote runs with the owner's whole account: its card
// says so, so the permission levels treat it as a step outside the sandbox.
func TestGitThatTalksToARemoteSaysItRunsOutsideTheSandbox(t *testing.T) {
	root := gitRepo(t)
	var asked []string
	p := &Project{Root: root, ApproveCommand: func(_ context.Context, _, detail string) (bool, error) {
		asked = append(asked, detail)
		return false, nil
	}}
	callGit(t, p, "fetch", filepath.Join(t.TempDir(), "nowhere"))
	callGit(t, p, "add", "a.txt")
	if len(asked) != 2 || !strings.Contains(asked[0], OutsideSandboxLine) || strings.Contains(asked[1], OutsideSandboxLine) {
		t.Fatalf("cards: %q", asked)
	}
}
