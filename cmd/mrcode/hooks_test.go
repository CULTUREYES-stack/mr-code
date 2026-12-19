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
	if ok, said := m.messageHook("fix the total"); !ok || said != "ticket 42" {
		t.Fatalf("message hook did not add: %v %q", ok, said)
	}
	m.addBlock("assistant", "Mr. Code", "Fixed the total.")
	m.stopHook("Ready")()
	seen, _ := os.ReadFile(filepath.Join(m.root, "stop.seen"))
	if !strings.Contains(string(seen), "Fixed the total.") || !strings.Contains(string(seen), `"hook":"stop"`) {
		t.Fatalf("stop hook heard: %s", seen)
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
