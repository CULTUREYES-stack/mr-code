package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/charmbracelet/x/ansi"
)

func sessionDir(root string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "mrcode", "projects", fmt.Sprintf("%x", sha256.Sum256([]byte(root)))), nil
}

func writeState(path string, data []byte, exclusive bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".save-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if exclusive {
		return os.Link(file.Name(), path)
	}
	return os.Rename(file.Name(), path)
}

func (m *model) saveSession(messages []provider.Message) error {
	if m.stateDir == "" {
		return nil
	}
	if m.sessionPath == "" {
		name := fmt.Sprintf("session-%s-%d.json", time.Now().UTC().Format("20060102T150405.000000000"), os.Getpid())
		m.sessionPath = filepath.Join(m.stateDir, name)
	}
	data, err := json.Marshal(messages)
	if err != nil {
		return err
	}
	return writeState(m.sessionPath, data, false)
}

func (m *model) projectDiff(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	git := exec.CommandContext(ctx, "git", "--no-optional-locks", "-c", "core.fsmonitor=false", "diff", "--no-ext-diff", "--no-textconv", "HEAD", "--")
	git.Dir = m.root
	pipe, err := git.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := git.Start(); err != nil {
		return "", err
	}
	const maxBytes = 256 << 10
	diff, readErr := io.ReadAll(io.LimitReader(pipe, maxBytes+1))
	if readErr != nil || len(diff) > maxBytes {
		cancel()
	}
	runErr := git.Wait()
	if readErr != nil {
		return "", readErr
	}
	if len(diff) > maxBytes {
		return ansi.Strip(string(diff[:maxBytes])) + "\n[Diff truncated. Inspect individual files for the rest.]", nil
	}
	if runErr != nil {
		return "", fmt.Errorf("compare tracked files with Git HEAD: %w", runErr)
	}
	return ansi.Strip(string(diff)), nil
}

func (m *model) commandEvidence() string {
	if m.project == nil {
		return "No command results were recorded."
	}
	workspace := m.project.Workspace(context.Background())
	var lines []string
	for i := len(m.messages) - 1; i >= 0 && len(lines) < 10; i-- {
		msg := m.messages[i]
		if msg.Execution == nil {
			continue
		}
		run := msg.Execution
		status := run.Status
		if run.ExitCode != nil {
			status += fmt.Sprintf(" (exit %d)", *run.ExitCode)
		}
		if status != "not run" {
			switch {
			case run.Workspace == "" || workspace == "":
				status += " · workspace match unknown"
			case run.Workspace != workspace:
				status += " · workspace changed since this run"
			default:
				status += " · matches tracked and unignored files"
			}
		}
		lines = append(lines, status+"\n"+ansi.Strip(run.Command))
	}
	if len(lines) == 0 {
		return "No command results were recorded. Verification has not been run in this context."
	}
	return strings.Join(lines, "\n\n")
}

func (m *model) resume() error {
	files, err := os.ReadDir(m.stateDir)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("no saved session for this project")
	}
	if err != nil {
		return err
	}
	var path string
	var updated time.Time
	for _, file := range files {
		if !file.Type().IsRegular() || !strings.HasPrefix(file.Name(), "session-") || filepath.Ext(file.Name()) != ".json" {
			continue
		}
		info, err := file.Info()
		if err != nil {
			return err
		}
		if !info.ModTime().Before(updated) {
			path, updated = filepath.Join(m.stateDir, file.Name()), info.ModTime()
		}
	}
	if path == "" {
		return errors.New("no saved session for this project")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, &m.messages); err != nil {
		return fmt.Errorf("read saved session: %w", err)
	}
	m.restoreTranscript()
	m.status = "Session resumed"
	return nil
}

func (m *model) restoreTranscript() {
	m.blocks = nil
	m.inlinePrinted = 0
	calls := make(map[string]string)
	for _, msg := range m.messages {
		body := ansi.Strip(msg.Content)
		switch msg.Role {
		case "user":
			m.blocks = append(m.blocks, transcriptBlock{kind: "user", title: "You", body: body, open: true})
		case "assistant":
			if body != "" {
				m.blocks = append(m.blocks, transcriptBlock{kind: "assistant", title: "Mr. Code", body: body, open: true})
			}
			for _, call := range msg.ToolCalls {
				calls[call.ID] = call.Name
				m.blocks = append(m.blocks, transcriptBlock{kind: "tool-running", title: call.Name, body: ansi.Strip(string(call.Arguments))})
			}
		case "tool":
			m.blocks = append(m.blocks, transcriptBlock{kind: "tool-result", title: calls[msg.ToolCallID] + " · Saved result", body: body})
		}
	}
}

func projectText(root *os.Root, names []string, fallback bool) (string, error) {
	var contents strings.Builder
	const maxBytes = 128 << 10
	for _, name := range names {
		file, err := root.Open(name)
		if errors.Is(err, os.ErrNotExist) && fallback {
			continue
		}
		if err != nil {
			return "", err
		}
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			file.Close()
			return "", fmt.Errorf("%s must be a regular text file", name)
		}
		data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
		file.Close()
		if err != nil {
			return "", err
		}
		if contents.Len()+len(data)+len(name)+5 > maxBytes {
			return "", errors.New("project instructions exceed 128 KiB")
		}
		fmt.Fprintf(&contents, "## %s\n%s\n\n", name, data)
		if fallback {
			break
		}
	}
	return contents.String(), nil
}

func (m *model) turnInstructions(ctx context.Context) (string, error) {
	root, err := os.OpenRoot(m.root)
	if err != nil {
		return "", err
	}
	defer root.Close()
	instructions, err := projectText(root, []string{"AGENTS.md", "CLAUDE.md", "GEMINI.md"}, true)
	if err != nil {
		return "", err
	}
	locked, err := os.ReadFile(filepath.Join(m.stateDir, "blueprint.md"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	gitCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	git := exec.CommandContext(gitCtx, "git", "--no-optional-locks", "-c", "core.fsmonitor=false", "status", "--short", "--branch")
	git.Dir = m.root
	status, _ := git.Output()
	if len(status) > 8192 {
		status = append(status[:8192], []byte("\n[status truncated]")...)
	}
	note := "You are Mr. Code, a coding agent working in " + m.root + ". Choose your own steps. Tool results describe what actually happened."
	if runtime.GOOS == "windows" && (m.project == nil || m.project.SandboxImage == "") {
		note += " Local commands use Windows PowerShell."
	}
	if len(locked) > 0 {
		note += "\n\nLocked blueprint. Follow these project decisions and raise conflicts with the owner. Only the owner can unlock this snapshot.\n" + string(locked)
	}
	if instructions != "" {
		note += "\n\nProject instructions\n" + instructions
	}
	if m.activeSkill != "" {
		note += "\n\nProject skill selected by the owner. It provides guidance and does not change tool permissions.\n" + m.activeSkill
	}
	if len(status) > 0 {
		note += "\n\nCurrent git status\n" + string(status)
	}
	return note, nil
}
