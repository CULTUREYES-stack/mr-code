package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	tea "github.com/charmbracelet/bubbletea"
)

type workerDoneMsg struct{}

// workerTurn is one step of the background worker: it drives the next unproven
// task, or stops when there is nothing left or the owner stopped it.
type workerTurn struct {
	text   string // what the worker tells the model
	action string
	task   string
}

// workerMsg returns the next thing the worker should do. It reads the board, not
// the conversation, so the owner can talk meanwhile without disturbing it. It
// returns no message when the job is done, blocked, or the owner stopped it.
func (m *model) workerStep() (workerTurn, bool) {
	if !m.blueprintLocked || m.workerStopped {
		return workerTurn{}, false
	}
	s := m.readSpec()
	if len(s.Tasks) == 0 {
		return workerTurn{}, false
	}
	board, err := m.evaluateSpec(context.Background(), s)
	if err != nil {
		return workerTurn{}, false
	}
	m.board = board
	if !board.Pending {
		return workerTurn{}, false
	}
	// A task in focus that is already proven moves on; an unproven one is the
	// next piece of work.
	id := ""
	for _, row := range board.Rows {
		if row.State == "proven" {
			continue
		}
		if row.State == "waiting" {
			continue
		}
		id = row.ID
		break
	}
	if id == "" {
		return workerTurn{}, false
	}
	task, ok := s.Task(id)
	if !ok {
		return workerTurn{}, false
	}
	// The worker is told the task, its wire, its scope and its check. It is not
	// asked to decide what to do next: the spec already did.
	var b strings.Builder
	fmt.Fprintf(&b, "Work on task %s: %s\n", task.ID, task.Name)
	if len(task.Needs) > 0 {
		fmt.Fprintf(&b, "It stands on task %s, which is already proven. Keep what it decided.\n", strings.Join(task.Needs, ", "))
	}
	if len(task.Touches) > 0 {
		fmt.Fprintf(&b, "Only change: %s. Nothing outside that.\n", strings.Join(task.Touches, ", "))
	}
	if task.Scope != "" {
		fmt.Fprintf(&b, "What to get right here: %s\n", task.Scope)
	}
	if task.Check != "" {
		fmt.Fprintf(&b, "When done, run this exact command through run_command: %s\n", task.Check)
		fmt.Fprintf(&b, "A task is not done until that command passes on the code as it is now. If it fails, fix the cause, not the check.\n")
	}
	b.WriteString("When the work for this task is finished, stop and say so in one line.")
	return workerTurn{text: b.String(), action: "work", task: task.ID}, true
}

// startWorker runs the tasks in order, without asking between them. The owner
// can keep typing; their messages are queued and answered between steps.
func (m *model) startWorker() tea.Cmd {
	if m.workerRunning {
		m.status = "The worker is already running · /stop to stop it"
		return nil
	}
	if !m.blueprintLocked {
		m.addBlock("notice", "Worker", "Lock a spec first with /plan and the card's [Y].")
		return nil
	}
	if m.client == nil || m.modelName == "" {
		m.addBlock("notice", "Worker", "Connect a model first with /connect.")
		return nil
	}
	m.workerRunning = true
	m.workerStopped = false
	m.workerStarted = time.Now()
	m.addBlock("notice", "Worker started", "Working through the locked tasks in order. You can keep typing; your messages are answered between steps. /stop stops it.")
	return m.workerStepCmd()
}

// workerStepCmd asks the model to do the current task. Its completion comes back
// as a workerDoneMsg so the loop can decide the next step on the main loop.
func (m *model) workerStepCmd() tea.Cmd {
	step, ok := m.workerStep()
	if !ok {
		return func() tea.Msg { return workerDoneMsg{} }
	}
	m.workerTask = step.task
	// The worker's turn runs through the same path as any other, so the gate,
	// the approvals and the evidence all apply to it.
	return m.runTurn(step.text, step.action)
}

// stopWorker stops the loop and the turn it is running. What was done stays
// done; nothing is undone silently.
func (m *model) stopWorker(reason string) {
	if !m.workerRunning {
		return
	}
	m.workerRunning = false
	m.workerStopped = true
	if m.cancelTurn != nil {
		m.cancelTurn()
	}
	elapsed := time.Since(m.workerStarted).Truncate(time.Second)
	m.addBlock("notice", "Worker stopped", fmt.Sprintf("%s after %s. What was proven stays proven; nothing was undone. /work starts again from the next open task.", reason, elapsed))
}

// workerSummary is the line the header shows while the worker runs, so the owner
// always knows whether it is moving and on what. Every value comes from the
// evaluator or the clock, never from a cached string.
func (m *model) workerSummary() string {
	if !m.workerRunning {
		return ""
	}
	task := m.workerTask
	if task == "" {
		task = "starting"
	} else {
		task = "task " + task
	}
	return fmt.Sprintf("worker %s · %s · %d/%d proven",
		time.Since(m.workerStarted).Truncate(time.Second), task, m.board.Proven, m.board.Total)
}

// specTaskNames returns the task names for use in a message, without repeating
// the id, so the owner reads words rather than numbers.
func specTaskNames(s spec.Spec, ids []string) string {
	var names []string
	for _, id := range ids {
		if t, ok := s.Task(id); ok {
			names = append(names, t.Name)
		}
	}
	return strings.Join(names, ", ")
}
