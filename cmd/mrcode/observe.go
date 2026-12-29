package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// An exit code says a command ended well, not that a service answers or that
// a result stayed right. A task that says how it is seen working is looked at
// by Mr. Code beside its check: its program is run and asked, its output and
// time are compared with what was there before.

// sighting is what was seen of a task, on one state of the files. Why says
// what is wrong; Unseen marks that it could not be seen here, which proves
// nothing either way.
type sighting struct {
	Workspace, Asked string
	Facts            []string `json:",omitempty"`
	Why              string   `json:",omitempty"`
	Unseen           bool     `json:",omitempty"`
}

func (m *model) sightingPath(planID, taskID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "seen-"+taskID+".json")
}

// lastSighting is the newest look at a task as the plan asks for it now.
func (m *model) lastSighting(planID string, task spec.Task) (sighting, bool) {
	var seen sighting
	data, err := os.ReadFile(m.sightingPath(planID, task.ID))
	return seen, task.Observed() != "" && err == nil && json.Unmarshal(data, &seen) == nil && seen.Asked == task.Observed()
}

// seenBeside tells who builds a task how it is seen working, beside its check.
func seenBeside(task spec.Task) string {
	if task.Observed() == "" {
		return ""
	}
	return "When it passes, the work is also seen running:\n" + task.Observed() + "\n"
}

// onlyOwnerSettles ends the reason of what cannot be seen here.
const onlyOwnerSettles = " It cannot be proved here. Do not work around it: begin your reply with NEEDS_OWNER: and what would let it be seen."

// seePrinting runs a program that ends by itself in a copy, and reads what it
// prints.
func (m *model) seePrinting(ctx context.Context, command string, asks []tools.Ask) (tools.Seen, error) {
	dir, done, err := m.project.Copy(ctx)
	if err != nil {
		return tools.Seen{Why: "No copy could be made to run it in: " + err.Error(), Unseen: true}, nil
	}
	defer done()
	result, err := m.project.RunInCopy(ctx, dir, command)
	if err != nil || ctx.Err() != nil {
		return tools.Seen{}, errors.Join(err, ctx.Err())
	}
	said := strings.TrimSpace(result.Content)
	seen := tools.Seen{Facts: []string{"`" + command + "` printed " + tail(said, 400)}}
	if result.Execution == nil || result.Execution.Status != "passed" {
		seen.Why = "It did not end well. It said:\n" + tail(said, 1500)
		return seen, nil
	}
	flat := strings.Join(strings.Fields(said), " ")
	for _, ask := range asks {
		if !strings.Contains(flat, strings.Join(strings.Fields(ask.Says), " ")) {
			seen.Why = fmt.Sprintf("It did not print %q. It said:\n%s", ask.Says, tail(said, 1500))
			break
		}
	}
	return seen, nil
}

// observe looks at a task whose check passed, or gives the last look at the
// same files.
func (m *model) observe(ctx context.Context, plan spec.Spec, task spec.Task) (sighting, error) {
	now := sighting{Workspace: m.project.Workspace(ctx), Asked: task.Observed()}
	if now.Asked == "" {
		return sighting{}, nil
	}
	if last, found := m.lastSighting(plan.ID, task); found && last.Why == "" && now.Workspace != "" && last.Workspace == now.Workspace {
		return last, nil
	}
	for _, command := range []string{task.Runs, task.Measure} {
		if command == "" {
			continue
		}
		stopped, err := m.ruleStops(ctx, fmt.Sprintf("Working directory: %s\nCommand: %s", m.root, command))
		if err != nil {
			return now, err
		}
		if stopped {
			now.Why, now.Unseen = "The owner's rules stop `"+command+"`.", true
		}
	}
	if now.Why == "" && task.Runs != "" {
		m.step("Task " + task.ID + ": starting it, to see it answer.")
		var asks []tools.Ask
		for _, line := range task.Answers {
			address, says, err := spec.ReadAnswer(line)
			if err != nil {
				return now, err
			}
			asks = append(asks, tools.Ask{Address: address, Says: says})
		}
		look := m.project.SeeRunning
		if asks[0].Address == "" {
			look = m.seePrinting
		}
		seen, err := look(ctx, task.Runs, asks)
		if err != nil {
			if ctx.Err() != nil {
				return now, ctx.Err()
			}
			seen = tools.Seen{Why: "It could not be started: " + err.Error()}
		}
		now.Facts, now.Why, now.Unseen = seen.Facts, seen.Why, seen.Unseen
	}
	if now.Why == "" && task.Measure != "" {
		if err := m.measure(ctx, plan, task, &now); err != nil {
			return now, err
		}
	}
	if ctx.Err() != nil {
		return now, ctx.Err()
	}
	if now.Why == "" && (now.Workspace == "" || m.project.Workspace(ctx) != now.Workspace) {
		now.Why = "Running it changed the project's own files, so what was seen is not of these files. Make it write only to ignored or temporary folders."
	}
	// What it answered is kept, shown and sent on: keys go by name, as they
	// already do in what a command prints.
	for i, fact := range now.Facts {
		now.Facts[i] = m.project.Hide(fact)
	}
	data, err := json.Marshal(now)
	if err == nil {
		err = writeState(m.sightingPath(plan.ID, task.ID), data, false)
	}
	for _, fact := range now.Facts {
		m.step("Task " + task.ID + ": " + fact)
	}
	if why, _, _ := strings.Cut(now.Why, "\n"); why != "" {
		m.step("Task " + task.ID + ": " + why)
	}
	return now, err
}

// speedRounds is how often each side runs when the claim is about time.
const speedRounds = 3

// measure runs one command on the files as they were before this task and the
// ones it stands on, and on the files as they are now, and compares both.
func (m *model) measure(ctx context.Context, plan spec.Spec, task spec.Task, now *sighting) error {
	unseen := func(why string) error { now.Why, now.Unseen = why, true; return nil }
	want, err := spec.ReadResult(task.Result)
	if err != nil {
		return err
	}
	if elsewhere.MatchString(task.Measure) || strings.Contains(task.Measure, m.root) {
		return unseen("`" + task.Measure + "` names an address or a whole path, so a copy with the files as they were would measure the same thing twice. Write it with paths inside the project.")
	}
	dir, done, err := m.project.Copy(ctx)
	if err != nil {
		return unseen("No copy could be made to measure in: " + err.Error())
	}
	defer done()
	before, rounds := "", 1
	if want.Of == "" || want.Faster > 0 {
		work, kept := m.startingFiles(ctx, plan, append(plan.Standing(task.ID), task.ID))
		if !kept {
			return unseen("The files as they were before this work were not kept, so there is nothing to compare with.")
		}
		// A new file that does the measuring is not what is measured: it stays
		// in both copies.
		for name, was := range work {
			if testFile(name) || was.made && namedIn(task.Measure, name) {
				delete(work, name)
			}
		}
		if len(work) == 0 {
			return unseen("Nothing this work changed is under what `" + task.Measure + "` measures, so before and after are the same files.")
		}
		var doneBefore func()
		if before, doneBefore, err = m.project.Copy(ctx); err != nil {
			return unseen("No copy could be made of the files as they were: " + err.Error())
		}
		defer doneBefore()
		for name, was := range work {
			if err := m.project.PutBack(ctx, before, was.kept, []string{name}); err != nil {
				return unseen("The files as they were before this work cannot be put back in a copy: " + err.Error())
			}
		}
	}
	if want.Faster > 0 {
		rounds = speedRounds
	}
	m.step(fmt.Sprintf("Task %s: measuring `%s`%s.", task.ID, task.Measure, map[bool]string{true: ", before this work and now", false: ""}[before != ""]))

	var was, is []measured
	card := tools.Watch{}
	run := func(where string) (measured, string, error) {
		seen := &tools.Watch{Card: want.GPU && where == dir}
		result, _ := m.project.RunInCopy(tools.Watching(ctx, seen), where, task.Measure)
		if ctx.Err() != nil {
			return measured{}, "", ctx.Err()
		}
		card.CardSeen, card.CardWorked = card.CardSeen || seen.CardSeen, card.CardWorked || seen.CardWorked
		if result.Execution == nil || result.Execution.Status != "passed" {
			return measured{}, "It said: " + tail(strings.TrimSpace(result.Content), 800), nil
		}
		if seen.Cut {
			return measured{}, "It prints more than can be compared whole. Print the result, not everything on the way.", nil
		}
		return readMeasured(strings.ReplaceAll(seen.Output, where, "."), seen.Took), "", nil
	}
	for round := range rounds {
		// They take turns, so a machine that warms up or gets busy helps neither.
		sides := []string{before, dir}
		if round%2 == 1 {
			slices.Reverse(sides)
		}
		for _, side := range sides {
			if side == "" {
				continue
			}
			got, failed, err := run(side)
			switch {
			case err != nil:
				return err
			case failed != "" && side == before:
				return unseen("`" + task.Measure + "` does not run on the files as they were before this work. When nothing was there to compare with, name a reference: \"within 0.5% of ref.txt\". When a new script does the measuring, name its file in the command. " + failed)
			case failed != "":
				now.Why = "`" + task.Measure + "` does not run on the finished work. " + failed
				return nil
			case side == before:
				was = append(was, got)
			default:
				is = append(is, got)
			}
		}
	}

	against, reference := "the files before this work", measured{}
	if want.Of != "" {
		against = want.Of
		data, err := os.ReadFile(filepath.Join(m.root, filepath.FromSlash(want.Of)))
		if err != nil {
			return unseen("The reference cannot be read: " + err.Error())
		}
		reference = readMeasured(m.project.Hide(string(data)), 0)
	} else {
		reference = was[0]
	}
	if strings.TrimSpace(reference.text) == "" {
		return unseen("There is no output in " + against + " to compare with. Make the command print its result; a time belongs on a line of its own, as \"time <part>: <n> ms\".")
	}
	// Both sides must agree with the reference; one that does not agree with
	// itself cannot tell anything.
	for _, side := range []struct {
		runs []measured
		what string
	}{{was, "before this work"}, {is, "now"}} {
		for _, got := range side.runs {
			said, same := compareOutput(reference, got, want)
			if !same {
				now.Why = "What it prints " + side.what + " is not that of " + against + ": " + said + "."
				now.Unseen = side.what != "now"
				return nil
			}
			told := func(f string) bool { return strings.HasPrefix(f, "same result") }
			if side.what == "now" && (got.text != reference.text || !slices.ContainsFunc(now.Facts, told)) {
				now.Facts = slices.DeleteFunc(now.Facts, told)
				now.Facts = append(now.Facts, "same result as "+against+": "+said)
			}
		}
	}
	if len(was) == 0 {
		now.Facts = append(now.Facts, "time: "+inMS(middle(is, took)))
	} else {
		old, new := middle(was, took), middle(is, took)
		now.Facts = append(now.Facts, fmt.Sprintf("time: %s before, %s now (%s; %s each, in turns)", inMS(old), inMS(new), change(old, new), map[bool]string{true: "one run", false: fmt.Sprintf("the middle of %d runs", rounds)}[rounds == 1]))
	}
	longest, most := "", 0.0
	for _, name := range is[0].order {
		part := func(r measured) float64 { return r.parts[name] }
		new := middle(is, part)
		if new > most {
			longest, most = name, new
		}
		fact := "time in " + name + ": " + inMS(new)
		if len(was) > 0 && was[0].parts[name] > 0 {
			fact = fmt.Sprintf("time in %s: %s before, %s now", name, inMS(middle(was, part)), inMS(new))
		}
		now.Facts = append(now.Facts, fact)
	}
	if want.Faster > 0 {
		old, new := middle(was, took), middle(is, took)
		slowest := slices.MaxFunc(is, func(a, b measured) int { return int(a.took - b.took) })
		quickest := slices.MinFunc(was, func(a, b measured) int { return int(a.took - b.took) })
		if new > old*(1-want.Faster/100) || slowest.took >= quickest.took {
			now.Why = fmt.Sprintf("It is not %g%% faster: %s before, %s now", want.Faster, inMS(old), inMS(new))
			if slowest.took >= quickest.took {
				now.Why += ", and the runs of both overlap"
			}
			now.Why += ". The study's explanation of where the time goes does not hold yet."
			if longest != "" {
				now.Why += " Most of it is in " + longest + " (" + inMS(most) + "). Look there first, and change the plan when it aims at another part."
			} else {
				now.Why += " Print where it goes, each part on its own line as \"time <part>: <n> ms\", before changing more code."
			}
			return nil
		}
	}
	if want.GPU {
		switch {
		case card.CardWorked:
			now.Facts = append(now.Facts, "seen working on the graphics card")
		case card.CardSeen:
			return unseen("The graphics card was not seen working while it ran.")
		default:
			return unseen("No graphics card that Mr. Code can read was seen on this computer, so it is not shown to run on the GPU.")
		}
	}
	return nil
}

// namedIn reports a command that names a file, or a folder it is in.
func namedIn(command, name string) bool {
	return slices.ContainsFunc(strings.FieldsFunc(command, func(r rune) bool { return strings.ContainsRune(" \t\n|&;()<>,\"'`=", r) }), func(word string) bool {
		word = strings.TrimSuffix(strings.TrimPrefix(filepath.ToSlash(word), "./"), "/")
		return word == name || word != "" && word != "." && strings.HasPrefix(name, word+"/")
	})
}

// firstKept is where a file's first content is kept, and whether the work made
// the file.
type firstKept struct {
	kept string
	made bool
}

// startingFiles are the files these tasks changed, each with what it held when
// the first of them opened. false says that was not kept for one of them.
func (m *model) startingFiles(ctx context.Context, plan spec.Spec, ids []string) (map[string]firstKept, bool) {
	sums, err := m.project.FileSums(ctx)
	if err != nil {
		return nil, false
	}
	work := map[string]firstKept{}
	for _, task := range plan.Tasks {
		if !slices.Contains(ids, task.ID) || len(task.Touches) == 0 {
			continue
		}
		var start filesAtStart
		data, err := os.ReadFile(m.filesAtStartPath(plan.ID, task.ID))
		if err != nil || json.Unmarshal(data, &start) != nil || start.Late || start.Kept == "" {
			return nil, false
		}
		for _, name := range tools.ChangedFiles(start.Files, ownSums(task, sums)) {
			if _, found := work[name]; !found {
				work[name] = firstKept{kept: start.Kept, made: start.Files[name] == ""}
			}
		}
	}
	return work, true
}

// measured is one run: its output without the lines that give a time, how long
// it took, and the time it gives each part, in milliseconds.
type measured struct {
	text  string
	took  float64
	parts map[string]float64
	order []string
}

var (
	partLine = regexp.MustCompile(`(?i)^\s*time ([^:]+):\s*(\d+(?:\.\d+)?)\s*(ms|s)\s*$`)
	aNumber  = regexp.MustCompile(`[-+]?\d+(?:\.\d+)?(?:[eE][-+]?\d+)?`)
)

func readMeasured(output string, took time.Duration) measured {
	got := measured{took: float64(took) / float64(time.Millisecond), parts: map[string]float64{}}
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		found := partLine.FindStringSubmatch(line)
		if found == nil {
			lines = append(lines, strings.TrimRight(line, " \t"))
			continue
		}
		name := strings.TrimSpace(found[1])
		n, _ := strconv.ParseFloat(found[2], 64)
		if strings.EqualFold(found[3], "s") {
			n *= 1000
		}
		if _, seen := got.parts[name]; !seen {
			got.order = append(got.order, name)
		}
		got.parts[name] += n
	}
	got.text = strings.TrimSpace(strings.Join(lines, "\n"))
	return got
}

// compareOutput says how close an output is to the reference, and whether that
// is close enough: every word the same, every number within what is allowed.
func compareOutput(reference, got measured, want spec.Result) (string, bool) {
	if got.text == reference.text {
		return "exactly", true
	}
	old, new := strings.Split(reference.text, "\n"), strings.Split(got.text, "\n")
	numbers, furthest := 0, 0.0
	for i := range max(len(old), len(new)) {
		a, b := "", ""
		if i < len(old) {
			a = old[i]
		}
		if i < len(new) {
			b = new[i]
		}
		differs := fmt.Sprintf("line %d is %q, not %q", i+1, shortLine(b), shortLine(a))
		if want.Exact && a != b || aNumber.ReplaceAllString(a, "\x00") != aNumber.ReplaceAllString(b, "\x00") {
			return differs, false
		}
		numbered, is := aNumber.FindAllString(a, -1), aNumber.FindAllString(b, -1)
		if len(numbered) != len(is) {
			return differs, false
		}
		for at, was := range numbered {
			x, errX := strconv.ParseFloat(was, 64)
			y, errY := strconv.ParseFloat(is[at], 64)
			allowed, off := want.Within, math.Abs(x-y)
			if want.Percent {
				allowed = want.Within / 100 * math.Abs(x)
			}
			if errX != nil || errY != nil || !(off <= allowed) {
				return differs, false
			}
			if want.Percent && x != 0 {
				off = off / math.Abs(x) * 100
			}
			numbers, furthest = numbers+1, max(furthest, off)
		}
	}
	unit := map[bool]string{true: "%", false: ""}[want.Percent]
	return fmt.Sprintf("%d numbers, the furthest %.3g%s off, %g%s allowed", numbers, furthest, unit, want.Within, unit), true
}

func shortLine(line string) string {
	if r := []rune(line); len(r) > 120 {
		return string(r[:120]) + "…"
	}
	return line
}

func took(r measured) float64 { return r.took }

// middle is the middle value of a few runs.
func middle(runs []measured, of func(measured) float64) float64 {
	var all []float64
	for _, r := range runs {
		all = append(all, of(r))
	}
	slices.Sort(all)
	return all[len(all)/2]
}

func inMS(ms float64) string {
	if ms >= 10_000 {
		return fmt.Sprintf("%.1f s", ms/1000)
	}
	return fmt.Sprintf("%.0f ms", ms)
}

func change(old, new float64) string {
	switch off := (old - new) / old * 100; {
	case off >= 0.5:
		return fmt.Sprintf("%.0f%% less", off)
	case off <= -0.5:
		return fmt.Sprintf("%.0f%% more", -off)
	}
	return "the same"
}

// observedKinds are the kinds of project whose work is not proven by an exit
// code: what a plan for them must say, and how.
var observedKinds = map[string]string{
	"app":         "runs",
	"service":     "runs",
	"data":        "measure",
	"calculation": "measure",
	"ML":          "measure",
	"mixed":       "either",
}

// seenBy is how finished work of this project is seen beside its check. An app
// with a live test in its design is walked as a user instead.
func (m *model) seenBy(judged changeSize) string {
	kind := m.projectKind()
	switch {
	case judged.Faster:
		return "measure"
	case kind == "app" && strings.Contains(strings.ToLower(m.agreed("design")), "## live test as a user"):
		return ""
	}
	return observedKinds[kind]
}

var notObserved = regexp.MustCompile(`(?i)^not observed:\s*\S`)

// observedFault holds a plan to seeing the work itself where an exit code does
// not show it. Only a plan being drafted is held to it.
func (m *model) observedFault(body string, plan spec.Spec, judged changeSize) string {
	needs := m.seenBy(judged)
	if needs == "" || !judged.Faster && spec.ReadBlueprint(body).IsFix() || !judged.Study && !judged.Consequential() && !judged.Faster || slices.ContainsFunc(spec.ReadBlueprint(body).NotInPlan, notObserved.MatchString) {
		return ""
	}
	for _, task := range plan.Tasks {
		want, _ := spec.ReadResult(task.Result)
		if needs != "measure" && task.Runs != "" || needs != "runs" && task.Measure != "" && (!judged.Faster || want.Faster > 0) {
			return ""
		}
	}
	missing := map[string]string{
		"runs":    "nobody sees this run: a check that ends well does not show that it answers. Give the task that finishes it" + runsLines,
		"measure": "nothing compares what this work gives with what is right: a check that ends well does not show it. Give the task that finishes it" + measureLines,
		"either":  "nobody sees the finished work run or compares what it gives: a check that ends well does not show it. Give the task that finishes it, for what people start and ask," + runsLines + "\nor, for what gives a result," + measureLines,
	}[needs]
	if judged.Faster {
		missing += "\nIt is asked for to be faster, so its result says by how much."
	}
	return missing + "\nOr, when it cannot be seen here, write under \"Not in this plan\": \"- Not observed: \" and why; the owner reads it"
}

const (
	runsLines = "\n      runs: the command that starts it, here\n" +
		"      answers: http://localhost:8080/health the words it must answer with (one line for each address that matters)\n" +
		"      or, for what ends by itself, answers: prints the words it must show"
	measureLines = "\n      measure: a command that prints its result, and each part of its time as \"time <part>: <n> ms\"\n" +
		"      result: exactly, or within 0.5%, of what it printed before this work (or \"within 0.5% of ref.txt\", a reference this task may not change); then, when claimed, \"20% faster\" and \"on the GPU\", with commas between"
)

// observedShape is what the plan's format adds for this kind of project.
func (m *model) observedShape() string {
	judged, _ := m.judgedChange(m.nextWay() != "")
	switch m.seenBy(judged) {
	case "runs":
		return "\n- Beside its check, the task that finishes the work says how it is seen running. It is started, asked and stopped for you:" + runsLines
	case "measure":
		return "\n- Beside its check, the task that finishes the work says how it is compared. It is run before and after for you:" + measureLines + "\n- The Design says on a line of its own which data the work reads and never changes" + dataLine
	case "either":
		return "\n- Beside its check, the task that finishes the work says how it is seen working. What people start and ask:" + runsLines + "\n  What gives a result, run before and after:" + measureLines + "\n- The Design says on a line of its own which data the work reads and never changes" + dataLine
	}
	return ""
}
