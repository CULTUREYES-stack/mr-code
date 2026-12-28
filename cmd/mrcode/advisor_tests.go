package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// The advisors, who built nothing, write the tests of the finished work. Mr.
// Code runs each as written, and only its author changes or drops one.

var (
	// An answer's first line has the advisor's name before it.
	openLine      = regexp.MustCompile(`(?i)^(?:\S+: )?[\s>*_#\d.)-]*OPEN[*_]*:[\s*_]*(\S.*)$`)
	testLine      = regexp.MustCompile(`(?i)^(?:\S+: )?[\s>*_#\d.)-]*TEST[*_]*:[\s*_]*(.*)$`)
	dropLine      = regexp.MustCompile(`(?im)^(?:\S+: )?[\s>*_#-]*WITHDRAWN\b`)
	advisorID     = regexp.MustCompile(`^A\d+$`)
	requirementIn = regexp.MustCompile(`\bR\d+\b`)
	keepLine      = regexp.MustCompile(`(?im)^(?:\S+: )?[\s>*_#-]*KEEP\b`)
	viewIn        = regexp.MustCompile(`\bE\d+\b`)
)

// advisorPoint is one thing an advisor left open. Unfit says why its test
// cannot be used, and Decided what the owner decided instead.
type advisorPoint struct{ ID, Text, Test, Author, Unfit, Decided string }

// pointAnswer is what an advisor said to an objection.
type pointAnswer struct {
	Test    string
	Dropped bool
	// Kept is the files on which the author let the test stand.
	Kept string
	// Rounds is how often Main objected to its test.
	Rounds         int    `json:",omitempty"`
	Unfit, Decided string `json:",omitempty"`
}

// saidLine is one line of an answer, with the block of code right under it.
type saidLine struct{ text, block string }

// saidLines reads an answer; what stands in a block of code is only code.
func saidLines(answer string) (lines []saidLine) {
	var block []string
	fence, indent := "", ""
	under := false // nothing but blank lines since the last line of text
	for _, line := range strings.Split(answer, "\n") {
		bare := strings.TrimSpace(line)
		switch {
		case fence != "" && strings.HasPrefix(bare, fence) && strings.Trim(bare, fence[:1]) == "":
			if under {
				lines[len(lines)-1].block = strings.Join(block, "\n")
			}
			fence, under = "", false
		case fence != "":
			block = append(block, strings.TrimPrefix(line, indent))
		case strings.HasPrefix(bare, "```") && !strings.Contains(bare[3:], "`") || strings.HasPrefix(bare, "~~~"):
			fence, block = bare[:3], nil
			indent = line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		case bare != "":
			lines, under = append(lines, saidLine{text: line}), true
			// The block can begin on the line itself.
			if found := testLine.FindStringSubmatch(line); found != nil && strings.HasPrefix(found[1], "```") && !strings.Contains(found[1][3:], "`") {
				fence, block, indent = "```", nil, ""
			}
		}
	}
	return lines
}

// test is the command of a TEST: line. A block of code right under it is the
// command, unless the line itself holds one marked as code.
func (l saidLine) test() (command string, found bool) {
	line := testLine.FindStringSubmatch(l.text)
	if line == nil {
		return "", false
	}
	command = strings.TrimSpace(line[1])
	if l.block != "" && !(strings.HasPrefix(command, "`") && !strings.HasPrefix(command, "```")) {
		return strings.TrimSpace(l.block), true
	}
	return bare(command), true
}

func openPoints(review string, advisors []string) (points []advisorPoint) {
	author := ""
	for _, line := range saidLines(review) {
		for _, id := range advisors {
			if strings.HasPrefix(line.text, id+": ") {
				author = id
			}
		}
		if found := openLine.FindStringSubmatch(line.text); found != nil {
			points = append(points, advisorPoint{ID: fmt.Sprintf("A%d", len(points)+1), Text: strings.TrimSpace(found[1]), Author: author})
		} else if test, found := line.test(); found && len(points) > 0 && points[len(points)-1].Test == "" {
			points[len(points)-1].Test = test
		}
	}
	return points
}

// bare takes the marks of written text off a command.
func bare(command string) string {
	command = strings.TrimSpace(command)
	if len(command) > 1 && strings.HasPrefix(command, "`") && strings.HasSuffix(command, "`") {
		command = strings.Trim(command, "`")
	}
	return strings.TrimSpace(command)
}

// Bind the review and its amendments to the work and team that produced it.
func (m *model) reviewPath(planID, workspace string) string {
	return filepath.Join(m.stateDir, "jobs", planID, fmt.Sprintf("review-%x", sha256.Sum256([]byte(workspace+"\x00"+strings.Join(m.judgeModels, "\x00")))))
}

func readAnswers(path string) map[string]pointAnswer {
	answers := map[string]pointAnswer{}
	if data, err := os.ReadFile(path); err == nil && (json.Unmarshal(data, &answers) != nil || answers == nil) {
		logEvent("advisors", "their answers on the tests cannot be read", nil)
		return map[string]pointAnswer{}
	}
	return answers
}

func (m *model) advisorPoints(planID, workspace string) []advisorPoint {
	path := m.reviewPath(planID, workspace)
	review, _ := os.ReadFile(path)
	answers := readAnswers(path + ".answers")
	points := openPoints(string(review), m.judgeModels)
	for i := range points {
		if test := answers[points[i].ID].Test; test != "" {
			points[i].Test = test
		}
		points[i].Unfit, points[i].Decided = answers[points[i].ID].Unfit, answers[points[i].ID].Decided
	}
	return slices.DeleteFunc(points, func(p advisorPoint) bool { return answers[p.ID].Dropped })
}

// advisorTest finds the test a try names.
func (m *model) advisorTest(planID, workspace, named string) (advisorPoint, bool) {
	points := m.advisorPoints(planID, workspace)
	i := slices.IndexFunc(points, func(p advisorPoint) bool { return strings.EqualFold(p.ID, strings.TrimSpace(named)) })
	if i < 0 {
		return advisorPoint{}, false
	}
	return points[i], true
}

// ranAs reports a try that ran a point's test as it stands now.
func (m *model) ranAs(try breakTry, point advisorPoint) bool {
	return point.Test != "" && try.Command == m.project.Hide(point.Test)
}

// lacksTests says what an advisor's reading of the finished work still lacks.
func lacksTests(reply string, requirements []string) error {
	points := openPoints(reply, nil)
	var missing []string
	for _, id := range requirements {
		if !slices.ContainsFunc(points, func(p advisorPoint) bool { return slices.Contains(requirementIn.FindAllString(p.Text, -1), id) }) {
			missing = append(missing, id)
		}
	}
	untested := slices.ContainsFunc(points, func(p advisorPoint) bool { return p.Test == "" })
	if len(missing) == 0 && !untested && (len(points) > 0 || strings.Contains(strings.ToUpper(reply), "NOTHING OPEN")) {
		return nil
	}
	why := "write each point as a line that begins with OPEN:, with one line under it that begins with TEST: and is its command"
	if len(missing) > 0 {
		why += "; there is none yet for " + strings.Join(missing, ", ")
	}
	return errors.New(why)
}

// testIn is the first test an answer holds.
func testIn(answer string) string {
	for _, line := range saidLines(answer) {
		if test, _ := line.test(); test != "" {
			return test
		}
	}
	return ""
}

// lacksAnswer says what an answer to an objection still lacks. One that
// cannot be read is asked for again, never taken as "the test stands".
func lacksAnswer(reply string) error {
	if testIn(reply) != "" || keepLine.MatchString(reply) || dropLine.MatchString(reply) {
		return nil
	}
	return errors.New("begin a line with TEST: and the command itself on that line or in a code block right under it, or with KEEP: or WITHDRAWN: and why")
}

// lastReading is the files the advisors read the finished work on.
type lastReading struct {
	Workspace string
	Files     map[string]string
	Round     int // how many readings there were, this one included
}

// readings is how often the advisors read this plan's finished work.
func (m *model) readings(planID string) int {
	var last lastReading
	data, err := os.ReadFile(m.lastReadingPath(planID))
	if err != nil || json.Unmarshal(data, &last) != nil {
		return 0
	}
	return max(1, last.Round)
}

func (m *model) lastReadingPath(planID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "reviewed.json")
}

// readBefore is what the advisors said of this plan's finished work before a
// repair, and what to ask them now: only what changed since. "" is a first reading.
func (m *model) readBefore(planID string, files map[string]string) (said, question string) {
	var last lastReading
	data, err := os.ReadFile(m.lastReadingPath(planID))
	if err != nil || json.Unmarshal(data, &last) != nil {
		return "", ""
	}
	review, _ := os.ReadFile(m.reviewPath(planID, last.Workspace))
	changed := tools.ChangedFiles(last.Files, files)
	if len(review) == 0 || len(changed) == 0 {
		return "", ""
	}
	question = "Files changed since you read it: " + strings.Join(changed, ", ")
	for _, try := range m.readTries(planID) {
		if try.Workspace == last.Workspace && !try.Held {
			question += "\n- It broke then: " + try.What
		}
	}
	for _, point := range m.advisorPoints(planID, last.Workspace) {
		question += "\n- Tested already, and run again as it is: " + point.Text
	}
	return string(review) + "\n", question
}

// keepReading keeps a reading with the answers given before it. An answer
// about the files as they were then does not count for these.
func (m *model) keepReading(planID, workspace, said string, again bool, files map[string]string) error {
	path := m.reviewPath(planID, workspace)
	if again {
		var last lastReading
		data, err := os.ReadFile(m.lastReadingPath(planID))
		if err == nil {
			err = json.Unmarshal(data, &last)
		}
		if err != nil {
			return err
		}
		answers := readAnswers(m.reviewPath(planID, last.Workspace) + ".answers")
		for id, answer := range answers {
			answer.Kept, answer.Unfit = "", ""
			answers[id] = answer
		}
		if data, err = json.Marshal(answers); err == nil {
			err = writeState(path+".answers", data, false)
		}
		if err != nil {
			return err
		}
	}
	if err := writeState(path, []byte(said), false); err != nil {
		return err
	}
	round := 1
	if again {
		round += m.readings(planID)
	}
	data, err := json.Marshal(lastReading{workspace, files, round})
	if err != nil {
		return err
	}
	return writeState(m.lastReadingPath(planID), data, false)
}

// runAdvisorTests runs every test not yet run on these files.
func (m *model) runAdvisorTests(ctx context.Context, plan spec.Spec) string {
	if m.project == nil || !m.mustTry {
		return ""
	}
	var out strings.Builder
	now, tries := m.project.Workspace(ctx), m.readTries(plan.ID)
	for _, point := range m.advisorPoints(plan.ID, now) {
		if point.Decided != "" || slices.ContainsFunc(tries, func(t breakTry) bool { return t.For == point.ID && t.Workspace == now && m.ranAs(t, point) }) {
			continue
		}
		result, err := m.runPoint(ctx, plan, point)
		if ctx.Err() != nil {
			return ""
		}
		if err != nil {
			result.Content += "\n" + err.Error()
		}
		fmt.Fprintf(&out, "\n- %s: %s\n  %s", point.ID, point.Text, strings.ReplaceAll(tail(strings.TrimSpace(result.Content), 2<<10), "\n", "\n  "))
		if m.project.Workspace(ctx) != now {
			break
		}
	}
	return out.String()
}

// runPoint runs an advisor's test as they wrote it. One that cannot serve as
// a test goes back to them.
func (m *model) runPoint(ctx context.Context, plan spec.Spec, point advisorPoint) (agent.ToolResult, error) {
	result, fault, err := agent.ToolResult{}, &testFault{why: "no test was written", sure: true}, error(nil)
	if point.Test != "" {
		result, fault, err = m.tryCommand(ctx, plan, breakTry{What: point.Text, For: point.ID}, point.Test, nil)
		result.Content = "test: " + m.project.Hide(point.Test) + "\n" + result.Content
	}
	if fault == nil && err == nil && m.nobodyAllows(point.Test) {
		now := m.project.Workspace(ctx)
		answer := readAnswers(m.reviewPath(plan.ID, now) + ".answers")[point.ID]
		answer.Unfit = "it needs the owner's yes to run, and nobody is here"
		return result, m.keepAnswer(plan.ID, now, point.ID, answer)
	}
	if fault == nil || err != nil || ctx.Err() != nil {
		return result, err
	}
	back, err := m.returnTest(ctx, plan, point, "Mr. Code could not use this test: "+fault.why, fault)
	back.Content = result.Content + "\n" + back.Content
	return back, err
}

// returnTest sends a test back to its author. When what comes back cannot be
// used either, the owner decides; until then its point stays open.
func (m *model) returnTest(ctx context.Context, plan spec.Spec, point advisorPoint, objection string, fault *testFault) (agent.ToolResult, error) {
	for {
		if fault != nil {
			m.say(point.ID + " returned to the advisor (" + orNone(point.Author) + "): " + fault.why)
		}
		result, left, err := m.objectTo(ctx, plan, point, objection, fault)
		if left == nil || err != nil || ctx.Err() != nil {
			return result, err
		}
		fault = left
		now := m.project.Workspace(ctx)
		if i := slices.IndexFunc(m.advisorPoints(plan.ID, now), func(p advisorPoint) bool { return p.ID == point.ID }); i >= 0 {
			point = m.advisorPoints(plan.ID, now)[i]
		}
		answer := readAnswers(m.reviewPath(plan.ID, now) + ".answers")[point.ID]
		answer.Unfit = fault.why
		if err := m.keepAnswer(plan.ID, now, point.ID, answer); err != nil {
			return result, err
		}
		if m.headless || m.project.AskOwner == nil {
			result.Content += "\n" + point.ID + " stays open: its test cannot be used, and only its author or the owner settles it."
			result.IsError = true
			return result, nil
		}
		const again, decide, leave = "Ask the advisor again", "Close it without a test, I decide", "Leave the plan open"
		said, err := m.project.AskOwner(ctx, "An advisor's test of the finished work cannot be used, also after it went back to them."+
			"\n\nWhat they left open: "+point.Text+"\nTheir test: "+orNone(m.project.Hide(point.Test))+"\nWhy it cannot be used: "+fault.why, []string{again, decide, leave})
		switch {
		case err != nil:
			return result, err
		case said == decide:
			answer.Decided = "closed by the owner without a test"
			kept, _ := os.ReadFile(m.decidedPath(plan.ID))
			if err := writeState(m.decidedPath(plan.ID), append(kept, []byte("- "+strings.Join(strings.Fields(point.Text), " ")+"\n")...), false); err != nil {
				return result, err
			}
			result.Content += "\nThe owner closed " + point.ID + " without a test."
			return result, m.keepAnswer(plan.ID, now, point.ID, answer)
		case said == "" || said == leave:
			result.Content += "\nThe owner left " + point.ID + " open."
			return result, nil
		case said == again:
			objection = "Mr. Code could not use this test: " + fault.why
		default:
			objection = "The owner says: " + said
		}
	}
}

// decidedPath keeps what the owner closed themself, through every revision of
// the plan, so a later reading does not open it again.
func (m *model) decidedPath(planID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "decided")
}

func (m *model) ownerDecided(planID string) string {
	kept, _ := os.ReadFile(m.decidedPath(planID))
	if len(kept) == 0 {
		return ""
	}
	return "\n\nThe owner already closed these themself:\n" + string(kept)
}

func (m *model) unknownPath(planID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "unknown")
}

// keepUnknown keeps what the card said was not known yet, for the last look.
func (m *model) keepUnknown(planID string) error {
	size, _ := os.ReadFile(m.sizePath())
	var lines []string
	for _, line := range strings.Split(string(size), "\n") {
		if what, found := strings.CutPrefix(line, notKnown+": "); found {
			lines = append(lines, "- "+what+"\n")
		}
	}
	if len(lines) == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(m.unknownPath(planID)), 0700); err != nil {
		return err
	}
	return writeState(m.unknownPath(planID), []byte(strings.Join(lines, "")), false)
}

func (m *model) unknownThen(planID string) string {
	kept, _ := os.ReadFile(m.unknownPath(planID))
	if len(kept) == 0 {
		return ""
	}
	return "\n\nNot known when the owner approved the plan. For each: what shows it now, or that it is still not known.\n" + strings.TrimSpace(string(kept))
}

func (m *model) keepAnswer(planID, workspace, id string, answer pointAnswer) error {
	path := m.reviewPath(planID, workspace) + ".answers"
	answers := readAnswers(path)
	answers[id] = answer
	data, err := json.Marshal(answers)
	if err != nil {
		return err
	}
	return writeState(path, data, false)
}

// authorKey carries the way to ask one advisor about its own test.
type authorKey struct{}

// objectTo puts an objection to the test's author, whose answer stands. fault
// is why the test could not be used, if that is the objection; it comes back
// when there is still no test that can.
func (m *model) objectTo(ctx context.Context, plan spec.Spec, point advisorPoint, objection string, fault *testFault) (agent.ToolResult, *testFault, error) {
	refuse := func(why string) (agent.ToolResult, *testFault, error) {
		return agent.ToolResult{Content: why, IsError: true}, fault, nil
	}
	now := m.project.Workspace(ctx)
	answers := readAnswers(m.reviewPath(plan.ID, now) + ".answers")
	if fault == nil && point.Test != "" && answers[point.ID].Kept == now {
		return refuse(point.Author + " already answered: the test for " + point.ID + " stands on these files. Repair the code in its task; the plan stays as it is.")
	}
	if fault == nil && answers[point.ID].Rounds >= roundsMost {
		return refuse(fmt.Sprintf("Not asked: %d rounds about the test for %s are over, and it stands. Repair the work, or bring it to the owner.", roundsMost, point.ID))
	}
	for _, try := range m.readTries(plan.ID) {
		if try.For == point.ID && try.Workspace == now && try.Held && m.ranAs(try, point) {
			return refuse("The test for " + point.ID + " held. There is nothing to object to.")
		}
	}
	ask, ok := ctx.Value(authorKey{}).(func(context.Context, string, string) agent.Reading)
	if !ok || point.Author == "" {
		return refuse("No advisor can be asked here.")
	}
	reading := ask(ctx, point.Author, "There is an objection to your test."+
		"\n\nWhat you left open: "+point.Text+"\nYour test: "+orNone(point.Test)+"\nThe objection: "+objection+
		"\n\nRead the files, then begin a line with one of these, and say why:"+
		"\n- TEST: a new command, as strict as before, run from the project's root."+
		"\n- KEEP: your test is right and the work is not."+
		"\n- WITHDRAWN: the files show the work is right, and no test is needed.")
	if ctx.Err() != nil {
		return agent.ToolResult{}, nil, ctx.Err()
	}
	if reading.Read == 0 {
		return refuse(point.ID + " stays open, its author did not answer: " + strings.Join(reading.Unread, "; "))
	}
	answer, said := answers[point.ID], ""
	test := testIn(reading.Said)
	if fault == nil {
		answer.Rounds++
	}
	switch {
	case test != "" && test != point.Test:
		answer, said = pointAnswer{Test: test, Rounds: answer.Rounds}, "has a new test"
	case test == "" && dropLine.MatchString(reading.Said):
		answer.Dropped, said = true, "was withdrawn"
	default:
		answer.Kept, said = now, "stands"
	}
	if err := m.keepAnswer(plan.ID, now, point.ID, answer); err != nil {
		return agent.ToolResult{}, nil, err
	}
	m.say("An advisor's test was objected to: " + point.Text + " " + point.Author + " answered, and it " + said + ".")
	result := agent.ToolResult{Content: reading.Said}
	switch {
	case test != "" && answer.Test == test:
		run, fault, err := m.tryCommand(ctx, plan, breakTry{What: point.Text, For: point.ID}, test, nil)
		run.Content = result.Content + "\n\nThe new test was run:\n" + run.Content
		return run, fault, err
	case answer.Dropped || fault == nil:
		return result, nil, nil
	case fault.sure:
		return result, fault, nil
	}
	// Its author stands by it: what it needs is what the work lacks.
	try := breakTry{What: point.Text + " (" + fault.why + ")", For: point.ID, Command: m.project.Hide(point.Test), Workspace: now}
	result.Content += "\nIt " + try.verdict() + "."
	return result, nil, m.recordTry(plan.ID, try)
}

func orNone(test string) string {
	if test == "" {
		return "none"
	}
	return test
}

// ownViews asks the advisors for their own answer before they see Main's, for
// a change whose study had to see it happen first.
func (m *model) ownViews(ctx context.Context) string {
	ask, ok := ctx.Value(wholeReviewKey{}).(func(context.Context, string, string) agent.Reading)
	if !ok || !m.viewsDue() {
		return ""
	}
	m.step("Before they see the design, the advisors give their own answer and how they would test it.")
	reading := ask(ctx, ownView, "The approved study is in your instructions.")
	if ctx.Err() != nil {
		return ""
	}
	if reading.Read == 0 {
		m.step("No advisor gave an answer of its own before seeing the design.")
		return ""
	}
	if err := writeState(m.beginPath("views.md"), []byte(reading.Said), false); err != nil {
		logEvent("advisors", "cannot keep their own answers", err)
	}
	return "What each of them would do, said before seeing your design:\n" + reading.Said + "\n\n"
}

// viewsDue says whether their own answers are still to be asked for.
func (m *model) viewsDue() bool {
	judged, _ := m.judgedChange()
	return judged.Consequential() && m.beginText("views.md") == ""
}

// viewPoints are what the advisors said, before any design, would have to be
// shown of the work.
func (m *model) viewPoints() []advisorPoint {
	points := slices.DeleteFunc(openPoints(m.beginText("views.md"), m.judgeModels), func(p advisorPoint) bool { return p.Author == "" })
	for i := range points {
		points[i].ID = fmt.Sprintf("E%d", i+1)
	}
	return points
}

func viewsText(points []advisorPoint) string {
	if len(points) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nWhat you said before there was a design\n- Answer each of your own again as an OPEN: line with its number and a TEST: for the files as they are now, or with WITHDRAWN, its number and why.")
	for _, p := range points {
		fmt.Fprintf(&b, "\n- %s (%s): %s\n  Your test then: %s", p.ID, p.Author, p.Text, orNone(p.Test))
	}
	return b.String()
}

// withViews adds to a reading of the finished work each of those it left out.
// It has no test for these files yet, so it goes back to its author.
func withViews(reading string, points []advisorPoint) string {
	answered := map[string]bool{}
	for _, line := range saidLines(reading) {
		if openLine.MatchString(line.text) || dropLine.MatchString(line.text) {
			for _, id := range viewIn.FindAllString(line.text, -1) {
				answered[id] = true
			}
		}
	}
	for _, p := range points {
		if !answered[p.ID] {
			reading += "\n" + p.Author + ": OPEN: " + p.ID + " " + p.Text
		}
	}
	return reading
}
