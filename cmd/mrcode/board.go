package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/charmbracelet/x/ansi"
)

// evidenceItem is the state of one task's latest result.
type evidenceItem struct {
	status string
	passed bool
}

// taskBoard is what the owner sees: every task, its state, and what still blocks
// the job. It is the single answer every screen reads, so the header, the cards
// and /proof can never disagree.
type taskBoard struct {
	SpecID   string
	Rows     []taskRow
	Proven   int
	Total    int
	Next     string
	NextName string
	Pending  bool
	Blocked  bool
	Stale    []string
	Details  string
}

type taskRow struct {
	ID     string
	Name   string
	State  string // proven, stale, pending, failed, waiting
	Check  string
	Note   string // scope note, shown on the active card
	Passed bool
}

// Summary is the one line every screen can show.
func (b taskBoard) Summary() string {
	if b.Total == 0 {
		return "Locked · no checks in the blueprint"
	}
	line := fmt.Sprintf("%d/%d proven", b.Proven, b.Total)
	if b.Pending {
		line += " · Open"
		if b.Next != "" {
			line += " · next: " + b.Next
		}
	} else {
		line += " · Verified"
	}
	return line
}

// readSpec loads the locked blueprint and reads its tasks, wires and scopes.
func (m *model) readSpec() spec.Spec {
	data, err := os.ReadFile(filepath.Join(m.stateDir, "blueprint.md"))
	if err != nil {
		return spec.Spec{}
	}
	return spec.Parse(string(data))
}

// recordTaskEvidence stores a result against the task it belongs to, bound to the
// workspace that produced it, so a later edit can make it stale.
func (m *model) recordTaskEvidence(taskID string, run provider.Execution) error {
	run.Task = taskID
	return m.recordExecution(run)
}

// evaluateSpec is the one evaluator. It answers, from recorded results and the
// current workspace: what is proven, what is stale, what may start now, and what
// still blocks the job. Cumulative proof and blast radius both live here, so
// there is one rule rather than two mechanisms.
func (m *model) evaluateSpec(ctx context.Context, s spec.Spec) (taskBoard, error) {
	board := taskBoard{SpecID: s.ID, Total: len(s.Tasks)}
	if len(s.Tasks) == 0 {
		return board, nil
	}
	workspace := ""
	if m.project != nil {
		workspace = m.project.Workspace(ctx)
	}

	// Latest result per task, newest first. Facts live in the project SOT
	// (.mrcode/sot); older sessions kept them in the app state dir, read too so
	// nothing already recorded is lost.
	latest := map[string]evidenceItem{}
	paths, err := m.evidenceFiles(s.ID)
	if err != nil {
		return board, err
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return board, err
		}
		var run provider.Execution
		if err := json.Unmarshal(data, &run); err != nil {
			continue
		}
		if run.Task == "" || run.Plan != s.ID {
			continue
		}
		if _, seen := latest[run.Task]; seen {
			continue
		}
		state := evidenceItem{status: run.Status}
		switch {
		case run.Status != "passed":
			state.status = "failed"
		case workspace == "" || run.Workspace == "":
			state.status = "unknown"
		case run.Workspace != workspace:
			state.status = "stale"
		case run.ExitCode != nil && *run.ExitCode == 0:
			state.status = "proven"
			state.passed = true
		default:
			state.status = "failed"
		}
		latest[run.Task] = state
	}

	// Every task, in the order the owner wrote them.
	for _, t := range s.Tasks {
		state := latest[t.ID]
		row := taskRow{ID: t.ID, Name: t.Name, Check: t.Check, Note: t.Scope, Passed: state.passed}
		switch {
		case t.Unproved:
			row.State = "unproved"
		case state.status == "":
			if reason := s.Refuse(t.ID, provenSet(latest)); reason != "" {
				row.State = "waiting"
			} else {
				row.State = "pending"
			}
		case state.status == "stale":
			row.State = "stale"
			board.Stale = append(board.Stale, t.ID)
		case state.passed:
			row.State = "proven"
			board.Proven++
		default:
			row.State = state.status
		}
		board.Rows = append(board.Rows, row)
	}

	// Cumulative: a task is only proven if everything under it is proven too.
	for i := range board.Rows {
		row := &board.Rows[i]
		if !row.Passed {
			continue
		}
		for _, need := range s.Standing(row.ID) {
			if !latest[need].passed {
				row.State = "blocked"
				row.Passed = false
				board.Blocked = true
				if !contains(board.Stale, row.ID) {
					board.Stale = append(board.Stale, row.ID)
				}
				break
			}
		}
	}
	// Recount after the cumulative pass.
	board.Proven = 0
	for _, row := range board.Rows {
		if row.Passed {
			board.Proven++
		}
	}

	board.Pending = board.Proven < board.Total
	if id, ok := s.Next(provenSet(latest)); ok {
		board.Next = id
		if t, found := s.Task(id); found {
			board.NextName = t.Name
			board.Next = id + " " + t.Name
		}
	}
	for _, row := range board.Rows {
		board.Details += rowLine(row) + "\n"
	}
	return board, nil
}

// provenSet turns the latest results into the set of tasks that passed.
func provenSet(latest map[string]evidenceItem) map[string]bool {
	set := map[string]bool{}
	for id, item := range latest {
		if item.passed {
			set[id] = true
		}
	}
	return set
}

// rowLine is how one task reads on the board and in /proof.
func rowLine(row taskRow) string {
	symbol := "·"
	switch row.State {
	case "proven":
		symbol = "✓"
	case "failed":
		symbol = "✗"
	case "stale", "blocked":
		symbol = "!"
	case "pending", "waiting":
		symbol = "▸"
	case "unproved":
		symbol = "?"
	}
	line := fmt.Sprintf("%s %s %s · %s", symbol, row.ID, row.Name, row.State)
	if row.Check != "" {
		line += "  " + ansi.Strip(row.Check)
	}
	return line
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// evidenceFiles lists fact files for a plan newest-first: the project SOT first,
// then the legacy app-data location for older sessions.
func (m *model) evidenceFiles(plan string) ([]string, error) {
	dirs := []string{
		filepath.Join(m.root, ".mrcode", "sot", plan),
		filepath.Join(m.stateDir, "jobs", plan),
	}
	var paths []string
	for _, dir := range dirs {
		files, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		for _, f := range files {
			if f.Type().IsRegular() && strings.HasSuffix(f.Name(), ".json") {
				paths = append(paths, filepath.Join(dir, f.Name()))
			}
		}
	}
	sort.Slice(paths, func(i, j int) bool { return filepath.Base(paths[i]) > filepath.Base(paths[j]) })
	return paths, nil
}
