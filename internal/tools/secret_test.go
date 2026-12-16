package tools

import (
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
		if _, blocked := commandSecretRef(command); blocked != want {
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
