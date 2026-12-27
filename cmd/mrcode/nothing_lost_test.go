package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// A settings or list file that got damaged is never replaced: what it held
// stays beside the new one.
func TestADamagedFileIsKept(t *testing.T) {
	ownSettings(t)
	dir := filepath.Dir(settingsPath())
	if err := os.MkdirAll(pluginsDir(dir), 0700); err != nil {
		t.Fatal(err)
	}
	for path, save := range map[string]func() error{
		settingsPath():  saveSettings,
		schedulesPath(): func() error { return saveSchedules([]schedule{{ID: "0a1b2c3d"}}) },
		filepath.Join(pluginsDir(dir), "plugins.json"): func() error { return savePlugins(dir, pluginState{}) },
	} {
		if err := os.WriteFile(path, []byte(`{"mine": "all of it"`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := save(); err != nil {
			t.Fatal(err)
		}
		kept, _ := filepath.Glob(path + ".damaged-*")
		if len(kept) != 1 {
			t.Errorf("%s: what it held is gone (%d kept)", filepath.Base(path), len(kept))
			continue
		}
		if data, _ := os.ReadFile(kept[0]); string(data) != `{"mine": "all of it"` {
			t.Errorf("%s: kept %q", filepath.Base(path), data)
		}
	}
}

// A setting another version wrote stays when this one saves.
func TestASettingFromAnotherVersionStays(t *testing.T) {
	ownSettings(t)
	if err := os.MkdirAll(filepath.Dir(settingsPath()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath(), []byte(`{"from_later": 7, "a_word": "x"}`), 0600); err != nil {
		t.Fatal(err)
	}
	loadSettings()
	if err := saveSettings(); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(settingsPath()); !strings.Contains(string(data), "from_later") || !strings.Contains(string(data), "a_word") {
		t.Errorf("lost: %s", data)
	}
}

// A schedule whose line is gone can still be stopped by its id.
func TestAForgottenScheduleCanBeStopped(t *testing.T) {
	ownSettings(t)
	m := serverModel(t)
	if runtime.GOOS == "linux" {
		old := systemdHere
		systemdHere = func() bool { return true }
		t.Cleanup(func() { systemdHere = old })
	}
	var ran []string
	old := runScheduler
	runScheduler = func(args []string) error { ran = append(ran, strings.Join(args, " ")); return nil }
	t.Cleanup(func() { runScheduler = old })
	m.handleSchedule("/schedule remove 0a1b2c3d")
	if len(ran) == 0 || !strings.Contains(ran[0], "0a1b2c3d") {
		t.Errorf("the timer was left running: %q", ran)
	}
	ran = nil
	m.handleSchedule("/schedule remove ../../x")
	if len(ran) != 0 {
		t.Errorf("a name that is no id reached the system: %q", ran)
	}
}

// A project not trusted cannot put its own skill in place of the owner's.
func TestAnUntrustedSkillDoesNotHideTheOwners(t *testing.T) {
	ownSettings(t)
	m := serverModel(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{home, m.root} {
		dir := filepath.Join(root, ".mrcode", "skills", "deploy")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\ndescription: d\n---\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// The project's one-file skill is named "project"; the owner has one too.
	dir := filepath.Join(home, ".mrcode", "skills", "project")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "SKILL.md"), filepath.Join(m.root, "skills.md")} {
		if err := os.WriteFile(path, []byte("---\ndescription: d\n---\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for trusted, want := range map[bool]string{false: "device", true: "project"} {
		m.projectTrusted = trusted
		paths, done, err := m.findSkills()
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"deploy", "project"} {
			if got := paths[name].source; got != want {
				t.Errorf("trusted %t: %s is the %s's, want the %s's", trusted, name, got, want)
			}
		}
		done()
	}
}

// /export writes through no link, one that leads nowhere included.
func TestExportWritesThroughNoLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a link needs a right here")
	}
	m := serverModel(t)
	m.addBlock("user", "You", "hello")
	target, link := filepath.Join(t.TempDir(), "elsewhere"), filepath.Join(t.TempDir(), "chat.md")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	said := m.exportChat(link)
	if _, err := os.Stat(target); err == nil || !strings.Contains(said, "Not saved") {
		t.Errorf("written through the link: %s", said)
	}
}

// A yes for one port of a computer is not a yes for its other programs; a
// rule saved before ports were told apart goes on covering them all.
func TestASiteRuleNamesItsPort(t *testing.T) {
	m := serverModel(t)
	const fetch = "fetch web page"
	if got := rulePattern(fetch, "http://localhost:3000/a"); got != "localhost:3000" {
		t.Errorf("saved as %q", got)
	}
	if got := rulePattern(fetch, "https://www.example.com:443/a"); got != "example.com" {
		t.Errorf("saved as %q", got)
	}
	for _, c := range []struct {
		action, saved, address, want string
	}{
		{"allow", "localhost:3000", "http://localhost:3000/b", "allow"},
		{"allow", "localhost:3000", "http://localhost:9200/", ""},
		{"allow", "localhost", "http://localhost:9200/", "allow"},
		{"deny", "example.com", "https://a.example.com:8443/", "deny"},
		{"allow", "example.com", "https://notexample.com/", ""},
	} {
		m.sessionRules = []approvalRule{{Tool: "web", Pattern: c.saved, Action: c.action}}
		if got, _ := m.checkRule(fetch, c.address); got != c.want {
			t.Errorf("%s %s, then %s: %q, want %q", c.action, c.saved, c.address, got, c.want)
		}
	}
}

// Removing Mr. Code also ends the schedules that would start it.
func TestUninstallEndsTheSchedules(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a script for sh")
	}
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	files := map[string]bool{
		"Library/LaunchAgents/ae.cultureyes.mrcode.0a1b2c3d.plist": false, "Library/LaunchAgents/com.other.app.plist": true,
		".config/systemd/user/mrcode-0a1b2c3d.timer": false, ".config/systemd/user/mrcode-0a1b2c3d.service": false, ".config/systemd/user/other.timer": true,
		"bin/mrcode": false,
	}
	for rel := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(home, rel)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, rel), nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// Stand-ins, so the test never speaks to the real system.
	fake := t.TempDir()
	for _, name := range []string{"launchctl", "systemctl"} {
		if err := os.WriteFile(filepath.Join(fake, name), []byte("#!/bin/sh\necho \"$@\" >> "+filepath.Join(fake, "asked")+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("sh", filepath.Join("..", "..", "scripts", "uninstall.sh"))
	cmd.Env = []string{"HOME=" + home, "PATH=" + fake + ":/usr/bin:/bin", "MRCODE_INSTALL_DIR=" + bin}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for rel, stays := range files {
		if _, err := os.Stat(filepath.Join(home, rel)); (err == nil) != stays {
			t.Errorf("%s: there %t, want %t", rel, err == nil, stays)
		}
	}
	if asked, _ := os.ReadFile(filepath.Join(fake, "asked")); !strings.Contains(string(asked), "ae.cultureyes.mrcode.0a1b2c3d") || !strings.Contains(string(asked), "mrcode-0a1b2c3d.timer") {
		t.Errorf("the system was asked: %s", asked)
	}
}

// A choice that could not be saved says so, and never says it is kept.
func TestAChoiceThatCouldNotBeSavedSaysSo(t *testing.T) {
	ownSettings(t)
	m := testModel()
	m.stateDir = t.TempDir()
	m.handleAuto([]string{"/permissions", "edits"})
	if said := m.blocks[len(m.blocks)-1].body; strings.Contains(said, "could not be saved") {
		t.Fatalf("saved, and says it was not: %s", said)
	}
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	// A file where the folder should be: nothing can be written there.
	_ = os.RemoveAll(filepath.Join(config, "mrcode"))
	_ = os.MkdirAll(config, 0700)
	if err := os.WriteFile(filepath.Join(config, "mrcode"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	defer m.setAlerts(alertMode)
	for name, choose := range map[string]func(){
		"level":  func() { m.handleAuto([]string{"/permissions", "ask"}) },
		"mouse":  func() { m.handleMouse("/mouse off") },
		"alerts": func() { m.setAlerts(alertMode) },
	} {
		choose()
		if said := m.blocks[len(m.blocks)-1].body; !strings.Contains(said, "could not be saved") {
			t.Errorf("%s: %s", name, said)
		}
	}
}

// Two windows that change one list at the same moment both keep their change,
// and a chat whose file is damaged is kept whole beside it.
func TestTwoWindowsKeepBothChanges(t *testing.T) {
	m := serverModel(t)
	var wait sync.WaitGroup
	for i := range 6 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if err := m.addRule("run command", fmt.Sprintf("make part%d", i), "allow", true); err != nil {
				t.Error(err)
			}
		}()
	}
	wait.Wait()
	if got := len(m.loadRules()); got != 6 {
		t.Fatalf("%d rules of 6 are left", got)
	}

	m.stateDir = t.TempDir()
	path := filepath.Join(m.stateDir, "session-20260101T000000.000000000-1.json")
	whole := `[{"role":"user","content":"first"},{"role":"assistant","content":"yes"},{"role":"user","cont`
	if err := os.WriteFile(path, []byte(whole), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.resume(); err != nil {
		t.Fatal(err)
	}
	copies, _ := filepath.Glob(path + ".damaged-*")
	if len(copies) != 1 || !strings.Contains(blockText(*m), "breaks off after 2 messages") {
		t.Fatalf("a damaged chat was not kept: %v %s", copies, blockText(*m))
	}
	if data, _ := os.ReadFile(copies[0]); string(data) != whole {
		t.Fatal("the copy is not whole")
	}
}
