package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/charmbracelet/x/ansi"
)

type roadStep int

const (
	roadUnderstand  roadStep = iota
	roadInvestigate roadStep = iota
	roadAgree       roadStep = iota
	roadBuild       roadStep = iota
	roadVerify      roadStep = iota
	roadClose       roadStep = iota
)

var roadLabels = [...]string{"understand", "investigate", "agree", "build", "verify", "close"}

type obligation struct {
	requirement string
	command     string
}

type job struct {
	id          string
	objective   string
	step        roadStep
	obligations []obligation
	decisions   string
}

type evidenceItem struct {
	status string
	passed bool
}

type jobStatus struct {
	step      roadStep
	summary   string
	details   string
	next      string
	pending   bool
	blocked   bool
	decisions string
}

func parseObligations(snapshot string) (string, []obligation) {
	var obligations []obligation
	var fence byte
	checkable := false
	for _, line := range strings.Split(snapshot, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			if fence == 0 {
				fence = line[0]
			} else if fence == line[0] {
				fence = 0
			}
			continue
		}
		if fence != 0 || !(strings.HasPrefix(line, "- [ ] ") || strings.HasPrefix(line, "- [x] ") || strings.HasPrefix(line, "- [X] ")) {
			continue
		}
		requirement, command, ok := strings.Cut(line[6:], " :: ")
		requirement, command = strings.TrimSpace(requirement), strings.TrimSpace(command)
		if requirement != "" {
			obligations = append(obligations, obligation{requirement, command})
			checkable = checkable || ok && command != ""
		}
	}
	if !checkable {
		obligations = nil
	}
	if snapshot == "" {
		return "", obligations
	}
	h := sha256.Sum256([]byte(snapshot))
	id := fmt.Sprintf("%x", h[:])
	return id, obligations
}

func (m *model) loadJob() (*job, error) {
	data, err := os.ReadFile(filepath.Join(m.stateDir, "blueprint.md"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	snapshot := string(data)
	id, obligations := parseObligations(snapshot)
	if id == "" {
		return nil, nil
	}
	j := &job{id: id, step: roadBuild, obligations: obligations}
	objective, err := os.ReadFile(filepath.Join(m.stateDir, "jobs", id, "objective"))
	if err == nil {
		j.objective = string(objective)
	}
	decisions, err := os.ReadFile(filepath.Join(m.stateDir, "jobs", id, "decisions"))
	if err == nil {
		j.decisions = string(decisions)
	}
	stepData, err := os.ReadFile(filepath.Join(m.stateDir, "jobs", id, "step"))
	if err == nil {
		for s := roadUnderstand; s <= roadClose; s++ {
			if roadLabels[s] == strings.TrimSpace(string(stepData)) {
				j.step = s
				break
			}
		}
	}
	return j, nil
}

func (m *model) saveJobStep(j *job) error {
	dir := filepath.Join(m.stateDir, "jobs", j.id)
	return writeState(filepath.Join(dir, "step"), []byte(roadLabels[j.step]), false)
}

func (j *job) evaluate(ctx context.Context, stateDir string, projectWorkspace func(context.Context) string, messages []provider.Message) (jobStatus, error) {
	workspace := ""
	if projectWorkspace != nil {
		workspace = projectWorkspace(ctx)
	}
	var runs []provider.Execution
	dir := filepath.Join(stateDir, "jobs", j.id)
	files, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return jobStatus{}, err
	}
	for _, file := range files {
		if !file.Type().IsRegular() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil {
			return jobStatus{}, err
		}
		var run provider.Execution
		if err := json.Unmarshal(data, &run); err != nil {
			return jobStatus{}, err
		}
		if run.Plan == j.id {
			runs = append(runs, run)
		}
	}
	latest := make(map[string]evidenceItem)
	var recent []string
	for i := len(runs) - 1; i >= 0; i-- {
		run := runs[i]
		state := evidenceItem{status: run.Status}
		if run.ExitCode != nil {
			state.status += fmt.Sprintf(" (exit %d)", *run.ExitCode)
		}
		switch {
		case run.Status != "passed":
		case run.Workspace == "" || workspace == "":
			state.status += " · workspace match unknown"
		case run.Workspace != workspace:
			state.status += " · stale after workspace change"
		case run.ExitCode != nil && *run.ExitCode == 0:
			state.status += " · matches tracked and unignored files"
			state.passed = true
		}
		command := strings.TrimSpace(run.Command)
		if _, ok := latest[command]; !ok {
			latest[command] = state
		}
		if len(recent) < 10 {
			recent = append(recent, state.status+"\n  "+ansi.Strip(command))
		}
	}
	if len(recent) == 0 {
		recent = append(recent, "No command evidence has been recorded for this scope.")
	}
	s := jobStatus{step: j.step, details: strings.Join(recent, "\n"), decisions: j.decisions}
	if len(j.obligations) == 0 {
		s.summary = "Open · no acceptance checks defined in the locked blueprint"
		s.pending = true
		return s, nil
	}
	var rows []string
	passed, blocked, next := 0, false, ""
	for _, check := range j.obligations {
		state := latest[check.command]
		switch {
		case check.command == "":
			state.status = "needs a check in the locked plan"
		case state.status == "":
			state.status = "pending"
		}
		if state.passed {
			passed++
		} else {
			if strings.Contains(state.status, "stale") || strings.Contains(state.status, "exit") {
				blocked = true
			}
			if next == "" {
				next = check.requirement
			}
		}
		rows = append(rows, ansi.Strip(state.status+" · "+check.requirement+"\n  "+check.command))
	}
	s.pending = passed < len(j.obligations)
	s.blocked = blocked || s.pending
	s.next = next
	s.summary = fmt.Sprintf("%d/%d locked checks passed", passed, len(j.obligations))
	if s.pending {
		s.summary += " · Open · Next: " + ansi.Strip(next)
	} else {
		s.summary += " · Verified"
	}
	s.details = strings.Join(rows, "\n") + "\n\nRecent command results\n" + s.details
	return s, nil
}

func (j *job) advance(to roadStep) error {
	if to < j.step {
		return fmt.Errorf("cannot move backward from %s to %s", roadLabels[j.step], roadLabels[to])
	}
	j.step = to
	return nil
}

func (j *job) roadLabel() string {
	if j == nil || j.step > roadClose {
		return ""
	}
	return roadLabels[j.step]
}
