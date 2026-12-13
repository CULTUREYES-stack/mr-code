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
	SpecID       string
	WorkspaceID  string
	ScopePending bool
	Rows         []taskRow
	Proven       int
	Total        int
	Next         string
	NextID       string
	NextName     string
	Pending      bool
	Blocked      bool
	Stale        []string
	Details      string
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
	if b.ScopePending {
		return line + " · Scope check pending"
	}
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

// refreshBoard re-evaluates the locked blueprint and stores the result. It is
// called only at the moments proof can change — a check finished, a lock or
// unlock, /proof — never from View(). Evaluating runs git and hashes files, so
// doing it on every keystroke is what made the composer feel slow.
func (m *model) refreshBoard(ctx context.Context) {
	if !m.blueprintLocked || m.project == nil {
		return
	}
	board, err := m.evaluateSpec(ctx, m.readSpec())
	if err != nil {
		return
	}
	m.board = board
}

// Receipts written before these checks were unified cannot establish proof.
const currentProofVersion = 1

// evaluateSpec is the one evaluator. It answers, from recorded results and the
// current workspace: what is proven, what is stale, what may start now, and what
// still blocks the job. Cumulative proof and blast radius both live here, so
// there is one rule rather than two mechanisms.
func (m *model) evaluateSpec(ctx context.Context, s spec.Spec) (taskBoard, error) {
	board := taskBoard{SpecID: s.ID, Total: len(s.Tasks)}
	if len(s.Tasks) == 0 {
		board.Pending = s.ID != ""
		return board, nil
	}
	if err := s.Validate(); err != nil {
		board.Pending = true
		return board, err
	}
	workspace := ""
	if m.project != nil {
		workspace = m.project.Workspace(ctx)
	}

	board.WorkspaceID = workspace
	_, pendingErr := os.Stat(filepath.Join(m.stateDir, "jobs", s.ID, "scope-pending"))
	board.ScopePending = !os.IsNotExist(pendingErr)

	// Use receipts from the app's state directory to decide what is proven.
	// The project copy is a readable history alongside the editable workspace.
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
		if run.Plan != s.ID {
			continue
		}
		command := strings.TrimSpace(run.Command)
		if command == "" {
			continue
		}
		state := evidenceItem{status: run.Status}
		switch {
		case run.Status != "passed":
			state.status = "failed"
		case run.ProofVersion != currentProofVersion || run.Task == "":
			state.status = "stale"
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
		for _, task := range s.Tasks {
			if (run.Task != "" && run.Task != task.ID) || strings.TrimSpace(task.Check) != command {
				continue
			}
			if _, seen := latest[task.ID]; !seen {
				latest[task.ID] = state
			}
		}
	}

	// A successful check only counts when the full dependency chain passed.
	proven := make(map[string]bool, len(latest))
	for id, item := range latest {
		if !item.passed {
			continue
		}
		proven[id] = true
		for _, need := range s.Standing(id) {
			if !latest[need].passed {
				delete(proven, id)
				break
			}
		}
	}
	for _, t := range s.Tasks {
		state := latest[t.ID]
		row := taskRow{ID: t.ID, Name: t.Name, Check: t.Check, Note: t.Scope, Passed: proven[t.ID], State: state.status}
		switch {
		case t.Unproved:
			row.State = "unproved"
		case row.Passed:
			board.Proven++
		case state.passed:
			row.State = "blocked"
			board.Blocked = true
			board.Stale = append(board.Stale, t.ID)
		case state.status == "stale":
			board.Stale = append(board.Stale, t.ID)
		case state.status == "":
			row.State = "pending"
			if s.Refuse(t.ID, proven) != "" {
				row.State = "waiting"
			}
		}
		board.Rows = append(board.Rows, row)
		board.Details += rowLine(row) + "\n"
	}

	board.Pending = board.ScopePending || board.Proven < board.Total
	if id, ok := s.Next(proven); ok {
		task, _ := s.Task(id)
		board.NextID, board.NextName = id, task.Name
		board.Next = strings.TrimSpace(id + " " + task.Name)
	}
	return board, nil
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

// evidenceFiles lists local execution receipts, newest first.
func (m *model) evidenceFiles(plan string) ([]string, error) {
	dir := filepath.Join(m.stateDir, "jobs", plan)
	files, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, f := range files {
		if f.Type().IsRegular() && strings.HasSuffix(f.Name(), ".json") {
			paths = append(paths, filepath.Join(dir, f.Name()))
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(paths)))
	return paths, nil
}
