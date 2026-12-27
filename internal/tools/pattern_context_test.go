package tools

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReleaseChecksDistinguishExpressionsFromPaths(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".env", "config/site.pem"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, expression := range []string{
		`text.matchAll(/([\s\S]*?)/g)`,
		`text.matchAll(/\b(?:let|const)\s+([A-Za-z_][A-Za-z0-9_]*)/g)`,
		`text.match(/\[([^\]]*)\]/)`,
	} {
		command := "bun -e '\nconst found = " + expression + ";\n'"
		if ref, blocked := BlockedCommand(root, command); blocked {
			t.Errorf("ordinary expression blocked as %s", ref)
		}
		for _, path := range []string{".env", "config/*.pem", "id_rsa", ".e*"} {
			if _, blocked := BlockedCommand(root, command+"\ncat "+path); !blocked {
				t.Errorf("lost protection for %s", path)
			}
		}
	}
}
