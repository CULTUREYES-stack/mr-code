package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// spillArtifact saves an oversized tool output inside the project's harness and
// returns a short pointer the model can page with read_file. Nothing is lost.
func (m *model) spillArtifact(content string) (string, error) {
	if m.launch {
		return "", errors.New("no project is open to keep the output in")
	}
	name := fmt.Sprintf("output-%x.txt", sha256.Sum256([]byte(content)))
	rel := filepath.Join(".mrcode", "artifacts", name)
	path := filepath.Join(m.root, rel)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err := writeState(path, []byte(content), true); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	return filepath.ToSlash(rel), nil
}
