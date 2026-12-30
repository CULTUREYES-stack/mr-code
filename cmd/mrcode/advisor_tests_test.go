package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// A test is the command on its line, or the whole block of code under it;
// nothing inside a block is read as anything else.
func TestAnAdvisorsWholeTestIsRead(t *testing.T) {
	for answer, want := range map[string]string{
		"TEST: go test ./...":                   "go test ./...",
		"TEST: `go test ./...`\n\n```\nok\n```": "go test ./...",
		"TEST: run from the project root\n\n```bash\nset -e\nnode <<'E'\nx\nE\n```\n\nWhy": "set -e\nnode <<'E'\nx\nE",
		"- **TEST:**\n  ```sh\n  if a; then\n    b\n  fi\n  ```":                           "if a; then\n  b\nfi",
		"TEST: ```\ntrue\n```":                    "true",
		"TEST: ~~~":                               "~~~",
		"**TEST**: `make`":                        "make",
		"TEST: a\n~~~\necho '```'\n~~~":           "echo '```'",
		"TEST: a\nmore words\n```\nnot this\n```": "a",
	} {
		points := openPoints("OPEN: it.\n"+answer, nil)
		if len(points) != 1 || points[0].Test != want {
			t.Errorf("%q: %+v, want %q", answer, points, want)
		}
	}
	if points := openPoints("1. **OPEN**: it.", nil); len(points) != 1 || points[0].Text != "it." {
		t.Errorf("%+v", points)
	}
	points := openPoints("m: OPEN: one.\nTEST: x\n```\ncat <<E\nOPEN: no\nTEST: no\nn: hi\nE\n```\nOPEN: two.\nTEST: y", []string{"m", "n"})
	if len(points) != 2 || points[1].Author != "m" || points[1].Test != "y" || !strings.Contains(points[0].Test, "OPEN: no") {
		t.Errorf("%+v", points)
	}
}

// advisedWork is a finished one-note plan whose advisor has read it and wrote
// test.
func advisedWork(t *testing.T, test string) (*model, *[]string, [][]provider.Event) {
	m, _, said := noteDone(t)
	m.judgeModels = []string{"advisor"}
	m.reviewTools, _ = agent.NewToolRegistry(m.project.Tools()...)
	return m, said, [][]provider.Event{reads("a.txt"), says("OPEN: R1 The word may be missing.\n" + test)}
}

// aboutPoint is Main's word on an advisor's point.
func aboutPoint(args map[string]string) []provider.Event {
	if args["requirement"] == "" {
		args["requirement"] = "A1"
	}
	return callsFor(tryTool, args)
}

// A test that cannot be used comes back to Main, never by itself to its author.
// Main asks the author, and the new test runs when Main sends it.
func TestAReturnedTestIsRunWhole(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a sh script")
	}
	m, said, replies := advisedWork(t, "TEST: git grep \"corrected a.txt")
	closed, why, p := workToTheEnd(t, m, append(replies, aboutPoint(map[string]string{}), aboutPoint(map[string]string{"objection": "The quotes are not closed."}), reads("a.txt"),
		says("TEST: run from the project root\n\n```bash\nset -euo pipefail\ncat a.txt |\n  grep -q corrected\n```\n\nWhy: the quotes were not closed."), aboutPoint(map[string]string{}), says("It is finished."))...)
	heard := ""
	for _, message := range p.last.Messages {
		heard += message.Content + "\n"
	}
	for _, want := range []string{"Nothing of it ran.", "It cannot be used: the shell cannot read it", "It has a new test, and nothing ran."} {
		if !strings.Contains(heard, want) {
			t.Errorf("Main did not hear %q", want)
		}
	}
	if !closed {
		t.Fatalf("%q\n%s", why, strings.Join(*said, "\n"))
	}
}

// What an advisor suggests is Main's to settle: no test of theirs runs, goes
// back or reaches the owner without him.
func TestAnUnusableTestIsMainsToSettle(t *testing.T) {
	done, wrong := says("It is finished."), tryCall("Wrong word.", "git grep --no-index -q corr a.txt")
	for name, c := range map[string]struct {
		replies [][]provider.Event
		closed  bool
		why     string
	}{
		"Main sends nothing": {[][]provider.Event{wrong, done, done, done}, false, "The word may be missing."},
		"his own command":    {[][]provider.Event{aboutPoint(map[string]string{}), aboutPoint(map[string]string{"command": "git grep --no-index -q corr a.txt"}), done}, true, ""},
		"he leaves it out":   {[][]provider.Event{aboutPoint(map[string]string{}), aboutPoint(map[string]string{"leave": "task 1 checks it already"}), wrong, done}, true, ""},
		"he only runs it":    {[][]provider.Event{aboutPoint(map[string]string{}), done, done, done}, false, "their test cannot be used: the shell cannot read it"},
	} {
		t.Run(name, func(t *testing.T) {
			m, said, replies := advisedWork(t, "TEST: git grep 'corrected a.txt")
			m.project.AskOwner = func(_ context.Context, question string, _ []string) (string, error) {
				t.Errorf("the owner was asked: %s", question)
				return "", nil
			}
			closed, why, p := workToTheEnd(t, m, append(replies, c.replies...)...)
			if closed != c.closed || !strings.Contains(why, c.why) {
				t.Fatalf("closed %t, %q after %d replies", closed, why, p.i)
			}
			if told := strings.Contains(strings.Join(*said, "\n"), "task 1 checks it already"); told != (name == "he leaves it out") {
				t.Errorf("the owner told why: %t", told)
			}
		})
	}
}

// Once it broke, Main puts no softer test in its place and does not leave it
// out by himself: he repairs, or brings it to the owner in his own words.
func TestWhatBrokeIsNotMainsToLeave(t *testing.T) {
	done, wrong := says("Done."), tryCall("Wrong word.", "git grep --no-index -q corr a.txt")
	for answer, closes := range map[string]bool{"nobody": false, "": false, "Keep it open": false, "Leave it, close this point": true, "Greet them first.": false} {
		m, _, replies := advisedWork(t, "TEST: git grep --no-index -q marhaba a.txt")
		asked := ""
		if m.headless = answer == "nobody"; m.headless {
			m.permissionMode = "trusted"
		}
		m.project.AskOwner = func(_ context.Context, question string, _ []string) (string, error) {
			asked = question
			return answer, nil
		}
		closed, why, p := workToTheEnd(t, m, append(replies, aboutPoint(map[string]string{}), aboutPoint(map[string]string{"command": "git grep --no-index -q corr a.txt"}),
			aboutPoint(map[string]string{"leave": "nobody asked for Arabic"}), wrong, done, done, done)...)
		heard := ""
		for _, message := range p.last.Messages {
			heard += message.Content + "\n"
		}
		if closed != closes || !closes && !strings.Contains(why, "The word may be missing.") || !strings.Contains(heard, "A1 broke, so no other command takes its place") {
			t.Errorf("%q: closed %t, %q", answer, closed, why)
		}
		if (asked == "") != m.headless || asked != "" && !strings.Contains(asked, "Why leave it: nobody asked for Arabic") {
			t.Errorf("%q: asked %q", answer, asked)
		}
	}
}

// An advisor's reading opens no card: what needs the owner's yes goes to Main.
func TestAnAdvisorOpensNoCard(t *testing.T) {
	m, _ := workerModel(t, "")
	asked := 0
	approve := m.approver(func(context.Context, string, string) (bool, error) { asked++; return true, nil }, func(string, string) {})
	m.permissionMode = "approve"
	if ok, err := approve(context.WithValue(t.Context(), advisorRunKey{}, true), tools.ReadFolderAction, "Folder: /elsewhere"); ok || err == nil || asked != 0 {
		t.Errorf("an advisor asked the owner: %t %v", ok, err)
	}
	if ok, err := approve(t.Context(), tools.ReadFolderAction, "Folder: /elsewhere"); !ok || err != nil || asked != 1 {
		t.Errorf("Main could not ask: %t %v", ok, err)
	}
}

// A test that held says what it said of the files before the work: only one
// that failed there shows the work did it.
func TestATestIsComparedWithTheFilesBefore(t *testing.T) {
	for test, want := range map[string]string{
		"git grep --no-index -q corrected a.txt":                       "failed",
		"git grep --no-index -q -e corrected -e teh -e original a.txt": "passed",
		"git grep --no-index -q corrected a.txt # http://localhost":    "",
		// PowerShell ends a check at the first program that fails.
		byShell("git grep --no-index -q no-such-word a.txt || no-such-program-too", "no-such-program-too"): "",
	} {
		m, root := workerModel(t, oneNote)
		m.project.ApproveCommand, m.mustTry = approveAll, true
		ctx, plan := context.Background(), m.readSpec()
		if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("original\n"), 0600); err != nil {
			t.Fatal(err)
		}
		m.rememberFilesAtStart(ctx, plan, plan.Tasks[0])
		if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("corrected\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if got := m.beforeTheWork(ctx, plan, test); got != want {
			t.Errorf("%s: %q, want %q", test, got, want)
		}
	}
	for try, want := range map[breakTry]string{
		{Held: true, Before: "failed"}: "fails on the files as they were before",
		{Held: true, Before: "passed"}: "shows only that this still works",
		{Held: true}:                   "held",
		{Before: "passed"}:             "broke",
	} {
		if got := try.verdict(); !strings.Contains(got, want) {
			t.Errorf("%+v: %q", try, got)
		}
	}
}

// Before the design is shown, a change others rely on is put to the advisors
// for their own answer, once. What they said has to be answered at the end.
func TestTheAdvisorsAnswerBeforeTheDesign(t *testing.T) {
	for name, judged := range map[string]changeSize{"used": {Uses: []string{"b.go"}}, "unknown": {Unknown: true}, "plain": {Changes: true}} {
		m, _ := workerModel(t, oneNote)
		m.judgeModels = []string{"advisor"}
		m.working = true // judged for the plan that is open
		if err := m.keepJudged(judged); err != nil {
			t.Fatal(err)
		}
		if err := writeState(m.beginPath("study.md"), []byte("What was found."), false); err != nil {
			t.Fatal(err)
		}
		var asked []string
		ctx := context.WithValue(context.Background(), wholeReviewKey{}, func(_ context.Context, what, body string) agent.Reading {
			asked = append(asked, what+"|"+body)
			return agent.Reading{Read: 1, Said: "advisor: I would lock it.\nOPEN: Two at once keep both.\nTEST: start two."}
		})
		said := m.ownViews(ctx) + m.ownViews(ctx)
		if judged.Consequential() != (len(asked) == 1) || judged.Consequential() != strings.Contains(said, "I would lock it") {
			t.Fatalf("%s: asked %q, said %q", name, asked, said)
		}
		if name == "plain" {
			continue
		}
		if asked[0] != ownView+"|The approved study is in your instructions." || strings.Contains(wholeReview(ownView, "x", "y"), "design:") {
			t.Errorf("%q", asked)
		}
		views := m.viewPoints()
		if len(views) != 1 || views[0].ID != "E1" || !strings.Contains(viewsText(views), "E1 (advisor): Two at once keep both.\n  Your test then: start two.") {
			t.Fatalf("%+v", views)
		}
		for reading, points := range map[string]int{
			"advisor: OPEN: R1 other.\nTEST: a":    2,
			"advisor: OPEN: E1 R1 both.\nTEST: a":  1,
			"advisor: WITHDRAWN E1: one at a time": 0,
		} {
			if got := openPoints(withViews(reading, views), m.judgeModels); len(got) != points || points == 2 && (got[1].Author != "advisor" || got[1].Test != "" || !strings.Contains(got[1].Text, "E1 Two at once")) {
				t.Errorf("%q: %+v", reading, got)
			}
		}
		m.clearBegin(t.TempDir())
		if len(m.viewPoints()) != 0 {
			t.Error("the next work starts with these views")
		}
	}
}

// The real program with nobody there: a test that never becomes one leaves
// the plan open and the run not finished (5); one that comes back right is
// run, compared and closes it.
func TestAnUnwatchedRunAndTheAdvisorsTest(t *testing.T) {
	for name, c := range map[string]struct {
		second, said string
		code         int
	}{
		"never a test": {"TEST: git grep 'still made a.txt", "their test cannot be used: the shell cannot read it", 5},
		"mended":       {"TEST: git grep --no-index -q made a.txt", "closed", 0},
	} {
		t.Run(name, func(t *testing.T) {
			ownSettings(t)
			m, root := projectWithPlan(t, "- [ ] **1** Make a file\n  touches: a.txt\n  scope: one file\n  check: git grep --no-index -q . a.txt\n")
			var mu sync.Mutex
			mains, sent, advisor := 0, 0, []string{}
			server := localModel(t, func(_ int, body string) []frame {
				mu.Lock()
				defer mu.Unlock()
				if strings.Contains(body, `"model":"advisor"`) {
					advisor = append(advisor, body)
					switch {
					case len(advisor)%2 == 1:
						return callsTool("r"+strconv.Itoa(len(advisor)), "read_file", frame{"path": "a.txt"})
					case len(advisor) == 2:
						return saysText("OPEN: The word may be missing.\nTEST: git grep 'made a.txt")
					}
					return saysText(c.second)
				}
				switch mains++; mains {
				case 1:
					return callsTool("s", "start_work", frame{})
				case 2:
					return callsTool("w", "write_file", frame{"path": "a.txt", "content": "made"})
				}
				// Main moves each step on: the test, the objection, the test again.
				if steps := []frame{{"requirement": "A1"}, {"requirement": "A1", "objection": "the shell cannot read it"}, {"requirement": "A1"}}; strings.Contains(body, "Nothing of it ran.") && sent < len(steps) {
					sent++
					return callsTool("t"+strconv.Itoa(sent), tryTool, steps[sent-1])
				}
				return saysText("Done.")
			})
			m.baseURL, m.modelName, m.judgeModels = server, "local", []string{"advisor"}
			if err := m.saveProvider(); err != nil {
				t.Fatal(err)
			}
			out := runProgram(t, root, server, nil, "--trusted", "-c", "run", "go on")
			if out.code != c.code || !strings.Contains(out.stderr, c.said) || len(advisor) != 4 || !strings.Contains(advisor[3], "The objection: the shell cannot read it") {
				t.Fatalf("%+v\nthe advisor was asked %d times", out, len(advisor))
			}
			_, _, _, open := m.openPlan()
			if open != (c.code == 5) {
				t.Errorf("open %t", open)
			}
		})
	}
}

// Sending the design asks for their own answer first, and Main reads both
// before the owner sees anything.
func TestTheirAnswerComesBeforeTheDesignIsRead(t *testing.T) {
	m, _ := workerModel(t, oneNote)
	if err := m.closePlan("test"); err != nil {
		t.Fatal(err)
	}
	m.setProjectKind("app", "owner", "")
	for _, err := range []error{m.keepJudged(changeSize{Unknown: true}), writeState(m.beginPath("study.md"), []byte(sampleStudy), false)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	chose(t, m, fullPlanKind)
	var asked []string
	ctx := context.WithValue(context.Background(), wholeReviewKey{}, func(_ context.Context, what, body string) agent.Reading {
		if what == ownView && strings.Contains(body, "## Design") {
			t.Error("they were shown the design")
		}
		asked = append(asked, what)
		return agent.Reading{Read: 1, Said: "advisor: about the " + what}
	})
	saved := ""
	for _, tool := range m.proposeBeginTools(nil, func(kind string) { saved = kind }) {
		if tool.Spec().Name != "propose_design" {
			continue
		}
		args, _ := json.Marshal(map[string]string{"text": sampleDesign})
		first, err := readBeside(t, m, tool, ctx, args)
		if err != nil || saved != "" || !strings.Contains(first.Content, "about the "+ownView) || !strings.Contains(first.Content, "about the design") {
			t.Fatalf("saved %q, %+v %v", saved, first, err)
		}
		if second, err := tool.Call(ctx, args); err != nil || saved != "design" {
			t.Fatalf("%+v %v", second, err)
		}
	}
	if strings.Join(asked, ",") != ownView+",design" {
		t.Errorf("asked %q", asked)
	}
}

// Main runs several of their tests with one word, each once on these files, also
// when two are the same command.
func TestATestThatRanStaysWhereItIs(t *testing.T) {
	m, _, replies := advisedWork(t, "TEST: git grep --no-index -q marhaba a.txt\nOPEN: again.\nTEST: git grep --no-index -q marhaba a.txt")
	_, why, p := workToTheEnd(t, m, append(replies, aboutPoint(map[string]string{"requirement": "A1, A2"}), aboutPoint(map[string]string{"mistake": "x"}), says("Done."), says("Done."), says("Done."))...)
	heard := ""
	for _, message := range p.last.Messages {
		heard += message.Content + "\n"
	}
	if tries := m.readTries(m.readSpec().ID); len(tries) != 2 || !strings.Contains(heard, "A1 already ran on these files") {
		t.Fatalf("%q, %+v\n%s", why, tries, heard)
	}
}

// An advisor's test may be what Main tried for a requirement: it runs as
// theirs. Main may not send it again.
func TestAnAdvisorsTestMayBeWhatMainTried(t *testing.T) {
	m, _, replies := advisedWork(t, "TEST: git grep --no-index -q marhaba a.txt")
	workToTheEnd(t, m, append(replies, says("Done."), says("Done."), says("Done."))...)
	plan, now := m.readSpec(), m.project.Workspace(context.Background())
	const command = "git grep --no-index -q corr a.txt"
	if err := m.recordTry(plan.ID, breakTry{What: "x", For: "R1", Command: command, Workspace: now, Held: true}); err != nil {
		t.Fatal(err)
	}
	if against, refused := m.triedFor(plan, breakTry{For: "A1", Workspace: now}, command); against != "A1" || refused != "" {
		t.Errorf("%q, %q", against, refused)
	}
	if _, refused := m.triedFor(plan, breakTry{For: "", Workspace: now}, command); refused == "" {
		t.Error("Main may repeat a try")
	}
}

// After a repair the advisors read what it changed, and nothing else: their
// earlier tests run again as they are, and what was settled stays settled.
func TestARepairIsReadAlone(t *testing.T) {
	m, root := workerModel(t, strings.Replace(oneNote, "git hash-object a.txt", "git grep --no-index -q corrected a.txt", 1))
	m.project.ApproveCommand, m.mustTry = approveAll, true
	m.judgeModels = []string{"advisor"}
	m.reviewTools, _ = agent.NewToolRegistry(m.project.Tools()...)
	var said []string
	m.notify = func(text string) { said = append(said, text) }
	plan := m.readSpec()
	m.rememberFilesAtStart(t.Context(), plan, plan.Tasks[0])
	putFile(t, root, "a.txt", "corrected\n")
	if passed, out, err := m.checkTask(t.Context(), plan, plan.Tasks[0], "mrcode"); err != nil || !passed {
		t.Fatalf("%s %v", out, err)
	}
	first := says("OPEN: R1 The word is there.\nTEST: git grep --no-index -q corr a.txt\nOPEN: It is signed.\nTEST: git grep --no-index -q signed a.txt")
	write := callsFor("write_file", map[string]string{"path": "a.txt", "content": "corrected and signed\n"})
	closed, why, p := workToTheEnd(t, m, reads("a.txt"), first, aboutPoint(map[string]string{"requirement": "A1, A2"}), write, says("Repaired."), reads("a.txt"), says("NOTHING OPEN"), says("It is finished."))
	if !closed {
		t.Fatalf("%q after %d replies\n%s", why, p.i, strings.Join(said, "\n"))
	}
	whole, repair := 0, 0
	for _, line := range said {
		whole += strings.Count(line, "read the finished work as a whole")
		repair += strings.Count(line, "read what the repair changed")
	}
	if whole != 1 || repair != 1 {
		t.Errorf("read whole %d times, the repair %d times\n%s", whole, repair, strings.Join(said, "\n"))
	}
	points := m.advisorPoints(plan.ID, m.project.Workspace(t.Context()))
	if len(points) != 2 {
		t.Fatalf("their earlier tests are gone: %+v", points)
	}
	files := map[string]string{"a.txt": "other"}
	if _, ask := m.readBefore(plan.ID, files); !strings.Contains(ask, "Files changed since you read it: a.txt") || !strings.Contains(ask, "It is signed.") {
		t.Errorf("asked: %s", ask)
	}
	if before, _ := m.readBefore("another plan", files); before != "" {
		t.Error("another plan's reading was used")
	}
}

// A corrected study or design is read for what changed, like a plan.
func TestACorrectedPieceIsReadForWhatChanged(t *testing.T) {
	m, _ := workerModel(t, "")
	if got := m.approvedBefore("study"); got != "" {
		t.Fatalf("a first study has one before it: %q", got)
	}
	for name, text := range map[string]string{"study.before.md": "old study", "design.md": "old design"} {
		if err := writeState(m.beginPath(name), []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}
	if m.approvedBefore("design") != "old design" || m.approvedBefore("study") != "" {
		t.Error("the study of closed work was taken for this one's")
	}
	if got := onlyChanged("study", "a\nb", "a\nc"); !strings.Contains(got, "approved this study before") || !strings.Contains(got, "Taken out:\nb\nPut in:\nc") {
		t.Error(got)
	}
}

// The finished work is read three times at most; what a later repair changed
// is said to be unread, and what they said before stays.
func TestTheReadingOfTheFinishedWorkEnds(t *testing.T) {
	m, root := workerModel(t, workerBlueprint)
	plan := m.readSpec()
	asked := 0
	ctx := context.WithValue(context.Background(), wholeReviewKey{}, func(context.Context, string, string) agent.Reading {
		asked++
		return agent.Reading{Said: fmt.Sprintf("one: reading %d", asked), Read: 1}
	})
	note := ""
	for i := range 4 {
		writeTree(t, root, map[string]string{"a.txt": fmt.Sprintf("repair %d\n", i)})
		note = m.closing(ctx, plan)
		if unread := strings.Contains(note, "did not read the last repair"); unread != (i == 3) {
			t.Fatalf("round %d says unread: %t\n%s", i+1, unread, note)
		}
	}
	if asked != 3 || !strings.Contains(note, "reading 1") || !strings.Contains(note, "reading 3") {
		t.Fatalf("asked %d\n%s", asked, note)
	}
}

// Main argues with an advisor's test three times at most: then it stands.
func TestAnObjectionEnds(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	plan := m.readSpec()
	now := m.project.Workspace(context.Background())
	point := advisorPoint{ID: "A1", Text: "It is signed.", Test: "false", Author: "one"}
	if err := m.keepAnswer(plan.ID, now, "A1", pointAnswer{Test: "false", Rounds: roundsMost}); err != nil {
		t.Fatal(err)
	}
	asked := 0
	ctx := context.WithValue(context.Background(), authorKey{}, func(context.Context, string, string) agent.Reading {
		asked++
		return agent.Reading{Said: "KEEP: it is right.", Read: 1}
	})
	if got, err := m.objectTo(ctx, plan, point, "No."); err != nil || !got.IsError || asked != 0 || !strings.Contains(got.Content, "rounds about the test for A1 are over") {
		t.Fatalf("%+v %v, asked %d", got, err, asked)
	}
	if err := m.keepAnswer(plan.ID, now, "A1", pointAnswer{Test: "false"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.objectTo(ctx, plan, point, "No."); err != nil || asked != 1 || readAnswers(m.reviewPath(plan.ID, now) + ".answers")["A1"].Rounds != 1 {
		t.Fatalf("%v, asked %d", err, asked)
	}
}
