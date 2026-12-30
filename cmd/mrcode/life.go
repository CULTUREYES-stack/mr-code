package main

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func (m *model) doctorReport() string {
	var checks, mend []string
	home, _ := os.UserHomeDir()
	configDir, _ := os.UserConfigDir()
	checks = append(checks, fmt.Sprintf("Home: %s", home))
	checks = append(checks, fmt.Sprintf("Config: %s", filepath.Join(configDir, "mrcode")))
	if m.root != "" {
		if info, err := os.Stat(m.root); err == nil && info.IsDir() {
			checks = append(checks, fmt.Sprintf("Workspace: %s (writable: %v)", m.root, isWritable(m.root)))
			if !isWritable(m.root) {
				mend = append(mend, "Nothing can be written in "+m.root+". Give your account the right to write there.")
			}
		} else {
			mend = append(mend, "The project folder is not there: "+m.root+". Open another with /project.")
		}
	}
	switch {
	case m.baseURL == "":
		checks = append(checks, "Provider: not connected")
		mend = append(mend, "No model is connected. /connect, then /model.")
	case m.modelName == "":
		checks = append(checks, "Provider: "+m.baseURL+" · no model chosen")
		mend = append(mend, "No model is chosen. /model.")
	default:
		state := m.apiStatus
		if m.client == nil {
			state = "not tried here"
		}
		checks = append(checks, fmt.Sprintf("Provider: %s · model %s · %s", m.baseURL, m.modelName, state))
		if strings.Contains(state, "failed") {
			mend = append(mend, "The provider refused or did not answer: "+state+".")
		}
	}
	if term := os.Getenv("TERM_PROGRAM"); term != "" {
		checks = append(checks, "Terminal: "+term)
	}
	// What a command gets here now, tried, not what is installed.
	switch mode := tools.HeldHere(); {
	case m.permissionMode == "trusted" && !m.keepsSandbox() && mode != tools.SandboxNone:
		checks = append(checks, "Sandbox: works here, and is not used: at trusted, commands run with your full account")
	case mode == tools.SandboxSeatbelt:
		checks = append(checks, "Sandbox: on — writes limited to the project, temp folders and build caches, network closed until a card opens it")
	case mode == tools.SandboxBubblewrap:
		checks = append(checks, "Sandbox: on — project writable, the rest read-only, network closed until a card opens it")
	case mode == tools.SandboxWindows:
		checks = append(checks, "Sandbox: on — writes limited to the project, a temp folder and build caches, keys unreadable, network closed until a card opens it")
	case mode == tools.SandboxOpenNet:
		checks = append(checks, "Sandbox: on — writes limited to the project, a temp folder and build caches, keys unreadable; this Windows cannot close the network")
	case os.Getenv("MRCODE_SANDBOX") == "off":
		checks = append(checks, "Sandbox: off (MRCODE_SANDBOX=off) — commands run with your full account")
	case runtime.GOOS == "darwin":
		checks = append(checks, "Sandbox: none — sandbox-exec not found; commands run with your full account")
	case runtime.GOOS == "linux":
		checks = append(checks, "Sandbox: none — bubblewrap (bwrap) is not installed, or this system refuses it; commands run with your full account")
		mend = append(mend, "Commands are not locked inside the project. Install bubblewrap, or start with --sandbox-image=IMAGE.")
	default:
		checks = append(checks, "Sandbox: none built into this system — start with --sandbox-image=IMAGE to run commands in a Docker container")
		mend = append(mend, "Commands are not locked inside the project. Read each before your yes, or start with --sandbox-image=IMAGE.")
	}
	if git, err := exec.LookPath("git"); err == nil {
		checks = append(checks, "Git: "+git)
	} else {
		checks = append(checks, "Git: not found")
		mend = append(mend, "Git is not installed. /undo and what changed need it.")
	}
	var langs, missing []string
	for _, srv := range []struct{ name, label string }{
		{"gopls", "Go"}, {"pyright-langserver", "Python"}, {"typescript-language-server", "TypeScript/JS"}, {"rust-analyzer", "Rust"},
	} {
		if _, err := exec.LookPath(srv.name); err == nil {
			langs = append(langs, srv.label)
		} else {
			missing = append(missing, srv.name)
		}
	}
	checks = append(checks, "Code navigation: "+cmp.Or(strings.Join(langs, ", "), "none"))
	if len(missing) > 0 {
		checks = append(checks, "Optional, not installed: "+strings.Join(missing, ", "))
	}
	checks = append(checks, fmt.Sprintf("Mr. Code %s on %s/%s", version, runtime.GOOS, runtime.GOARCH))
	checks = append(checks, "\nInstructions\n"+m.instructionReport())
	if !m.launch && !m.projectTrusted && m.root != "" && len(tools.RulesFiles(m.root)) > 0 {
		mend = append(mend, "This project's own rules are not in use. /trust.")
	}
	if entries, err := os.ReadDir(m.stateDir); err == nil {
		count, bytes := 0, int64(0)
		for _, entry := range entries {
			if entry.Type().IsRegular() && strings.HasPrefix(entry.Name(), "session-") && filepath.Ext(entry.Name()) == ".json" {
				if info, err := entry.Info(); err == nil {
					count++
					bytes += info.Size()
				}
			}
		}
		checks = append(checks, fmt.Sprintf("Saved chats: %d · %s · review with /sessions", count, humanSize(bytes)))
	}
	if m.project != nil && !m.launch {
		steps, size := m.project.CheckpointUsage()
		checks = append(checks, fmt.Sprintf("Undo history: %d steps · %s · kept %d days (/settings checkpoint_days) · clear it from /rewind", steps, humanSize(size), tools.Limits.CheckpointDays))
	}
	left := m.leftovers()
	checks = append(checks, "\n"+leftoverReport(left))
	if remove, size := removable(left); len(remove) > 0 {
		mend = append(mend, fmt.Sprintf("Leftovers take %s. /doctor clean.", humanSize(size)))
	}
	first := "Nothing needs mending."
	if len(mend) > 0 {
		first = "To mend\n- " + strings.Join(mend, "\n- ")
	}
	return first + "\n\n" + strings.Join(checks, "\n")
}

func isWritable(path string) bool {
	f, err := os.OpenFile(filepath.Join(path, ".mrcode-test"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(filepath.Join(path, ".mrcode-test"))
	return true
}

func uninstall(dryRun, purge bool) error {
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	target, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return err
	}
	configDir, err := os.UserConfigDir()
	if err != nil && purge {
		return err
	}
	if manager := packageManager(target); manager != "" {
		by := "brew uninstall mrcode"
		if strings.HasPrefix(manager, "npm") {
			by = "npm uninstall -g mrcode"
		}
		return errors.New("Mr. Code was installed with a package manager; remove it with: " + by)
	}
	return removeProgram(target, filepath.Join(configDir, "mrcode"), dryRun, purge)
}

// removeProgram ends the schedules, which would start a program that is gone,
// and removes it.
func removeProgram(target, dataDir string, dryRun, purge bool) error {
	schedules := loadSchedules()
	if dryRun {
		fmt.Printf("Would remove %s\n", target)
		if len(schedules) > 0 {
			fmt.Printf("Would end %s\n", tasksWordAs(len(schedules), "schedule"))
		}
		if purge {
			fmt.Printf("Would remove settings and sessions at %s\n", dataDir)
		} else {
			fmt.Println("Settings and sessions would be kept.")
		}
		return nil
	}
	for _, s := range schedules {
		fmt.Printf("Ended the schedule %s: %s%s\n", s.ID, s.Task, endSchedule(s))
	}
	if len(schedules) > 0 && !purge {
		if err := changeSchedules(func([]schedule) []schedule { return nil }); err != nil {
			fmt.Println("The list of schedules was not saved: " + err.Error())
		}
	}
	if err := os.Remove(target); err != nil {
		// Windows keeps a running program but lets it move aside.
		aside := target + ".old"
		if runtime.GOOS != "windows" || os.Rename(target, aside) != nil {
			return err
		}
		fmt.Println("Windows keeps the running program until it ends; delete " + aside + " after that.")
	}
	if purge {
		if err := os.RemoveAll(dataDir); err != nil {
			return fmt.Errorf("binary removed, settings and sessions could not be removed: %w", err)
		}
	}
	fmt.Printf("Uninstalled %s\n", target)
	if dir := mrcodeHome(); dir != "" {
		if _, err := os.Stat(dir); err == nil {
			fmt.Println("Kept: " + dir + ", with your servers, skills and plugins, and the keys in this computer's credential store.")
		}
	}
	return nil
}

// leftover is something Mr. Code left behind that nothing uses any more.
type leftover struct {
	what, path string
	size       int64
	// kept holds the owner's work, so it is only named, never removed.
	kept bool
	// unused says again, just before removal, that nothing uses it.
	unused func() bool
}

// leftovers finds what /doctor offers to clean: boxes that hold nothing,
// outputs older than a week, pieces of deleted chats and verify runs that did
// not finish. The saved work of a project whose folder is not there now (moved,
// renamed, on a drive that is not connected) is named as kept.
func (m *model) leftovers() []leftover {
	var found []leftover
	list := func(item leftover) {
		if item.size = folderSize(item.path); item.size >= 0 {
			found = append(found, item)
		}
	}
	add := func(what, path string, unused func() bool) {
		list(leftover{what: what, path: path, unused: unused})
	}
	always := func() bool { return true }
	addBox := func(what, box string) {
		list(leftover{what: what, path: box, kept: boxHoldsWork(box), unused: func() bool { return !boxHoldsWork(box) }})
	}
	config, _ := os.UserConfigDir()
	home, _ := os.UserHomeDir()
	boxes := filepath.Join(config, "mrcode", "projects")
	if home != "" {
		old := filepath.Join(boxes, fmt.Sprintf("%x", sha256.Sum256([]byte(home))))
		addBox("Saved state for the home folder, which is a launch place, not a project", old)
		add("Mr. Code files inside the home folder", filepath.Join(home, ".mrcode", "artifacts"), always)
		list(leftover{what: "Plans inside the home folder", path: filepath.Join(home, ".mrcode", "sot"), kept: true})
	}
	entries, _ := os.ReadDir(boxes)
	for _, entry := range entries {
		box := filepath.Join(boxes, entry.Name())
		if !entry.IsDir() || box == m.stateDir || (home != "" && entry.Name() == fmt.Sprintf("%x", sha256.Sum256([]byte(home)))) {
			continue
		}
		if folder, err := os.ReadFile(filepath.Join(box, "folder")); err == nil {
			if _, err := os.Stat(string(folder)); errors.Is(err, os.ErrNotExist) {
				addBox("Saved state for "+string(folder)+", which no longer exists there", box)
			}
			continue
		}
		// A box touched today may belong to a window open right now.
		if info, err := os.Stat(box); err == nil && time.Since(info.ModTime()) > 24*time.Hour && !boxHoldsWork(box) {
			addBox("Saved state with no chat, plan or settings in it", box)
		}
	}
	if m.stateDir != "" {
		files, _ := os.ReadDir(m.stateDir)
		for _, file := range files {
			name := file.Name()
			for _, suffix := range append([]string{".json.lock"}, chatPieces...) {
				if strings.HasPrefix(name, "session-") && strings.HasSuffix(name, suffix) {
					chat := filepath.Join(m.stateDir, strings.TrimSuffix(name, suffix)+".json")
					deleted := func() bool {
						_, err := os.Stat(chat)
						return errors.Is(err, os.ErrNotExist)
					}
					if deleted() {
						add("Piece of a deleted chat", filepath.Join(m.stateDir, name), deleted)
					}
				}
			}
		}
	}
	if m.stateDir != "" {
		list(leftover{what: "Data set aside when approved data was put back", path: m.dataAside(), kept: true})
	}
	if m.root != "" && m.stateDir != "" && !homeRoot(m.root) {
		for _, folder := range []string{filepath.Join(m.stateDir, "artifacts"), filepath.Join(m.root, ".mrcode", "artifacts")} {
			outputs, _ := os.ReadDir(folder)
			for _, file := range outputs {
				if info, err := file.Info(); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > 7*24*time.Hour {
					add("Saved command output older than a week", filepath.Join(folder, file.Name()), always)
				}
			}
		}
	}
	runs, _ := os.ReadDir(filepath.Join(config, "mrcode", "verify"))
	for _, run := range runs {
		add("Files of a verify run from an earlier version", filepath.Join(config, "mrcode", "verify", run.Name()), always)
	}
	return found
}

// boxHoldsWork reports whether a project box keeps anything the owner made:
// a chat, a plan, rules, servers or settings. Logs and locks do not count.
func boxHoldsWork(box string) bool {
	files, err := os.ReadDir(box)
	if err != nil {
		return true
	}
	for _, file := range files {
		switch name := file.Name(); {
		case name == "folder", name == "mrcode.log", name == "mrcode.log.1", name == "job.lock", name == "verified", strings.HasSuffix(name, ".lock"), strings.HasPrefix(name, ".save-"):
		default:
			return true
		}
	}
	return false
}

// folderSize is the size of a file or folder, or -1 when it is not there.
func folderSize(path string) int64 {
	info, err := os.Lstat(path)
	if err != nil {
		return -1
	}
	if !info.IsDir() {
		return info.Size()
	}
	var size int64
	_ = filepath.WalkDir(path, func(_ string, entry os.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			if info, err := entry.Info(); err == nil {
				size += info.Size()
			}
		}
		return nil
	})
	return size
}

func leftoverReport(found []leftover) string {
	remove, size := removable(found)
	text := "Leftovers: none"
	line := func(item leftover) string {
		return fmt.Sprintf("\n- %s · %s · %s", item.what, item.path, humanSize(item.size))
	}
	if len(remove) > 0 {
		text = fmt.Sprintf("Leftovers: %d · %s", len(remove), humanSize(size))
		for _, item := range remove {
			text += line(item)
		}
		text += "\n/doctor clean removes exactly these."
	}
	if len(remove) < len(found) {
		text += "\nKept, never removed by /doctor clean:"
		for _, item := range found {
			if item.kept {
				text += line(item)
			}
		}
	}
	return text
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}

// removable are the leftovers that hold none of the owner's work.
func removable(found []leftover) ([]leftover, int64) {
	var remove []leftover
	var size int64
	for _, item := range found {
		if !item.kept {
			remove = append(remove, item)
			size += item.size
		}
	}
	return remove, size
}

// cleanLeftovers removes what leftovers finds now, so nothing that appeared
// or changed since the report is removed by surprise.
func (m *model) cleanLeftovers() string {
	return removeLeftovers(m.leftovers())
}

// removeLeftovers removes the ones still unused now, and counts those.
func removeLeftovers(found []leftover) string {
	remove, _ := removable(found)
	if len(remove) == 0 {
		return "Nothing to clean."
	}
	var freed int64
	var failed []string
	removed := 0
	for _, item := range remove {
		if !item.unused() || folderSize(item.path) < 0 {
			continue
		}
		if err := os.RemoveAll(item.path); err != nil {
			failed = append(failed, item.path+": "+err.Error())
			continue
		}
		removed++
		freed += item.size
	}
	text := fmt.Sprintf("Removed %d %s · %s freed.", removed, plural(removed, "leftover"), humanSize(freed))
	if len(failed) > 0 {
		text += "\nCould not remove:\n" + strings.Join(failed, "\n")
	}
	return text
}
