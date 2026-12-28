package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The project's hooks run at each moment under the same trust: the start
// hook's words reach the model, a message hook can stop or add to a message,
// and the stop hook hears how a turn ended.
func TestHooksRunAtEachMoment(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	m.projectTrusted = true
	hook := func(phase, posix, powershell string) {
		path := filepath.Join(m.root, ".mrcode", "hooks", phase)
		_ = os.MkdirAll(filepath.Dir(path), 0o700)
		_ = os.WriteFile(path, []byte(byShell(posix, powershell)), 0o700)
	}
	hook("start", "echo branch is main\n", "'branch is main'\n")
	hook("message", "case \"$(cat)\" in *deploy*) echo not on friday; exit 1;; esac\necho ticket 42\n",
		"if ([Console]::In.ReadToEnd() -like '*deploy*') { 'not on friday'; exit 1 }\n'ticket 42'\n")
	hook("stop", "cat > \"$MRCODE_HOOK.seen\"\n", "[Console]::In.ReadToEnd() | Set-Content stop.seen\n")
	_ = m.setTrust(true)

	msg := m.startHook()()
	m.Update(msg)
	if m.startSaid != "branch is main" {
		t.Fatalf("start hook: %q", m.startSaid)
	}
	if ok, said := m.messageHook("deploy it now"); ok || !strings.Contains(said, "not on friday") {
		t.Fatalf("message hook did not stop: %v %q", ok, said)
	}
	long := strings.Repeat("a line\n", 30) + "deploy\n"
	folded := m.foldPaste(long)
	if ok, _ := m.messageHook(folded); ok || strings.Contains(folded, "deploy") {
		t.Fatalf("the hook did not see what was pasted: %q", folded)
	}
	if ok, said := m.messageHook("fix the total"); !ok || said != "ticket 42" {
		t.Fatalf("message hook did not add: %v %q", ok, said)
	}
	m.addBlock("assistant", "Mr. Code", "Fixed the total.")
	m.stopHook("Ready")()
	seen, _ := os.ReadFile(filepath.Join(m.root, "stop.seen"))
	if !strings.Contains(string(seen), "Fixed the total.") || !strings.Contains(string(seen), `"hook":"stop"`) {
		t.Fatalf("stop hook heard: %s", seen)
	}

	// Without trust none of them runs.
	m.projectTrusted, m.startSaid = false, ""
	_ = os.Remove(filepath.Join(m.root, "stop.seen"))
	if cmd := m.startHook(); cmd != nil {
		m.Update(cmd())
	}
	if ok, said := m.messageHook("deploy it now"); !ok || said != "" || m.startSaid != "" {
		t.Fatalf("a hook ran in a project that is not trusted: %v %q %q", ok, said, m.startSaid)
	}
	if cmd := m.stopHook("Ready"); cmd != nil {
		cmd()
	}
	if _, err := os.Stat(filepath.Join(m.root, "stop.seen")); err == nil {
		t.Fatal("the stop hook ran in a project that is not trusted")
	}
}

// A message the hook stops stays in the box and is never sent.
func TestAStoppedMessageStaysInTheBox(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	m.projectTrusted = true
	path := filepath.Join(m.root, ".mrcode", "hooks", "message")
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	_ = os.WriteFile(path, []byte(byShell("echo no; exit 1\n", "'no'; exit 1\n")), 0o700)
	_ = m.setTrust(true)
	if cmd := m.sendMessage("deploy"); cmd != nil || m.busy || m.input.Value() != "deploy" {
		t.Fatalf("a stopped message went on: busy=%v box=%q", m.busy, m.input.Value())
	}
}

// A run without a screen runs the project's hooks too.
func TestHooksRunWithoutAScreen(t *testing.T) {
	m, root := projectWithPlan(t, "")
	m.projectTrusted = true
	for phase, script := range map[string]string{
		"start": byShell("echo branch is main\n", "'branch is main'\n"),
		"after": byShell("cat >> after.seen\n", "[Console]::In.ReadToEnd() | Add-Content after.seen\n"),
		"stop":  byShell("cat > stop.seen\n", "[Console]::In.ReadToEnd() | Set-Content stop.seen\n"),
	} {
		path := filepath.Join(root, ".mrcode", "hooks", phase)
		_ = os.MkdirAll(filepath.Dir(path), 0o700)
		_ = os.WriteFile(path, []byte(script), 0o700)
	}
	if err := m.setTrust(true); err != nil {
		t.Fatal(err)
	}
	told := false
	url := localModel(t, func(n int, body string) []frame {
		told = told || strings.Contains(body, "branch is main")
		if n == 1 {
			return callsTool("c1", "list_files", map[string]any{"path": "."})
		}
		return saysText("The answer.")
	})
	out := runProgram(t, root, url, nil, "run", "a question")
	seen, _ := os.ReadFile(filepath.Join(root, "stop.seen"))
	if out.code != 0 || !told || !strings.Contains(string(seen), "The answer.") {
		t.Fatalf("told=%t stop=%q %+v", told, seen, out)
	}
	if after, _ := os.ReadFile(filepath.Join(root, "after.seen")); !strings.Contains(string(after), "list files") {
		t.Fatalf("the after hook heard: %q", after)
	}
}
