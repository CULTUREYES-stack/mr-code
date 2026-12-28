package main

import (
	"os"
	"path/filepath"
)

// everywherePath is where a setting the owner made holds for every project:
// the screen, the working mode, and the last permission level and team, which
// a project starts with when it has none of its own.
func everywherePath(name string) string {
	config, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(config, "mrcode", "settings", name)
}

// readSetting is the owner's setting for every project, or, from before it
// was kept there, the one this project saved.
func readSetting(stateDir, name string) ([]byte, error) {
	if path := everywherePath(name); path != "" {
		if data, err := os.ReadFile(path); err == nil {
			return data, nil
		}
	}
	if stateDir == "" {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(filepath.Join(stateDir, name))
}

// writeSetting keeps a setting for every project.
// notKept says that a choice holds only until Mr. Code closes, and why.
func notKept(err error) string {
	if err == nil {
		return ""
	}
	logEvent("settings", "a choice could not be saved", err)
	return "\nIt could not be saved, so it holds only until Mr. Code closes: " + friendlyError(err)
}

func writeSetting(name string, data []byte) error {
	path := everywherePath(name)
	if path == "" {
		return os.ErrNotExist
	}
	return writeState(path, data, false)
}
