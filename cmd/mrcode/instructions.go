package main

import (
	"errors"
	"fmt"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func (m *model) handleInstructions(parts []string) (*model, tea.Cmd) {
	if len(parts) == 2 && parts[1] == "organize" {
		return m, m.doctorOrganize()
	}
	if len(parts) >= 3 && parts[1] == "remove" {
		key := strings.Join(parts[2:len(parts)-1], " ")
		confirm := parts[len(parts)-1] == "confirm"
		if key == "" {
			key = parts[2]
			confirm = false
		}
		if !confirm {
			m.instructionDeletePending = key
			m.addBlock("notice", "Review instruction removal", fmt.Sprintf("This removes %s. No project files or approved blueprint are changed, and Mr. Code's record in MRCODE.md stays. If this is correct, repeat the command and add `confirm`.", instructionPath(m, key)))
			return m, nil
		}
		if m.instructionDeletePending != key {
			m.instructionDeletePending = ""
			m.addBlock("notice", "Instructions kept", "Nothing was removed. Start again with /instructions remove <shared|MRCODE.md>.")
			return m, nil
		}
		m.instructionDeletePending = ""
		if err := m.removeInstruction(key); err != nil {
			m.addBlock("notice", "Instructions kept", err.Error())
		} else {
			m.addBlock("notice", "Instruction removed", instructionPath(m, key)+" was removed.")
		}
		return m, nil
	}
	m.addBlock("notice", "Instructions", m.instructionReport())
	m.instructionsMenu()
	return m, nil
}

func instructionPath(m *model, key string) string {
	if key == "shared" {
		config, _ := os.UserConfigDir()
		return filepath.Join(config, "mrcode", "INSTRUCTIONS.md")
	}
	return filepath.Join(m.root, key)
}

func (m *model) instructionReport() string {
	config, _ := os.UserConfigDir()
	shared := filepath.Join(config, "mrcode", "INSTRUCTIONS.md")
	lines := []string{"Built in · Mr. Code's plan, approval and proof workflow · every project"}
	if info, err := os.Stat(shared); err == nil && info.Mode().IsRegular() {
		lines = append(lines, fmt.Sprintf("Yours for every project · loaded · %s · %d KiB", shared, (info.Size()+1023)/1024))
	} else {
		lines = append(lines, "Yours for every project · none yet · "+shared)
	}
	if m.launch {
		return strings.Join(append(lines, "No project is open. Open one to see its rules."), "\n")
	}
	found := false
	for _, name := range tools.RulesFiles(m.root) {
		path := filepath.Join(m.root, filepath.FromSlash(name))
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		status := "another agent's file · read as notes; a plan quotes the rules you agree to"
		if tools.IsOwnRules(name) {
			found, status = true, "this project's rules · followed in every step"
		}
		switch {
		case !m.projectTrusted:
			status = "not loaded until the project's own files are in use (/trust)"
		}
		lines = append(lines, fmt.Sprintf("This project · %s · %s · %d KiB", status, path, (info.Size()+1023)/1024))
	}
	if !found {
		lines = append(lines, "This project · no rules of its own yet · tell Mr. Code a rule and he writes MRCODE.md, after your yes")
	}
	if notes := m.projectNotes(); notes != "" {
		lines = append(lines, fmt.Sprintf("Your notes for this project · loaded · /memory · %d lines", strings.Count(notes, "\n")+1))
	}
	return strings.Join(lines, "\n")
}

// projectNotes are what the owner saved with /memory for this project, kept
// in the record of its MRCODE.md. The model reads them every turn. The newest notes_kb are kept when there are more.
func (m *model) projectNotes() string {
	if m.launch || m.stateDir == "" {
		return ""
	}
	// Notes saved before they were kept in MRCODE.md are still read.
	data, _ := os.ReadFile(filepath.Join(m.settingsDir(), "memory.md"))
	if notes, _, _ := recordParts(m.readRecord()); len(notes) > 0 {
		data = append(data, []byte(strings.Join(notes, "\n")+"\n")...)
	}
	if len(data) > notesKB<<10 {
		data = data[len(data)-notesKB<<10:]
		if i := strings.IndexByte(string(data), '\n'); i >= 0 {
			data = data[i+1:]
		}
	}
	return strings.TrimSpace(string(data))
}

func (m *model) removeInstruction(key string) error {
	if key == "shared" {
		path := instructionPath(m, key)
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
			return errors.New("the shared instruction file was not found as a regular file")
		}
		if err := os.Remove(path); err != nil {
			return err
		}
		return nil
	}
	if key != tools.OwnRules {
		return errors.New("choose shared or MRCODE.md; the files of other agents are theirs, and yours to remove")
	}
	if !m.projectTrusted {
		return errors.New("trust this project before managing its instructions")
	}
	if m.launch {
		return errors.New("the home folder is a launch location; move project rules into the project's own folder")
	}
	root, err := os.OpenRoot(m.root)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Stat(key)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("the project instruction file was not found as a regular file")
	}
	// Mr. Code's record stays: only the rules above it are removed.
	data, err := root.ReadFile(key)
	if err != nil {
		return err
	}
	if _, record := tools.SplitRecord(string(data)); record != "" {
		return root.WriteFile(key, []byte(record+"\n"), info.Mode().Perm())
	}
	return root.Remove(key)
}

func (m *model) doctorOrganize() tea.Cmd {
	return m.runTurn("Review the instruction files actually loaded for this project and the built-in Mr. Code workflow.\n- Propose a shorter, clearer organization that separates shared guidance from project rules.\n- Preserve every distinct requirement, point out conflicts and repeated directions, and identify exact source files.\n- Do not edit or delete anything; show the proposal for the owner to approve.", "discuss")
}
