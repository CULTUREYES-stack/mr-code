package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

// commitTasks: each task whose check passes is committed in git with its own
// files. Off until the owner turns it on; kept for every project.
var commitTasks = false

func commitTasksPath() string { return filepath.Join(filepath.Dir(settingsPath()), "commit-tasks") }

func loadCommitTasks() {
	if data, err := os.ReadFile(commitTasksPath()); err == nil {
		commitTasks = strings.TrimSpace(string(data)) == "on"
	}
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func (m *model) commitTasksMenu() {
	set := func(on bool) func(*model) tea.Cmd {
		return func(m *model) tea.Cmd {
			commitTasks = on
			err := writeState(commitTasksPath(), []byte(onOff(on)+"\n"), false)
			m.addBlock("notice", "Commits", "A commit for each proven task: "+onOff(on)+"."+notKept(err))
			return nil
		}
	}
	m.openMenu("A git commit for each task whose check passes", []menuItem{
		{label: "On", detail: "only the task's own files; your other changes stay as they are", current: commitTasks, pick: set(true)},
		{label: "Off", detail: "you commit when you choose", current: !commitTasks, pick: set(false)},
	})
}

// commitTask commits the task's own changed files after its check passed,
// leaving every other change, staged or not, as it was. It says what it did.
func (m *model) commitTask(ctx context.Context, plan spec.Spec, task spec.Task, reopened bool) string {
	if !commitTasks || m.project == nil || m.launch {
		return ""
	}
	git := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = m.root
		cmd.Env = tools.CommandEnv(os.Environ())
		tools.ProtectGit(ctx, m.project, m.root, cmd)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		tools.Detach(cmd)
		err := cmd.Run()
		return out.String(), err
	}
	status, err := git("status", "--porcelain", "-z", "--untracked-files=all")
	if err != nil {
		return "\nNot committed: " + gitSaid(status)
	}
	// Git names files from the repository's folder, the plan from the project's.
	folder, _ := git("rev-parse", "--show-prefix")
	folder = strings.TrimSpace(folder)
	mine := allowedNow(plan, task, reopened)
	var files, add []string
	entries := strings.Split(status, "\x00")
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < 4 {
			continue
		}
		old := ""
		if entry[0] == 'R' || entry[0] == 'C' {
			if i++; i < len(entries) && entry[0] == 'R' {
				old = entries[i] // the old name follows a renamed file
			}
		}
		if path, here := strings.CutPrefix(filepath.ToSlash(entry[3:]), folder); here && mine(path) {
			files = append(files, path)
			if entry[:2] != "D " { // git has taken note of that one already
				add = append(add, path)
			}
			if old, here := strings.CutPrefix(filepath.ToSlash(old), folder); here && old != "" {
				files = append(files, old)
			}
		}
	}
	if len(files) == 0 {
		return ""
	}
	if len(add) > 0 {
		if out, err := git(append([]string{"add", "--"}, add...)...); err != nil {
			return "\nNot committed: " + gitSaid(out)
		}
	}
	proven, _ := git("write-tree")
	message := strings.TrimSpace("Task " + task.ID + ": " + task.Name)
	if out, err := git(append([]string{"commit", "-m", message, "--"}, files...)...); err != nil {
		return "\nNot committed: " + gitSaid(out)
	}
	hash, _ := git("rev-parse", "--short", "HEAD")
	hash = strings.TrimSpace(hash)
	said := fmt.Sprintf("\nCommitted %s: %s (%s).", hash, message, tasksWordAs(len(files), "file"))
	// The owner's commit hook may rewrite a file the check proved: in what
	// was committed, or in the folder.
	inCommit, _ := git(append([]string{"diff", "--relative", "--name-only", strings.TrimSpace(proven), "HEAD", "--"}, files...)...)
	inFolder, _ := git(append([]string{"diff", "--relative", "--name-only", "HEAD", "--"}, files...)...)
	if changed := slices.Compact(slices.Sorted(slices.Values(strings.Fields(inCommit + " " + inFolder)))); len(changed) > 0 {
		said += " The commit hook changed " + strings.Join(changed, ", ") + " after the check: run the check again."
	}
	return said
}

// gitSaid is the first line git said.
func gitSaid(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

// editErrors: after an edit, the language server installed for the file's
// language is asked for its errors. Off until the owner turns it on: it
// starts a program of its own.
var editErrors = false

func editErrorsPath() string { return filepath.Join(filepath.Dir(settingsPath()), "edit-errors") }

func loadEditErrors() {
	if data, err := os.ReadFile(editErrorsPath()); err == nil {
		editErrors = strings.TrimSpace(string(data)) == "on"
	}
}

func (m *model) editErrorsMenu() {
	set := func(on bool) func(*model) tea.Cmd {
		return func(m *model) tea.Cmd {
			editErrors = on
			if m.project != nil {
				m.project.CheckEdits = on
			}
			err := writeState(editErrorsPath(), []byte(onOff(on)+"\n"), false)
			m.addBlock("notice", "Errors after edits", "Errors after edits: "+onOff(on)+"."+notKept(err))
			return nil
		}
	}
	m.openMenu("Errors after edits", []menuItem{
		{label: "On", detail: "after an edit, the language server installed for its language (gopls, pyright…) is asked for errors; Mr. Code starts it and says so", current: editErrors, pick: set(true)},
		{label: "Off", detail: "no language server is started for edits", current: !editErrors, pick: set(false)},
	})
}
