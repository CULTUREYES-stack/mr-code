package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Credential files stay protected; source code named after a credential word
// is ordinary code, and a plain word in a command names no file.
func TestSecretsAreFilesNotWords(t *testing.T) {
	for name, want := range map[string]bool{
		".env": true, ".env.local": true, ".env.example": false, ".env.example.local": true, "id_rsa": true, "server.pem": true,
		"credentials.json": true, "secrets.yaml": true, "token.txt": true,
		"token.go": false, "tokens.css": false, "password.tsx": false, "credentials.py": false, "main.go": false,
	} {
		if isSecret(name) != want {
			t.Errorf("isSecret(%q) = %v, want %v", name, !want, want)
		}
	}
	for command, want := range map[string]bool{
		"cat .env":                 true,
		"cat .e*":                  true,
		"cat config/*.pem":         true,
		"grep -rn password src":    false,
		"go test ./internal/token": false,
		"git log --grep token":     false,
		"cat src/token.go":         false,
		"ls *.go":                  false,
	} {
		if _, blocked := commandSecretRef("", command); blocked != want {
			t.Errorf("%q blocked = %v, want %v", command, blocked, want)
		}
	}
}

// Commands keep what git and ssh need and lose keys and tokens.
func TestCommandEnvKeepsGitAndSSH(t *testing.T) {
	got := strings.Join(CommandEnv([]string{"SSH_AUTH_SOCK=/tmp/agent", "GIT_AUTHOR_NAME=A", "GIT_AUTHOR_EMAIL=a@b", "OPENAI_API_KEY=k", "GITHUB_TOKEN=t", "PATH=/bin"}), " ")
	for _, keep := range []string{"SSH_AUTH_SOCK=", "GIT_AUTHOR_NAME=", "GIT_AUTHOR_EMAIL=", "PATH="} {
		if !strings.Contains(got, keep) {
			t.Errorf("%s was dropped: %s", keep, got)
		}
	}
	for _, drop := range []string{"OPENAI_API_KEY", "GITHUB_TOKEN"} {
		if strings.Contains(got, drop) {
			t.Errorf("%s reached the command: %s", drop, got)
		}
	}
}

// Only wildcards name a protected file when one is really there.
func TestALoneStarIsNotAProtectedFile(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"dist", "keys"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".env", "a.txt", "dist/app.js", "keys/server.pem"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for command, want := range map[string]bool{
		"ls *": false, "rm -rf dist/*": false, "echo $((2 * 3))": false, "find . -name '*'": false, "go test ./.../*": false,
		"cat keys/*": true, "cat keys/?*": true, "cat .e*": true,
	} {
		if ref, blocked := commandSecretRef(root, command); blocked != want {
			t.Errorf("%q: blocked=%t (%s), want %t", command, blocked, ref, want)
		}
	}
}

// A link to a private file is as private as the file.
func TestSearchDoesNotFollowALinkToAPrivateFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("DB_HOST=secret-place"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".env", filepath.Join(root, "settings.txt")); err != nil {
		t.Skip("no links here")
	}
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.search(t.Context(), []byte(`{"query":"DB_HOST"}`))
	if err != nil || strings.Contains(got.Content, "secret-place") {
		t.Fatalf("%v %s", err, got.Content)
	}
}

func TestHarmlessNamesReachACommand(t *testing.T) {
	kept := strings.Join(CommandEnv([]string{"XAUTHORITY=x", "MAX_TOKENS=1", "TOKENIZERS_PARALLELISM=false", "AUTHOR=me", "NPM_TOKEN=s", "MY_AUTH=s"}), " ")
	if kept != "XAUTHORITY=x MAX_TOKENS=1 TOKENIZERS_PARALLELISM=false AUTHOR=me" {
		t.Fatal(kept)
	}
}

func TestSmallToolRepairs(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"data", "data.tmp"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeProjectFile(filepath.Join(root, "data"), []byte("new")); err != nil {
		t.Fatal(err)
	}
	if other, _ := os.ReadFile(filepath.Join(root, "data.tmp")); string(other) != "data.tmp" {
		t.Fatalf("the project's own data.tmp is now %q", other)
	}
	if left, _ := os.ReadDir(root); len(left) != 2 {
		t.Fatalf("%d files left", len(left))
	}

	p, _ := NewProject(root, nil)
	if got, err := p.search(t.Context(), []byte(`{"pattern":"n[e]w"}`)); err != nil || !strings.Contains(got.Content, "data:1:new") {
		t.Fatalf("an expression sent in pattern: %v %s", err, got.Content)
	}

	defer func(s int) { Limits.LSPSeconds = s }(Limits.LSPSeconds)
	Limits.LSPSeconds = 0
	ctx, cancel := lspTime(t.Context())
	defer cancel()
	if _, limited := ctx.Deadline(); limited || ctx.Err() != nil {
		t.Fatal("0 seconds is not no limit")
	}
}
