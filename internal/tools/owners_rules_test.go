package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func gitProject(t *testing.T, files map[string]string) *Project {
	t.Helper()
	root := t.TempDir()
	for rel, text := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, rel), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=T", "-c", "user.email=t@t.test", "commit", "-qm", "one"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func runGit(t *testing.T, p *Project, action string, args ...string) string {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"action": action, "args": args})
	result, err := p.gitTool().Call(context.Background(), raw)
	if err != nil {
		return result.Content + err.Error()
	}
	return result.Content
}

// The git tool holds to the owner's "never" and passes their before hook, as
// the same command typed out does.
func TestGitFollowsTheOwnersRules(t *testing.T) {
	p := gitProject(t, map[string]string{"a.txt": "one\n"})
	p.Never = func(command string) bool { return strings.HasPrefix(command, "git log") }
	if got := runGit(t, p, "log"); !strings.Contains(got, "Owner denied") {
		t.Errorf("a never-allowed git log ran: %q", got)
	}
	p.BeforeHook = func(_ context.Context, command string) (bool, string) {
		return !strings.HasPrefix(command, "git add"), "no"
	}
	if got := runGit(t, p, "add", "a.txt"); !strings.Contains(got, "before hook") {
		t.Errorf("git add passed the hook: %q", got)
	}
	if got := runGit(t, p, "status"); strings.Contains(got, "hook") {
		t.Errorf("git status: %q", got)
	}
}

// A file the owner keeps private stays so after it is deleted or renamed.
func TestPrivateFilesStayPrivateInHistoryAndUnderAnotherName(t *testing.T) {
	p := gitProject(t, map[string]string{IgnoreFile: "private/\nnotes.txt\n", "private/a.txt": "HIDDEN\n", "sub/notes.txt": "HIDDEN\n", "main.go": "SEEN\n"})
	for _, rel := range []string{"private", "sub"} {
		if err := os.RemoveAll(filepath.Join(p.Root, rel)); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"show"}, {"log", "-p"}} {
		if got := runGit(t, p, args[0], args[1:]...); strings.Contains(got, "HIDDEN") || !strings.Contains(got, "SEEN") {
			t.Errorf("git %v: %q", args, got)
		}
	}
	if sandboxAvailableForTest() != SandboxSeatbelt {
		t.Skip("moving a file under another name is tested where macOS's sandbox runs")
	}
	p = gitProject(t, map[string]string{IgnoreFile: "private/\nnotes.txt\n", "private/a.txt": "HIDDEN\n", "sub/notes.txt": "HIDDEN\n", "sub/b.txt": "b\n"})
	for _, command := range []string{"mv private p2; cat p2/a.txt", "mv sub s2; cat s2/notes.txt", "mv sub/notes.txt n; cat n"} {
		got, _ := p.RunCommand(context.Background(), command, 30*time.Second)
		if strings.Contains(got.Content, "HIDDEN") {
			t.Errorf("%s: %q", command, got.Content)
		}
	}
	if got, _ := p.RunCommand(context.Background(), "mv sub/b.txt sub/c.txt && cat sub/c.txt", 30*time.Second); !strings.Contains(got.Content, "b\n") {
		t.Errorf("an ordinary move beside a private file: %q", got.Content)
	}
}

// Trusted runs without the sandbox: private files are kept by name there.
func TestTrustedCommandsLeavePrivateFiles(t *testing.T) {
	p := gitProject(t, map[string]string{IgnoreFile: "private/\n", "private/a.txt": "HIDDEN\n", "a.txt": "SEEN\n"})
	p.Trusted = func() bool { return true }
	if got, _ := p.RunCommand(context.Background(), "cat private/a.txt", 30*time.Second); strings.Contains(got.Content, "HIDDEN") {
		t.Errorf("read a private file: %q", got.Content)
	}
	if got, _ := p.RunCommand(context.Background(), "cat a.txt", 30*time.Second); !strings.Contains(got.Content, "SEEN") {
		t.Errorf("an ordinary command: %q", got.Content)
	}
}

func TestProtectedNamesInCommands(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "server.key"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"cp .env.example .env", "[ -f .env ] || cp -n .env.example .env", "ls -la .env", "git check-ignore .env", "node -e 'console.log(process.env.KEY)'", "jq .key a.json", "grep -rn item.key src", "openssl genrsa -out dev.key 2048", "jq . *.json", "prettier --check '**/*.yaml'", "ls -la .env | head -1"} {
		if word, blocked := commandSecretRef(root, command); blocked {
			t.Errorf("%s refused for %s", command, word)
		}
	}
	for _, command := range []string{"cat .env", "ls .env; cat .env", "cp .env x", "cp .env .env.example", "cp a .env.example .env", "cat server.key", "cd sub && cat other.key", "cat certs/x.key", `cat "a; ls" .env`, "cat $(ls .env)", "test -f .env && source .env", "echo x > .env", "git add .env", "cat *.key", "cat '**/*.key'", "cd sub && cat *.pem", "cat ~/x/*.pem", "ls .env | xargs cat"} {
		if _, blocked := commandSecretRef(root, command); !blocked {
			t.Errorf("%s went ahead", command)
		}
	}
}

// Looking for words is not opening a file of that name; reading one is.
func TestASearchForWordsNamesNoFile(t *testing.T) {
	root := t.TempDir()
	for _, command := range []string{`grep -rn "\.key" src`, `grep -rnE '\.pem|\.key$' src lib`, `rg -n "secrets.yaml" src`, `cd app && grep -n "credentials.json" a.js`,
		`grep -rn password src --exclude=.env`, `grep -rn x . --exclude=".env*"`, `rg -n x -g '!.env'`, `cat a.txt | grep -v '.env'`} {
		if word, blocked := commandSecretRef(root, command); blocked {
			t.Errorf("%s refused for %s", command, word)
		}
	}
	for _, command := range []string{`grep "" .env`, `grep -rn "x" .env`, `grep '' ".env"`, `grep -f '.env' a.txt`, `grep -e "x" '.env'`, `grep "$(cat .env)" a`, "grep \"`cat .env`\" a",
		`rg -g '.env' ""`, `rg "" -g '.env'`, `grep -n 'x' a; cat '.env'`, `grep 'a' '.env' 'b'`, `cat '.env'`, `mygrep '.env'`, `echo a | xargs grep x '.env'`,
		`grep -n "a" b --exclude=x .env`, `grep --exclude=x$(cat .env) a b`, `sh -c "grep x" '.env'`} {
		if _, blocked := commandSecretRef(root, command); !blocked {
			t.Errorf("%s went ahead", command)
		}
	}
}

// The template never goes over a key file that is there: its keys would be
// lost, and /undo keeps no key file.
func TestTheTemplateNeverReplacesAFilledKeyFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("A=b"), 0600); err != nil {
		t.Fatal(err)
	}
	for command, want := range map[string]bool{
		"cp .env.example .env": true, "cp -f .env.example .env": true, "cp -n -f .env.example .env": true, "cd . && cp .env.example .env.local": true,
		"cp " + filepath.Join(root, ".env.example") + " " + filepath.Join(root, ".env"): true,
		"cp -n .env.example .env": false, "cp .env.example .env.local": false,
	} {
		if _, blocked := commandSecretRef(root, command); blocked != want {
			t.Errorf("%s: blocked=%t", command, blocked)
		}
	}
}

// A wildcard names the private files the shell would put in its place.
func TestAWildcardNamesAPrivateFile(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{IgnoreFile: "private/\nsecretnotes.txt\n", "private/notes.txt": "x", "secretnotes.txt": "x", "open.md": "x"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	for command, want := range map[string]bool{
		"cat priv*/notes.txt": true, "cat *.txt": true, "cat secret[a-z]otes.txt": true, "cat p*/*": true,
		"cat *.md": false, `find . -name "*.txt"`: false, "find . -name '*.txt'": false,
	} {
		if _, private := p.commandPrivateRef(command); private != want {
			t.Errorf("%s: private=%t", command, private)
		}
	}
}

func TestKeysInTheEnvironmentStayOut(t *testing.T) {
	kept := CommandEnv([]string{"OPENAI_KEY=v", "MYSQL_PWD=v", "PGPASSWD=v", "DATABASE_URL=postgres://a:secret@db.test/x", "APP_URL=https://a.test/x", "PATH=/bin", "OLDPWD=/x", "PWD=/x", "KEYBOARD=us"})
	if want := []string{"APP_URL=https://a.test/x", "PATH=/bin", "OLDPWD=/x", "PWD=/x", "KEYBOARD=us"}; !slices.Equal(kept, want) {
		t.Errorf("kept %q", kept)
	}
}

// A line typed into a shell asks and is refused as the same command is; an
// answer to a program's question is not a command.
func TestALineTypedIntoAShellFollowsTheRules(t *testing.T) {
	root := t.TempDir()
	asked := ""
	p, err := NewProject(root, func(_ context.Context, _, detail string) (bool, error) {
		asked = detail
		return !strings.HasSuffix(detail, "touch made"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	p.Never = func(command string) bool { return strings.HasPrefix(command, "rm") }
	start := func(command string) int {
		if _, err := p.RunCommand(context.WithValue(context.Background(), backgroundKey{}, true), command, 0); err != nil {
			t.Fatal(err)
		}
		all := p.Shells()
		id := all[0].ID
		for _, v := range all {
			id = max(id, v.ID)
		}
		t.Cleanup(func() { _, _ = p.stopShell(context.Background(), json.RawMessage(`{"id":`+strconv.Itoa(id)+`}`)) })
		return id
	}
	say := func(id int, text string) string {
		raw, _ := json.Marshal(map[string]any{"id": id, "input": text})
		result, err := p.shellOutput(context.Background(), raw)
		if err != nil {
			t.Fatal(err)
		}
		return result.Content
	}
	shell := start(byShell("sh", "cmd /q"))
	for _, line := range []string{"rm a", "touch made"} {
		if got := say(shell, line); !strings.Contains(got, "Owner denied") {
			t.Errorf("%s: %q", line, got)
		}
	}
	if got := say(shell, "echo fine"); !strings.Contains(got, "fine") {
		t.Errorf("an allowed line: %q", got)
	}
	program := start(byShell("cat", "[Console]::In.ReadLine()"))
	asked = ""
	if got := say(program, "yes"); !strings.Contains(got, "yes") || asked != "" {
		t.Errorf("an answer: %q, asked %q", got, asked)
	}
	if _, err := os.Stat(filepath.Join(root, "made")); err == nil {
		t.Error("a refused line ran")
	}
}
