package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// recordExecution stores one command result. The evaluator matches its command to the locked checks.
func (m *model) recordExecution(run provider.Execution) error {
	if run.At == "" {
		run.At = time.Now().UTC().Format(time.RFC3339Nano)
	}
	silent := false
	if run.Status == "passed" || m.project == nil {
		run.Said = ""
	} else {
		// What Mr. Code adds beside a command is not what the command said.
		lines := slices.DeleteFunc(strings.Split(run.Said, "\n"), tools.OwnNote)
		run.Said = strings.TrimSpace(m.project.Hide(strings.Join(lines, "\n")))
		if run.Status != reopenedStatus { // what was found is kept whole
			run.Said = strings.ToValidUTF8(tail(run.Said, saidMax), "")
		}
		if silent = run.Said == "" && run.ExitCode != nil; silent {
			run.Said = fmt.Sprintf("it printed nothing and ended with exit code %d", *run.ExitCode)
		}
	}
	data, err := json.Marshal(run)
	if err != nil {
		return err
	}
	// A task that passes after not passing is a step in the project's record.
	proven := false
	if run.Status == "passed" && run.Task != "" {
		last, ran, _ := m.lastCheck(run.Plan, run.Task)
		proven = !ran || last.Status != "passed"
	}
	name := fmt.Sprintf("%s-%d.json", time.Now().UTC().Format("20060102T150405.000000000"), os.Getpid())
	if err := writeState(filepath.Join(m.stateDir, "jobs", run.Plan, name), data, true); err != nil {
		return err
	}
	if run.Status == "passed" && run.Task != "" {
		m.noteMade(run.Plan, run.Task)
	}
	if silent {
		run.Said = "" // what is learned holds only what a check printed
	}
	m.learnFrom(run)
	if proven {
		line := "Task " + run.Task + " proven"
		if task, ok := m.readSpec().Task(run.Task); ok && task.Name != "" {
			line += ": " + task.Name
		}
		m.writeRecord(line, "")
	}
	if run.Task != "" {
		m.noteProgress()
	}
	return nil
}

// lockWork takes the project's work lock, so two sessions cannot write the same
// files at once. The lock is released by closing the file.
func (m *model) lockWork() (io.Closer, error) {
	if err := os.MkdirAll(m.stateDir, 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(m.stateDir, "job.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := tools.LockFile(file.Fd()); err != nil {
		file.Close()
		if errors.Is(err, tools.ErrInUse) {
			return nil, errors.New("another Mr. Code window is working on this project; try again when it is done")
		}
		return nil, fmt.Errorf("the project's work cannot be locked: %w", err)
	}
	return workLock{file}, nil
}

// workLock is the project's work lock: closing it lets go of it.
type workLock struct{ file *os.File }

func (l workLock) Close() error {
	tools.UnlockFile(l.file)
	return nil
}

func (m *model) madePath(planID, taskID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "made-"+taskID+".json")
}

// noteMade keeps which of a task's files were there when its check passed.
func (m *model) noteMade(planID, taskID string) {
	task, found := m.readSpec().Task(taskID)
	if !found || m.readSpec().ID != planID || m.project == nil {
		return
	}
	save := func(id string, files []string) {
		data, err := json.Marshal(files)
		if err == nil {
			err = writeState(m.madePath(planID, id), data, false)
		}
		if err != nil {
			logEvent("plan", "the files task "+id+" made were not noted", err)
		}
	}
	files, err := m.project.Files(context.Background())
	if err != nil {
		logEvent("plan", "the files task "+taskID+" made were not noted", err)
		return
	}
	files = slices.DeleteFunc(files, func(rel string) bool {
		_, err := os.Lstat(filepath.Join(m.root, rel))
		return err != nil || !task.AllowsPath(rel)
	})
	save(taskID, files)
	// A file this task was allowed to move or remove is no longer missing
	// from the task that made it.
	for _, other := range m.readSpec().Tasks {
		if other.ID == taskID {
			continue
		}
		made := m.madeFiles(planID, other.ID)
		kept := slices.DeleteFunc(slices.Clone(made), func(rel string) bool {
			_, err := os.Lstat(filepath.Join(m.root, rel))
			return errors.Is(err, os.ErrNotExist) && task.AllowsPath(rel)
		})
		if len(kept) < len(made) {
			save(other.ID, kept)
		}
	}
}

func (m *model) madeFiles(planID, taskID string) []string {
	var files []string
	if data, err := os.ReadFile(m.madePath(planID, taskID)); err != nil || json.Unmarshal(data, &files) != nil {
		return nil
	}
	return files
}

// madeGone reports a built task one of whose files is no longer there.
func (m *model) madeGone(planID, taskID string) bool {
	return slices.ContainsFunc(m.madeFiles(planID, taskID), func(rel string) bool {
		_, err := os.Lstat(filepath.Join(m.root, rel))
		return errors.Is(err, os.ErrNotExist)
	})
}
