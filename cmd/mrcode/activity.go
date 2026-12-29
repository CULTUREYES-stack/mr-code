package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
	"github.com/charmbracelet/x/ansi"
)

func (m *model) activityEnd(start int) int {
	if m.activityMode == "full" {
		return start
	}
	end := start
	for ; end < len(m.blocks); end++ {
		b := m.blocks[end]
		if b.kind != "tool" || m.bubble(b) || (b.toolState != "Done" && b.toolState != "Saved result") {
			// The step under way stays on the line of the steps before it, so
			// the screen holds still while one follows another.
			if b.kind == "tool" && !m.bubble(b) && b.toolState == "Running" && b.body == "" && end > start && end == len(m.blocks)-1 && m.pending == nil {
				end++
			}
			break
		}
	}
	if end-start == 1 && m.activityMode != "compact" && !m.blocks[start].groupOpen {
		return start
	}
	return end
}

// ownSteps are Mr. Code's own bookkeeping: nothing in them is the owner's to
// read or decide. The log and /activity full keep them.
var ownSteps = toolSet("set_project_kind", "judge_change", "keep_note", causeTool, tryTool, "find_server_tools", "wait_lane")

// ownStep says whether b is one of them, finished, and stays off the screen.
func (m *model) ownStep(b transcriptBlock) bool {
	return m.activityMode != "full" && b.kind == "tool" && ownSteps[b.toolName] && (b.toolState == "Done" || b.toolState == "Saved result")
}

// ownRun says whether the steps from start to end are only those, and where
// they end. A single step is a run of one.
func (m *model) ownRun(start, end int) (int, bool) {
	end = max(end, start+1)
	return end, !slices.ContainsFunc(m.blocks[start:end], func(b transcriptBlock) bool { return !m.ownStep(b) })
}

func (m *model) activitySummary(start, end int) string {
	var reads, searches, skills, scans, commands, changes, web, other int
	now := ""
	if b := m.blocks[end-1]; b.toolState == "Running" {
		now = " · now " + b.title + " " + time.Since(b.started).Truncate(time.Second).String()
	}
	var who, names []string
	for _, b := range m.blocks[start:end] {
		if ownSteps[b.toolName] {
			continue
		}
		by, what := stepSubject(b)
		if by != "" && !slices.Contains(who, by) {
			who = append(who, by)
		}
		if what != "" && !slices.Contains(names, what) {
			names = append(names, what)
		}
		switch b.toolName {
		case "thinking":
		case "web_search", "web_fetch":
			web++
		case "read_file", "batch_read", "library_docs":
			reads++
		case "search_files", "find_files":
			searches++
		case "use_skill":
			skills++
		case "list_files", "project_map", "code_navigation":
			scans++
		case "run_command":
			commands++
		case "write_file", "edit_file":
			changes++
		default:
			other++
		}
	}
	var parts []string
	for _, part := range []struct {
		n     int
		label string
	}{{reads, "read"}, {searches, "search"}, {web, "web step"}, {skills, "skill load"}, {scans, "project scan"}, {commands, "command"}, {changes, "change"}, {other, "other step"}} {
		if part.n == 0 {
			continue
		}
		label := part.label
		if part.n != 1 {
			if label == "search" {
				label += "e"
			}
			label += "s"
		}
		parts = append(parts, fmt.Sprintf("%d %s", part.n, label))
	}
	label := "Activity"
	if len(parts) == 0 {
		parts = append(parts, "thinking")
	} else if commands+changes+web+other == 0 {
		label = "Explored project"
	}
	if len(who) > 0 {
		label = strings.Join(who, ", ") + " · " + label
	}
	head, rest := label+" · "+strings.Join(parts, " · "), now+" · click or Ctrl+O to open"
	// As many names as the line has room for: the counts and the way to open it stay.
	for shown := min(3, len(names)); shown > 0; shown-- {
		listed := " · " + strings.Join(names[:shown], ", ")
		if more := len(names) - shown; more > 0 {
			listed += fmt.Sprintf(", %d more", more)
		}
		if m.width == 0 || ansi.StringWidth(head+listed+rest)+6 <= m.width {
			return head + listed + rest
		}
	}
	return head + rest
}

// stepSubject is who took a step and what it read or looked for. A command
// has no short name of its own and stays a count.
func stepSubject(b transcriptBlock) (by, what string) {
	title := b.title
	if b.actor != "" {
		by, _, _ = strings.Cut(b.actor, " · ")
		title = strings.TrimPrefix(title, by+" · ")
	}
	if b.toolName == "thinking" || b.toolName == "run_command" {
		return by, ""
	}
	_, what, _ = strings.Cut(title, " ") // its icon
	return by, ansi.Truncate(strings.TrimPrefix(what, "Read "), 28, "…")
}

func toolDetail(name string, arguments []byte) string {
	switch {
	case name == "run_command":
		if command, ok := commandFromArgs(arguments); ok {
			return "$ " + ansi.Strip(command)
		}
	case name == "read_file":
		var args struct {
			Path          string
			Offset, Limit int
			ByteOffset    *int64 `json:"byte_offset"`
		}
		if json.Unmarshal(arguments, &args) == nil && args.Path != "" {
			label := "Read " + args.Path
			if strings.HasPrefix(args.Path, ".mrcode/artifacts/output-") {
				label = "Saved command output"
			}
			if args.ByteOffset != nil {
				return fmt.Sprintf("%s · byte %d", label, *args.ByteOffset)
			}
			if args.Offset > 0 && args.Limit > 0 {
				return fmt.Sprintf("%s · lines %d–%d", label, args.Offset, args.Offset+args.Limit-1)
			}
			if args.Offset > 0 {
				return fmt.Sprintf("%s · from line %d", label, args.Offset)
			}
			if args.Limit > 0 {
				return fmt.Sprintf("%s · first %d lines", label, args.Limit)
			}
			return label
		}
	case name == "git":
		var args struct {
			Action string
			Args   []string
		}
		if json.Unmarshal(arguments, &args) == nil {
			return ansi.Strip("git " + strings.Join(append([]string{strings.TrimPrefix(args.Action, "git ")}, args.Args...), " "))
		}
	case name == "edit_file" || name == "write_file":
		var args struct{ Path string }
		if json.Unmarshal(arguments, &args) == nil {
			return ansi.Strip(args.Path)
		}
	case discoveryTool(name) && len(arguments) > 0:
		return plainArguments(arguments)
	case name == "consult_specialist" || name == "delegate_task":
		var args struct{ Question, Instructions string }
		if json.Unmarshal(arguments, &args) == nil {
			return ansi.Strip(args.Question + args.Instructions)
		}
	}
	return ""
}

// plainArguments says what a step was asked, one thing a line, as words.
func plainArguments(arguments []byte) string {
	var asked map[string]any
	if json.Unmarshal(arguments, &asked) != nil {
		return ansi.Strip(string(arguments))
	}
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(asked)) {
		value := asked[name]
		if list, ok := value.([]any); ok {
			value = strings.Trim(fmt.Sprintln(list...), "\n")
		}
		lines = append(lines, ansi.Strip(fmt.Sprintf("%s: %v", strings.ReplaceAll(name, "_", " "), value)))
	}
	return strings.Join(lines, "\n")
}

// withChange puts the lines a step changed under its result, on screen only.
func withChange(text, change string) string {
	if change == "" {
		return text
	}
	return text + "\n" + change
}

// stepPreview is what a finished step came to, in a few words beside its name.
func stepPreview(b transcriptBlock) string {
	body := strings.TrimSpace(b.body)
	if b.toolState != "Failed" {
		switch {
		case b.toolName == "read_file" || b.toolName == "batch_read":
			return tasksWordAs(strings.Count(body, "\n")+1, "line")
		case strings.Contains(body, "\n@@ "):
			added, removed := 0, 0
			for _, line := range strings.Split(body, "\n") {
				switch {
				case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
					added++
				case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
					removed++
				}
			}
			if _, counted, ok := strings.Cut(body, "[+"); ok && strings.HasSuffix(body, tools.ChangeCut) {
				counted, _, _ = strings.Cut(counted, "]")
				return "+" + strings.Replace(counted, "-", "−", 1) // not all of it is here
			}
			return fmt.Sprintf("+%d −%d", added, removed)
		}
	}
	// The newest line that says something: how a command ran and its exit are told elsewhere.
	last := ""
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && line != "(exit 0)" && !strings.HasPrefix(line, "not sandboxed:") {
			last = line
		}
	}
	return last
}

func (m *model) toolOutputOpen(b transcriptBlock) bool {
	return b.open || (m.activityMode == "full" && !b.foldedInFull)
}

// toMain is the line an advisor's answer shows as: it was said to Main, and
// what the owner hears of it, Main tells them. The whole is there to open.
const toMain = "Answered Main, who weighs it and decides."

func adviceToMain(event agent.JudgeEvent) bool {
	return event.Kind == "say" && !strings.HasPrefix(event.Role, "Coder")
}

func saidToMain(event agent.JudgeEvent) string {
	if adviceToMain(event) {
		return toMain + "\n\n" + event.Text
	}
	return event.Text
}

// foldAdvice folds a long message of the team; an error stays open.
func (m *model) foldAdvice(event agent.JudgeEvent) {
	if n := len(m.blocks); n > 0 && event.Kind == "say" {
		m.blocks[n-1].folds, m.blocks[n-1].toMain, m.blocks[n-1].open = true, adviceToMain(event), false
		m.refreshTranscript()
	}
}

func (m *model) navigateActivity(direction int) {
	var rows []int
	for row := range m.toolRows {
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return
	}
	sort.Ints(rows)
	at := len(rows) - 1
	if m.activityFocus != nil {
		for i, row := range rows {
			if m.toolRows[row] == *m.activityFocus {
				at = min(len(rows)-1, max(0, i+direction))
				break
			}
		}
	}
	id := m.toolRows[rows[at]]
	m.activityFocus = &id
	if direction == 0 {
		m.toggleTool(id)
		return
	}
	m.refreshTranscript()
	m.revealActivity(id)
}

// foldOpened closes the output the owner opened last, then the group around
// it, and reports whether there was anything to close.
func (m *model) foldOpened() bool {
	if m.activityFocus == nil {
		return false
	}
	id := *m.activityFocus
	at := id
	if id < 0 {
		at = ^id
	}
	m.activityFocus = nil
	if at >= len(m.blocks) {
		return false
	}
	if id < 0 && m.blocks[at].groupOpen || id >= 0 && m.toolOutputOpen(m.blocks[at]) {
		if id >= 0 {
			for i := at; i >= 0 && m.blocks[i].kind == "tool"; i-- {
				if m.blocks[i].groupOpen {
					group := ^i
					m.activityFocus = &group
					break
				}
			}
		}
		m.toggleTool(id)
		return true
	}
	return false
}

func (m *model) turnPhase() string {
	switch {
	case m.cancelRequested:
		return "Cancelling"
	case m.pending != nil:
		return "Waiting for you"
	case m.checkWaitedFor() != nil:
		return "Verifying"
	case strings.HasPrefix(m.status, "Waiting for review"):
		return "Advisor reviewing"
	case strings.HasPrefix(m.status, "Waiting for model"):
		return "Thinking"
	case strings.HasPrefix(m.status, "Writing"):
		return "Responding"
	case strings.HasPrefix(m.status, "Running the check"):
		return "Verifying"
	case strings.HasPrefix(m.status, "Running"):
		return "Running tool"
	case strings.HasPrefix(m.status, "Reworking"):
		return "Reworking"
	case strings.HasPrefix(m.status, "Waiting to retry"):
		return "Retrying"
	case strings.HasPrefix(m.status, "Reconnecting"):
		return "Reconnecting"
	default:
		return "Working"
	}
}

// memberAtWork is one of the team that was asked and has not answered yet.
type memberAtWork struct{ role, model string }

// memberEvent keeps who is at work: the header goes back to Main only when
// nobody else is.
func (m *model) memberEvent(event agent.JudgeEvent) {
	role, _, _ := strings.Cut(event.Role, " · ")
	m.orchestraRole, m.orchestraModel = "", ""
	switch event.Kind {
	case "verify":
		return
	case "start":
		m.atWork = append(m.atWork, memberAtWork{role, event.Model})
	default:
		// Coders side by side end with one word for all of them.
		ended := func(w memberAtWork) bool { return w.role == role && (role == "Coder" || w.model == event.Model) }
		m.atWork = slices.DeleteFunc(m.atWork, ended)
	}
	if n := len(m.atWork); n > 0 {
		m.orchestraRole, m.orchestraModel = m.atWork[n-1].role, m.atWork[n-1].model
	}
}

// stepBy names the one who takes this step, as the step itself says.
func (m *model) stepBy(call provider.ToolCall) {
	role, _, _ := strings.Cut(call.Role, " · ")
	if role == "Main" || role == ownName {
		role = ""
	}
	m.orchestraRole, m.orchestraModel = role, ""
	if role != "" {
		m.orchestraModel = call.Model
	}
}

// teamMember is one of the team at work now: an advisor, a Coder, or Mr. Code
// with a check. The screen reads from it who works, and who is silent.
type teamMember struct {
	role, model string
	lane        *bgLane // nil when Main waits for it where it was asked
	started     time.Time
	heard       atomic.Int64 // when it last sent anything (Unix nanoseconds)
	steps       atomic.Int32 // of its own, running now
	tokens      atomic.Int64 // of its last request
}

func (w *teamMember) waitedFor() bool {
	return w.lane == nil || w.lane.waitedFor() && !w.lane.halted()
}

// ownName is who takes the program's own steps.
const ownName = "Mr. Code"

// checkWaitedFor is Mr. Code's own check, while Main waits for it.
func (m *model) checkWaitedFor() *teamMember {
	if w := m.waitsFor(); w != nil && w.role == ownName {
		return w
	}
	return nil
}

// memberWaitedFor is the model Main waits for, never Mr. Code's own check.
func (m *model) memberWaitedFor() *teamMember {
	if w := m.waitsFor(); w != nil && w.role != ownName {
		return w
	}
	return nil
}

// starts puts a member among those at work. The result takes it off again.
func (m *model) starts(ctx context.Context, role, model string) (w *teamMember, leaves func()) {
	m.laneInit()
	set := m.lanes
	w = &teamMember{role: role, model: model, started: time.Now()}
	w.lane, _ = ctx.Value(laneKey{}).(*bgLane)
	w.heard.Store(w.started.UnixNano())
	set.mu.Lock()
	set.team = append(set.team, w)
	set.mu.Unlock()
	return w, func() {
		set.mu.Lock()
		set.team = slices.DeleteFunc(set.team, func(o *teamMember) bool { return o == w })
		set.mu.Unlock()
	}
}

// waitsFor is the one Main waits for now: Mr. Code's check, or of the team the
// one heard last. nil: Main itself is at work, whoever works beside it.
func (m *model) waitsFor() (found *teamMember) {
	for _, w := range m.teamNow() {
		if !w.waitedFor() {
			continue
		}
		if w.role == ownName {
			return w
		}
		if found == nil || w.heard.Load() > found.heard.Load() {
			found = w
		}
	}
	return found
}

func (m *model) teamNow() []*teamMember {
	if m.lanes == nil {
		return nil
	}
	m.lanes.mu.Lock()
	defer m.lanes.mu.Unlock()
	return slices.Clone(m.lanes.team)
}

// beside reports whether an event is of one that works beside Main, so it
// changes nothing of what the screen shows of Main.
func (m *model) beside(e uiEvent) bool {
	if e.call.Role == "" {
		return false
	}
	known := false
	for _, w := range m.teamNow() {
		if w.role == e.call.Role && (w.role == ownName || w.model == e.call.Model) {
			if w.waitedFor() {
				return false
			}
			known = true
		}
	}
	return known || e.call.Role != ownName
}

func (m *model) activeOrchestraRole() (string, string) {
	if w := m.memberWaitedFor(); w != nil {
		return w.role, w.model
	}
	return "Main", m.modelName
}

// promptUsed is the size of the last request of the one the screen shows.
func (m *model) promptUsed() int {
	if w := m.memberWaitedFor(); w != nil {
		return int(w.tokens.Load())
	}
	return m.lastPromptTokens
}

// memberUsage is what a member's request used: it counts in the totals, and
// its size is never taken for Main's.
type memberUsage struct{ provider.Usage }

// memberScreen puts a member at work, and its name on all the screen is told
// of it. The result ends that.
func (m *model) memberScreen(ctx context.Context, child *agent.Agent, role string) func() {
	w, leaves := m.starts(ctx, role, child.Model)
	child.OnHeard = func() { w.heard.Store(time.Now().UnixNano()) }
	call, result := child.OnToolCall, child.OnToolResult
	child.OnToolCall = func(c provider.ToolCall) {
		w.steps.Add(1)
		if call != nil {
			call(c)
		}
	}
	child.OnToolResult = func(c provider.ToolCall, r agent.ToolResult, err error) {
		w.steps.Add(-1)
		w.heard.Store(time.Now().UnixNano()) // its model is asked only now
		if result != nil {
			result(c, r, err)
		}
	}
	if m.headless || m.streamQueue == nil {
		return leaves
	}
	who := provider.ToolCall{Role: role, Model: child.Model}
	if child.OnResponse != nil {
		child.OnResponse = func() { m.streamQueue <- streamMsg{kind: "response", call: who} }
	}
	if child.OnRecovery != nil {
		child.OnRecovery = func(reason string) { m.streamQueue <- streamMsg{kind: "recovery", text: reason, call: who} }
	}
	if child.OnRetry != nil {
		child.OnRetry = func(reason string, attempt int) {
			m.streamQueue <- streamMsg{kind: "retry", text: modelRetryMessage(reason, attempt), call: who}
		}
	}
	if child.OnUsage != nil {
		child.OnUsage = func(u provider.Usage) {
			w.tokens.Store(int64(u.PromptTokens))
			m.streamQueue <- memberUsage{u}
		}
	}
	return leaves
}

func modelRetryMessage(reason string, attempt int) string {
	message := "Provider connection interrupted; trying again · Ctrl+R now"
	switch reason {
	case "empty":
		message = "Model sent an empty reply"
	case "context":
		message = "Model ran out of room; retrying with less history"
	}
	if wait, ok := strings.CutPrefix(reason, "busy:"); ok {
		message = "The provider is busy; trying again in " + wait + " · Ctrl+R now · Esc stops"
	}
	return fmt.Sprintf("Retry %d · %s", attempt, message)
}
