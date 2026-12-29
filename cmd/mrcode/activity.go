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
	for _, b := range m.blocks[start:end] {
		if ownSteps[b.toolName] {
			continue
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
	return label + " · " + strings.Join(parts, " · ") + now + " · click or Ctrl+O to open"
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
	case strings.HasPrefix(m.status, "Writing"):
		return "Responding" // also while a check runs beside it
	case atomic.LoadInt32(&m.ownChecks) > 0:
		return "Verifying"
	case strings.HasPrefix(m.status, "Waiting for review"):
		return "Advisor reviewing"
	case strings.HasPrefix(m.status, "Waiting for model"):
		return "Thinking"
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
	if role == "Main" || role == "Mr. Code" {
		role = ""
	}
	m.orchestraRole, m.orchestraModel = role, ""
	if role != "" {
		m.orchestraModel = call.Model
	}
}

func (m *model) activeOrchestraRole() (string, string) {
	if m.teamWaitedFor() {
		if m.orchestraRole != "" {
			return m.orchestraRole, m.orchestraModel
		}
		if n := len(m.atWork); n > 0 {
			return m.atWork[n-1].role, m.atWork[n-1].model
		}
	}
	return "Main", m.modelName
}

// teamWaitedFor says whether Main waits for one of the team now. Work beside
// Main never takes its place on the screen.
func (m *model) teamWaitedFor() bool {
	return atomic.LoadInt32(&m.askedDirectly) > 0 || slices.ContainsFunc(m.lanesActive(), (*bgLane).waitedFor)
}

// beside reports whether an event is of a member Main does not wait for.
func (m *model) beside(e uiEvent) bool {
	return e.call.Role != "" && e.call.Role != "Mr. Code" && !m.teamWaitedFor()
}

// memberScreen names the member in what the screen is told of its work, and
// counts it while Main waits for it outside a lane. The result ends that.
func (m *model) memberScreen(ctx context.Context, child *agent.Agent, role string) func() {
	child.OnHeard = func() { atomic.StoreInt64(&m.teamHeardAt, time.Now().UnixNano()) }
	if !m.headless && m.streamQueue != nil {
		who := provider.ToolCall{Role: role, Model: child.Model}
		if child.OnResponse != nil {
			child.OnResponse = func() { m.streamQueue <- streamMsg{kind: "response", call: who} }
		}
		if child.OnRetry != nil {
			child.OnRetry = func(reason string, attempt int) {
				m.streamQueue <- streamMsg{kind: "retry", text: modelRetryMessage(reason, attempt), call: who}
			}
		}
	}
	if ctx.Value(laneKey{}) != nil {
		return func() {}
	}
	atomic.AddInt32(&m.askedDirectly, 1)
	return func() { atomic.AddInt32(&m.askedDirectly, -1) }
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
