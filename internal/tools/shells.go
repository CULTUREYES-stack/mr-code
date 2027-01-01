package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

// A shell is a command that goes on by itself while the conversation goes
// on: started that way, or moved there by the owner while it ran.
type shell struct {
	id      int
	command string
	started time.Time
	out     *tailBuffer
	stop    context.CancelFunc
	mu      sync.Mutex
	ended   time.Time
	kept    bool // what it changed is in the undo history
	exit    int
	failed  string
	asked   bool // stopped with stop_shell, by the owner or with Mr. Code
	origin  string
	task    string
	// in is the shell's input line, for a command started in the background.
	in io.WriteCloser
}

// ShellView is what the owner and the model see of a shell.
type ShellView struct {
	ID      int
	Command string
	Started time.Time
	Ended   time.Time
	Running bool
	Exit    int
	// Failed says why it ended without an exit code of its own.
	Failed string
	// Asked: someone stopped it.
	Asked  bool
	Output string
	// Input: a line can be typed into it.
	Input bool
	// Origin is the conversation that started it, and Task the task of the
	// Coder that did.
	Origin, Task string
}

// Ending is the shell's state in a few words.
func (v ShellView) Ending() string {
	switch {
	case v.Running:
		return "running for " + time.Since(v.Started).Round(time.Second).String()
	case v.Failed != "":
		return v.Failed
	default:
		return fmt.Sprintf("ended with exit %d after %s", v.Exit, v.Ended.Sub(v.Started).Round(time.Second))
	}
}

type shells struct {
	mu   sync.Mutex
	next int
	all  []*shell
	// detach holds one channel for each command running in a turn now.
	detach map[chan struct{}]bool
}

// errDetached ends the wait for a command that goes on in the background.
var errDetached = errors.New("goes on in the background")

// errMovedLong is a command Mr. Code moved after it ran past AutoBackground.
var errMovedLong = fmt.Errorf("ran long and %w", errDetached)

type backgroundKey struct{}

// waitsKey marks a command the model gave its own timeout: it is waited for.
type waitsKey struct{}

type originKey struct{}

type shellTaskKey struct{}

// FromCoder names the task whose Coder starts the commands of this run.
func FromCoder(ctx context.Context, task string) context.Context {
	return context.WithValue(ctx, shellTaskKey{}, task)
}

// FromConversation names the conversation a turn's commands belong to.
func FromConversation(ctx context.Context, conversation string) context.Context {
	return context.WithValue(ctx, originKey{}, conversation)
}

// BackgroundLine opens the card's line for a command in the background.
const BackgroundLine = "In the background: "

// Background asks for a command that goes on while the conversation goes on.
func Background(ctx context.Context) context.Context {
	return context.WithValue(ctx, backgroundKey{}, true)
}

// leftRunning is said of a command that ended while a program it started goes on.
const leftRunning = "[Mr. Code] A program this command started is still running. It is not in /shells, and is not stopped with Mr. Code. What has to keep running goes in a background command of its own."

// follow runs the command. One asked for the background returns at once; one
// in the turn is waited for, until it ends, the turn stops, or the owner moves
// it to the background.
func (p *Project) follow(ctx context.Context, cmd *exec.Cmd, stop context.CancelFunc, command string, output *limitedBuffer, tail *tailBuffer, input io.WriteCloser, done func(error)) (int, error) {
	release := stayInPlace(cmd)
	if err := cmd.Start(); err != nil {
		release()
		return 0, err
	}
	finished := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		release()
		if errors.Is(err, exec.ErrWaitDelay) {
			// It ended well; a program it left running holds its output open.
			err = nil
			fmt.Fprint(cmd.Stdout, "\n"+leftRunning)
		}
		finished <- err
	}()
	strict, _ := ctx.Value(proofCommandKey{}).(bool)
	check, _ := ctx.Value(planCheckKey{}).(bool)
	if strict || check {
		// A check runs to its end in the turn: nobody moves it. It ends with
		// the turn that is stopped.
		defer context.AfterFunc(ctx, stop)()
		if seen, _ := ctx.Value(watchKey{}).(*Watch); seen != nil && seen.Card {
			ended := make(chan struct{})
			watched := make(chan struct{})
			go func() { defer close(watched); seen.watchCard(cmd.Process.Pid, ended) }()
			defer func() { close(ended); <-watched }()
		}
		return 0, p.waitCheck(cmd, command, output, finished)
	}
	moved := errDetached
	if background, _ := ctx.Value(backgroundKey{}).(bool); !background {
		detach := make(chan struct{})
		p.shells.mu.Lock()
		if p.shells.detach == nil {
			p.shells.detach = map[chan struct{}]bool{}
		}
		p.shells.detach[detach] = true
		p.shells.mu.Unlock()
		defer func() {
			p.shells.mu.Lock()
			delete(p.shells.detach, detach)
			p.shells.mu.Unlock()
		}()
		var later <-chan time.Time
		if waits, _ := ctx.Value(waitsKey{}).(bool); p.AutoBackground > 0 && !waits {
			timer := time.NewTimer(p.AutoBackground)
			defer timer.Stop()
			later = timer.C
		}
		select {
		case err := <-finished:
			return 0, err
		case <-ctx.Done():
			stop()
			return 0, <-finished
		case <-detach:
		case <-later:
			moved = errMovedLong
		}
	}
	output.quiet()
	p.shells.mu.Lock()
	p.shells.next++
	origin, _ := ctx.Value(originKey{}).(string)
	task, _ := ctx.Value(shellTaskKey{}).(string)
	s := &shell{id: p.shells.next, command: command, started: time.Now(), out: tail, stop: stop, origin: origin, task: task, in: input}
	p.shells.all = append(p.shells.all, s)
	p.shells.mu.Unlock()
	go func() {
		told := false
		err := whileQuiet(cmd, output, finished, func(time.Duration, bool) {
			if view, _ := p.Shell(s.id); !told && p.OnShellQuiet != nil {
				told = true
				p.OnShellQuiet(view)
			}
		})
		s.mu.Lock()
		s.ended = time.Now()
		switch {
		case cmd.ProcessState != nil && cmd.ProcessState.ExitCode() >= 0:
			s.exit = cmd.ProcessState.ExitCode()
		case s.asked:
			s.failed = "stopped, as asked"
		case err != nil:
			s.failed = "ended: " + err.Error()
		}
		s.mu.Unlock()
		done(err)
		s.mu.Lock()
		s.kept = true
		s.mu.Unlock()
		if p.OnShellEnd != nil {
			view, _ := p.Shell(s.id)
			p.OnShellEnd(view)
		}
	}()
	return s.id, moved
}

func (p *Project) view(s *shell) ShellView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return ShellView{ID: s.id, Command: s.command, Started: s.started, Ended: s.ended, Running: s.ended.IsZero(), Exit: s.exit, Failed: s.failed, Asked: s.asked, Output: p.secrets.hideOutput(s.out.String()), Origin: s.origin, Task: s.task, Input: s.in != nil}
}

// Shells lists this project's shells, the newest last.
func (p *Project) Shells() []ShellView {
	p.shells.mu.Lock()
	all := append([]*shell(nil), p.shells.all...)
	p.shells.mu.Unlock()
	views := make([]ShellView, len(all))
	for i, s := range all {
		views[i] = p.view(s)
	}
	return views
}

// Shell is one shell by its number.
func (p *Project) Shell(id int) (ShellView, bool) {
	for _, v := range p.Shells() {
		if v.ID == id {
			return v, true
		}
	}
	return ShellView{}, false
}

// end stops the shell because someone asked.
func (s *shell) end() {
	s.mu.Lock()
	s.asked = true
	s.mu.Unlock()
	s.stop()
}

// StopShell stops a shell and everything it started.
func (p *Project) StopShell(id int) bool {
	p.shells.mu.Lock()
	defer p.shells.mu.Unlock()
	for _, s := range p.shells.all {
		if s.id == id {
			s.end()
			return true
		}
	}
	return false
}

// CloseShells stops every shell: Mr. Code leaves nothing running behind him.
func (p *Project) CloseShells() {
	p.shells.mu.Lock()
	all := append([]*shell(nil), p.shells.all...)
	p.shells.mu.Unlock()
	for _, s := range all {
		s.end()
	}
	// Its end first, then what undo keeps of it, which a large project makes slower.
	ending, keeping := time.Now().Add(3*time.Second), time.Now().Add(15*time.Second)
	for _, s := range all {
		for {
			s.mu.Lock()
			ended, kept := !s.ended.IsZero(), s.kept
			s.mu.Unlock()
			if kept || time.Now().After(keeping) || !ended && time.Now().After(ending) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// ToBackground moves the commands running in a turn now to the background,
// and says whether there was one.
func (p *Project) ToBackground() bool {
	p.shells.mu.Lock()
	defer p.shells.mu.Unlock()
	moved := len(p.shells.detach) > 0
	for detach := range p.shells.detach {
		close(detach)
		delete(p.shells.detach, detach)
	}
	return moved
}

// CommandRunning says whether a command runs in a turn now.
func (p *Project) CommandRunning() bool {
	p.shells.mu.Lock()
	defer p.shells.mu.Unlock()
	return len(p.shells.detach) > 0
}

// tailBuffer keeps the newest output: what a server or a deploy says last is
// what matters.
type tailBuffer struct {
	mu  sync.Mutex
	b   []byte
	max int
	cut bool
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	// Twice the room before the old half goes, so a line costs its own length.
	if len(t.b) > 2*t.max {
		t.b = t.b[:copy(t.b, t.b[len(t.b)-t.max:])]
		t.cut = true
	}
	return len(p), nil
}

const earlierNotKept = "… (earlier output not kept)\n"

func (t *tailBuffer) String() string {
	text, cut := t.last(t.max)
	if cut {
		text = earlierNotKept + text
	}
	return text
}

func (t *tailBuffer) last(most int) (text string, cut bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	b := t.b[max(0, len(t.b)-most):]
	return strings.ToValidUTF8(string(b), ""), t.cut || len(b) < len(t.b)
}

// liveOutput is how much of a running command's output the screen is given.
const liveOutput = 64 << 10

// newest is the end of the output for the screen. The first line of a cut text
// may be the end of a secret: it is left out.
func (t *tailBuffer) newest(most int) string {
	text, cut := t.last(most)
	if cut {
		_, text, _ = strings.Cut(text, "\n")
		text = earlierNotKept + text
	}
	return text
}

func (p *Project) shellOutput(ctx context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		ID    int
		Input *string
		Wait  int `json:"wait_seconds"`
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if a.ID != 0 && a.Input != nil {
		if refused, err := p.typedRefusal(ctx, a.ID, *a.Input); err != nil || refused != "" {
			return agent.ToolResult{Content: refused, IsError: refused != ""}, err
		}
		if err := p.SendShell(a.ID, *a.Input); err != nil {
			return agent.ToolResult{Content: err.Error(), IsError: true}, nil
		}
		if a.Wait == 0 {
			// What it says back comes a moment later.
			a.Wait = 1
		}
	}
	if a.ID != 0 && a.Wait > 0 {
		p.waitShell(ctx, a.ID, time.Duration(min(a.Wait, 600))*time.Second)
	}
	if a.ID == 0 {
		var lines []string
		if a.Input != nil {
			lines = append(lines, "Nothing was typed: give the id of the command it is for.")
		}
		for _, v := range p.Shells() {
			lines = append(lines, fmt.Sprintf("Shell %d · %s · %s", v.ID, v.Ending(), v.Command))
		}
		if len(p.Shells()) == 0 {
			lines = append(lines, "No command runs in the background.")
		}
		return agent.ToolResult{Content: strings.Join(lines, "\n")}, nil
	}
	v, ok := p.Shell(a.ID)
	if !ok {
		return agent.ToolResult{Content: "No command with that id. shell_output without id lists them.", IsError: true}, nil
	}
	// One read is enough: an ended shell does not change, and a running one
	// is announced when it ends.
	next := "\nThis shell has ended: this output is final, and reading it again shows the same."
	if v.Running {
		next = "\nIt still runs. You are told when it ends: go on with the work, or wait with wait_seconds once, rather than reading it again."
	}
	return agent.ToolResult{Content: fmt.Sprintf("Shell %d · %s · %s\n%s%s", v.ID, v.Ending(), v.Command, v.Output, next)}, nil
}

// runsLines are programs that run each line typed to them.
var runsLines = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "pwsh": true, "powershell": true, "cmd": true, "ssh": true, "docker": true, "su": true, "sudo": true}

// codeLines are programs that run what is typed when no file is given to
// them; the ones marked true do so always.
var codeLines = map[string]bool{"python": false, "python3": false, "node": false, "irb": true, "ruby": false, "php": false, "lua": false, "perl": false, "deno": false, "bun": false, "ghci": true, "iex": true, "R": true, "psql": true, "mysql": true, "sqlite3": true, "mongosh": true, "redis-cli": true}

// readsCode reports a program waiting for code or queries to run.
func readsCode(words []string) bool {
	for i, word := range words {
		always, known := codeLines[filepath.Base(word)]
		if !known {
			continue
		}
		rest := words[i+1:]
		return always || slices.Contains(rest, "-i") || !slices.ContainsFunc(rest, func(w string) bool { return !strings.HasPrefix(w, "-") })
	}
	return false
}

// typedRefusal holds a line the model types into a shell to the same rules as
// a command: never allowed is refused, and one that a shell would run asks as
// a command does. An answer to a program's question goes in as it is.
func (p *Project) typedRefusal(ctx context.Context, id int, text string) (string, error) {
	line := strings.TrimSpace(text)
	if line == "" {
		return "", nil
	}
	if p.Never != nil && p.Never(line) {
		return OwnerDenied + "typing this", nil
	}
	if ref, blocked := commandSecretRef(p.Root, line); blocked {
		return "blocked: command references protected file (" + ref + ")", nil
	}
	if ref, private := p.historyRef(line); private {
		return "blocked: the owner keeps " + ref + " private, in the history too", nil
	}
	v, ok := p.Shell(id)
	words := strings.Fields(v.Command)
	if !ok || !slices.ContainsFunc(words, func(w string) bool { return runsLines[filepath.Base(w)] }) && !readsCode(words) || p.ApproveCommand == nil {
		return "", nil
	}
	if p.BeforeHook != nil {
		if allowed, output := p.BeforeHook(ctx, line); !allowed {
			return "blocked by before hook: " + output, nil
		}
	}
	allowed, err := p.ApproveCommand(ctx, "run command", fmt.Sprintf("Working directory: %s\nTyped into: shell %d (%s)\nCommand: %s", p.Root, id, v.Command, line))
	if err != nil || allowed {
		return "", err
	}
	return p.Denied("typing this"), nil
}

// SendShell writes a line to a shell's input, as typing it would.
func (p *Project) SendShell(id int, text string) error {
	p.shells.mu.Lock()
	var s *shell
	for _, one := range p.shells.all {
		if one.id == id {
			s = one
		}
	}
	p.shells.mu.Unlock()
	if s == nil {
		return fmt.Errorf("there is no shell %d", id)
	}
	if v := p.view(s); !v.Running {
		return fmt.Errorf("shell %d has ended", id)
	}
	if s.in == nil {
		return fmt.Errorf("shell %d takes no input: only a command started in the background does", id)
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if _, err := io.WriteString(s.in, text); err != nil {
		return fmt.Errorf("shell %d did not take it: %v", id, err)
	}
	return nil
}

// waitShell waits for a shell to end, up to the given time.
func (p *Project) waitShell(ctx context.Context, id int, most time.Duration) {
	deadline := time.Now().Add(most)
	for time.Now().Before(deadline) {
		if v, ok := p.Shell(id); !ok || !v.Running {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (p *Project) stopShell(_ context.Context, b json.RawMessage) (agent.ToolResult, error) {
	var a struct{ ID int }
	if err := json.Unmarshal(b, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if v, there := p.Shell(a.ID); there && !v.Running {
		return agent.ToolResult{Content: fmt.Sprintf("Shell %d had already ended.", a.ID)}, nil
	}
	if !p.StopShell(a.ID) {
		return agent.ToolResult{Content: fmt.Sprintf("There is no shell %d. shell_output without id lists them.", a.ID), IsError: true}, nil
	}
	return agent.ToolResult{Content: fmt.Sprintf("Shell %d is stopped.", a.ID)}, nil
}

// Detach gives a program Mr. Code starts its own session, as a command gets:
// no terminal to write over the screen, and stopping it stops what it
// started too.
func Detach(cmd *exec.Cmd) { stopWhole(cmd) }

// checkLook is how often a running check is looked at.
var checkLook, stuckUnit = 30 * time.Second, time.Minute

// waitCheck waits for a check to end, however long it works. Working is
// output, processor or graphics card use; a check with none of them for StuckMinutes is told to
// the owner once, and again if it works and goes quiet again. When it works
// again it is told with quiet zero. It is never stopped here.
func (p *Project) waitCheck(cmd *exec.Cmd, command string, output *limitedBuffer, finished <-chan error) error {
	if p.OnCheckStuck == nil {
		return <-finished
	}
	return whileQuiet(cmd, output, finished, func(quiet time.Duration, cardSeen bool) { p.OnCheckStuck(command, quiet, cardSeen) })
}

// whileQuiet waits for a command to end, and says so each time it goes quiet.
func whileQuiet(cmd *exec.Cmd, output *limitedBuffer, finished <-chan error, tell func(quiet time.Duration, cardSeen bool)) error {
	if Limits.StuckMinutes <= 0 {
		return <-finished
	}
	limit := time.Duration(Limits.StuckMinutes) * stuckUnit
	every := min(checkLook, limit)
	look := time.NewTicker(every)
	defer look.Stop()
	used, _, _ := treeCPU(cmd.Process.Pid)
	active, told, cardSeen := time.Now(), false, false
	resume := false
	for {
		select {
		case err := <-finished:
			return err
		case <-look.C:
		}
		if resume {
			// Its last line and its end are not working again: tell zero only
			// while it still runs.
			select {
			case err := <-finished:
				return err
			default:
			}
			tell(0, false)
			resume = false
		}
		looked := time.Now()
		output.mu.Lock()
		printed := output.printed
		output.mu.Unlock()
		// shortcut: a check inside a container uses the processor out of
		// sight here, so only its output counts; a quiet one is told.
		now, pids, ok := treeCPU(cmd.Process.Pid)
		if printed.After(active) {
			if told {
				resume = true
			}
			active, told = printed, false
		}
		working := ok && now-used > every/100
		if ok && !working && looked.Sub(active) >= every {
			working, cardSeen = gpuUse(pids)
		}
		if working {
			if told {
				tell(0, false)
			}
			active, told = time.Now(), false
		}
		used = now
		if quiet := looked.Sub(active); !told && quiet >= limit {
			told = true
			tell(quiet, cardSeen)
		}
	}
}
