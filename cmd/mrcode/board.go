package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/charmbracelet/x/ansi"
)

// maxTries is how many times a task's check may fail, each time on changed
// files, before the task is set aside for this round and the work moves on.
// 0, as it comes, sets none aside: the work stays until the cause is mended.
// The whole plan is still proven only at 100%.
var maxTries = 0

// withTries keeps the tries setting as it is now for a board read that may
// still run when the owner changes it.
func withTries(ctx context.Context) context.Context {
	return context.WithValue(ctx, triesKey{}, maxTries)
}

type triesKey struct{}

func triesAllowed(ctx context.Context) int {
	if tries, ok := ctx.Value(triesKey{}).(int); ok {
		return tries
	}
	return maxTries
}

// failedTimes counts tries, beside the owner's limit when there is one.
func failedTimes(tries int) string {
	switch {
	case maxTries > 0:
		return fmt.Sprintf("failed %d of %d tries", tries, maxTries)
	case tries == 1:
		return "failed once"
	}
	return fmt.Sprintf("failed %d times", tries)
}

// openAfter is the state of a task the work went past.
func openAfter(row taskRow) string {
	if row.Tries == 0 {
		return "open"
	}
	return "open · " + failedTimes(row.Tries)
}

// taskBoard is what the owner sees: every task, its state, and what still blocks
// the plan. It is the single answer every screen reads, so the header, the
// cards and /proof can never disagree.
//
// A task is built when its latest check passed. Built tasks stay built while
// the rest of the work goes on; the plan is proven only by the final proof,
// which runs every check on one set of files.
type taskBoard struct {
	SpecID      string
	WorkspaceID string
	Rows        []taskRow
	Built       int
	Proven      int
	Total       int
	Next        string
	NextID      string
	NextName    string
	// Ready: every open task whose upstream tasks are done, in plan order;
	// the first is NextID. One that passed before and broke is listed only
	// as NextID.
	Ready []string
	// Reopened marks a current task that was built before and broke: its
	// neighbours' files may be changed to mend it.
	Reopened bool
	Pending  bool
	// FinalDue: every task is built or set aside; the final proof runs next.
	FinalDue bool
	// Closed: the plan was proven and filed in this turn.
	Closed  bool
	Aside   []string
	Judged  []string
	Details string
	// Open is what still lacks proof after every check passed together: until
	// it is empty nothing reads as proven.
	Open string
	// Review is what the last look tried and found, one line each.
	Review string
}

type taskRow struct {
	ID     string
	Name   string
	State  string // proven, built, open, reopened, aside, waiting, judged
	Check  string
	Note   string // scope note, shown on the active card
	Passed bool
	Tries  int
	Why    string   // what the last failed check said
	Seen   []string // what Mr. Code saw of it beside its check
	Mended []string // the faults it was repaired of, as /proof tells them
}

// Count is the short count every screen shows: built while the work runs,
// proven only after the final proof.
func (b taskBoard) Count() string {
	checked := b.Total - len(b.Judged)
	if b.Proven > 0 && b.Proven == checked {
		return fmt.Sprintf("%d/%d proven", b.Proven, checked)
	}
	return fmt.Sprintf("%d/%d built", b.Built, checked)
}

// Summary is the one line every screen can show.
func (b taskBoard) Summary() string {
	if b.Total == 0 {
		return "Locked · no checks in the blueprint"
	}
	checked := b.Total - len(b.Judged)
	var line string
	switch {
	case b.Closed:
		line = fmt.Sprintf("%d/%d proven · closed", b.Proven, checked)
	case b.Proven > 0 && b.Proven == checked:
		line = fmt.Sprintf("%d/%d proven", b.Proven, checked)
	case b.Open != "":
		line = fmt.Sprintf("%d/%d built · last look next", b.Built, checked)
	case b.FinalDue:
		line = fmt.Sprintf("%d/%d built · final check next", b.Built, checked)
	default:
		line = fmt.Sprintf("%d/%d built", b.Built, checked)
		if b.Next != "" {
			line += " · next: " + b.Next
		}
	}
	if len(b.Aside) > 0 && !b.FinalDue {
		line += " · left open: " + strings.Join(b.Aside, ", ")
	}
	if len(b.Judged) > 0 && !b.Pending {
		line += " · you judge: " + strings.Join(b.Judged, ", ") + " (/close when satisfied)"
	}
	return line
}

// passState is the plan's record of its final proofs. Rounds start again after
// a final proof finds a break, so set-aside tasks get their tries again.
type passState struct {
	Round        int         `json:"round"`
	RoundStarted string      `json:"round_started,omitempty"`
	Final        *finalProof `json:"final,omitempty"`
	LastFailed   *finalProof `json:"last_failed,omitempty"`
}

type finalProof struct {
	Workspace string   `json:"workspace"`
	At        string   `json:"at"`
	Failed    []string `json:"failed,omitempty"`
	Same      int      `json:"same,omitempty"` // times in a row it failed alike on the same files
	// ProofVersion is the rule this proof was earned under.
	ProofVersion int `json:"proof_version,omitempty"`
}

func (m *model) passPath(planID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "pass.json")
}

func (m *model) readPass(planID string) (passState, error) {
	var state passState
	data, err := os.ReadFile(m.passPath(planID))
	if os.IsNotExist(err) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	return state, json.Unmarshal(data, &state)
}

func (m *model) savePass(planID string, state passState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := writeState(m.passPath(planID), data, false); err != nil {
		return err
	}
	m.noteProgress()
	return nil
}

// evaluateSpec is the one evaluator. From the recorded checks it answers what
// is built, what was set aside, what is next, and whether the plan is proven.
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
	state, err := m.readPass(s.ID)
	if err != nil {
		return board, err
	}
	roundStart, _ := time.Parse(time.RFC3339Nano, state.RoundStarted)
	receipts := map[string][]provider.Execution{}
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
		if json.Unmarshal(data, &run) != nil || run.Plan != s.ID {
			continue
		}
		for _, task := range s.Tasks {
			if (run.Task == "" || run.Task == task.ID) && strings.TrimSpace(run.Command) != "" && strings.TrimSpace(task.Check) == strings.TrimSpace(run.Command) {
				receipts[task.ID] = append(receipts[task.ID], run)
			}
		}
	}
	passed := func(run provider.Execution) bool {
		return run.Status == "passed" && run.ExitCode != nil && *run.ExitCode == 0 && run.ProofVersion == currentProofVersion && run.Task != ""
	}
	built, aside, judged, reopened := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	tries := map[string]int{}
	for _, task := range s.Tasks {
		if task.Unproved {
			judged[task.ID] = true
			board.Judged = append(board.Judged, task.ID)
			continue
		}
		runs := receipts[task.ID] // newest first
		if len(runs) > 0 && passed(runs[0]) && !m.madeGone(s.ID, task.ID) {
			built[task.ID] = true
			board.Built++
			continue
		}
		// A try is the task's own check failing (failed, timed out, or
		// changing files it must not) on files that changed since the last
		// try, in this round, since the task last passed. Re-checks and the
		// final proof only find breaks; they never spend a task's tries.
		seen := map[string]bool{}
		for _, run := range runs {
			// Opened again because the design changed, not because it broke: it
			// has only its own files, and its tries begin here.
			if run.By == "design" {
				break
			}
			if passed(run) {
				reopened[task.ID] = true
				break
			}
			at, _ := time.Parse(time.RFC3339Nano, run.At)
			if run.Task != task.ID || run.By == "neighbour" || run.By == "final" || run.By == "owner" || !roundStart.IsZero() && at.Before(roundStart) || seen[run.Workspace] {
				continue
			}
			if run.Status != "failed" && run.Status != "interrupted" && run.Status != "unverified" {
				continue
			}
			seen[run.Workspace] = true
			tries[task.ID]++
		}
		if allowed := triesAllowed(ctx); allowed > 0 && tries[task.ID] >= allowed {
			aside[task.ID] = true
			board.Aside = append(board.Aside, task.ID)
		}
	}
	checked := board.Total - len(board.Judged)
	finalHolds := false
	if state.Final != nil && state.Final.ProofVersion == currentProofVersion && board.Built == checked && m.project != nil {
		board.WorkspaceID = m.project.Workspace(ctx)
		finalHolds = board.WorkspaceID != "" && board.WorkspaceID == state.Final.Workspace
	}
	ready := func(task spec.Task) bool {
		for _, need := range task.Needs {
			if !built[need] && !aside[need] && !judged[need] {
				return false
			}
		}
		return true
	}
	for _, task := range s.Tasks {
		if judged[task.ID] || built[task.ID] || aside[task.ID] || !ready(task) {
			continue
		}
		if board.NextID != "" {
			// One that passed before and broke is mended alone, as the current task.
			if !reopened[task.ID] {
				board.Ready = append(board.Ready, task.ID)
			}
			continue
		}
		board.Ready = append(board.Ready, task.ID)
		board.NextID, board.NextName = task.ID, task.Name
		board.Next = strings.TrimSpace(task.ID + " " + task.Name)
		board.Reopened = reopened[task.ID]
	}
	var evidence string
	if finalHolds {
		board.Open, evidence = m.reviewEvidence(s, board.WorkspaceID)
		if board.Open == "" {
			board.Proven = checked
		}
	}
	board.Pending = checked > 0 && !finalHolds
	board.FinalDue = board.Pending && board.NextID == "" && board.Built+len(board.Aside) == checked
	for _, task := range s.Tasks {
		row := taskRow{ID: task.ID, Name: task.Name, Check: task.Check, Note: task.Scope, Tries: tries[task.ID]}
		switch {
		case judged[task.ID]:
			row.State = "judged"
		case finalHolds && board.Open == "":
			row.State, row.Passed = "proven", true
		case built[task.ID]:
			row.State, row.Passed = "built", true
		case aside[task.ID]:
			row.State = "aside"
		case task.ID == board.NextID && reopened[task.ID]:
			row.State = "reopened"
		case task.ID == board.NextID:
			row.State = "open"
		default:
			row.State = "waiting"
		}
		if seen, found := m.lastSighting(s.ID, task); found && row.Passed {
			row.Seen = seen.Facts
		}
		if !row.Passed && row.Tries > 0 {
			_, row.Why = m.lastFailure(s.ID, task)
		}
		board.Rows = append(board.Rows, row)
		board.Details += rowLine(row) + "\n"
	}
	board.Review = evidence
	board.Details += evidence
	if board.Open != "" {
		board.Details += "Still open: " + board.Open + "\n"
	}
	for _, cause := range m.causes(s.ID) {
		line := "Task " + cause.Task + " · the fault was in " + strings.TrimSpace(faultPlaces[cause.Where].named+" "+cause.Line) + ": " + ansi.Strip(sentence(cause.Shown)) + "\n"
		board.Details += line
		if i := slices.IndexFunc(board.Rows, func(row taskRow) bool { return row.ID == cause.Task && row.Passed }); i >= 0 {
			board.Rows[i].Mended = append(board.Rows[i].Mended, line)
		}
	}
	return board, nil
}

// readSpec loads the locked blueprint and reads its tasks, wires and scopes.
func (m *model) readSpec() spec.Spec {
	_, plan, _, _ := m.openPlan()
	return plan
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
		// What it said before may no longer hold.
		logEvent("plan", "the board could not be read", err)
		board = taskBoard{}
	}
	m.board = board
}

// Receipts written before these checks were unified cannot establish proof.
const currentProofVersion = 2

// brief is the board a model works from: number, name and state of each open
// task, and the numbers of the finished ones, whose names are in the plan.
// What they were repaired of stays in /proof. The check of the task at hand is
// told beside it.
func (b taskBoard) brief() string {
	details := b.Details
	var done []string
	for _, row := range b.Rows {
		if row.Passed {
			done = append(done, row.ID)
			for _, gone := range append(row.Mended, rowLine(row)+"\n") {
				details = strings.Replace(details, gone, "", 1)
			}
			continue
		}
		short := row
		short.Check, short.Seen = "", nil
		details = strings.Replace(details, rowLine(row)+"\n", rowLine(short)+"\n", 1)
	}
	if len(done) > 0 {
		details = "✓ Finished: " + strings.Join(done, ", ") + "\n" + details
	}
	return details
}

// rowLine is how one task reads on the board and in /proof.
func rowLine(row taskRow) string {
	symbol := "·"
	switch row.State {
	case "proven":
		symbol = "✓"
	case "built":
		symbol = "✓"
	case "reopened", "aside":
		symbol = "!"
	case "open", "waiting":
		symbol = "▸"
	case "judged":
		symbol = "?"
	}
	state := row.State
	switch {
	case row.State == "aside":
		state = openAfter(row)
	case row.State == "judged":
		state = "you judge"
	case row.Tries > 0:
		state += " · " + failedTimes(row.Tries)
	}
	line := fmt.Sprintf("%s %s %s · %s", symbol, row.ID, row.Name, state)
	if row.Check != "" {
		line += "  " + ansi.Strip(row.Check)
	}
	for _, fact := range row.Seen {
		line += "\n    seen: " + ansi.Strip(fact)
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
		// Receipts are named by time; the plan's other files are not receipts.
		if name := f.Name(); f.Type().IsRegular() && strings.HasSuffix(name, ".json") && name[0] >= '0' && name[0] <= '9' {
			paths = append(paths, filepath.Join(dir, f.Name()))
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(paths)))
	return paths, nil
}
