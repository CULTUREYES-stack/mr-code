package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUndoAndRedoPreserveUserChanges(t *testing.T) {
	project, err := NewProject(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	project.StateDir, project.ApproveCommand = t.TempDir(), approveAll
	target := filepath.Join(project.Root, "file")
	if err := os.WriteFile(target, []byte("user work\nold\n"), 0755); err != nil {
		t.Fatal(err)
	}
	// The mode the system gave the file (Windows keeps only read-only).
	created, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	original := json.RawMessage(`{"path":"file","old":"old","new":"new"}`)
	if _, err := project.edit(context.Background(), original); err != nil {
		t.Fatal(err)
	}
	preview, err := project.Rewind(false, "")
	if err != nil || !strings.Contains(preview, "file") {
		t.Fatalf("missing undo preview: %q (%v)", preview, err)
	}
	_, id, err := project.RewindPreview(false)
	if err != nil || id == "" {
		t.Fatalf("no step to undo: %v", err)
	}
	if err := os.WriteFile(target, []byte("later user edit\nnew\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := project.Rewind(false, id); err == nil {
		t.Fatal("undo accepted a file that changed after the recorded edit")
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "later user edit\nnew\n" {
		t.Fatalf("undo modified later user edits: %q %v", got, err)
	}
	if err := os.WriteFile(target, []byte("user work\nnew\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := project.Rewind(false, id); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(target)
	if err != nil || string(got) != "user work\nold\n" {
		t.Fatalf("undo lost preexisting work: %q %v", got, err)
	}
	_, id, _ = project.RewindPreview(true)
	if _, err := project.Rewind(true, id); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(target)
	if err != nil || string(got) != "user work\nnew\n" {
		t.Fatalf("redo did not restore the change: %q %v", got, err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != created.Mode().Perm() {
		t.Fatalf("file mode changed: %v %v", info, err)
	}
}

func TestCommandProofChangesWithWorkspace(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=Mr Code Test", "-c", "user.email=example@example.invalid", "-c", "core.hooksPath=/dev/null", "commit", "--allow-empty", "-qm", "Fixture"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("setup Git fixture: %v %s", err, out)
		}
	}
	project, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	result, err := project.runCommand(context.Background(), json.RawMessage(`{"command":"printf 'checks complete'"}`))
	if err != nil || result.Execution == nil || result.Execution.ExitCode == nil || *result.Execution.ExitCode != 0 || result.Execution.Workspace == "" {
		t.Fatalf("command lacked evidence: %+v %v", result, err)
	}
	changed, err := project.RunCommand(context.Background(), "echo modified > self-modified.txt", 0)
	if err != nil || changed.Execution == nil || changed.Execution.Status != "passed" || changed.Execution.Workspace == "" {
		t.Fatalf("a mutating command must earn post-run proof: %+v %v", changed, err)
	}
	if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("human change"), 0600); err != nil {
		t.Fatal(err)
	}
	if next := project.Workspace(context.Background()); next == "" || next == changed.Execution.Workspace {
		t.Fatal("proof remained current after a change")
	}
}

// Without git, undo and redo walk the edits in order, across a restart, and
// a new edit ends what could be redone.
func TestFallbackUndoSequence(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	root, state := t.TempDir(), t.TempDir()
	var p *Project
	start := func() {
		t.Helper()
		var err error
		if p, err = NewProject(root, approveAll); err != nil {
			t.Fatal(err)
		}
		p.StateDir = state
	}
	start()
	write := func(text string) {
		t.Helper()
		args, _ := json.Marshal(map[string]string{"path": "a.txt", "content": text})
		if result, err := p.edit(context.Background(), args); err != nil || result.IsError {
			t.Fatalf("write %q: %+v %v", text, result, err)
		}
	}
	move := func(redo bool, want string) {
		t.Helper()
		_, id, err := p.RewindPreview(redo)
		if err != nil {
			t.Fatalf("redo=%t, want %s: %v", redo, want, err)
		}
		if _, err := p.Rewind(redo, id); err != nil || readText(t, p, "a.txt") != want {
			t.Fatalf("redo=%t: %q, want %q: %v", redo, readText(t, p, "a.txt"), want, err)
		}
	}
	none := func(redo bool) {
		t.Helper()
		if _, id, err := p.RewindPreview(redo); err == nil {
			t.Fatalf("redo=%t still offers %s", redo, id)
		}
	}

	write("A")
	write("B")
	_, stale, err := p.RewindPreview(false)
	if err != nil {
		t.Fatal(err)
	}
	move(false, "A")
	if _, err := p.Rewind(false, stale); err == nil || readText(t, p, "a.txt") != "A" {
		t.Fatalf("a stale confirmation was accepted: %v", err)
	}
	move(false, "<missing>")
	none(false)
	start()
	move(true, "A")
	move(true, "B")
	none(true)
	move(false, "A")
	write("C")
	none(true)
	move(false, "A")
	move(true, "C")
	none(true)

	// A file changed by hand is left alone and nothing moves in the history.
	putText(t, p, "a.txt", "mine")
	_, id, _ := p.RewindPreview(false)
	if _, err := p.Rewind(false, id); err == nil || readText(t, p, "a.txt") != "mine" {
		t.Fatalf("undo wrote over a change by hand: %v", err)
	}
	none(true)
	putText(t, p, "a.txt", "C")

	// When the history cannot be saved, the result says so.
	if err := os.Mkdir(filepath.Join(state, "edits", id+".tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Rewind(false, id); err == nil || !strings.Contains(err.Error(), "history") {
		t.Fatalf("a history that was not saved is hidden: %v", err)
	}
}
func TestFileToolShapes(t *testing.T) {
	p := checkpointProject(t, false)
	approved := 0
	p.ApproveCommand = func(context.Context, string, string) (bool, error) { approved++; return true, nil }
	for _, tool := range p.Tools() {
		name := tool.Spec().Name
		if name != "edit_file" && name != "write_file" {
			continue
		}
		bad := []string{`{"path":"main.py","old":"1"}`, `{"path":"main.py","old":"1","new":null}`, `{"path":"main.py","old":"1","new":"2","content":"oops"}`, `{"path":"main.py","content":"oops","all":true}`}
		if name == "edit_file" {
			bad = append(bad, `{"path":"main.py","content":"oops"}`)
		} else {
			bad = append(bad, `{"path":"main.py","old":"1","new":"2"}`)
		}
		for _, raw := range bad {
			if _, err := tool.Call(t.Context(), []byte(raw)); err == nil {
				t.Errorf("%s accepted %s", name, raw)
			}
		}
	}
	if approved != 0 || readText(t, p, "main.py") != "print(1)\n" {
		t.Fatal("a malformed edit reached approval or changed a file")
	}
	for _, tool := range p.Tools() {
		if tool.Spec().Name == "edit_file" {
			if _, err := tool.Call(t.Context(), []byte(`{"path":"main.py","old":"1","new":""}`)); err != nil || readText(t, p, "main.py") != "print()\n" {
				t.Fatal("explicit deletion", err)
			}
		}
	}
}

// Spaces at the end of a line cannot be seen in what was read: an edit fits
// without them, and still only in one place.
func TestAnEditFitsWithoutUnseenSpaces(t *testing.T) {
	p := checkpointProject(t, false)
	putText(t, p, "a.txt", "one\n  \ntwo \nthree\none\nend\n")
	if _, err := p.edit(t.Context(), []byte(`{"path":"a.txt","old":"one\n\ntwo\nthree","new":"1\n2"}`)); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, p, "a.txt"); got != "1\n2\none\nend\n" {
		t.Fatalf("%q", got)
	}
	putText(t, p, "a.txt", "x \ny\nx  \ny\n")
	for _, old := range []string{`x\ny`, `x\n y`, `\n\n`} {
		if _, err := p.edit(t.Context(), []byte(`{"path":"a.txt","old":"`+old+`","new":"z"}`)); err == nil {
			t.Fatalf("%q changed the file: %q", old, readText(t, p, "a.txt"))
		}
	}
}

// A passage that does not fit is told where it stops fitting, without the
// file's own words.
func TestAnEditThatMissesIsToldWhere(t *testing.T) {
	p := checkpointProject(t, false)
	putText(t, p, "a.txt", "a\nb\nx\na\nb\nc\nkept\n")
	for old, want := range map[string]string{`a\nb\nc\nd`: "first 3 lines fit, then it differs at line 7 of", `q\nr`: "as it is now. Send"} {
		_, err := p.edit(t.Context(), []byte(`{"path":"a.txt","old":"`+old+`","new":"z"}`))
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "kept") {
			t.Errorf("%q: %v", old, err)
		}
	}
}
