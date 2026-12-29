package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	tea "github.com/charmbracelet/bubbletea"
)

// lane is one background worker (a Coder, an advisor batch, a check or a long
// command) while Main stays free to read the owner's words and answer.
//
// A lane finished while a tool waits for it fills result and closes doneCh,
// and that waiting tool returns the result: no note goes out, so the result
// arrives exactly once. A lane that finishes with nobody waiting sends its
// note to the main loop instead. claim and claimed keep those two paths apart.
type bgLane struct {
	id      string
	label   string
	task    string
	started time.Time
	cancel  context.CancelFunc
	mu      sync.Mutex
	paused  bool
	coders  int      // in this lane still building; one when it is not said
	tasks   []string // built here, each on its own files; none for one mended alone
	rests   int      // of them, paused with their last step ended
	stopped bool
	done    bool
	result  agent.ToolResult
	err     error
	sent    bool
	claimed bool
	open    bool // a command of Main's with no time limit, which may never end
	set     *laneSet
	doneCh  chan struct{}
}

// laneDoneMsg returns a finished lane's result to the main loop, when no tool
// is waiting for it. stopped says the owner stopped the lane on purpose: Main
// is told, but its turn goes on.
type laneDoneMsg struct {
	id      string
	label   string
	task    string
	result  agent.ToolResult
	err     error
	stopped bool
	told    bool // Main's open turn has it already; the screen only shows it
}

// laneSet is the project's background lanes. It lives behind a pointer, so
// the model can be copied by value while the main loop and the tool
// goroutines share one set.
type laneSet struct {
	mu    sync.Mutex
	lanes map[string]*bgLane
	seq   int
	turn  *laneTurn
	team  []*teamMember // who works now, in a lane or not
	kept  []laneDoneMsg // ended between two turns of a run with no screen
	// unread counts the notes on their way to Main in this turn.
	unread   atomic.Int32
	together together
	about    map[string][]string    // the notes on their way, and their tasks
	coders   map[string]chan string // Main's line to each Coder at work, by task
}

// laneTurn is Main's open turn: what ends in the background goes to it.
type laneTurn struct {
	ctx   context.Context
	fail  context.CancelCauseFunc
	steer chan string
}

// laneNews begins the note Main reads when background work ends.
const laneNews = "Background work "

// listen makes this turn the one background work reports to, until the
// returned function is called.
func (s *laneSet) listen(turn *laneTurn) func() {
	s.unread.Store(0)
	s.mu.Lock()
	s.turn = turn
	kept := s.kept
	s.kept = nil
	s.mu.Unlock()
	for _, msg := range kept {
		s.tell(turn, msg)
	}
	return func() {
		s.mu.Lock()
		s.turn = nil
		s.mu.Unlock()
	}
}

// tell gives Main's open turn what ended. A real failure stops the turn with
// its reason; anything else is a note Main reads at its next step.
func (s *laneSet) tell(turn *laneTurn, msg laneDoneMsg) bool {
	if turn.ctx.Err() != nil {
		return false
	}
	if msg.err != nil && !msg.stopped {
		turn.fail(msg.err)
		return true
	}
	s.unread.Add(1)
	note := agent.NotePrefix + msg.note()
	s.mu.Lock()
	if s.about == nil {
		s.about = map[string][]string{}
	}
	s.about[note] = msg.result.About
	s.mu.Unlock()
	select {
	case turn.steer <- note:
		return true
	case <-turn.ctx.Done():
		s.unread.Add(-1)
		return false
	}
}

// aboutNote names the tasks a note is about, once.
func (s *laneSet) aboutNote(text string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	about := s.about[text]
	delete(s.about, text)
	return about
}

// read counts a note Main has now read.
func (s *laneSet) read(text string) {
	if strings.HasPrefix(text, agent.NotePrefix+laneNews) && s.unread.Load() > 0 {
		s.unread.Add(-1)
	}
}

// report carries a result nobody waited for: to Main's open turn, and to the
// screen, which starts a turn with it when none is open.
func (s *laneSet) report(l *bgLane, queue chan tea.Msg) {
	l.mu.Lock()
	msg := laneDoneMsg{id: l.id, label: l.label, task: l.task, result: l.result, err: l.err, stopped: l.stopped}
	l.mu.Unlock()
	s.mu.Lock()
	turn := s.turn
	s.mu.Unlock()
	msg.told = turn != nil && s.tell(turn, msg)
	if queue != nil {
		queue <- msg
	} else if !msg.told {
		s.mu.Lock()
		s.kept = append(s.kept, msg)
		s.mu.Unlock()
	}
	s.drop(l.id)
}

// working reports whether anything still runs, or ended and is not yet read. A
// command of Main's with no end in sight holds no turn open.
func (s *laneSet) working() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.lanes {
		if l == nil {
			return true
		}
		l.mu.Lock()
		open := l.sent || !l.done && !(l.open && time.Since(l.started) > mainStepMost)
		l.mu.Unlock()
		if open {
			return true
		}
	}
	return s.unread.Load() > 0
}

// next waits, as long as it takes, while background work runs: until the owner
// writes or something ends. It reports whether there is something to read.
func (s *laneSet) next(ctx context.Context, steer <-chan string) bool {
	for s.working() {
		if len(steer) > 0 {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(30 * time.Millisecond):
		}
	}
	return false
}

// nextNews waits for what Main reads next. With nobody there to write, a pause
// ends when Main stops working, as no one else could end it.
func (m *model) nextNews(ctx context.Context, steer <-chan string) bool {
	if m.headless && m.mendWaits() == "" {
		for _, l := range m.lanesActive() {
			l.resume()
		}
	}
	return m.lanes.next(ctx, steer)
}

func (m *model) laneInit() {
	if m.lanes == nil {
		m.lanes = &laneSet{lanes: map[string]*bgLane{}}
	}
}

// laneKey marks the lane a Coder works in, so its steps are held while it is
// paused.
type laneKey struct{}

// held reports whether this lane is paused; while paused it waits here between
// steps, and stops as soon as its context is cancelled.
func (l *bgLane) held(ctx context.Context) bool {
	resting := false
	for {
		l.mu.Lock()
		if !l.paused {
			if resting {
				l.rests--
			}
			l.mu.Unlock()
			return false
		}
		if !resting {
			resting = true
			l.rests++
		}
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return true
		case <-time.After(30 * time.Millisecond):
		}
	}
}

// building says how many Coders work in this lane, and builtOne that one ended.
func (l *bgLane) building(coders int) {
	if l != nil {
		l.mu.Lock()
		l.coders = coders
		l.mu.Unlock()
	}
}

func (l *bgLane) builtOne() {
	if l != nil {
		l.mu.Lock()
		l.coders--
		l.mu.Unlock()
	}
}

// claim marks the lane as waited for: when it finishes, its result goes to the
// tool that called this, and never also as a note to Main.
func (l *bgLane) claim() {
	l.mu.Lock()
	l.claimed = true
	l.mu.Unlock()
}

// release gives back a claim when the waiting tool returned on the owner's
// words. If the lane finished in that window, nobody else will carry its
// result: it goes to Main now, once, on the queue the model runs on.
func (l *bgLane) release(queue chan tea.Msg) {
	l.mu.Lock()
	l.claimed = false
	report := l.done && !l.sent
	l.sent = l.sent || report
	l.mu.Unlock()
	if report {
		l.set.report(l, queue)
	}
}

// waitedFor says whether a tool of Main's waits for this lane now.
func (l *bgLane) waitedFor() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.claimed
}

// openLane starts a lane. claimed says the tool that starts it waits for it,
// from before its first step, so a quick one is never also sent as a note.
func (m *model) openLane(ctx context.Context, label, task string, claimed bool, fn func(context.Context) (agent.ToolResult, error)) *bgLane {
	m.laneInit()
	ctx, cancel := context.WithCancel(ctx)
	id := m.lanes.nextID(task, label)
	queue := m.streamQueue
	if m.headless {
		queue = nil // no screen reads it
	}
	l := &bgLane{id: id, label: label, task: task, started: time.Now(), cancel: cancel, claimed: claimed, set: m.lanes, doneCh: make(chan struct{})}
	l.tasks, _ = ctx.Value(parallelBatchKey{}).([]string)
	m.lanes.add(l)
	ctx = context.WithValue(ctx, laneKey{}, l)
	go func() {
		res, err := fn(ctx)
		l.mu.Lock()
		res.About = l.about()
		l.done, l.result, l.err = true, res, err
		// When a tool waits, it returns this result; a note would repeat it.
		report := !l.claimed
		l.sent = report
		l.mu.Unlock()
		close(l.doneCh)
		if report {
			l.set.report(l, queue)
		}
	}()
	return l
}

// about names the tasks this lane's result is about: a Coder's are its own,
// an advisor's answer serves any, and a command's belongs where it ran.
func (l *bgLane) about() []string {
	switch {
	case len(l.tasks) > 0:
		return l.tasks
	case l.task != "":
		return []string{l.task}
	case l.label == "Command":
		return nil
	}
	return []string{provider.AboutAll}
}

// nextID takes the next free lane key, and reserves it so two lanes started at
// the same moment never take the same one.
func (s *laneSet) nextID(task, label string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	base := "lane-" + strings.Trim(strings.TrimSpace(task+"-"+label), "-")
	if base == "lane-" {
		base = "lane"
	}
	base += "-" + strings.TrimSpace(time.Now().Format("150405.000")) + "-"
	for letter := 0; ; letter++ {
		id := base + string(rune('a'+(s.seq+letter)%26))
		if _, taken := s.lanes[id]; !taken {
			s.seq += letter + 1
			s.lanes[id] = nil
			return id
		}
	}
}

func (s *laneSet) add(l *bgLane) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lanes[l.id] = l
}

func (s *laneSet) get(id string) *bgLane {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lanes[id]
}

func (s *laneSet) drop(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.lanes, id)
}

func (s *laneSet) all() []*bgLane {
	s.mu.Lock()
	defer s.mu.Unlock()
	lanes := make([]*bgLane, 0, len(s.lanes))
	for _, l := range s.lanes {
		lanes = append(lanes, l)
	}
	return lanes
}

func (m *model) laneByID(id string) *bgLane {
	m.laneInit()
	return m.lanes.get(id)
}

// lanesNow names the work in the background, for a call that missed it.
func (m *model) lanesNow() string {
	var names []string
	for _, l := range m.lanesActive() {
		names = append(names, l.id)
	}
	return cmp.Or(strings.Join(names, ", "), "none")
}

func (m *model) lanesActive() []*bgLane {
	m.laneInit()
	var out []*bgLane
	for _, l := range m.lanes.all() {
		if l == nil {
			continue
		}
		l.mu.Lock()
		active := !l.done
		l.mu.Unlock()
		if active {
			out = append(out, l)
		}
	}
	return out
}

// laneWait reports whether a Coder is working in this project.
func (m *model) laneWait() bool { return len(m.lanesActive()) > 0 }

// laneWords is what a waiting tool gives Main when the owner wrote first: the
// words as they are when they are a Mr. Code note, and named as the owner's
// when they are theirs.
func laneWords(words string) string {
	if strings.HasPrefix(words, agent.NotePrefix) {
		// Mr. Code's own note: shown as it is, never as the owner's words.
		return "Mr. Code's note: " + strings.TrimPrefix(words, agent.NotePrefix)
	}
	return "The owner said: " + words
}

// answerNow is what Main can do while a lane goes on: wait for it only where
// this turn has the tool to.
func answerNow(work *agent.Agent, id, what string) string {
	if work.Tools == nil || work.Tools.Lookup("wait_lane") == nil {
		return " Answer them; its " + what + " comes to you when it ends."
	}
	return " Answer them, or call wait_lane with \"" + id + "\" to wait for its " + what + "."
}

// awaitLane waits for the lane to finish or for the owner to write. When the
// owner writes first, it returns the words so Main can answer while the lane
// keeps working, and marks them read so the turn does not send them again.
// With most it waits no longer than that.
func (m *model) awaitLane(ctx context.Context, l *bgLane, steer <-chan string, most ...time.Duration) (done bool, words string) {
	var enough <-chan time.Time
	if len(most) > 0 {
		enough = time.After(most[0])
	}
	select {
	case <-l.doneCh:
		return true, ""
	case <-enough:
		return false, ""
	case text := <-steer:
		l.set.read(text)
		if !strings.HasPrefix(text, agent.NotePrefix) {
			// The words are read: the Update loop takes them off the waiting
			// list, so takeWaiting does not send them to Main again.
			if m.streamQueue != nil {
				select {
				case m.streamQueue <- streamMsg{kind: "read"}:
				default:
				}
			}
		}
		return false, text
	case <-ctx.Done():
		l.stop()
		l.ends(stopWait)
		return true, ""
	}
}

// stopWait is how long a stopped lane gets for its last step.
const stopWait = 10 * time.Second

// ends waits at most that long for a stopped lane, and says whether it ended.
func (l *bgLane) ends(most time.Duration) bool {
	select {
	case <-l.doneCh:
		return true
	case <-time.After(most):
		return false
	}
}

// finish is what the waiting tool returns when the lane is done: its result
// and its error.
func (l *bgLane) finish() (agent.ToolResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.done {
		return agent.ToolResult{}, fmt.Errorf("%s was stopped before it ended: %w", l.id, context.Canceled)
	}
	return l.result, l.err
}

// endLanes stops every lane and waits until none runs, a moment at most: a
// turn that failed leaves nobody to lead them, or to hold the project for them.
func (m *model) endLanes() {
	m.stopLanes()
	for deadline := time.Now().Add(5 * time.Second); len(m.lanesActive()) > 0 && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
}

// stopLanes cancels every lane, called when the owner stops or closes.
func (m *model) stopLanes() {
	for _, l := range m.lanesActive() {
		l.stop()
	}
}

func (l *bgLane) pause() {
	l.mu.Lock()
	l.paused = true
	l.mu.Unlock()
}

func (l *bgLane) resume() {
	l.mu.Lock()
	l.paused = false
	l.mu.Unlock()
}

// resting and halted say the lane is paused, or was stopped on purpose.
func (l *bgLane) resting() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.paused && !l.done
}

func (l *bgLane) halted() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stopped
}

// stop cancels the lane and marks it stopped on purpose: Main is told it
// stopped, but its own turn goes on. Only a real failure stops the turn.
func (l *bgLane) stop() {
	if l != nil {
		l.mu.Lock()
		l.stopped = true
		l.mu.Unlock()
		l.cancel()
	}
}

// laneNote is what Main reads when a lane finishes with nobody waiting for it.
func (m *model) laneNote(msg laneDoneMsg) string {
	m.laneInit()
	m.lanes.drop(msg.id)
	return msg.note()
}

func (msg laneDoneMsg) note() string {
	text := msg.label
	if msg.task != "" {
		text = "Task " + msg.task + " (" + msg.label + ")"
	}
	if msg.err != nil {
		return laneNews + "ended: " + text + " stopped: " + msg.err.Error() + "\n" + msg.result.Content
	}
	return laneNews + "finished: " + text + "\n" + msg.result.Content
}

// checkGate refuses a model's file-changing tool while Mr. Code's own check
// runs, so the check sees stable files. The check's own command is marked
// proof or plan check, and the owner's own command is theirs; neither is
// refused. An owner command that changes files makes the running check not
// count and it runs again, as assessCheck already records.
func checkGate(ctx context.Context, m *model, call provider.ToolCall) error {
	if atomic.LoadInt32(&m.ownChecks) == 0 && !m.checkLaneActive() || !changeTools[call.Name] {
		return nil
	}
	if tools.IsOwnerCommand(ctx) || markedForCheck(ctx) || call.Role == "Mr. Code" {
		return nil
	}
	return fmt.Errorf("A check is running, so %s waits until it ends. Reading goes on", call.Name)
}

// ownCheckLane labels the lane Mr. Code's own check runs in.
const ownCheckLane = "Check"

// checkLaneActive says whether one runs now.
func (m *model) checkLaneActive() bool {
	return slices.ContainsFunc(m.lanesActive(), func(l *bgLane) bool { return l.label == ownCheckLane })
}

// ownCheck runs Mr. Code's own check in a lane. Main waits for it, and when
// the owner writes first Main goes on with them: ended is false then, and the
// result comes to Main as any background work's does.
func (m *model) ownCheck(ctx context.Context, task string, steer <-chan string, run func(context.Context) (string, error)) (said string, ended bool, err error) {
	l := m.openLane(ctx, ownCheckLane, task, true, func(ctx context.Context) (agent.ToolResult, error) {
		said, err := run(ctx)
		return agent.ToolResult{Content: strings.TrimSpace(said)}, err
	})
	if !l.endsFirst(steer) {
		queue := m.streamQueue
		if m.headless {
			queue = nil
		}
		l.release(queue)
		return "", false, nil
	}
	m.lanes.drop(l.id)
	result, err := l.finish()
	return result.Content, true, err
}

// endsFirst waits until the lane ends, or there are words for Main to read. A
// lane that is cancelled ends too, so nothing runs on after its turn.
func (l *bgLane) endsFirst(steer <-chan string) bool {
	for {
		select {
		case <-l.doneCh:
			return true
		case <-time.After(30 * time.Millisecond):
			if len(steer) > 0 {
				return false
			}
		}
	}
}

// endOwnChecks stops what a turn leaves behind: a check needs the turn that
// holds the project, and runs again in the next one.
func (m *model) endOwnChecks() {
	for _, l := range m.lanesActive() {
		if l.label == ownCheckLane {
			l.claim()
			l.stop()
			l.ends(stopWait)
			m.lanes.drop(l.id)
		}
	}
}

// markedForCheck says whether this context carries Mr. Code's own check mark,
// the proof or the plan check mark the project puts on a check's command.
func markedForCheck(ctx context.Context) bool {
	return tools.IsProofCommand(ctx) || tools.IsPlanCheck(ctx)
}

// coderLaneActive says whether a Coder is working in a lane now.
func (m *model) coderLaneActive() bool {
	for _, l := range m.lanesActive() {
		if l.label == "Coder" {
			return true
		}
	}
	return false
}

// besideWait is how long Main waits for its own command while a Coder works,
// before it goes on and the result follows.
var besideWait = 10 * time.Second

// oneWriter keeps Main's edits off the files while a Coder changes them, until
// that Coder rests, stops or is done. Its commands run beside the Coder's, but
// for a task's check, and none runs beside a mend.
func (m *model) oneWriter(ctx context.Context, call provider.ToolCall) error {
	if !changeTools[call.Name] || strings.HasPrefix(call.Name, "delegate_task") || tools.IsOwnerCommand(ctx) || markedForCheck(ctx) {
		return nil
	}
	beside := m.besideCommand(ctx, call)
	for _, l := range m.lanesActive() {
		l.mu.Lock()
		working := l.label == "Coder" && !(l.paused && l.rests > 0 && l.rests >= l.coders)
		l.mu.Unlock()
		if !working || beside && len(l.tasks) > 0 {
			continue
		}
		if beside {
			return fmt.Errorf("the Coder is fixing task %s (%s), which it does alone, so this was not run. Wait for its report with wait_lane, or pause_lane first; a pause counts once its current step has ended", l.task, l.id)
		}
		if call.Name == "run_command" {
			return fmt.Errorf("the Coder is building (%s, task %s), so this was not run: a task's check runs by itself when its Coder reports. Any other command runs beside the Coder", l.id, l.task)
		}
		return fmt.Errorf("nothing was changed: the Coder is changing the project's files (%s, task %s). Wait for it with wait_lane, or pause_lane first", l.id, l.task)
	}
	return nil
}

// besideCommand says whether this step is a command of Main's own that runs
// in a lane beside the Coders: not the owner's, and not a check of the plan.
func (m *model) besideCommand(ctx context.Context, call provider.ToolCall) bool {
	if call.Name != "run_command" || m.project == nil || tools.IsOwnerCommand(ctx) || markedForCheck(ctx) {
		return false
	}
	var args struct{ Command string }
	if json.Unmarshal(call.Arguments, &args) != nil {
		return false
	}
	command := strings.TrimSpace(m.project.PlainCommand(args.Command))
	plan := m.readSpec()
	return command != "" && !slices.ContainsFunc(plan.Tasks, func(t spec.Task) bool { return t.Check == command })
}

// mendWaits says which command of Main's still runs: a mend starts, or goes
// on, only after it.
func (m *model) mendWaits() string {
	for _, l := range m.lanesActive() {
		if l.label == "Command" {
			return "This task is fixed alone, and your command " + l.id + " is still running. Wait for it with wait_lane, or stop it with stop_lane, first."
		}
	}
	return ""
}

// tellCoder passes words to the Coder at work on a task, which reads them
// before its next step.
func (s *laneSet) tellCoder(task, words string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case s.coders[task] <- words:
		return true
	default:
		return false
	}
}

// mainSays opens what Main tells a Coder at work.
const mainSays = "Main says, while you work: "

// hearing names the tasks whose Coder can be told something now.
func (s *laneSet) hearing() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.coders))
}

// hears gives a Coder its line from Main; the returned function closes it and
// gives back what the Coder did not read.
func (s *laneSet) hears(task string) (chan string, func() string) {
	line := make(chan string, 16)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.coders == nil {
		s.coders = map[string]chan string{}
	}
	s.coders[task] = line
	return line, func() string {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.coders[task] == line {
			delete(s.coders, task)
		}
		left := ""
		for len(line) > 0 {
			words, yours := strings.CutPrefix(strings.TrimPrefix(<-line, agent.NotePrefix), mainSays)
			if yours {
				words = "It ended before it read this from you: " + words
			}
			left += "\n" + words
		}
		return left
	}
}

// registry0 finds a tool by name in a list.
func registry0(tools []agent.Tool, name string) agent.Tool {
	for _, tool := range tools {
		if tool != nil && tool.Spec().Name == name {
			return tool
		}
	}
	return nil
}
