package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

type logEntry struct {
	Time    string `json:"time"`
	Kind    string `json:"kind"`
	Details string `json:"details"`
	Error   string `json:"error,omitempty"`
}

var logPath string

func openLog(dir string) error {
	logPath = filepath.Join(dir, "mrcode.log")
	return os.MkdirAll(dir, 0700)
}

func logEvent(kind, details string, err error) {
	if logPath == "" {
		return
	}
	entry := logEntry{
		Time:    time.Now().UTC().Format(time.RFC3339),
		Kind:    kind,
		Details: details,
	}
	if err != nil {
		entry.Error = err.Error()
	}
	data, _ := json.Marshal(entry)
	data = append(data, '\n')
	f, openErr := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if openErr != nil {
		return
	}
	defer f.Close()
	f.Write(data)
}
