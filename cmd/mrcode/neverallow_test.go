package main

import "testing"

// A "never allow" rule holds however the command is written.
func TestNeverAllowCannotBeSlippedPast(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.permissionMode = "trusted"
	m.sessionRules = []approvalRule{{Tool: "run command", Pattern: "rm", Action: "deny"}, {Tool: "run command", Pattern: "git push", Action: "deny"}}
	for _, command := range []string{
		"rm -rf build",
		"'rm' -rf build",
		`"rm" -rf build`,
		`r"m" -rf build`,
		`\rm -rf build`,
		"/bin/rm -rf build",
		"/usr/bin/env rm -rf build",
		"env FOO=1 rm -rf build",
		"FOO=1 rm -rf build",
		"command rm -rf build",
		"sudo rm -rf build",
		"nice -n 5 rm -rf build",
		"timeout 5 rm -rf build",
		"xargs rm < list.txt",
		"find . -name '*.o' -exec rm {} +",
		"sh -c 'rm -rf build'",
		`bash -c "rm -rf build"`,
		"bash -lc 'cd x && rm -rf build'",
		"echo hi; rm -rf build",
		"true && rm -rf build",
		"false || rm -rf build",
		"ls | xargs rm",
		"echo $(rm -rf build)",
		"echo `rm -rf build`",
		"(rm -rf build)",
		"{ rm -rf build; }",
		"echo hi\nrm -rf build",
		"git push",
		"git -C . push origin main",
		"git -c core.x=y push",
		"'git' push",
		"eval 'git push'",
	} {
		if got := m.decide("Run command", "Command: "+command); got != "deny" {
			t.Errorf("%q slipped past never allow: %s", command, got)
		}
	}
	// A name built when the command runs cannot be read; the owner decides.
	for _, command := range []string{`$'\x72m' -rf build`, "r${x}m -rf build", "$CMD -rf build", "echo 'rm -rf build' | sh", "cat cmds.txt | bash", "bash < cmds.txt"} {
		if got := m.decide("Run command", "Command: "+command); got == "allow" {
			t.Errorf("%q went ahead with a name no rule can read", command)
		}
	}
	for _, command := range []string{"echo rm", "grep -r 'git push' docs", "ls rm-notes", "echo $HOME"} {
		if got := m.decide("Run command", "Command: "+command); got == "deny" {
			t.Errorf("%q was refused but runs nothing it names", command)
		}
	}
}

// A shell running a named script is read by its name, not refused.
func TestAScriptIsNotAHiddenName(t *testing.T) {
	m := testModel()
	m.stateDir = t.TempDir()
	m.permissionMode = "trusted"
	m.sessionRules = []approvalRule{{Tool: "run command", Pattern: "rm", Action: "deny"}}
	if got := m.decide("Run command", "Command: bash build.sh"); got != "allow" {
		t.Errorf("bash build.sh = %s", got)
	}
}
