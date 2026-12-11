package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

// recordExecution stores one command result as evidence, bound to the task whose
// check it is. The command identifies the task: if two tasks name the same
// command, both are answered by one run, which is correct — the code either
// passes it or does not.
func (m *model) recordExecution(run provider.Execution) error {
	if run.Task == "" {
		run.Task = m.taskForCommand(run.Command)
	}
	if run.At == "" {
		run.At = time.Now().UTC().Format(time.RFC3339)
	}
	data, err := json.Marshal(run)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%s-%d.json", time.Now().UTC().Format("20060102T150405.000000000"), os.Getpid())
	return writeState(filepath.Join(m.root, ".mrcode", "sot", run.Plan, name), data, true)
}

// taskForCommand returns the task whose check this command is, or "" when the
// command belongs to no locked task — an exploratory run, which is evidence of
// what happened but proof of nothing in the spec.
func (m *model) taskForCommand(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return ""
	}
	for _, task := range m.readSpec().Tasks {
		if strings.TrimSpace(task.Check) == command {
			return task.ID
		}
	}
	return ""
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
