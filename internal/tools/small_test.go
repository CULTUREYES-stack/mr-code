package tools

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A file deleted but not committed yet is gone for every tool.
func TestADeletedFileIsNotListed(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"kept.txt", "gone.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v", out, err)
		}
	}
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	p := &Project{Root: root}
	files, err := p.Files(context.Background())
	if err != nil || !slices.Equal(files, []string{"kept.txt"}) {
		t.Fatalf("%v %v", files, err)
	}
}

// A search that cannot be made is said at once; the owner is not asked for a
// yes that would do nothing.
func TestASearchThatCannotWorkAsksNothing(t *testing.T) {
	p := &Project{Root: t.TempDir(),
		Search:         func(context.Context, string) (string, error) { return "found", nil },
		SearchReady:    func() error { return errors.New("no web search here") },
		ApproveCommand: func(context.Context, string, string) (bool, error) { t.Fatal("the owner was asked"); return false, nil }}
	if registry, err := agent.NewToolRegistry(p.webSearchTool()); err != nil || len(registry.Specs()) != 0 {
		t.Fatalf("offered though it cannot run: %v", err)
	}
	got, err := p.webSearchTool().Call(context.Background(), json.RawMessage(`{"query":"x"}`))
	if err != nil || !got.IsError || !strings.Contains(got.Content, "no web search here") {
		t.Fatalf("%+v %v", got, err)
	}
}

// Every tool a model is given still hides itself where it cannot work.
func TestAToolThatCannotWorkIsNotOffered(t *testing.T) {
	p, err := NewProject(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ready := errors.New("no web search here")
	p.SearchReady = func() error { return ready }
	reg, err := agent.NewToolRegistry(p.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	offered := func() bool {
		return slices.ContainsFunc(reg.Specs(), func(s provider.ToolSpec) bool { return s.Name == "web_search" })
	}
	if offered() {
		t.Fatal("web_search is offered where nothing can search")
	}
	if ready = nil; !offered() {
		t.Fatal("web_search is missing where the provider searches")
	}
}
