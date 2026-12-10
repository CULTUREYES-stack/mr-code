package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPlansNeverReachTheRepository covers the owner's rule: planning and working
// notes live on his machine, not in the public repository. They are not the
// product, and a spec that ships with the code rots into a lie.
func TestPlansNeverReachTheRepository(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("../..", ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	ignored := string(data)
	for _, name := range []string{"REQUIREMENTS.md", "DESIGN.md", "TASKS.md", "PROOF.md", "SCREEN.md"} {
		if !strings.Contains(ignored, "/"+name) {
			t.Errorf("%s is not ignored; it could be pushed to the public repository", name)
		}
	}
}

// TestRepositoryIsClean covers the rule the owner set: nothing dead, nothing
// leftover, nothing that could be pushed by accident. A stray binary or a build
// directory is caught here rather than discovered in a release artefact.
func TestRepositoryIsClean(t *testing.T) {
	root := "../.."
	// Things that must never live in the tree, whether or not they are ignored.
	forbidden := []string{
		"mrcode",       // the built binary
		"dist",         // release output
		"bin",          // build output
		".DS_Store",    // macOS litter
		"__pycache__",  // stray python
		".mrcode-test", // a probe file left behind
	}
	for _, name := range forbidden {
		path := filepath.Join(root, name)
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s is in the working tree; it must never be here", name)
		}
	}
}

// TestNoStaleDocuments covers the other half: a document that describes a state
// the code no longer has is worse than no document, because it is believed.
func TestNoStaleDocuments(t *testing.T) {
	root := "../.."
	gone := []string{
		"PHASES.md",  // a second task list that contradicted the locked spec
		"REMARKS.md", // a fix list whose every item is now fixed
	}
	for _, name := range gone {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			t.Errorf("%s is back; it described work that no longer exists", name)
		}
	}
}

// TestOneTaskList covers the rule that there is one authority: the locked
// TASKS.md. A second list is fragmentation, and it drifts.
func TestOneTaskList(t *testing.T) {
	root := "../.."
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var lists []string
	for _, e := range entries {
		name := strings.ToLower(e.Name())
		if e.IsDir() || !strings.HasSuffix(name, ".md") {
			continue
		}
		// A file that reads like a plan or a task list.
		for _, marker := range []string{"phase", "tasks", "plan", "remark", "todo"} {
			if strings.Contains(name, marker) {
				lists = append(lists, e.Name())
				break
			}
		}
	}
	allowed := map[string]bool{"TASKS.md": true, "PLAN.md": true}
	for _, name := range lists {
		if !allowed[name] {
			t.Errorf("%s looks like a second task list; the authority is TASKS.md", name)
		}
	}
}

// TestGitignoreCoversBuildOutput covers the guard that stops a mistake reaching
// a push: the binary and the release output are ignored.
func TestGitignoreCoversBuildOutput(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("../..", ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	ignored := string(data)
	for _, want := range []string{"/mrcode", "/dist/"} {
		if !strings.Contains(ignored, want) {
			t.Errorf(".gitignore does not cover %s", want)
		}
	}
}
