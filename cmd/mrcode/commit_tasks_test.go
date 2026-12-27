package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// A proven task is committed with its own files only; the owner's other
// changes, staged or not, stay as they were. Off, nothing is committed.
func TestAProvenTaskIsCommittedWithItsOwnFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, name := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(name, "Owner")
	}
	for _, name := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(name, "owner@example.com")
	}
	root := t.TempDir()
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return string(out)
	}
	run("init", "-q")
	write := func(name, text string) { _ = os.WriteFile(filepath.Join(root, name), []byte(text), 0o600) }
	write("app.txt", "one\n")
	write("notes.txt", "mine\n")
	run("add", ".")
	run("commit", "-qm", "start")
	write("app.txt", "two\n")
	write("new.txt", "made by the task\n")
	write("notes.txt", "mine, changed\n")
	run("add", "notes.txt")

	m := testModel()
	m.root = root
	m.project, _ = tools.NewProject(root, nil)
	task := spec.Task{ID: "T1", Name: "Count twice", Touches: []string{"app.txt", "new.txt"}}
	defer func(on bool) { commitTasks = on }(commitTasks)
	commitTasks = false
	if said := m.commitTask(context.Background(), spec.Spec{Tasks: []spec.Task{task}}, task, false); said != "" {
		t.Fatalf("committed while off: %s", said)
	}
	commitTasks = true
	said := m.commitTask(context.Background(), spec.Spec{Tasks: []spec.Task{task}}, task, false)
	if !strings.Contains(said, "Committed") || !strings.Contains(said, "Task T1: Count twice") {
		t.Fatalf("said %q", said)
	}
	if files := run("show", "--name-only", "--format=", "HEAD"); strings.TrimSpace(files) != "app.txt\nnew.txt" {
		t.Fatalf("commit holds %q", files)
	}
	if status := run("status", "--porcelain"); strings.TrimSpace(status) != "M  notes.txt" {
		t.Fatalf("the owner's change moved: %q", status)
	}

	// A file the task renamed or took out of git is committed whole.
	run("mv", "new.txt", "newer.txt")
	run("rm", "-q", "app.txt")
	moved := spec.Task{ID: "T2", Name: "Tidy", Touches: []string{"app.txt", "newer.txt"}}
	if said := m.commitTask(context.Background(), spec.Spec{Tasks: []spec.Task{moved}}, moved, false); !strings.Contains(said, "Committed") {
		t.Fatalf("a rename and a removal: %q", said)
	}
	if files := strings.TrimSpace(run("ls-files")); files != "newer.txt\nnotes.txt" {
		t.Fatalf("git holds %q", files)
	}
	if status := run("status", "--porcelain"); strings.TrimSpace(status) != "M  notes.txt" {
		t.Fatalf("something was left behind: %q", status)
	}

	// A project that is a folder of a larger repository commits too.
	if err := os.Mkdir(filepath.Join(root, "part"), 0o700); err != nil {
		t.Fatal(err)
	}
	write("part/app.txt", "three\n")
	write("app.txt", "not this task's\n")
	m.root = filepath.Join(root, "part")
	m.project, _ = tools.NewProject(m.root, nil)
	if said := m.commitTask(context.Background(), spec.Spec{Tasks: []spec.Task{task}}, task, false); !strings.Contains(said, "Committed") {
		t.Fatalf("in a subfolder: %q", said)
	}
	if files := run("show", "--name-only", "--format=", "HEAD"); strings.TrimSpace(files) != "part/app.txt" {
		t.Fatalf("the subfolder's commit holds %q", files)
	}
}

// Through the real work loop: each proven task gets its own commit, the plan
// still closes proven, and a commit hook that rewrites a proven file is said.
func TestADrivenPlanCommitsEachProvenTask(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil || runtime.GOOS == "windows" {
		t.Skip("needs git and a shell hook")
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	defer func(on bool) { commitTasks = on }(commitTasks)
	commitTasks = true
	for _, name := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(name, "Owner")
	}
	for _, name := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(name, "owner@example.com")
	}
	m, root := workerModel(t, builtBlueprint)
	hook := filepath.Join(root, ".git", "hooks", "pre-commit")
	_ = os.MkdirAll(filepath.Dir(hook), 0o755)
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nif [ -f b.txt ]; then echo hooked >> b.txt; git add b.txt; fi\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	registry, err := agent.NewToolRegistry(m.project.Tools()...)
	if err != nil {
		t.Fatal(err)
	}
	call := func(id, name, args string) []provider.Event {
		return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: []byte(args)}}}}
	}
	p := &scriptProvider{responses: [][]provider.Event{
		call("edit-1", "write_file", `{"path":"a.txt","content":"first task"}`),
		{{TextDelta: "Task 1 is done."}},
		call("edit-2", "write_file", `{"path":"b.txt","content":"second task"}`),
		call("prove-2", "run_command", `{"command":"git hash-object b.txt"}`),
		{{TextDelta: "Both files are written."}},
	}}
	var said []string
	work := agent.Agent{Provider: p, Tools: registry, OnToolResult: func(c provider.ToolCall, r agent.ToolResult, err error) {
		said = append(said, r.Content)
	}}
	j, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	m.drivePlan(&work, j.Spec)
	turn, err := work.RunTurn(context.Background(), nil, "finish the blueprint")
	if err != nil {
		t.Fatal(err)
	}
	summary, _ := m.finishPlan(context.Background(), j, &turn, &err)
	if err != nil || !strings.Contains(summary, "2/2 proven · closed") {
		t.Fatalf("the plan did not close proven: %s %v", summary, err)
	}
	out, _ := exec.Command("git", "-C", root, "log", "--format=%s").Output()
	if !strings.Contains(string(out), "Task 1: first") || !strings.Contains(string(out), "Task 2: second") {
		t.Fatalf("commits: %s", out)
	}
	if !strings.Contains(strings.Join(said, "\n"), "commit hook changed b.txt") {
		t.Fatalf("the hook's change was not said: %v", said)
	}
}
