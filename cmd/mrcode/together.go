package main

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

// together is what Coders at work at the same time share. Their steps run at
// once, each on its own task's files; a check runs only while none of them
// changes a file.
type together struct {
	// gate is held while a step is judged, never while it runs.
	gate sync.Mutex

	mu      sync.Mutex
	steps   []*coderStep // changing files now
	still   bool         // a check holds the files
	waiting int          // checks waiting for the steps to end
	unsure  []string     // changed while several commands ran, by one of them
}

// coderStep is one step that may change files, and what ran beside it.
type coderStep struct {
	task    string
	command bool
	beside  map[string]bool // task, and whether a command of its ran
	began   time.Time
}

type coderStepKey struct{}

type judgingKey struct{}

// judge takes the gate while a step is judged, and marks the context with it.
func (g *together) judge(ctx context.Context) (context.Context, func()) {
	g.gate.Lock()
	return context.WithValue(ctx, judgingKey{}, g), g.gate.Unlock
}

// asking gives the gate back while the owner reads a card, so the others'
// steps go on; the returned function takes it again.
func asking(ctx context.Context) func() {
	g, _ := ctx.Value(judgingKey{}).(*together)
	if g == nil {
		return func() {}
	}
	g.gate.Unlock()
	return g.gate.Lock
}

const stepWait = 15 * time.Millisecond

// mainStepMost is how long a check waits for a command of Main's own. One that
// runs on, a server for example, holds no check: files changed under a check
// make it run again.
var mainStepMost = time.Minute

func (g *together) wait(ctx context.Context, free func() bool) error {
	for {
		g.mu.Lock()
		ok := free()
		g.mu.Unlock()
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(stepWait):
		}
	}
}

// change starts a step that may change files, once no check holds or waits
// for them. The returned function ends it.
func (g *together) change(ctx context.Context, task string, command bool) (*coderStep, func(), error) {
	s := &coderStep{task: task, command: command, beside: map[string]bool{}}
	err := g.wait(ctx, func() bool {
		if g.still || g.waiting > 0 {
			return false
		}
		for _, other := range g.steps {
			s.beside[other.task] = s.beside[other.task] || other.command
			other.beside[task] = other.beside[task] || command
		}
		s.began = time.Now()
		g.steps = append(g.steps, s)
		return true
	})
	return s, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.steps = slices.DeleteFunc(g.steps, func(o *coderStep) bool { return o == s })
	}, err
}

// hold keeps the files still for a check, once the steps at work have ended.
func (g *together) hold(ctx context.Context) (func(), error) {
	g.mu.Lock()
	g.waiting++
	g.mu.Unlock()
	err := g.wait(ctx, func() bool {
		if g.still || slices.ContainsFunc(g.steps, func(s *coderStep) bool { return s.task != "" || time.Since(s.began) < mainStepMost }) {
			return false
		}
		g.still = true
		return true
	})
	g.mu.Lock()
	g.waiting--
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		g.still = false
		g.mu.Unlock()
	}, err
}

// ranBeside says whether this step ran while that task's Coder changed files,
// and whether any other Coder's command ran meanwhile.
func (g *together) ranBeside(ctx context.Context, task string) (its, anyCommand bool) {
	s, _ := ctx.Value(coderStepKey{}).(*coderStep)
	if s == nil {
		return false, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	_, its = s.beside[task]
	for _, command := range s.beside {
		anyCommand = anyCommand || command
	}
	return its, anyCommand
}

func (g *together) notSure(files []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, f := range files {
		if !slices.Contains(g.unsure, f) {
			g.unsure = append(g.unsure, f)
		}
	}
}

// settleShared asks, once the files are still, for what changed outside every
// task while several commands ran: a yes adds it to the task checked now. A no
// leaves it recorded, as any other change outside the plan.
func (m *model) settleShared(ctx context.Context, task spec.Task) error {
	g := &m.lanes.together
	g.mu.Lock()
	files := slices.Clone(g.unsure)
	g.mu.Unlock()
	if len(files) == 0 || m.project == nil {
		return nil
	}
	ctx, judged := g.judge(ctx)
	defer judged()
	plan := m.readSpec()
	after, err := m.project.FileSums(ctx)
	if err != nil {
		return err
	}
	left, err := m.stillOutside(ctx, plan.ID, after)
	if err != nil {
		return err
	}
	left = slices.DeleteFunc(left, func(f string) bool { return !slices.Contains(files, f) })
	g.mu.Lock()
	g.unsure = slices.DeleteFunc(g.unsure, func(f string) bool { return slices.Contains(files, f) })
	g.mu.Unlock()
	if len(left) == 0 {
		return nil
	}
	_, err = m.openForTask(ctx, plan, task, wholeFolders(left, nil, after), " It changed while several tasks were built at the same time, by a command of one of them.")
	return err
}

// isCheckOf says whether this step runs the task's own check, and whether it
// runs nothing else.
func (m *model) isCheckOf(task spec.Task, call provider.ToolCall) (runs, alone bool) {
	if call.Name != "run_command" || m.project == nil {
		return false, false
	}
	commands := commandsFromArgs(call.Arguments)
	runs = slices.ContainsFunc(commands, func(command string) bool {
		return strings.TrimSpace(m.project.PlainCommand(command)) == task.Check
	})
	return runs, runs && len(commands) == 1
}

// filesInWork are the files and folders of the tasks being built, but for this
// one: no command of another's changes them. A task that names no files closes
// none; what changes beside it is noticed after the command.
func (m *model) filesInWork(own string) []string {
	var files []string
	plan := m.readSpec()
	for _, id := range m.buildingNow() {
		if task, ok := plan.Task(id); ok && id != own {
			files = append(files, task.Touches...)
		}
	}
	return files
}

// buildingNow names the tasks Coders are at work on.
func (m *model) buildingNow() []string {
	var ids []string
	for _, l := range m.lanesActive() {
		if l.label == "Coder" {
			ids = append(ids, l.tasks...)
		}
	}
	return ids
}

// canJoin names the open tasks another Coder can start on now, beside those
// at work: nothing they need is open, and no file is shared.
func (m *model) canJoin(plan spec.Spec, board taskBoard) []string {
	var out []string
	for _, id := range board.Ready {
		if m.joins(plan, board, id) == "" {
			out = append(out, id)
		}
	}
	return out
}

// joins says why a task cannot be built beside those at work, or "".
func (m *model) joins(plan spec.Spec, board taskBoard, id string) string {
	set := []string{id}
	for _, other := range m.buildingNow() {
		if other == id {
			return "task " + id + " is being built now"
		}
		if slices.Contains(board.Ready, other) {
			set = append(set, other)
		}
	}
	for _, l := range m.lanesActive() {
		if l.label == "Coder" && len(l.tasks) == 0 {
			return "the task being fixed is built alone"
		}
	}
	if len(set) == 1 {
		return ""
	}
	if i := slices.Index(set, board.NextID); i > 0 {
		set[0], set[i] = set[i], set[0]
	}
	return sideBySide(plan, board, set, m.besideNowMost())
}
