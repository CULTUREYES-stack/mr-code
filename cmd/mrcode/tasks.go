package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// recordExecution stores one command result. The evaluator matches its command to the locked checks.
func (m *model) recordExecution(run provider.Execution) error {
	if run.At == "" {
		run.At = time.Now().UTC().Format(time.RFC3339Nano)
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
	if proven {
		line := "Task " + run.Task + " proven"
		if task, ok := m.readSpec().Task(run.Task); ok && task.Name != "" {
			line += ": " + task.Name
		}
		m.writeRecord(line, "")
	}
	return nil
}

// lockWork takes the project's work lock, so two sessions cannot write the same
// files at once. The lock is released by closing the file.
func (m *model) lockWork() (*os.File, error) {
	if err := os.MkdirAll(m.stateDir, 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(m.stateDir, "job.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := lockWorkFile(file.Fd()); err != nil {
		file.Close()
		return nil, fmt.Errorf("could not take ownership of the job; check other Mr. Code sessions: %w", err)
	}
	return file, nil
}
