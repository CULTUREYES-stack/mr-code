package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A brand-new project has no Git history. The project map must still work, or
// nothing in that folder can be read or verified.
func TestProjectMapWithoutGit(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewProject(dir, nil); err != nil {
		t.Fatal(err)
	}
	write := func(rel, body string) {
		path := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(path), 0700)
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("main.go", "package main\n\nfunc main() {}\nfunc helper() {}\n")
	p := &Project{Root: dir}
	got, err := p.projectMap(context.Background(), []byte(`{"filter":"helper"}`))
	if err != nil {
		t.Fatalf("project map failed without Git: %v", err)
	}
	if !strings.Contains(got.Content, "helper") {
		t.Fatalf("no declaration found: %q", got.Content)
	}
}
