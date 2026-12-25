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
)

// The advisors, who built nothing, write the tests of the finished work. Mr.
// Code runs each as written, and only its author changes or drops one.

var (
	// An answer's first line has the advisor's name before it.
	openLine      = regexp.MustCompile(`(?i)^(?:\S+: )?[\s>*_#\d.)-]*OPEN:[\s*_]*(\S.*)$`)
	testLine      = regexp.MustCompile(`(?i)^(?:\S+: )?[\s>*_#\d.)-]*TEST:[\s*_]*(\S.*)$`)
	dropLine      = regexp.MustCompile(`(?im)^(?:\S+: )?[\s>*_#-]*WITHDRAWN\b`)
	advisorID     = regexp.MustCompile(`^A\d+$`)
	requirementIn = regexp.MustCompile(`\bR\d+\b`)
)

type advisorPoint struct{ ID, Text, Test, Author string }

// pointAnswer is what an advisor said to an objection.
type pointAnswer struct {
	Test    string
	Dropped bool
	// Kept is the files on which the author let the test stand.
	Kept string
}

func openPoints(review string, advisors []string) (points []advisorPoint) {
	author := ""
	for _, line := range strings.Split(review, "\n") {
		for _, id := range advisors {
			if strings.HasPrefix(line, id+": ") {
				author = id
			}
		}
		if found := openLine.FindStringSubmatch(line); found != nil {
			points = append(points, advisorPoint{ID: fmt.Sprintf("A%d", len(points)+1), Text: strings.TrimSpace(found[1]), Author: author})
		} else if found := testLine.FindStringSubmatch(line); found != nil && len(points) > 0 && points[len(points)-1].Test == "" {
			points[len(points)-1].Test = bare(found[1])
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
	}
	return slices.DeleteFunc(points, func(p advisorPoint) bool { return answers[p.ID].Dropped })
}

// advisorTest finds the test a try names. One whose author the owner took off
// the team is nobody's: Main tries it with a command of its own.
func (m *model) advisorTest(planID, workspace, named string) (advisorPoint, bool) {
	points := m.advisorPoints(planID, workspace)
	i := slices.IndexFunc(points, func(p advisorPoint) bool { return strings.EqualFold(p.ID, strings.TrimSpace(named)) })
	if i < 0 || points[i].Author == "" {
		return advisorPoint{}, false
	}
	return points[i], true
}

// ranAs reports a try that ran a point's test as it stands now.
func (m *model) ranAs(try breakTry, point advisorPoint) bool {
	return point.Author == "" || point.Test != "" && try.Command == m.project.Hide(point.Test)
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

// runAdvisorTests runs every test not yet run on these files.
func (m *model) runAdvisorTests(ctx context.Context, plan spec.Spec) string {
	if m.project == nil || !m.mustTry {
		return ""
	}
	var out strings.Builder
	now, tries := m.project.Workspace(ctx), m.readTries(plan.ID)
	for _, point := range m.advisorPoints(plan.ID, now) {
		if point.Author == "" {
			fmt.Fprintf(&out, "\n- %s: %s: not run, its author is unknown; try it with a command of your own", point.ID, point.Text)
			continue
		}
		if point.Test == "" {
			fmt.Fprintf(&out, "\n- %s: %s: no test was written; object, and %s writes one", point.ID, point.Text, point.Author)
			continue
		}
		if i := slices.IndexFunc(tries, func(t breakTry) bool { return t.For == point.ID && t.Workspace == now && m.ranAs(t, point) }); i >= 0 {
			continue
		}
		result, err := m.runTry(ctx, plan, breakTry{What: point.Text, For: point.ID}, point.Test, nil)
		if ctx.Err() != nil {
			return ""
		}
		if err != nil {
			result.Content += "\n" + err.Error()
		}
		fmt.Fprintf(&out, "\n- %s: %s\n  test: %s\n  %s", point.ID, point.Text, m.project.Hide(point.Test), strings.ReplaceAll(tail(strings.TrimSpace(result.Content), 2<<10), "\n", "\n  "))
		if m.project.Workspace(ctx) != now {
			break
		}
	}
	return out.String()
}

// authorKey carries the way to ask one advisor about its own test.
type authorKey struct{}

// objectTo puts Main's objection to the test's author, whose answer stands.
func (m *model) objectTo(ctx context.Context, plan spec.Spec, point advisorPoint, objection string) (agent.ToolResult, error) {
	refuse := func(why string) (agent.ToolResult, error) { return agent.ToolResult{Content: why, IsError: true}, nil }
	now := m.project.Workspace(ctx)
	path := m.reviewPath(plan.ID, now) + ".answers"
	answers := readAnswers(path)
	if point.Test != "" && answers[point.ID].Kept == now {
		return refuse(point.Author + " already answered: the test for " + point.ID + " stands on these files. Mend the work with a plan.")
	}
	for _, try := range m.readTries(plan.ID) {
		if try.For == point.ID && try.Workspace == now && try.Held && m.ranAs(try, point) {
			return refuse("The test for " + point.ID + " held. There is nothing to object to.")
		}
	}
	ask, ok := ctx.Value(authorKey{}).(func(context.Context, string, string) agent.Reading)
	if !ok {
		return refuse("No advisor can be asked here.")
	}
	reading := ask(ctx, point.Author, "You wrote a test of the finished work, and Main objects to it."+
		"\n\nWhat you left open: "+point.Text+"\nYour test: "+orNone(point.Test)+"\nMain's objection: "+objection+
		"\n\nRead the files it is about, then answer with one of these at the start of a line, and why:"+
		"\n- TEST: and a new command, when yours was wrong, could not run, or was never written. It is run from the project's root as you write it, and is as strict as before."+
		"\n- KEEP, when your test is right and the work is not."+
		"\n- WITHDRAWN, only when the files show the work is right in this and no test is needed.")
	if ctx.Err() != nil {
		return agent.ToolResult{}, ctx.Err()
	}
	if reading.Read == 0 {
		return refuse(point.ID + " stays open, its author did not answer: " + strings.Join(reading.Unread, "; "))
	}
	answer, said := answers[point.ID], ""
	test := ""
	for _, line := range strings.Split(reading.Said, "\n") {
		if found := testLine.FindStringSubmatch(line); found != nil {
			test = bare(found[1])
			break
		}
	}
	switch {
	case test != "" && test != point.Test:
		answer, said = pointAnswer{Test: test}, "has a new test"
	case test == "" && dropLine.MatchString(reading.Said):
		answer.Dropped, said = true, "was withdrawn"
	default:
		answer.Kept, said = now, "stands"
	}
	answers[point.ID] = answer
	data, err := json.Marshal(answers)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if err := writeState(path, data, false); err != nil {
		return agent.ToolResult{}, err
	}
	m.say("Main objected to an advisor's test: " + point.Text + " " + point.Author + " answered, and it " + said + ".")
	result := agent.ToolResult{Content: reading.Said}
	if answer.Test != "" && test == answer.Test {
		point.Test = test
		run, err := m.runTry(ctx, plan, breakTry{What: point.Text, For: point.ID}, test, nil)
		run.Content = result.Content + "\n\nThe new test was run:\n" + run.Content
		return run, err
	}
	return result, nil
}

func orNone(test string) string {
	if test == "" {
		return "none was written"
	}
	return test
}
