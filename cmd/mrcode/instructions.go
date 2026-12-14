package main

import (
	"errors"
	"fmt"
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
			m.addBlock("notice", "Review instruction removal", fmt.Sprintf("This removes %s. No project files or approved blueprint are changed. If this is correct, repeat the command and add `confirm`.", instructionPath(m, key)))
			return m, nil
		}
		if m.instructionDeletePending != key {
			m.instructionDeletePending = ""
			m.addBlock("notice", "Instructions kept", "Nothing was removed. Start again with /instructions remove <shared|AGENTS.md|CLAUDE.md|GEMINI.md>.")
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
	m.addBlock("notice", "Instructions", m.instructionReport()+"\n\nUse /instructions organize to get a read-only cleanup proposal. Remove one source with /instructions remove shared or /instructions remove AGENTS.md, then repeat with confirm.")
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
	var lines []string
	if info, err := os.Stat(shared); err == nil && info.Mode().IsRegular() {
		lines = append(lines, fmt.Sprintf("Shared · loaded when a project is trusted · %s · %d KiB", shared, (info.Size()+1023)/1024))
	} else {
		lines = append(lines, "Shared · none")
	}
	active := false
	for _, name := range []string{"AGENTS.md", "CLAUDE.md", "GEMINI.md"} {
		path := filepath.Join(m.root, name)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		status := "present; not loaded"
		if m.projectTrusted && !active {
			status, active = "loaded", true
		}
		lines = append(lines, fmt.Sprintf("Project · %s · %s · %d KiB", status, path, (info.Size()+1023)/1024))
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.Clean(home) == filepath.Clean(m.root) {
		if _, err := os.Stat(filepath.Join(home, "AGENTS.md")); err == nil {
			lines = append(lines, "Home folder · its AGENTS.md is not loaded as project rules")
		}
	}
	if len(lines) == 1 && lines[0] == "Shared · none" {
		return "No shared or root project instruction files found."
	}
	return strings.Join(lines, "\n")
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
	if key != "AGENTS.md" && key != "CLAUDE.md" && key != "GEMINI.md" {
		return errors.New("choose shared, AGENTS.md, CLAUDE.md, or GEMINI.md")
	}
	if !m.projectTrusted {
		return errors.New("trust this project before managing its instructions")
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.Clean(home) == filepath.Clean(m.root) {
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
	return root.Remove(key)
}

func (m *model) doctorOrganize() tea.Cmd {
	return m.runTurn("Review the instruction files actually loaded for this project and the built-in Mr. Code workflow. Propose a shorter, clearer organization that separates shared guidance from project rules. Preserve every distinct requirement, point out conflicts and repeated directions, and identify exact source files. Do not edit or delete anything; show the proposal for the owner to approve.", "discuss")
}
