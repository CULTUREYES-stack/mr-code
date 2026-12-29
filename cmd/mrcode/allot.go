package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/provider/openai"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

// One rule says how a change is worked on: how hard each model thinks and how
// many tasks are built at once. It reads the facts of the change, what each
// model has shown, and the owner's settings. What the owner set always wins,
// and no check, requirement or model ever changes with it.

// thinking is the level the rule asks one member for, "" for the model's own.
func thinking(size string, c capability) string {
	has := func(level string) bool { return slices.Contains(c.says.Efforts, level) }
	at := func(level string) int { return slices.Index(openai.AllEfforts, level) }
	own := at(c.says.Thinks)
	switch {
	case own < 0: // not listed, so more or less than it is not known
	case size == largeChange && has("high") && own < at("high"):
		return "high"
	case size == smallChange && c.role != "Advisor" && has("low") && !c.struggles() && own > at("low"):
		return "low"
	}
	return ""
}

// struggles reports a model that clearly loses steps or fails checks.
func (c capability) struggles() bool { return c.seen.losesSteps() || c.seen.failsChecks() }

// atOnce is how many tasks Coders may build beside each other, and why when it
// is fewer than the setting allows.
type atOnce struct {
	most int
	why  string
}

// ownersAtOnce is the setting alone.
func ownersAtOnce() atOnce { return atOnce{most: max(1, parallelTasks)} }

// tasksAtOnce is the rule's own; struggling names the builder that struggles.
func tasksAtOnce(change changeSize, struggling string) atOnce {
	most := ownersAtOnce()
	if s := findSetting("parallel_tasks"); most.most < 2 || s == nil || chosen[s.key] || *s.value != s.start {
		return most
	}
	switch {
	case change.Lasting:
		return atOnce{1, "this change cannot be undone"}
	case struggling != "":
		return atOnce{1, struggling + " lost steps or failed checks lately"}
	}
	return most
}

// builder is who a task is handed to: the Coder, or Main's model as one when
// none is set.
func (m *model) builder() capability {
	return m.capabilityOf("Coder", cmp.Or(m.coderModel, m.modelName))
}

// besideNowMost is how many tasks may be built at once in the open plan.
func (m *model) besideNowMost() atOnce { return m.mostFor(m.workedChange()) }

func (m *model) mostFor(change changeSize) atOnce {
	struggling := ""
	if m.builder().struggles() {
		struggling = "the Coder"
	} else if m.coderModel == "" && m.capabilityOf("Main", m.modelName).seen.losesSteps() {
		struggling = "Main" // who also builds
	}
	return tasksAtOnce(change, struggling)
}

func (m *model) planChangePath() string { return m.beginPath("change.json") }

// plannedChange is the change as judged for the plan now being written.
func (m *model) plannedChange() (change changeSize, found bool) {
	err := json.Unmarshal([]byte(m.beginText("change.json")), &change)
	return change, err == nil
}

// workedChange is the change the open plan was approved for.
func (m *model) workedChange() changeSize {
	if _, _, record, open := m.openPlan(); open && record.Change != nil {
		return *record.Change
	}
	return changeSize{}
}

// effortOf gives one member's level for each request. In a plan's work it
// follows the approved change; before that, the change being studied, which
// can only call for more thought. The owner's own level goes before it where
// the request is made.
func (m *model) effortOf(role, id string, work bool) func() string {
	return func() string {
		change := changeSize{}
		if work {
			change = m.workedChange()
		} else if change, _ = m.judgedChange(m.forNext("study")); change.Size != largeChange {
			return ""
		}
		return thinking(change.Size, m.capabilityOf(role, id))
	}
}

// allotted says how a change will be worked on, and why, for the card and the
// plan's record.
func (m *model) allotted(change changeSize) []string {
	if change.Size == "" || m.modelName == "" {
		return nil
	}
	team := m.team()
	why := map[string]string{smallChange: "the change is small and nothing about it is unknown", newWork: "the work is new and nothing about it is unknown", largeChange: "others rely on what changes"}[change.Size]
	switch {
	case change.Unknown:
		why = "something about it is still unknown"
	case change.Lasting:
		why = "it cannot be undone"
	case change.Size == largeChange && len(change.Uses) == 0:
		why = "what it reaches is not fully known"
	}
	var levels []string
	for _, c := range team {
		if level := thinking(change.Size, c); level != "" {
			levels = append(levels, c.role+" "+c.id+" at "+level)
		}
	}
	var out []string
	switch owner := openai.CurrentEffort(); {
	case owner == openai.OwnEffort:
		out = append(out, "Thinking: each model at its own level, as you set it.")
	case owner != "":
		out = append(out, "Thinking: "+owner+" for every model, as you set it.")
	case len(levels) == 0:
		out = append(out, "Thinking: each model at its own level.")
	default:
		line := "Thinking: " + strings.Join(levels, ", ")
		if len(levels) < len(team) {
			line += ", the others at their own level"
		}
		out = append(out, line+", because "+why+".")
	}
	switch beside := m.mostFor(change); {
	case beside.why != "":
		out = append(out, "Tasks: one at a time, because "+beside.why+".")
	case beside.most > 1:
		out = append(out, fmt.Sprintf("Tasks: up to %d at once, when they share no files.", beside.most))
	default:
		out = append(out, "Tasks: one at a time.")
	}
	for _, way := range m.teamWays() {
		out = append(out, way.shown)
	}
	if line := m.unpricedLine(team); line != "" {
		out = append(out, line)
	}
	return out
}

// unpricedLine says whose cost the owner's spending limit may miss.
func (m *model) unpricedLine(team []capability) string {
	unpriced := m.unpriced(team)
	if len(unpriced) == 0 || spendLimitChat <= 0 && spendLimitPlan <= 0 {
		return ""
	}
	return "No price is listed for " + strings.Join(unpriced, ", ") + ": your spending limit counts it only if its provider reports the cost."
}

// unpriced names the members no provider's list gives a price for.
func (m *model) unpriced(team []capability) (ids []string) {
	if m.spend == nil {
		return nil
	}
	m.spend.mu.Lock()
	defer m.spend.mu.Unlock()
	for _, c := range team {
		if _, ok := m.spend.priceOf(c.id); !ok && c.says.In == "" && !slices.Contains(ids, c.id) {
			ids = append(ids, c.id)
		}
	}
	return ids
}

// weighRest compares what the open tasks would cost, going by what this plan's
// finished ones did cost, with what is left of the owner's limit. When it does
// not fit, the next step pauses and asks, once for each limit. With nobody to
// ask, the limit alone decides.
func (m *model) weighRest(plan spec.Spec, board taskBoard) {
	if m.spend == nil || !board.Pending || m.coderLaneActive() {
		return
	}
	done := 0
	for _, row := range board.Rows {
		if row.Passed {
			done++
		}
	}
	open := len(board.Rows) - done
	if done == 0 || open == 0 {
		return
	}
	s := m.spend
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.plan == "" || s.planSpent <= 0 {
		return
	}
	rest := s.planSpent / float64(done) * float64(open)
	for _, l := range []struct {
		which string
		spent float64
		limit int
	}{{"plan", s.planSpent, spendLimitPlan}, {"chat", s.chatSpent, spendLimitChat}} {
		if l.limit <= 0 || l.spent >= float64(l.limit) || l.spent+rest <= float64(l.limit) {
			continue
		}
		said := fmt.Sprintf("%s:%d", l.which, l.limit)
		path := filepath.Join(m.stateDir, "jobs", plan.ID, "weighed")
		if asked, _ := os.ReadFile(path); slices.Contains(strings.Fields(string(asked)), said) {
			continue
		} else if err := writeState(path, append(asked, []byte(said+"\n")...), false); err != nil {
			logEvent("spend", "could not note what was asked", err)
			return
		}
		why := fmt.Sprintf("the %s left would cost about %s, going by the %d done, and %s of this %s's %s limit is left", tasksWord(open), money(rest), done, money(float64(l.limit)-l.spent), l.which, money(float64(l.limit)))
		logEvent("spend", why, nil)
		if m.headless {
			m.say("The spending limit may stop this: " + why + ".")
		} else {
			s.short, s.shortOf = why, l.which
		}
		return
	}
}

// keepAllotted writes how the plan is worked on to the log, when that changed.
func (m *model) keepAllotted() {
	now := strings.Join(m.allotted(m.workedChange()), " ")
	if now != "" && now != m.allottedLast {
		m.allottedLast = now
		logEvent("allotted", now, nil)
	}
}

// ownThinking is what a provider's list says of a model's levels.
func ownThinking(entry openai.Model) (levels []string, own string) {
	levels, _ = entry.Efforts()
	if entry.Reasoning != nil {
		own = entry.Reasoning.Default
	}
	return levels, own
}
