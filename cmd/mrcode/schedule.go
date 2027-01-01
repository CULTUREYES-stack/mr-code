package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// schedule is a task Mr. Code runs at set times, also while no window is
// open. Mr. Code's own list is the truth; the system's scheduler holds one
// small entry per schedule that only starts mrcode with its id.
type schedule struct {
	ID      string    `json:"id"`
	Root    string    `json:"root"`
	When    string    `json:"when"`
	Task    string    `json:"task"`
	Trusted bool      `json:"trusted,omitempty"`
	Added   time.Time `json:"added"`
}

// when is a schedule's time: daily, weekdays or weekly at a time, or hourly.
type when struct {
	kind         string
	day          int // 0 is Sunday, for weekly
	hour, minute int
}

var weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

func schedulesPath() string { return filepath.Join(filepath.Dir(settingsPath()), "schedules.json") }

func loadSchedules() []schedule {
	var list []schedule
	if data, err := os.ReadFile(schedulesPath()); err == nil {
		_ = json.Unmarshal(data, &list)
	}
	return list
}

// changeSchedules changes the list as it is on disk now, one window at a time.
func changeSchedules(with func([]schedule) []schedule) error {
	release, err := holdFile(schedulesPath())
	if err != nil {
		return err
	}
	defer release()
	return saveSchedules(with(loadSchedules()))
}

func saveSchedules(list []schedule) error {
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return writeState(schedulesPath(), data, false)
}

// parseWhen reads the time at the start of text and returns the rest.
func parseWhen(text string) (when, string, error) {
	words := strings.Fields(text)
	bad := errors.New("say when as daily 09:00, weekdays 09:00, weekly mon 09:00 or hourly, then the task")
	if len(words) == 0 {
		return when{}, "", bad
	}
	at := func(i int) (int, int, bool) {
		if i >= len(words) {
			return 0, 0, false
		}
		h, m, ok := strings.Cut(words[i], ":")
		hour, err1 := strconv.Atoi(h)
		minute, err2 := strconv.Atoi(m)
		return hour, minute, ok && err1 == nil && err2 == nil && hour >= 0 && hour < 24 && minute >= 0 && minute < 60
	}
	rest := func(i int) string { return strings.Join(words[min(i, len(words)):], " ") }
	switch strings.ToLower(words[0]) {
	case "hourly":
		return when{kind: "hourly"}, rest(1), nil
	case "daily", "weekdays":
		if hour, minute, ok := at(1); ok {
			return when{kind: strings.ToLower(words[0]), hour: hour, minute: minute}, rest(2), nil
		}
	case "weekly":
		if len(words) > 1 {
			for day, name := range weekdays {
				if strings.HasPrefix(strings.ToLower(words[1]), name) {
					if hour, minute, ok := at(2); ok {
						return when{kind: "weekly", day: day, hour: hour, minute: minute}, rest(3), nil
					}
				}
			}
		}
	}
	return when{}, "", bad
}

func (w when) String() string {
	switch w.kind {
	case "hourly":
		return "hourly"
	case "weekly":
		return fmt.Sprintf("weekly %s %02d:%02d", weekdays[w.day], w.hour, w.minute)
	}
	return fmt.Sprintf("%s %02d:%02d", w.kind, w.hour, w.minute)
}

// stableBinary is the mrcode the scheduler starts: the one on PATH when it
// is this program, so an update in place keeps working.
func stableBinary() string {
	self, _ := os.Executable()
	if found, err := exec.LookPath("mrcode"); err == nil {
		a, errA := os.Stat(found)
		b, errB := os.Stat(self)
		if errA == nil && errB == nil && os.SameFile(a, b) {
			if abs, err := filepath.Abs(found); err == nil {
				return abs
			}
		}
	}
	return self
}

// schedulerEntry is the system's entry for a schedule: a file to write, if
// any, and the commands that register and remove it. On macOS and
// Linux PATH goes with it, so
// the run finds the same programs; no key is ever written there.
type schedulerEntry struct {
	files                map[string]string
	register, unregister [][]string
}

// systemdHere says whether this Linux runs systemd user timers; tests set it.
var systemdHere = func() bool { _, err := exec.LookPath("systemctl"); return err == nil }

func entryFor(goos, home string, s schedule, w when, binary, path, logFile string) (schedulerEntry, error) {
	label := "ae.cultureyes.mrcode." + s.ID
	switch goos {
	case "darwin":
		calendar := func(day int) string {
			dict := "<dict>"
			if day >= 0 {
				dict += fmt.Sprintf("<key>Weekday</key><integer>%d</integer>", day)
			}
			if w.kind != "hourly" {
				dict += fmt.Sprintf("<key>Hour</key><integer>%d</integer>", w.hour)
			}
			return dict + fmt.Sprintf("<key>Minute</key><integer>%d</integer></dict>", w.minute)
		}
		times := calendar(-1)
		switch w.kind {
		case "weekly":
			times = calendar(w.day)
		case "weekdays":
			times = "<array>"
			for day := 1; day <= 5; day++ {
				times += calendar(day)
			}
			times += "</array>"
		}
		esc := html.EscapeString
		plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>` + label + `</string>
<key>ProgramArguments</key><array><string>` + esc(binary) + `</string><string>--scheduled</string><string>` + s.ID + `</string></array>
<key>EnvironmentVariables</key><dict><key>PATH</key><string>` + esc(path) + `</string></dict>
<key>StartCalendarInterval</key>` + times + `
<key>StandardOutPath</key><string>` + esc(logFile) + `</string>
<key>StandardErrorPath</key><string>` + esc(logFile) + `</string>
</dict></plist>
`
		file := filepath.Join(home, "Library", "LaunchAgents", label+".plist")
		domain := "gui/" + strconv.Itoa(os.Getuid())
		return schedulerEntry{files: map[string]string{file: plist},
			register:   [][]string{{"launchctl", "bootstrap", domain, file}},
			unregister: [][]string{{"launchctl", "bootout", domain + "/" + label}}}, nil
	case "linux":
		if !systemdHere() {
			return schedulerEntry{}, errors.New("this system has no systemd, which Mr. Code uses to run a schedule while it is closed")
		}
		calendar := fmt.Sprintf("*-*-* %02d:%02d:00", w.hour, w.minute)
		switch w.kind {
		case "hourly":
			calendar = "*-*-* *:00:00"
		case "weekdays":
			calendar = "Mon..Fri " + calendar
		case "weekly":
			calendar = strings.ToUpper(weekdays[w.day][:1]) + weekdays[w.day][1:] + " " + calendar
		}
		quote := strconv.Quote
		unit := "mrcode-" + s.ID
		dir := filepath.Join(home, ".config", "systemd", "user")
		service := "[Unit]\nDescription=Mr. Code schedule " + s.ID + "\n\n[Service]\nType=oneshot\nEnvironment=" + quote("PATH="+path) + "\nExecStart=" + quote(binary) + " --scheduled " + s.ID + "\nStandardOutput=append:" + logFile + "\nStandardError=append:" + logFile + "\n"
		timer := "[Unit]\nDescription=Mr. Code schedule " + s.ID + "\n\n[Timer]\nOnCalendar=" + calendar + "\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n"
		return schedulerEntry{files: map[string]string{filepath.Join(dir, unit+".service"): service, filepath.Join(dir, unit+".timer"): timer},
			register:   [][]string{{"systemctl", "--user", "daemon-reload"}, {"systemctl", "--user", "enable", "--now", unit + ".timer"}},
			unregister: [][]string{{"systemctl", "--user", "disable", "--now", unit + ".timer"}}}, nil
	case "windows":
		args := []string{"schtasks", "/Create", "/F", "/TN", "Mr Code " + s.ID, "/TR", `"` + binary + `" --scheduled ` + s.ID}
		at := fmt.Sprintf("%02d:%02d", w.hour, w.minute)
		switch w.kind {
		case "hourly":
			args = append(args, "/SC", "HOURLY")
		case "daily":
			args = append(args, "/SC", "DAILY", "/ST", at)
		case "weekdays":
			args = append(args, "/SC", "WEEKLY", "/D", "MON,TUE,WED,THU,FRI", "/ST", at)
		case "weekly":
			args = append(args, "/SC", "WEEKLY", "/D", strings.ToUpper(weekdays[w.day]), "/ST", at)
		}
		return schedulerEntry{register: [][]string{args}, unregister: [][]string{{"schtasks", "/Delete", "/F", "/TN", "Mr Code " + s.ID}}}, nil
	}
	return schedulerEntry{}, fmt.Errorf("Mr. Code cannot schedule on %s", goos)
}

// endSchedule takes a schedule off the system and says what stayed.
func endSchedule(s schedule) (left string) {
	w, _, _ := parseWhen(s.When + " x")
	home, _ := os.UserHomeDir()
	entry, err := entryFor(runtime.GOOS, home, s, w, stableBinary(), "", scheduleLog(s.ID))
	if err != nil {
		return ""
	}
	for _, command := range entry.unregister {
		if err := runScheduler(command); err != nil {
			logEvent("schedule", "the system did not take it off", err)
			left = "\nThe system answered: " + err.Error() + ". Check that it no longer runs."
		}
	}
	for file := range entry.files {
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			left = "\nThis file is still there: " + file
		}
	}
	return left
}

// runScheduler runs one of the system scheduler's commands; tests replace it.
var runScheduler = func(args []string) error {
	out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %s", strings.Join(args[:2], " "), strings.TrimSpace(string(out)))
	}
	return nil
}

func scheduleLog(id string) string {
	return filepath.Join(filepath.Dir(settingsPath()), "schedules", id+".log")
}

// handleSchedule is /schedule: list, add or remove this project's schedules.
func (m *model) handleSchedule(text string) {
	args := strings.TrimSpace(strings.TrimPrefix(text, "/schedule"))
	verb, rest, _ := strings.Cut(args, " ")
	list := loadSchedules()
	show := func(title, body string) { m.addBlock("notice", title, body) }
	switch verb {
	case "":
		var lines []string
		for _, s := range list {
			if s.Root == m.root {
				level := ""
				if s.Trusted {
					level = " · trusted"
				}
				lines = append(lines, fmt.Sprintf("%s · %s%s · %s\n  %s", s.ID, s.When, level, s.Task, lastRun(s.ID)))
			}
		}
		if len(lines) == 0 {
			lines = append(lines, "No schedule in this project.")
		}
		show("Schedules", strings.Join(lines, "\n")+"\n\n/schedule add weekdays 09:00 <task> runs a task at set times, also while Mr. Code is closed; /schedule add daily 02:00 continue works on the approved plan. /schedule remove <id> ends one. Each run is a chat of its own in this project, at the saved permission level capped at auto: a run stops at a step that would ask you, and its log names it. Add trusted before the time (/schedule add trusted daily 02:00 continue) to let that schedule run in your whole account, commands outside the sandbox.")
	case "add":
		if m.launch {
			show("Schedules", "Open a project first: a schedule runs in its project.")
			return
		}
		trusted := false
		if word, after, ok := strings.Cut(strings.TrimSpace(rest), " "); ok && strings.EqualFold(word, "trusted") {
			trusted, rest = true, strings.TrimSpace(after)
		}
		w, task, err := parseWhen(rest)
		if err != nil || strings.TrimSpace(task) == "" {
			show("Schedules", "Say when as daily 09:00, weekdays 09:00, weekly mon 09:00 or hourly, then the task: /schedule add daily 02:00 continue")
			return
		}
		id := make([]byte, 4)
		_, _ = rand.Read(id)
		s := schedule{ID: hex.EncodeToString(id), Root: m.root, When: w.String(), Task: task, Trusted: trusted, Added: time.Now()}
		home, _ := os.UserHomeDir()
		entry, err := entryFor(runtime.GOOS, home, s, w, stableBinary(), os.Getenv("PATH"), scheduleLog(s.ID))
		for file, content := range entry.files {
			if err == nil {
				_ = os.MkdirAll(filepath.Dir(file), 0o700)
				err = os.WriteFile(file, []byte(content), 0o600)
			}
		}
		if err == nil {
			_ = os.MkdirAll(filepath.Dir(scheduleLog(s.ID)), 0o700)
			for _, command := range entry.register {
				if err = runScheduler(command); err != nil {
					break
				}
			}
		}
		if err != nil {
			for file := range entry.files {
				_ = os.Remove(file)
			}
			show("Schedules", "Not scheduled: "+err.Error())
			return
		}
		if err := changeSchedules(func(list []schedule) []schedule { return append(list, s) }); err != nil {
			for _, command := range entry.unregister {
				_ = runScheduler(command)
			}
			for file := range entry.files {
				_ = os.Remove(file)
			}
			show("Schedules", "Not saved: "+err.Error())
			return
		}
		where := "at the permission level saved for this project, capped at auto"
		if s.Trusted {
			where = "trusted: every step goes ahead in your whole account, commands outside the sandbox"
		}
		said := fmt.Sprintf("Scheduled %s: %s · %s\nIt runs also while Mr. Code is closed, here, %s. Each run is a chat of its own (/sessions); /schedule shows how the last one ended.", s.ID, s.When, s.Task, where)
		if os.Getenv("MR_CODE_MODEL") != "" || os.Getenv("MR_CODE_API_KEY") != "" || os.Getenv("MR_CODE_BASE_URL") != "" {
			said += "\nYour model is set in this terminal (MR_CODE_…), which a scheduled run does not see: /connect saves one it can use."
		}
		show("Schedules", said)
	case "remove":
		id := strings.TrimSpace(rest)
		for _, s := range list {
			if s.ID != id {
				continue
			}
			left := endSchedule(s)
			if err := changeSchedules(func(list []schedule) []schedule {
				return slices.DeleteFunc(list, func(have schedule) bool { return have.ID == id })
			}); err != nil {
				show("Schedules", "Not removed: "+err.Error())
				return
			}
			show("Schedules", "Removed "+id+": "+s.Task+left)
			return
		}
		// The system may still start one whose line here is gone.
		if scheduleID.MatchString(id) {
			home, _ := os.UserHomeDir()
			w, _, _ := parseWhen("hourly x")
			if entry, err := entryFor(runtime.GOOS, home, schedule{ID: id}, w, stableBinary(), "", scheduleLog(id)); err == nil {
				removed := false
				for _, command := range entry.unregister {
					removed = runScheduler(command) == nil || removed
				}
				for file := range entry.files {
					removed = os.Remove(file) == nil || removed
				}
				if removed {
					show("Schedules", "Removed "+id+" from this computer's own timers; it was not in the list any more.")
					return
				}
			}
		}
		show("Schedules", "No schedule "+id+". /schedule lists them.")
	default:
		show("Schedules", "/schedule lists them; /schedule add daily 09:00 <task>; /schedule remove <id>.")
	}
}

var scheduleID = regexp.MustCompile(`^[0-9a-f]{8}$`)

// lastRun says when a schedule last ran and the last thing it said.
func lastRun(id string) string {
	data, err := os.ReadFile(scheduleLog(id))
	start := strings.LastIndex(string(data), "\n=== ")
	if err != nil || start < 0 {
		return "not run yet"
	}
	lines := strings.Split(strings.TrimSpace(string(data[start:])), "\n")
	when, _, _ := strings.Cut(strings.TrimPrefix(lines[0], "=== "), " · ")
	if at, err := time.Parse(time.RFC3339, when); err == nil {
		when = at.Format("Jan 2 15:04")
	}
	last := "still running, or it said nothing"
	if len(lines) > 1 {
		last = strings.TrimSpace(lines[len(lines)-1])
		if len(last) > 160 {
			last = strings.ToValidUTF8(last[:160], "") + "…"
		}
	}
	return "last run " + when + ": " + last
}

// scheduledRun is what the system starts: the schedule's task, headless, in
// its project, at the saved permission level capped at auto unless the
// schedule asks for trusted.
func scheduledRun(id string) (root, task string, trusted bool, err error) {
	for _, s := range loadSchedules() {
		if s.ID == id {
			return s.Root, s.Task, s.Trusted, nil
		}
	}
	return "", "", false, fmt.Errorf("no schedule %s: it was removed; remove its entry with /schedule remove %s", id, id)
}
