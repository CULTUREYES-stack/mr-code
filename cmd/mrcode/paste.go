package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// pasteThreshold is how many lines a paste may have before it folds to one row.
// A long paste pushed into the box pushes the work off the screen, and the owner
// loses sight of both.
const pasteThreshold = 8

// foldPaste turns a long paste into one row that names its size, keeping the
// text in a file the owner can reopen. Short pastes pass through untouched.
func (m *model) foldPaste(text string) string {
	// Count real lines, so the folded row tells the truth about the paste.
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) < pasteThreshold {
		return text
	}
	dir := m.stateDir
	if dir == "" {
		return text
	}
	folder := dir + "/pastes"
	os.MkdirAll(folder, 0700)
	path := fmt.Sprintf("%s/paste-%d.txt", folder, m.pasteSeq)
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		return text
	}
	m.pasteSeq++
	m.foldedPastes = append(m.foldedPastes, path)
	return fmt.Sprintf("[pasted %d lines · /open %d to see it]", len(lines), len(m.foldedPastes)-1)
}

// openPaste shows a folded paste again, so nothing the owner pasted is lost.
func (m *model) openPaste(index int) string {
	if index < 0 || index >= len(m.foldedPastes) {
		return fmt.Sprintf("There are %d folded pastes. Use /open 0 for the first.", len(m.foldedPastes))
	}
	data, err := os.ReadFile(m.foldedPastes[index])
	if err != nil {
		return "That paste is gone: " + err.Error()
	}
	return string(data)
}

// openInEditor hands the draft to the owner's own editor. Ctrl+G is the habit
// from every other terminal tool, and a long instruction is easier to write
// there than in a box three lines tall.
func (m *model) openInEditor() (string, error) {
	editor := firstEnv("VISUAL", "EDITOR")
	if editor == "" {
		editor = "vi"
	}
	file, err := os.CreateTemp("", "mrcode-draft-*.md")
	if err != nil {
		return "", err
	}
	path := file.Name()
	defer os.Remove(path)
	if _, err := file.WriteString(m.input.Value()); err != nil {
		file.Close()
		return "", err
	}
	file.Close()

	cmd := exec.Command("/bin/sh", "-c", editor+" "+path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w", editor, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
