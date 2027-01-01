package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Times are read as the owner says them.
func TestScheduleTimes(t *testing.T) {
	for text, want := range map[string]string{"daily 09:30 run tests": "daily 09:30", "weekdays 7:05 x": "weekdays 07:05", "weekly Monday 18:00 x": "weekly mon 18:00", "hourly check": "hourly"} {
		w, rest, err := parseWhen(text)
		if err != nil || w.String() != want || rest == "" {
			t.Fatalf("%q: %v %q %v", text, w, rest, err)
		}
	}
	for _, text := range []string{"", "daily", "daily 25:00 x", "weekly 09:00 x", "tomorrow 09:00 x"} {
		if _, _, err := parseWhen(text); err == nil {
			t.Fatalf("%q was taken", text)
		}
	}
}

// Each system gets one small entry that starts mrcode with the schedule's id
// and PATH, and never a key.
func TestScheduleEntriesForEachSystem(t *testing.T) {
	defer func(f func() bool) { systemdHere = f }(systemdHere)
	systemdHere = func() bool { return true }
	s := schedule{ID: "ab12cd34", Root: "/work/shop", Task: "run the tests"}
	w, _, _ := parseWhen("weekdays 09:00 x")
	mac, err := entryFor("darwin", "/home/o", s, w, "/opt/homebrew/bin/mrcode", "/usr/bin:/bin", "/logs/ab.log")
	plist := mac.files[filepath.Join("/home/o", "Library", "LaunchAgents", "ae.cultureyes.mrcode.ab12cd34.plist")]
	if err != nil || !strings.Contains(plist, "<string>/opt/homebrew/bin/mrcode</string><string>--scheduled</string><string>ab12cd34</string>") ||
		strings.Count(plist, "<key>Weekday</key>") != 5 || !strings.Contains(plist, "/usr/bin:/bin") || mac.register[0][0] != "launchctl" {
		t.Fatalf("mac: %v\n%s", err, plist)
	}
	linux, err := entryFor("linux", "/home/o", s, w, "/usr/local/bin/mrcode", "/usr/bin", "/logs/ab.log")
	units := filepath.Join("/home/o", ".config", "systemd", "user")
	timer := linux.files[filepath.Join(units, "mrcode-ab12cd34.timer")]
	service := linux.files[filepath.Join(units, "mrcode-ab12cd34.service")]
	if err != nil || !strings.Contains(timer, "OnCalendar=Mon..Fri *-*-* 09:00:00") || !strings.Contains(service, `ExecStart="/usr/local/bin/mrcode" --scheduled ab12cd34`) {
		t.Fatalf("linux: %v\n%s\n%s", err, service, timer)
	}
	windows, err := entryFor("windows", `C:\Users\o`, s, w, `C:\mrcode\mrcode.exe`, "", "")
	if err != nil || !strings.Contains(strings.Join(windows.register[0], " "), `/SC WEEKLY /D MON,TUE,WED,THU,FRI /ST 09:00`) || len(windows.files) != 0 {
		t.Fatalf("windows: %v %v", err, windows.register)
	}
	for _, text := range []string{plist, timer, service, strings.Join(windows.register[0], " ")} {
		if upper := strings.ToUpper(text); strings.Contains(upper, "_KEY") || strings.Contains(upper, "TOKEN") || strings.Contains(upper, "SECRET") {
			t.Fatal("a key went into a scheduler entry")
		}
	}
}

// /schedule adds a schedule and its entry, lists it, and removes both; the
// system's scheduler is never reached in a test.
func TestScheduleAddAndRemove(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("no scheduler here")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("USERPROFILE", home)
	defer func(f func([]string) error, g func() bool) { runScheduler, systemdHere = f, g }(runScheduler, systemdHere)
	var ran []string
	runScheduler = func(args []string) error { ran = append(ran, strings.Join(args, " ")); return nil }
	systemdHere = func() bool { return true }
	m := testModel()
	m.root = t.TempDir()
	m.handleSchedule("/schedule add daily 08:00 run the tests and tell me what fails")
	list := loadSchedules()
	if len(list) != 1 || list[0].Task != "run the tests and tell me what fails" || list[0].Root != m.root || len(ran) == 0 {
		t.Fatalf("list %v ran %v: %s", list, ran, m.blocks[len(m.blocks)-1].body)
	}
	root, task, trusted, err := scheduledRun(list[0].ID)
	if err != nil || root != m.root || task != list[0].Task || trusted {
		t.Fatalf("run: %q %q %v %v", root, task, trusted, err)
	}
	m.handleSchedule("/schedule")
	if body := m.blocks[len(m.blocks)-1].body; !strings.Contains(body, list[0].ID) || !strings.Contains(body, "not run yet") {
		t.Fatalf("not listed: %s", body)
	}
	_ = os.MkdirAll(filepath.Dir(scheduleLog(list[0].ID)), 0o700)
	_ = os.WriteFile(scheduleLog(list[0].ID), []byte("\n=== 2026-12-19T08:00:00+04:00 · run the tests\nAll 12 tests pass.\n"), 0o600)
	m.handleSchedule("/schedule")
	if body := m.blocks[len(m.blocks)-1].body; !strings.Contains(body, "last run Dec 19 08:00: All 12 tests pass.") {
		t.Fatalf("last run not shown: %s", body)
	}
	ran = nil
	m.handleSchedule("/schedule remove " + list[0].ID)
	if len(loadSchedules()) != 0 || len(ran) == 0 {
		t.Fatalf("not removed: ran %v", ran)
	}
	if runtime.GOOS == "darwin" {
		if entries, _ := os.ReadDir(filepath.Join(home, "Library", "LaunchAgents")); len(entries) != 0 {
			t.Fatal("the entry file stayed")
		}
	}
}

// The real program, started as the system's scheduler starts it, runs the
// task in its project, writes its own log, keeps the run as a chat there,
// and holds a step that would ask, naming it.
func TestAScheduledRunRunsAndHolds(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	keep := loadSchedules()
	t.Cleanup(func() { _ = saveSchedules(keep) })
	if err := saveSchedules(append(keep, schedule{ID: "e2e00001", Root: root, When: "daily 09:00", Task: "say hello"})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(scheduleLog("e2e00001")) })
	model := localModel(t, func(int, string) []frame { return saysText("Hello from the schedule.") })
	out := runProgram(t, t.TempDir(), model, nil, "--scheduled", "e2e00001")
	log, _ := os.ReadFile(scheduleLog("e2e00001"))
	if out.code != 0 || !strings.Contains(string(log), "· say hello") || !strings.Contains(string(log), "Hello from the schedule.") {
		t.Fatalf("run: %+v\nlog: %s", out, log)
	}
	box, _ := sessionDir(root)
	if chats, _ := filepath.Glob(filepath.Join(box, "session-*.json")); len(chats) == 0 {
		t.Fatal("the run left no chat in its project")
	}
	if !strings.Contains(lastRun("e2e00001"), "Hello from the schedule.") {
		t.Fatalf("last run: %s", lastRun("e2e00001"))
	}
	// Changes happen in an approved plan; a step there that would ask is
	// held and named, and nothing is changed.
	_, planned := projectWithPlan(t, "- [ ] **1** Make a file\n  touches: a.txt\n  scope: one file\n  check: git hash-object a.txt\n")
	if err := saveSchedules(append(loadSchedules(), schedule{ID: "e2e00002", Root: planned, When: "daily 02:00", Task: "continue"})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(scheduleLog("e2e00002")) })
	model = localModel(t, func(n int, _ string) []frame {
		switch n {
		case 1:
			return callsTool("s", "start_work", frame{})
		case 2:
			return callsTool("w", "write_file", frame{"path": "a.txt", "content": "made"})
		}
		return saysText("Done.")
	})
	out = runProgram(t, t.TempDir(), model, nil, "--scheduled", "e2e00002")
	log, _ = os.ReadFile(scheduleLog("e2e00002"))
	if out.code != 2 || !strings.Contains(string(log), "needed your approval") {
		t.Fatalf("held: %+v\nlog: %s", out, log)
	}
	if _, err := os.Stat(filepath.Join(planned, "a.txt")); err == nil {
		t.Fatal("a step that asks ran with no one there")
	}
	out = runProgram(t, t.TempDir(), model, nil, "--scheduled", "gone0000")
	if out.code == 0 || !strings.Contains(out.stderr, "no schedule gone0000") {
		t.Fatalf("a removed schedule: %+v", out)
	}
}

// The path the system's scheduler keeps is one that lasts through an update.
func TestAScheduleKeepsThePathThatLasts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses links")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if got := stableBinary(); got != self {
		t.Errorf("not on PATH: %s", got)
	}
	link := filepath.Join(bin, "mrcode")
	if err := os.Symlink(self, link); err != nil {
		t.Fatal(err)
	}
	if got := stableBinary(); got != link {
		t.Errorf("the link on PATH: %s", got)
	}
}

// Unattended runs do not inherit a project's saved trusted level: a headless
// run and a schedule stay at most auto, and stop at a step that would ask,
// unless trusted was asked for with --trusted or the word trusted at
// /schedule add. A window stays at the saved level.
func TestUnattendedRunsDoNotInheritTrusted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("writes a file with sh syntax")
	}
	for _, c := range []struct {
		saved             string
		asked, unattended bool
		want              string
	}{
		{"trusted", false, false, "trusted"},
		{"trusted", false, true, "auto"},
		{"trusted", true, true, "trusted"},
		{"auto", false, true, "auto"},
		{"edits", false, true, "edits"},
		{"", false, true, ""},
	} {
		if got := launchLevel(c.saved, c.asked, c.unattended); got != c.want {
			t.Errorf("launchLevel(%q, asked=%v, unattended=%v) = %q, want %q", c.saved, c.asked, c.unattended, got, c.want)
		}
	}
	const plan = "- [ ] **1** Make a file\n  touches: a.txt\n  scope: one file\n  check: git hash-object a.txt\n"
	reply := func(n int, _ string) []frame {
		switch n {
		case 1:
			return callsTool("s", "start_work", frame{})
		case 2:
			return callsTool("c", "run_command", frame{"command": "echo made > a.txt", "outside_sandbox": true, "reason": "The plan needs this command outside the sandbox."})
		case 4:
			return triesFile()
		}
		return saysText("Done.")
	}
	_, root := projectWithPlan(t, plan)
	box, err := sessionDir(root)
	if err != nil {
		t.Fatal(err)
	}
	markFolder(box, root)
	if err := writeState(filepath.Join(box, "permission"), []byte("trusted"), false); err != nil {
		t.Fatal(err)
	}
	out := runProgram(t, root, localModel(t, reply), nil, "run", "continue the work")
	if out.code != 2 || !strings.Contains(out.stderr, "needed your approval") {
		t.Fatalf("headless without --trusted: %+v", out)
	}
	if _, err := os.Stat(filepath.Join(root, "a.txt")); err == nil {
		t.Fatal("a command outside the sandbox ran at the capped auto level")
	}
	out = runProgram(t, root, localModel(t, reply), nil, "run", "--trusted", "continue the work")
	if data, err := os.ReadFile(filepath.Join(root, "a.txt")); out.code != 0 || err != nil || string(data) != "made\n" {
		t.Fatalf("headless with --trusted: %+v %q %v", out, data, err)
	}

	_, scheduledRoot := projectWithPlan(t, plan)
	sbox, err := sessionDir(scheduledRoot)
	if err != nil {
		t.Fatal(err)
	}
	markFolder(sbox, scheduledRoot)
	if err := writeState(filepath.Join(sbox, "permission"), []byte("trusted"), false); err != nil {
		t.Fatal(err)
	}
	keep := loadSchedules()
	t.Cleanup(func() { _ = saveSchedules(keep) })
	_ = os.Remove(scheduleLog("e2e55001"))
	_ = os.Remove(scheduleLog("e2e55002"))
	t.Cleanup(func() {
		_ = os.Remove(scheduleLog("e2e55001"))
		_ = os.Remove(scheduleLog("e2e55002"))
	})
	if err := saveSchedules(append(keep,
		schedule{ID: "e2e55001", Root: scheduledRoot, When: "daily 09:00", Task: "continue the work"},
		schedule{ID: "e2e55002", Root: scheduledRoot, When: "daily 09:00", Task: "continue the work", Trusted: true},
	)); err != nil {
		t.Fatal(err)
	}
	out = runProgram(t, t.TempDir(), localModel(t, reply), nil, "--scheduled", "e2e55001")
	log, _ := os.ReadFile(scheduleLog("e2e55001"))
	if out.code != 2 || !strings.Contains(string(log), "needed your approval") {
		t.Fatalf("schedule without trusted: %+v\nlog: %s", out, log)
	}
	if _, err := os.Stat(filepath.Join(scheduledRoot, "a.txt")); err == nil {
		t.Fatal("a command outside the sandbox ran in a schedule at the capped auto level")
	}
	out = runProgram(t, t.TempDir(), localModel(t, reply), nil, "--scheduled", "e2e55002")
	if data, err := os.ReadFile(filepath.Join(scheduledRoot, "a.txt")); out.code != 0 || err != nil || string(data) != "made\n" {
		t.Fatalf("schedule with trusted: %+v %q %v", out, data, err)
	}
}

// A schedule says trusted in its confirmation and in the list only when the
// owner wrote the word before the time.
func TestAScheduleTrustedOptInIsShown(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("no scheduler here")
	}
	ownSettings(t)
	defer func(f func([]string) error, g func() bool) { runScheduler, systemdHere = f, g }(runScheduler, systemdHere)
	runScheduler = func([]string) error { return nil }
	systemdHere = func() bool { return true }
	m := testModel()
	m.root = t.TempDir()
	m.handleSchedule("/schedule add trusted daily 09:00 continue")
	list := loadSchedules()
	if len(list) != 1 || !list[0].Trusted || list[0].Task != "continue" {
		t.Fatalf("line %v: %s", list, m.blocks[len(m.blocks)-1].body)
	}
	if body := m.blocks[len(m.blocks)-1].body; !strings.Contains(body, "trusted") || !strings.Contains(body, "whole account") {
		t.Fatalf("the confirmation does not say trusted: %s", body)
	}
	m.handleSchedule("/schedule add daily 08:00 say hello")
	list = loadSchedules()
	if len(list) != 2 || list[1].Trusted || list[1].Task != "say hello" {
		t.Fatalf("line %v", list)
	}
	if body := m.blocks[len(m.blocks)-1].body; strings.Contains(body, "whole account") {
		t.Fatalf("a plain schedule says trusted: %s", body)
	}
	m.handleSchedule("/schedule")
	body := m.blocks[len(m.blocks)-1].body
	lines := map[string]string{}
	for _, line := range strings.Split(body, "\n") {
		for _, s := range list {
			if strings.HasPrefix(line, s.ID+" · ") {
				lines[s.ID] = line
			}
		}
	}
	if !strings.Contains(lines[list[0].ID], "trusted") || !strings.Contains(lines[list[1].ID], list[1].When) || strings.Contains(lines[list[1].ID], "trusted") {
		t.Fatalf("the list hides or repeats the level: %s", body)
	}
}
