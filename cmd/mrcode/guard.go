package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func (m *model) trustProject() (bool, error) {
	trustFile := filepath.Join(m.stateDir, "trusted")
	if _, err := os.Stat(trustFile); err == nil {
		return true, nil
	}
	return false, fmt.Errorf("project trust not yet confirmed")
}

func (m *model) approvalRule(detail string) string {
	digest := sha256.Sum256([]byte(os.Getenv("MRCODE_SANDBOX") + "\x00" + detail))
	return filepath.Join(m.stateDir, "command-approvals", fmt.Sprintf("%x", digest))
}

func (m *model) approvalRules(revoke string) (string, error) {
	dir := filepath.Join(m.stateDir, "command-approvals")
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	var lines []string
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		name := entry.Name()
		if len(name) != 64 {
			continue
		}
		if revoke == name {
			return "Revoked approval " + name, os.Remove(filepath.Join(dir, name))
		}
		lines = append(lines, name)
	}
	if revoke != "" {
		return "", fmt.Errorf("approval ID not found")
	}
	return "Saved approvals for exact shell commands · /rules revoke <ID>\n" + strings.Join(lines, "\n"), nil
}
