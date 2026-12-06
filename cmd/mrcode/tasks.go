package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

func (m *model) recordExecution(run provider.Execution) error {
	data, err := json.Marshal(run)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%s-%d.json", time.Now().UTC().Format("20060102T150405.000000000"), os.Getpid())
	return writeState(filepath.Join(m.stateDir, "jobs", run.Plan, name), data, true)
}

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
