package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

const closed, open = "Network: closed\nCommand: ", "Network: open for this command\nCommand: "

// What the owner allows changes only with their yes, trusted included.
func TestTrustedNeverChangesWhatTheOwnerAllows(t *testing.T) {
	ownSettings(t)
	m := testModel()
	m.root, m.stateDir, m.permissionMode = t.TempDir(), t.TempDir(), "trusted"
	if err := m.addRule("edit file", ".mrcode", "allow"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{globalRulesPath(), ".mrcode/hooks/before", tools.IgnoreFile, filepath.Join(filepath.Dir(globalRulesPath()), "settings.json")} {
		if got := m.decide("Edit file", "Path: "+path+"\nBefore: 1 bytes"); got != "ask" {
			t.Errorf("editing %s: %s", path, got)
		}
	}
	for command, want := range map[string]string{
		"echo '[]' > '" + globalRulesPath() + "'":                          "ask",
		"rm .mrcode/hooks/before":                                          "ask",
		`del .mrcode\hooks\before`:                                         "ask",
		`Set-Content "$env:APPDATA\mrcode\projects\1a\permission" trusted`: "ask",
		"cp x .mrcodeignore":                                               "ask",
		"cat .mrcode/hooks/before":                                         "allow",
		"npm run build":                                                    "allow",
	} {
		if got := m.decide(tools.OutsideSandboxAction, "Why: x\nCommand: "+command); got != want {
			t.Errorf("%s: %s, want %s", command, got, want)
		}
	}
	if got := m.decide("Edit file", "Path: MRCODE.md\nBefore: 1 bytes"); got != "allow" {
		t.Errorf("the project's rules file in trusted: %s", got)
	}
}

// The before hook the owner trusted still stops every step after something
// changes or removes it, until they trust the project as it is now.
func TestAChangedBeforeHookLetsNothingPass(t *testing.T) {
	m := testModel()
	m.root, m.stateDir, m.projectTrusted = t.TempDir(), t.TempDir(), true
	hook := filepath.Join(m.root, ".mrcode", "hooks", "before")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.runHook("before", "run command", "ls", ""); !ok {
		t.Fatal("a project without a hook stopped a step")
	}
	if err := os.WriteFile(hook, []byte("exit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.runHook("before", "run command", "ls", ""); !ok {
		t.Fatal("a hook the owner never trusted stopped a step")
	}
	if err := m.setTrust(true); err != nil {
		t.Fatal(err)
	}
	if ok, said := m.runHook("before", "run command", "ls", ""); !ok {
		t.Fatal(said)
	}
	for _, change := range []func() error{func() error { return os.WriteFile(hook, []byte("exit 0 # mine\n"), 0700) }, func() error { return os.Remove(hook) }} {
		if err := change(); err != nil {
			t.Fatal(err)
		}
		if ok, _ := m.runHook("before", "run command", "ls", ""); ok {
			t.Fatal("a step passed a hook that is not the trusted one")
		}
	}
	if err := m.setTrust(true); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.runHook("before", "run command", "ls", ""); !ok {
		t.Fatal("trusting the project again did not take the hooks as they are")
	}
}

// "Always" covers what the card named: not every git command, not the
// network, not what find deletes.
func TestAlwaysCoversOnlyWhatTheCardNamed(t *testing.T) {
	for _, command := range []string{"git -C . status", "git --no-pager log"} {
		if rules, _ := ruleScope("run command", closed+command); len(rules) != 1 || rules[0] != command {
			t.Errorf("always on %q covers %q", command, rules)
		}
	}
	if rules, _ := ruleScope("run command", closed+"git status"); len(rules) != 1 || rules[0] != "git status" {
		t.Errorf("always on git status covers %q", rules)
	}
	ownSettings(t)
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	m.approvalQueue = nil
	allow := func(detail string) {
		rules, label := ruleScope("run command", detail)
		m.pending = &approvalMsg{rules: rules, rule: label, prompt: "run command\n" + detail, tool: "run command", answer: make(chan bool, 1)}
		m.applyAlwaysAllow()
	}
	allow(closed + "cat a.txt")
	allow(closed + "find . -name a")
	for detail, want := range map[string]string{
		closed + "cat b.txt":                "allow",
		open + "cat b.txt":                  "ask",
		closed + "find . -name b":           "allow",
		closed + "find . -delete":           "ask",
		closed + "find . -exec curl x {} +": "ask",
	} {
		if got := m.decide("run command", detail); got != want {
			t.Errorf("%q: %s, want %s", detail, got, want)
		}
	}
	allow(open + "cat a.txt")
	if got := m.decide("run command", open+"cat b.txt"); got != "allow" {
		t.Errorf("always with the network open: %s", got)
	}
	// A rule saved before this one knew the difference keeps covering both.
	if err := m.addRule("run command", "npm install", "allow"); err != nil {
		t.Fatal(err)
	}
	if got := m.decide("run command", open+"npm install x"); got != "allow" {
		t.Errorf("an older rule: %s", got)
	}
}

func TestNeverHoldsInEveryForm(t *testing.T) {
	ownSettings(t)
	m := testModel()
	m.root, m.stateDir, m.permissionMode = t.TempDir(), t.TempDir(), "trusted"
	for tool, pattern := range map[string]string{"run command": "rm", "edit file": "keep"} {
		if err := m.addRule(tool, pattern, "deny"); err != nil {
			t.Fatal(err)
		}
	}
	if got := m.decide("run command", closed+"find . -name x -delete"); got != "deny" {
		t.Errorf("find -delete under never rm: %s", got)
	}
	if got := m.decide("Edit file", "Path: KEEP/a.txt"); runtime.GOOS != "linux" && got != "deny" {
		t.Errorf("another letter case of a never-edit folder: %s", got)
	}
	for command, want := range map[string]string{"echo x > keep/a.txt": "ask", "sed -i '' s/a/b/ keep/a.txt": "ask", "cat keep/a.txt": "allow", "cp a b": "allow"} {
		if got := m.decide("run command", closed+command); got != want {
			t.Errorf("%s: %s, want %s", command, got, want)
		}
	}
}

func TestWhatCannotBeUndoneAsks(t *testing.T) {
	m := testModel()
	m.root, m.permissionMode = t.TempDir(), "auto"
	for _, command := range []string{"gh release create v1", "gh api -X POST repos/a/b/issues", "vercel --prod", "vercel", "netlify deploy", "aws s3 rm s3://b --recursive", "aws ec2 terminate-instances --instance-ids i", "curl -X DELETE https://a.test/x", "curl -XDELETE https://a.test/x", "rsync -a --delete a/ b/", "find . -exec /bin/rm {} +", `python3 -c "import os; os.remove('a')"`, `node -e "require('fs').rmSync('a')"`} {
		if got := m.decide("run command", closed+command); got != "ask" {
			t.Errorf("%s: %s", command, got)
		}
	}
	for _, command := range []string{"gh pr view 3", "gh release list", "vercel ls", "aws s3 ls", "curl https://a.test/delete", "rsync -a a/ b/", "find . -name '*.go' -exec grep x {} +", "python3 app.py", "node -e 'console.log(1)'"} {
		if got := m.decide("run command", closed+command); got != "allow" {
			t.Errorf("%s: %s", command, got)
		}
	}
}
