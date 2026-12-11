package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The harness is the project's own durable foundation, stored inside the
// project folder so it travels with it and survives reinstalls or a move to a
// new machine/model/provider. Mr. Code owns it; the provider only ever sees it.
type harnessFoundation struct {
	Version   int    `json:"version"`
	SHA256    string `json:"sha256"`
	SavedAt   string `json:"saved_at"`
	Blueprint string `json:"blueprint"`
}

func harnessFile(root string) string { return filepath.Join(root, ".mrcode", "foundation.json") }

func blueprintHash(blueprint string) string {
	sum := sha256.Sum256([]byte(blueprint))
	return hex.EncodeToString(sum[:])
}

// saveHarness writes the locked blueprint into the project folder, atomically,
// with a hash so a later load can prove it is intact.
func saveHarness(root, blueprint string) error {
	if strings.TrimSpace(blueprint) == "" {
		return nil
	}
	dir := filepath.Join(root, ".mrcode")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	record := harnessFoundation{
		Version:   1,
		SHA256:    blueprintHash(blueprint),
		SavedAt:   time.Now().UTC().Format(time.RFC3339),
		Blueprint: blueprint,
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	tmp := harnessFile(root) + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, harnessFile(root))
}

// loadHarness reads the project foundation and verifies its hash. found is
// false when the project has no harness yet.
func loadHarness(root string) (harnessFoundation, bool, error) {
	data, err := os.ReadFile(harnessFile(root))
	if errors.Is(err, os.ErrNotExist) {
		return harnessFoundation{}, false, nil
	}
	if err != nil {
		return harnessFoundation{}, false, err
	}
	var record harnessFoundation
	if err := json.Unmarshal(data, &record); err != nil {
		return harnessFoundation{}, true, err
	}
	if blueprintHash(record.Blueprint) != record.SHA256 {
		return record, true, errors.New("harness foundation hash does not match; it may have been changed outside Mr. Code")
	}
	return record, true, nil
}

func removeHarness(root string) {
	_ = os.Remove(harnessFile(root))
}

// hydrateHarness reconnects the live runtime to the project's stored foundation
// when the project is opened or resumed: it verifies the hash, restores the
// locked blueprint the spec/board/gate read from, and re-locks it so the same
// scopes and tasks continue under whatever model/provider is connected now.
// It only runs for a trusted project, because a cloned folder can carry a harness.
func (m *model) hydrateHarness() string {
	if !m.projectTrusted || m.stateDir == "" {
		return ""
	}
	record, found, err := loadHarness(m.root)
	if !found {
		return ""
	}
	if err != nil {
		return err.Error() + "\nNot loading it; /lock a fresh blueprint to replace it."
	}
	path := filepath.Join(m.stateDir, "blueprint.md")
	if existing, readErr := os.ReadFile(path); readErr != nil || string(existing) != record.Blueprint {
		if writeErr := writeState(path, []byte(record.Blueprint), false); writeErr != nil {
			return "Could not restore the project blueprint: " + writeErr.Error()
		}
	}
	m.blueprintLocked = true
	return "Reconnected to this project's locked harness (blueprint, scopes, tasks) — " + record.SavedAt
}

// spillArtifact saves an oversized tool output inside the project's harness and
// returns a short pointer the model can page with read_file. Nothing is lost.
func (m *model) spillArtifact(content string) (string, error) {
	dir := filepath.Join(m.root, ".mrcode", "artifacts")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	name := fmt.Sprintf("output-%d.txt", time.Now().UnixNano())
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
		return "", err
	}
	return filepath.ToSlash(filepath.Join(".mrcode", "artifacts", name)), nil
}
