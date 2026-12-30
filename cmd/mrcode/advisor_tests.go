package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// Advisors suggest tests of the finished work; Main decides which run.
// A broken one is repaired, withdrawn by its author or left by the owner.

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
// cannot be used, and Decided how it was settled without a try.
type advisorPoint struct {
	ID, Text, Test, Author, Unfit, Decided string
	// Broke: its test broke, and its author replaced it since.
	Broke bool
}

// pointAnswer is what an advisor said to an objection.
type pointAnswer struct {
	Test    string
	Dropped bool
	// Kept is the files on which the author let the test stand.
	Kept string
	// Rounds is how often Main objected to its test.
	Rounds         int    `json:",omitempty"`
	Unfit, Decided string `json:",omitempty"`
	Broke          bool   `json:",omitempty"`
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
		answer := answers[points[i].ID]
		points[i].Unfit, points[i].Decided, points[i].Broke = answer.Unfit, answer.Decided, answer.Broke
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

// missingKey carries the advisors who have still to read the finished work.
type missingKey struct{}

// heardWork is what some advisors said of the finished work while another
// failed: the next reading asks only who is missing.
type heardWork struct {
	Workspace, What string
	By              map[string]string
}

func (m *model) heardPath(planID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "heard.json")
}

// heardBefore is what today's advisors said already of these same files, and
// who among them has not.
func (m *model) heardBefore(planID, workspace, what string) (kept map[string]string, missing []string) {
	var heard heardWork
	if data, err := os.ReadFile(m.heardPath(planID)); err != nil || json.Unmarshal(data, &heard) != nil || heard.Workspace != workspace || heard.What != what {
		heard.By = nil
	}
	kept = map[string]string{}
	for _, id := range m.judgeModels {
		if said := heard.By[id]; said != "" {
			kept[id] = said
		} else {
			missing = append(missing, id)
		}
	}
	return kept, missing
}

func (m *model) keepHeard(planID, workspace, what string, kept, said map[string]string) {
	all := heardWork{workspace, what, maps.Clone(kept)}
	maps.Copy(all.By, said)
	data, err := json.Marshal(all)
	if err == nil {
		err = writeState(m.heardPath(planID), data, false)
	}
	if err != nil {
		logEvent("advisors", "what they said could not be kept", err)
	}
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

// suggestedTests lists what the advisors would test and nothing settled yet, for
// Main to decide on. Nothing of it runs by itself.
func (m *model) suggestedTests(ctx context.Context, plan spec.Spec) string {
	if m.project == nil || !m.mustTry {
		return ""
	}
	var out strings.Builder
	now, tries := m.project.Workspace(ctx), m.readTries(plan.ID)
	for _, point := range m.advisorPoints(plan.ID, now) {
		if point.Decided == "" && !slices.ContainsFunc(tries, func(t breakTry) bool { return t.Workspace == now && m.settles(t, point) }) {
			fmt.Fprintf(&out, "\n- %s: %s", point.ID, point.Text)
		}
	}
	return out.String()
}

// of reports a try that Main made for an advisor's point.
func (t breakTry) of(point advisorPoint) bool { return t.For == point.ID && t.What == point.Text }

// settles reports a try that answers an advisor's point: made for it, or the
// same command run on its own, which held.
func (m *model) settles(try breakTry, point advisorPoint) bool {
	return try.of(point) || try.Held && point.Test != "" && try.Command == m.project.Hide(point.Test)
}

// brokeLast reports a point whose newest try broke, also when its author has
// replaced the test since and the new one has not run.
func (m *model) brokeLast(planID string, point advisorPoint) bool {
	broke := point.Broke
	for _, try := range m.readTries(planID) {
		if try.of(point) {
			broke = !try.Held
		}
	}
	return broke
}

// runPoint tries the work for an advisor's point, on Main's word: with the test
// as it was written, or with Main's own command. What cannot serve as a test is
// Main's to settle, not the advisor's and not the owner's.
func (m *model) runPoint(ctx context.Context, plan spec.Spec, point advisorPoint, own string) (agent.ToolResult, error) {
	refuse := func(why string) (agent.ToolResult, error) { return agent.ToolResult{Content: why, IsError: true}, nil }
	const settle = " Yours to settle: a command of your own, its author asked with objection, or left out with leave and why."
	command, now := cmp.Or(own, point.Test), m.project.Workspace(ctx)
	if command == "" {
		return refuse(point.ID + " has no test." + settle)
	}
	if own != "" && own != point.Test && m.brokeLast(plan.ID, point) {
		return refuse(point.ID + " broke, so no other command takes its place. Repair the work. The test is wrong: ask its author with objection, or bring it to the owner with leave and why.")
	}
	if slices.ContainsFunc(m.readTries(plan.ID), func(t breakTry) bool {
		return t.of(point) && t.Workspace == now && t.Command == m.project.Hide(command)
	}) {
		return refuse(point.ID + " already ran on these files. Fix the work, or send it with an objection.")
	}
	result, fault, err := m.tryCommand(ctx, plan, breakTry{What: point.Text, For: point.ID}, command, nil)
	result.Content = point.ID + ": " + m.project.Hide(command) + "\n" + result.Content
	if fault == "" || err != nil || ctx.Err() != nil {
		return result, err
	}
	answer := readAnswers(m.reviewPath(plan.ID, now) + ".answers")[point.ID]
	answer.Unfit = fault
	result.Content += "\nIt cannot be used: " + fault + "." + settle
	return result, m.keepAnswer(plan.ID, now, point.ID, answer)
}

// leavePoint leaves an advisor's point without a try, for Main's reason, which
// the owner sees. One that broke is only the owner's to leave.
func (m *model) leavePoint(ctx context.Context, plan spec.Spec, point advisorPoint, why string) (agent.ToolResult, error) {
	now := m.project.Workspace(ctx)
	answer := readAnswers(m.reviewPath(plan.ID, now) + ".answers")[point.ID]
	why = strings.Join(strings.Fields(m.project.Hide(why)), " ")
	if !m.brokeLast(plan.ID, point) {
		answer.Decided = "left out by Main: " + why
		m.say("Left without a test: " + point.Text + " Why: " + why)
		return agent.ToolResult{Content: point.ID + " is left out, and the owner sees why. Say it in the closing report too."}, m.keepAnswer(plan.ID, now, point.ID, answer)
	}
	if m.headless || m.project.AskOwner == nil {
		return agent.ToolResult{Content: point.ID + " broke, and only the owner leaves it so. Nobody is here to ask: repair the work, or it stays open.", IsError: true}, nil
	}
	const leave, keep = "Leave it, close this point", "Keep it open"
	said, err := m.project.AskOwner(ctx, "A test of the finished work failed. Mr. Code thinks the work is right and asks to leave it."+
		"\n\nWhat was tested: "+point.Text+"\nWhy leave it: "+why, []string{leave, keep})
	switch {
	case err != nil:
		return agent.ToolResult{}, err
	case said == leave:
		answer.Decided = "closed by the owner"
		kept, _ := os.ReadFile(m.decidedPath(plan.ID))
		if err := writeState(m.decidedPath(plan.ID), append(kept, []byte("- "+strings.Join(strings.Fields(point.Text), " ")+"\n")...), false); err != nil {
			return agent.ToolResult{}, err
		}
		return agent.ToolResult{Content: "The owner closed " + point.ID + "."}, m.keepAnswer(plan.ID, now, point.ID, answer)
	case said == "" || said == keep:
		return agent.ToolResult{Content: "The owner keeps " + point.ID + " open: the work is repaired."}, nil
	}
	return agent.ToolResult{Content: "The owner on " + point.ID + ": " + said, Owner: true}, nil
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
	var lines []string
	for _, line := range strings.Split(m.planSizeText(), "\n") {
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

// objectTo puts Main's objection to the test's author. What comes back goes to
// Main, who decides.
func (m *model) objectTo(ctx context.Context, plan spec.Spec, point advisorPoint, objection string) (agent.ToolResult, error) {
	refuse := func(why string) (agent.ToolResult, error) { return agent.ToolResult{Content: why, IsError: true}, nil }
	now := m.project.Workspace(ctx)
	answers := readAnswers(m.reviewPath(plan.ID, now) + ".answers")
	const then = " Repair the work, or bring it to the owner with leave and why."
	if point.Test != "" && answers[point.ID].Kept == now {
		return refuse(point.Author + " already answered: the test for " + point.ID + " stands on these files." + then)
	}
	if answers[point.ID].Rounds >= roundsMost {
		return refuse(fmt.Sprintf("Not asked: %d rounds about the test for %s are over.", roundsMost, point.ID) + then)
	}
	if slices.ContainsFunc(m.readTries(plan.ID), func(t breakTry) bool { return t.of(point) && t.Workspace == now && t.Held }) {
		return refuse(point.ID + " held. There is nothing to object to.")
	}
	ask, ok := ctx.Value(authorKey{}).(func(context.Context, string, string) agent.Reading)
	if !ok || point.Author == "" {
		return refuse("No advisor can be asked here.")
	}
	reading := ask(ctx, point.Author, "Main objects to your test."+
		"\n\nWhat you left open: "+point.Text+"\nYour test: "+orNone(point.Test)+"\nThe objection: "+objection+
		"\n\nRead the files, then begin a line with one of these, and say why:"+
		"\n- TEST: a new command, as strict as before, run from the project's root."+
		"\n- KEEP: your test is right and the work is not."+
		"\n- WITHDRAWN: the files show the work is right, and no test is needed.")
	if ctx.Err() != nil {
		return agent.ToolResult{}, ctx.Err()
	}
	if reading.Read == 0 {
		return refuse(point.ID + " stays open, its author did not answer: " + strings.Join(reading.Unread, "; "))
	}
	answer, said := answers[point.ID], "The test stands."+then
	answer.Rounds++
	switch test := testIn(reading.Said); {
	case test != "" && test != point.Test:
		// The new test takes the old one's place, with nothing tried yet.
		broke := m.brokeLast(plan.ID, point)
		if err := m.forgetTries(plan.ID, point); err != nil {
			return agent.ToolResult{}, err
		}
		answer, said = pointAnswer{Test: test, Rounds: answer.Rounds, Broke: broke}, "It has a new test, and nothing ran. Send "+point.ID+" to run it."
	case test == "" && dropLine.MatchString(reading.Said):
		answer.Dropped, said = true, "It is withdrawn."
	default:
		answer.Kept = now
	}
	return agent.ToolResult{Content: reading.Said + "\n\n" + said}, m.keepAnswer(plan.ID, now, point.ID, answer)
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
	if ctx.Err() != nil && !goesWithout(ctx) || m.setApart(ctx) {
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
