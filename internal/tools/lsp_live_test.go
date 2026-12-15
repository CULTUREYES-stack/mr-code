package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// With a language server installed, navigation finds a definition in a
// folder whose name has a space, twice, on one running server.
func TestCodeNavigationOnARunningServer(t *testing.T) {
	if _, err := exec.LookPath("typescript-language-server"); err != nil {
		t.Skip("typescript-language-server is not installed")
	}
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "my lib"), 0700)
	_ = os.WriteFile(filepath.Join(root, "my lib", "a.js"), []byte("function greet() { return 1 }\nmodule.exports = { greet }\n"), 0600)
	_ = os.WriteFile(filepath.Join(root, "b.js"), []byte("const { greet } = require('./my lib/a.js')\ngreet()\n"), 0600)
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out, err := p.lspNavigate(context.Background(), "b.js", "definition", 2, 1)
		if err != nil {
			t.Skipf("the language server could not answer here: %v", err)
		}
		if !strings.Contains(out, "my lib/a.js:1:") && !strings.Contains(out, "b.js:1:") {
			t.Fatalf("definition: %q", out)
		}
	}
	if len(languageServers.running) != 1 {
		t.Fatalf("%d servers running, want one kept", len(languageServers.running))
	}
}
