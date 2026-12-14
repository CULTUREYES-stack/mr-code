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
	"sort"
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

func (m *model) saveSession(messages []provider.Message, target ...string) error {
	if m.stateDir == "" {
		return nil
	}
	path := m.sessionPath
	if len(target) > 0 {
		path = target[0]
	} else if path == "" {
		name := fmt.Sprintf("session-%s-%d.json", time.Now().UTC().Format("20060102T150405.000000000"), os.Getpid())
		path = filepath.Join(m.stateDir, name)
	}
	data, err := json.Marshal(messages)
	if err != nil {
		return err
	}
	if len(target) > 0 {
		return writeState(path, data, false)
	}
	if err := os.MkdirAll(m.stateDir, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := lockWorkFile(lock.Fd()); err != nil {
		return fmt.Errorf("session is being saved in another terminal: %w", err)
	}
	if m.sessionPath != "" {
		current, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if sha256.Sum256(current) != m.sessionDigest {
			return errors.New("session changed in another terminal; reopen it before continuing")
		}
	}
	if m.sessionPath == "" && m.sessionPlan != "" {
		if err := writeState(path+".plan", []byte(m.sessionPlan), true); err != nil {
			return err
		}
	}
	if err := writeState(path, data, m.sessionPath == ""); err != nil {
		return err
	}
	m.sessionPath, m.sessionDigest = path, sha256.Sum256(data)
	return nil
}

func (m *model) projectDiff(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	const limit = 256 << 10
	const maxNewFiles = 64
	var diff strings.Builder
	var paths []string
	for index := 0; index < 2 || index-2 < len(paths); index++ {
		if index == maxNewFiles+2 {
			fmt.Fprintf(&diff, "\n[Showing the first %d new files. %d more omitted.]\n", maxNewFiles, len(paths)-maxNewFiles)
			break
		}
		var args []string
		switch index {
		case 0:
			args = []string{"ls-files", "--others", "--exclude-standard", "-z"}
		case 1:
			args = []string{"diff", "--no-ext-diff", "--no-textconv", "HEAD", "--"}
			head := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "HEAD")
			head.Dir = m.root
			if head.Run() != nil {
				empty := exec.CommandContext(ctx, "git", "hash-object", "-t", "tree", "--stdin")
				empty.Dir = m.root
				tree, err := empty.Output()
				if err != nil {
					return "", fmt.Errorf("find the initial Git tree: %w", err)
				}
				args[3] = strings.TrimSpace(string(tree))
			}
		default:
			name := paths[index-2]
			info, err := os.Lstat(filepath.Join(m.root, name))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", err
			}
			if !info.Mode().IsRegular() || info.Size() > limit {
				fmt.Fprintf(&diff, "New file %q (contents omitted)\n", name)
				if diff.Len() > limit {
					return ansi.Strip(diff.String()[:limit]) + "\n[Diff truncated. Inspect individual files for the rest.]", nil
				}
				continue
			}
			args = []string{"diff", "--no-index", "--no-ext-diff", "--no-textconv", "--", "/dev/null", name}
		}
		git := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false"}, args...)...)
		git.Dir = m.root
		pipe, err := git.StdoutPipe()
		if err != nil {
			return "", err
		}
		if err := git.Start(); err != nil {
			return "", err
		}
		maxBytes := limit - diff.Len()
		data, readErr := io.ReadAll(io.LimitReader(pipe, int64(maxBytes)+1))
		overLimit := len(data) > maxBytes
		if readErr != nil || overLimit {
			_ = pipe.Close()
		}
		runErr := git.Wait()
		if readErr != nil {
			return "", readErr
		}
		if index == 0 && overLimit {
			return "", errors.New("too many new Git paths to review; narrow the workspace or ignore generated files")
		}
		if overLimit {
			diff.Write(data[:maxBytes])
			return ansi.Strip(diff.String()) + "\n[Diff truncated. Inspect individual files for the rest.]", nil
		}
		var exit *exec.ExitError
		if runErr != nil && !(index >= 2 && errors.As(runErr, &exit) && exit.ExitCode() == 1) {
			return "", fmt.Errorf("read Git changes: %w", runErr)
		}
		if index == 0 {
			if len(data) > 0 {
				paths = strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
			}
			continue
		}
		diff.Write(data)
	}
	return ansi.Strip(diff.String()), nil
}

type savedSession struct {
	id      string
	updated time.Time
	preview string
}

func (m *model) savedSessions() ([]savedSession, error) {
	files, err := os.ReadDir(m.stateDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sessions []savedSession
	for _, file := range files {
		if !file.Type().IsRegular() || !strings.HasPrefix(file.Name(), "session-") || filepath.Ext(file.Name()) != ".json" {
			continue
		}
		info, err := file.Info()
		if err == nil {
			sessions = append(sessions, savedSession{id: strings.TrimSuffix(file.Name(), ".json"), updated: info.ModTime()})
		}
	}
	sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].updated.After(sessions[j].updated) })
	for i := range sessions[:min(100, len(sessions))] {
		if name, err := os.ReadFile(filepath.Join(m.stateDir, sessions[i].id+".name")); err == nil && len(name) > 0 {
			sessions[i].preview = string(name)
			continue
		}
		file, err := os.Open(filepath.Join(m.stateDir, sessions[i].id+".json"))
		if err != nil {
			continue
		}
		decoder := json.NewDecoder(io.LimitReader(file, 32<<10))
		var first provider.Message
		if token, err := decoder.Token(); err == nil && token == json.Delim('[') && decoder.Decode(&first) == nil {
			sessions[i].preview = ansi.Truncate(strings.Join(strings.Fields(ansi.Strip(first.Content)), " "), 56, "…")
		}
		file.Close()
	}
	return sessions, nil
}

func (m *model) resume(names ...string) error {
	sessions, err := m.savedSessions()
	if err != nil {
		return err
	}
	for _, session := range sessions {
		path := filepath.Join(m.stateDir, session.id+".json")
		if len(names) > 0 && names[0] != session.id {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var messages []provider.Message
		if err := json.Unmarshal(data, &messages); err != nil {
			return fmt.Errorf("read saved session: %w", err)
		}
		m.messages = messages
		m.sessionPath, m.sessionDigest = path, sha256.Sum256(data)
		m.restoreTranscript()
		if m.width != 0 {
			m.refreshTranscript()
		}
		m.status = "Session resumed"
		return nil
	}
	if len(names) > 0 {
		return errors.New("no matching session for this project; use /sessions")
	}
	return errors.New("no saved session for this project")
}

func (m *model) deleteSavedSession(id string) error {
	if m.stateDir == "" || id == "" || filepath.Base(id) != id || !strings.HasPrefix(id, "session-") {
		return errors.New("choose a saved conversation from this project's /sessions list")
	}
	if filepath.Base(m.sessionPath) == id+".json" {
		return errors.New("this conversation is open here; switch to another conversation before removing it")
	}
	for _, tab := range m.tabs {
		if filepath.Base(tab.sessionPath) == id+".json" {
			return errors.New("this conversation is open in another tab; close that tab before removing it")
		}
	}
	path := filepath.Join(m.stateDir, id+".json")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("that saved conversation was not found in this project")
	}
	lockPath := path + ".lock"
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	if err := lockWorkFile(lock.Fd()); err != nil {
		lock.Close()
		return errors.New("that conversation is being saved right now; try again when it finishes")
	}
	defer lock.Close()
	staging, err := os.MkdirTemp(m.stateDir, ".remove-session-")
	if err != nil {
		return err
	}
	var moved []string
	for _, suffix := range []string{".json", ".plan", ".draft.md", ".name"} {
		from := filepath.Join(m.stateDir, id+suffix)
		info, err := os.Lstat(from)
		if errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			for _, name := range moved {
				_ = os.Rename(filepath.Join(staging, name), filepath.Join(m.stateDir, name))
			}
			_ = os.Remove(staging)
			return err
		}
		if !info.Mode().IsRegular() {
			for _, name := range moved {
				_ = os.Rename(filepath.Join(staging, name), filepath.Join(m.stateDir, name))
			}
			_ = os.Remove(staging)
			return errors.New("a conversation attachment is not a regular file; nothing was removed")
		}
		if err := os.Rename(from, filepath.Join(staging, id+suffix)); err != nil {
			for _, name := range moved {
				_ = os.Rename(filepath.Join(staging, name), filepath.Join(m.stateDir, name))
			}
			_ = os.Remove(staging)
			return err
		}
		moved = append(moved, id+suffix)
	}
	if len(moved) == 0 {
		_ = os.Remove(staging)
		return errors.New("no removable conversation files were found")
	}
	if err := lock.Close(); err != nil {
		return err
	}
	if err := os.RemoveAll(staging); err != nil {
		return err
	}
	return nil
}

// Only the plan ID travels with a conversation. The project owns the approved bytes and proof.
func (m *model) restoreSessionPlan() {
	m.sessionPlan, m.jobStep, m.board = "", "", taskBoard{}
	m.blueprintLocked = m.readSpec().ID != ""
	m.specCard, m.draftReady, m.specReview, m.approvalOffset = nil, false, false, 0
	m.queued, m.history, m.historyPos = nil, nil, 0
	m.workerTask, m.modelRetry, m.orchestraRole, m.orchestraModel = "", "", "", ""
	m.turnStopped, m.transcriptScrolled, m.lastPromptTokens = false, false, 0
	m.resetReading()
	if m.sessionPath == "" {
		return
	}
	id, _ := os.ReadFile(m.sessionPath + ".plan")
	if plan := m.readSpec(); plan.ID != "" && (string(id) == plan.ID || filepath.Base(m.sessionPath) == "session-job-"+plan.ID+".json") {
		m.sessionPlan, m.blueprintLocked = plan.ID, true
	}
	if card, err := m.buildSpecCard(); err == nil && len(card.Tasks) > 0 && blueprintHash(string(card.blueprint)) != string(id) {
		m.specCard, m.draftReady = &card, true
	}
}

func (m *model) restoreTranscript() {
	m.restoreSessionPlan()
	m.blocks = nil
	m.activityFocus = nil
	m.inlinePrinted = 0
	calls := make(map[string]int)
	for _, msg := range m.messages {
		body := ansi.Strip(msg.Content)
		switch msg.Role {
		case "user":
			m.blocks = append(m.blocks, transcriptBlock{kind: "user", title: "You", body: body, open: true})
		case "assistant":
			body, _, _ = strings.Cut(body, provider.DeepSeekTrailer)
			if body != "" {
				m.blocks = append(m.blocks, transcriptBlock{kind: "assistant", title: "Mr. Code", body: body, open: true})
			}
			for _, call := range msg.ToolCalls {
				calls[call.ID] = len(m.blocks)
				m.blocks = append(m.blocks, transcriptBlock{kind: "tool", title: stepTitle(call.Name, call.Arguments), toolID: call.ID, toolName: call.Name, detail: toolDetail(call.Name, call.Arguments), toolState: "Interrupted"})
			}
		case "tool":
			if i, ok := calls[msg.ToolCallID]; ok {
				m.blocks[i].toolState = "Saved result"
				m.blocks[i].body = displayToolResult(body)
				if strings.HasPrefix(body, "Tool error:") {
					m.blocks[i].toolState = "Failed"
				}
				if run := msg.Execution; run != nil {
					m.blocks[i].detail = "$ " + ansi.Strip(run.Command)
					if run.ExitCode != nil {
						m.blocks[i].detail += fmt.Sprintf(" · exit %d", *run.ExitCode)
					}
					switch run.Status {
					case "passed":
						m.blocks[i].toolState = "Done"
					case "failed":
						m.blocks[i].toolState = "Failed"
					case "interrupted":
						m.blocks[i].toolState = "Interrupted"
					}
				}
				m.blocks[i].open = m.blocks[i].toolState == "Failed"
			}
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

func (m *model) turnInstructions(ctx context.Context, activeSkills []string, projectWork bool) (string, *job, error) {
	root, err := os.OpenRoot(m.root)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	var j *job
	if projectWork || m.sessionPlan != "" || m.blueprintLocked {
		j, err = m.loadJob()
		if err != nil {
			return "", nil, err
		}
		if !projectWork && m.sessionPlan != "" && j != nil && j.ID != m.sessionPlan {
			j = nil
		}
	}
	var instructions string
	if m.projectTrusted {
		// The home directory is a launch location, not a project. Its AGENTS.md
		// can contain rules for one of the user's projects.
		home, _ := os.UserHomeDir()
		configDir, _ := os.UserConfigDir()
		if configDir != "" {
			path := filepath.Join(configDir, "mrcode", "INSTRUCTIONS.md")
			data, readErr := os.ReadFile(path)
			if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
				return "", nil, readErr
			}
			if readErr == nil {
				if len(instructions)+len(data) > 128<<10 {
					return "", nil, errors.New("shared instructions exceed 128 KiB")
				}
				instructions += "## Shared instructions\n" + string(data) + "\n\n"
			}
		}
		// Only visit the root and ancestors of files in this plan. Walking
		// every descendant here made even a greeting scan a whole home folder.
		dirs := []string{}
		if filepath.Clean(home) != m.root {
			dirs = append(dirs, ".")
		}
		seen := map[string]bool{".": true}
		if j != nil {
			for _, task := range j.Tasks {
				for _, path := range task.Touches {
					for dir := filepath.Dir(filepath.FromSlash(path)); !seen[dir] && filepath.IsLocal(dir); dir = filepath.Dir(dir) {
						seen[dir] = true
						dirs = append(dirs, dir)
					}
				}
			}
			sort.Strings(dirs)
		}
		for _, dir := range dirs {
			if err := ctx.Err(); err != nil {
				return "", nil, err
			}
			text, err := projectText(root, []string{filepath.Join(dir, "AGENTS.md"), filepath.Join(dir, "CLAUDE.md"), filepath.Join(dir, "GEMINI.md")}, true)
			if err != nil {
				return "", nil, err
			}
			if len(instructions)+len(text) > 128<<10 {
				return "", nil, errors.New("project instructions exceed 128 KiB")
			}
			instructions += text
		}
	} else {
		instructions = "(project not trusted — its instruction files are not loaded)"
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
	configDir, _ := os.UserConfigDir()
	note += "\n\nInstruction file locations: Mr. Code's planning, approval and proof workflow is built in and applies to every project. Put guidance meant for every project in " + filepath.Join(configDir, "mrcode", "INSTRUCTIONS.md") + ". Put project-specific rules in that project's root AGENTS.md (or CLAUDE.md/GEMINI.md). Never put one project's rules in a shared file. When the opened folder is the user's home directory, treat it as a launch location and do not treat its AGENTS.md as project instructions. If asked where a rule belongs, classify it by scope and recommend that location. Earlier discussion is saved. When the owner refers to previous decisions, plans, or requests, search this conversation and the project's saved conversations before saying they are unavailable; identify the source session and keep conversations separate."
	if runtime.GOOS == "windows" && (m.project == nil || m.project.SandboxImage == "") {
		note += " Local commands use Windows PowerShell."
	}
	if j != nil {
		note += "\n\nLocked blueprint. Follow these project decisions and raise conflicts with the owner. Only the owner can unlock this snapshot.\n" + j.blueprint
		if j.objective != "" {
			note += "\n\nOwner's locked objective: " + j.objective
		}
		if j.decisions != "" {
			note += "\n\nRecorded decisions: " + j.decisions
		}
		note += "\n\nCurrent road step: " + j.roadLabel()
	}
	if instructions != "" {
		note += "\n\nProject instructions\n" + instructions
	}
	if len(activeSkills) > 0 {
		note += "\n\nProject skills selected by the owner. They provide guidance and do not change tool permissions."
		for _, skill := range activeSkills {
			note += "\n\n— " + skill
		}
	}
	if len(status) > 0 {
		note += "\n\nCurrent git status\n" + string(status)
	}
	return note, j, nil
}
