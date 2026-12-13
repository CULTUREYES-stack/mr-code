package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type workerDoneMsg struct{ err error }

// workerTurn carries only screen state. The shared flow owns all instructions
// about what to change and what counts as proof.
type workerTurn struct {
	task string
	err  error
}

func (m *model) workerStep() (workerTurn, bool) {
	if !m.blueprintLocked || m.workerStopped {
		return workerTurn{}, false
	}
	s := m.readSpec()
	if len(s.Tasks) == 0 {
		return workerTurn{err: errors.New("the locked plan has no acceptance checks")}, false
	}
	board, err := m.evaluateSpec(context.Background(), s)
	if err != nil {
		return workerTurn{err: err}, false
	}
	m.board = board
	return workerTurn{task: board.NextID}, board.Pending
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
		return func() tea.Msg { return workerDoneMsg{err: step.err} }
	}
	m.workerTask = step.task
	// The worker's turn runs through the same path as any other, so the gate,
	// the approvals and the evidence all apply to it.
	m.busy = true
	m.status = "Waiting for model · Esc cancels"
	return m.runTurn("Continue the locked plan from its recorded proof.", "worker")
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
	task := m.board.NextID
	if task == "" {
		task = m.workerTask
	}
	if task == "" {
		task = "starting"
	} else {
		task = "task " + task
	}
	return fmt.Sprintf("worker %s · %s · %d/%d proven",
		time.Since(m.workerStarted).Truncate(time.Second), task, m.board.Proven, m.board.Total)
}
