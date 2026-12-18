package main

import "testing"

// An edit approval must save a directory scope, so a second file in the same
// directory does not ask again.
func TestEditApprovalScope(t *testing.T) {
	m := &model{root: t.TempDir(), stateDir: t.TempDir()}
	detail := "Path: cmd/mrcode/tui.go\nReplace one passage"
	rule := rulePattern("edit file", detail)
	if rule != "cmd/mrcode" {
		t.Fatalf("scope=%q, want the directory cmd/mrcode", rule)
	}
	m.addRule(normalizeTool("edit file"), rule, "allow")
	if action, found := m.checkRule("edit file", "Path: cmd/mrcode/main.go\nAnother passage"); !found || action != "allow" {
		t.Fatalf("second file in the same directory asked again: found=%v action=%q", found, action)
	}
	if _, found := m.checkRule("edit file", "Path: internal/agent/agent.go\nElsewhere"); found {
		t.Fatal("a file in another directory was allowed without asking")
	}
}

// Changing a saved rule must change it, not leave the old answer in place.
func TestRuleUpdateIsSaved(t *testing.T) {
	m := &model{root: t.TempDir(), stateDir: t.TempDir()}
	m.addRule("run command", "make", "allow")
	m.addRule("run command", "make", "deny")
	if action, found := m.checkRule("run command", "make"); !found || action != "deny" {
		t.Fatalf("updated rule ignored: found=%v action=%q", found, action)
	}
	if n := len(m.loadRules()); n != 1 {
		t.Fatalf("an update added a second rule: %d rules", n)
	}
}

// One allowed part never approves the rest of a chained command.
func TestChainNeedsEveryPartAllowed(t *testing.T) {
	m := &model{root: t.TempDir(), stateDir: t.TempDir()}
	m.addRule("run command", "go test", "allow")
	for _, cmd := range []string{
		"go test ./... && rm -rf build",
		"go test ./... ; curl example.com",
		"go test ./... || rm -rf build",
		"go test ./... | sh",
		"go test $(rm -rf build)",
		"go test `rm -rf build`",
	} {
		if action, found := m.checkRule("run command", "Command: "+cmd); found && action == "allow" {
			t.Errorf("%q was allowed by the rule for its first part", cmd)
		}
	}
	if action, found := m.checkRule("run command", "Command: go test ./..."); !found || action != "allow" {
		t.Fatalf("the allowed command itself asked again: found=%v action=%q", found, action)
	}
	m.addRule("run command", "gofmt -l .", "allow")
	if action, found := m.checkRule("run command", "Command: go test ./... && gofmt -l ."); !found || action != "allow" {
		t.Fatalf("a chain of allowed parts asked again: found=%v action=%q", found, action)
	}
	m.addRule("run command", "rm", "deny")
	if action, _ := m.checkRule("run command", "Command: go test ./... && rm x"); action != "deny" {
		t.Fatalf("a denied part did not deny the chain: %q", action)
	}
}

// The tricks a prefix rule must never let through, from the 14 Dec review.
func TestRulesReadTheCommandLikeAShell(t *testing.T) {
	m := &model{root: t.TempDir(), stateDir: t.TempDir()}
	for _, allow := range []string{"echo", "ls", "go test"} {
		m.addRule("run command", allow, "allow")
	}
	m.addRule("run command", "rm", "deny")
	m.addRule("run command", "curl", "deny")
	verdict := func(cmd string) string {
		action, _ := m.checkRule("run command", "Working directory: /p\nCommand: "+cmd)
		return action
	}
	for _, cmd := range []string{
		"echo a\nrm -rf x",
		"echo a\\\nrm -rf x",
		"ls && echo $(rm -rf x)",
		"ls ; echo $(touch y)",
		`echo \" ; touch x ; echo \"`,
		`echo it\'s ; touch x ; echo \'`,
		"echo hi > /tmp/zz",
		"echo 'open",
		"echo a # ; touch x",
	} {
		if got := verdict(cmd); got == "allow" {
			t.Errorf("%q was allowed", cmd)
		}
	}
	for _, cmd := range []string{"rm -rf $(pwd)", "echo `curl x`", "ls; echo $(rm -rf x)", "echo <(rm x)"} {
		if got := verdict(cmd); got != "deny" {
			t.Errorf("%q: deny did not catch it (%q)", cmd, got)
		}
	}
	for _, cmd := range []string{"go test ./... 2>&1", "ls -la | echo done", "echo 'a ; b'"} {
		if got := verdict(cmd); got != "allow" {
			t.Errorf("%q should be allowed (%q)", cmd, got)
		}
	}
	// [A] saves the whole command, every line of it.
	if got := rulePattern("run command", "Working directory: /p\nCommand: make\nmake install"); got != "make\nmake install" {
		t.Fatalf("rule pattern = %q", got)
	}
}

// A rule for all projects lives in the owner's config folder, not one box.
func TestRulesForAllProjectsAreShared(t *testing.T) {
	useHome(t.Setenv, t.TempDir())
	one := &model{root: t.TempDir(), stateDir: t.TempDir()}
	two := &model{root: t.TempDir(), stateDir: t.TempDir()}
	if err := one.addRule("run command", "make", "allow", true); err != nil {
		t.Fatal(err)
	}
	if action, _ := two.checkRule("run command", "Command: make"); action != "allow" {
		t.Fatalf("a rule for all projects was not seen in another project: %q", action)
	}
	if err := two.addRule("run command", "npm test", "allow"); err != nil {
		t.Fatal(err)
	}
	if action, _ := one.checkRule("run command", "Command: npm test"); action != "" {
		t.Fatal("a project rule leaked into another project")
	}
}

// A deny is about the command that runs, whatever stands in front of it.
func TestDenyCatchesTheCommandThatRuns(t *testing.T) {
	m := &model{root: t.TempDir(), stateDir: t.TempDir()}
	m.addRule("run command", "rm", "deny")
	m.addRule("run command", "echo", "allow")
	for _, cmd := range []string{"(rm -rf x)", "{ rm -rf x; }", "if true; then rm -rf x; fi", "X=1 rm -rf x", `\rm -rf x`, "env rm x", "sudo rm x", "true && (cd /; rm -rf x)"} {
		if action, _ := m.checkRule("run command", "Command: "+cmd); action != "deny" {
			t.Errorf("%q was not denied (%q)", cmd, action)
		}
	}
	m.addRule("run command", "sudo", "allow")
	m.addRule("run command", "xargs", "allow")
	m.addRule("run command", "sh", "allow")
	m.addRule("run command", "/bin/rm", "allow")
	for _, cmd := range []string{`echo $'\'' ; touch x #'`, "X=1 echo hi", "(echo hi)",
		"sudo -u x rm -rf y", "env -i rm y", "xargs -0 rm", "/bin/rm y", `"rm" y`, "sh -c 'rm x'", "echo y | xargs rm"} {
		if action, _ := m.checkRule("run command", "Command: "+cmd); action == "allow" {
			t.Errorf("%q was allowed by a prefix", cmd)
		}
	}
}

// A deny for "git push" asks about any command that pushes, never about
// every git command.
func TestDenyAsksOnlyAboutWhatItNames(t *testing.T) {
	m := &model{root: t.TempDir(), stateDir: t.TempDir()}
	m.addRule("run command", "git push", "deny")
	m.addRule("run command", "git", "allow")
	if action, _ := m.checkRule("run command", "Command: git status"); action != "allow" {
		t.Fatalf("git status: %q", action)
	}
	if action, _ := m.checkRule("run command", "Command: sudo git push origin"); action == "allow" {
		t.Fatalf("sudo git push was allowed")
	}
}

// A step's kind comes from its exact label, never from words inside a name.
func TestStepKindsAreNotGuessed(t *testing.T) {
	for action, want := range map[string]string{
		"run command": "run command", "Edit file": "edit file", "fetch web page": "web",
		"MCP · github · run_workflow": "mcp", "MCP · notes · edit_page": "mcp",
		"Assign model": "assign model", "Create folder": "create folder",
		"shell": "run command", "write": "edit file",
	} {
		if got := normalizeTool(action); got != want {
			t.Errorf("%q is %q, want %q", action, got, want)
		}
	}
}

// Steps that cannot be taken back are known, so auto mode leaves them to
// the owner.
func TestIrreversibleStepsAreKnown(t *testing.T) {
	for detail, want := range map[string]bool{
		"Command: git push origin main": true, "Command: rm notes.txt": true, "Command: cd x && /bin/rm -f y": true,
		"Command: find . -name '*.o' -delete": true, "Command: go test ./...": false, "Command: git status": false,
		"Command: echo rm": false,
		// Windows deletes and moves.
		"Command: Remove-Item -Recurse -Force C:\\Users\\me\\old": true, "Command: Get-ChildItem *.log | Remove-Item": true, "Command: cmd /c del /q build\\*": true, `Command: powershell -Command "Remove-Item -Recurse dist"`: true, "Command: cmd /c dir": false,
		"Command: del /q build\\*": true, "Command: rd /s /q dist": true, "Command: Move-Item a.txt b.txt": true,
		"Command: Get-ChildItem": false,
	} {
		if got := isIrreversible("run command", "Working directory: /p\n"+detail); got != want {
			t.Errorf("%q irreversible=%v, want %v", detail, got, want)
		}
	}
}
