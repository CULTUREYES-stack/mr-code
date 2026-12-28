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

// The words an advisor puts before its command are not run, and what went
// wrong and who has it now is said.
func TestAReturnedTestIsRunWhole(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a sh script")
	}
	m, said, replies := advisedWork(t, "TEST: git grep \"corrected a.txt")
	closed, why, _ := workToTheEnd(t, m, append(replies, reads("a.txt"),
		says("TEST: run from the project root\n\n```bash\nset -euo pipefail\ncat a.txt |\n  grep -q corrected\n```\n\nWhy: the quotes were not closed."), says("It is finished."))...)
	all := strings.Join(*said, "\n")
	if !closed || !strings.Contains(all, "A1 returned to the advisor (advisor): the shell cannot read it") || !strings.Contains(all, "and it has a new test") {
		t.Fatalf("closed %t, %q\n%s", closed, why, all)
	}
}

// A test that cannot be used after it went back is the owner's to settle, who
// sees the test itself. With nobody there the plan stays open.
func TestAnUnusableTestIsTheOwnersToSettle(t *testing.T) {
	back := [][]provider.Event{reads("a.txt"), says("TEST: git grep 'still corrected a.txt")}
	done := says("It is finished.")
	for name, c := range map[string]struct {
		answers []string
		replies [][]provider.Event
		closed  bool
		why     string
	}{
		"ask again":           {[]string{"Ask the advisor again"}, [][]provider.Event{reads("a.txt"), says("TEST: git grep --no-index -q corr a.txt"), done}, true, ""},
		"their word":          {[]string{"Look for corr only."}, [][]provider.Event{reads("a.txt"), says("TEST: git grep --no-index -q corr a.txt"), done}, true, ""},
		"decide":              {[]string{"Close it without a test, I decide"}, [][]provider.Event{tryCall("Wrong word.", "git grep --no-index -q corr a.txt"), done}, true, ""},
		"leave":               {[]string{"Leave the plan open"}, [][]provider.Event{done, done, done}, false, "their test cannot be used"},
		"closed the question": {[]string{""}, [][]provider.Event{done, done, done}, false, "their test cannot be used"},
		"nobody":              {nil, [][]provider.Event{done, done, done}, false, "their test cannot be used"},
	} {
		t.Run(name, func(t *testing.T) {
			m, _, replies := advisedWork(t, "TEST: git grep 'corrected a.txt")
			var asked []string
			planID := m.readSpec().ID
			m.project.AskOwner = func(_ context.Context, question string, options []string) (string, error) {
				asked = append(asked, question)
				return c.answers[len(asked)-1], nil
			}
			if m.headless = c.answers == nil; m.headless {
				m.permissionMode = "trusted"
			}
			closed, why, p := workToTheEnd(t, m, append(append(replies, back...), c.replies...)...)
			if closed != c.closed || !strings.Contains(why, c.why) || len(asked) != len(c.answers) {
				t.Fatalf("closed %t, %q after %d replies, asked %d", closed, why, p.i, len(asked))
			}
			if len(asked) > 0 && !strings.Contains(asked[0], "Their test: git grep 'still corrected a.txt") {
				t.Errorf("the owner did not see their test: %s", asked[0])
			}
			if name == "decide" {
				kept, _ := os.ReadFile(m.reviewPath(planID, m.project.Workspace(context.Background())) + ".answers")
				if !strings.Contains(string(kept), "closed by the owner without a test") {
					t.Errorf("their decision is not kept: %s", kept)
				}
			}
		})
	}
}

// Main's own command never stands in for an advisor's test: under its number
// it is refused, and one that holds beside it does not close the plan.
func TestMainHasNoTestInTheirPlace(t *testing.T) {
	m, _, replies := advisedWork(t, "TEST: git grep 'corrected a.txt")
	m.headless, m.permissionMode = true, "trusted"
	rewrite := []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "r", Name: tryTool, Arguments: []byte(`{"mistake":"x","requirement":"A1","command":"git grep --no-index -q corr a.txt"}`)}}}}
	closed, why, p := workToTheEnd(t, m, append(replies, reads("a.txt"), says("KEEP"), rewrite, tryCall("Wrong word.", "git grep --no-index -q corr a.txt"), says("Done."), says("Done."), says("Done."))...)
	if closed || !strings.Contains(why, "A1") {
		t.Fatalf("closed %t, %q", closed, why)
	}
	heard := ""
	for _, message := range p.last.Messages {
		heard += message.Content + "\n"
	}
	if !strings.Contains(heard, "A1 is advisor's test, and only they change it. Nothing was run.") {
		t.Error("the rewrite was not refused by name")
	}
	for _, try := range m.readTries(m.readSpec().ID) {
		if try.For == "A1" {
			t.Errorf("something was recorded as their test: %+v", try)
		}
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
		m.clearBegin()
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
			mains, advisor := 0, []string{}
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
				return saysText("Done.")
			})
			m.baseURL, m.modelName, m.judgeModels = server, "local", []string{"advisor"}
			if err := m.saveProvider(); err != nil {
				t.Fatal(err)
			}
			out := runProgram(t, root, server, nil, "--trusted", "-c", "run", "go on")
			if out.code != c.code || !strings.Contains(out.stderr, c.said) || len(advisor) != 4 || !strings.Contains(advisor[3], "Mr. Code could not use this test: the shell cannot read it") {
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

// A test that already ran on these files is not sent back to its author for
// that, and one that Main or another advisor also tried still runs.
func TestATestThatRanStaysWhereItIs(t *testing.T) {
	m, said, replies := advisedWork(t, "TEST: git grep --no-index -q marhaba a.txt\nOPEN: again.\nTEST: git grep --no-index -q marhaba a.txt")
	again := []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "r", Name: tryTool, Arguments: []byte(`{"mistake":"x","requirement":"A1"}`)}}}}
	_, why, p := workToTheEnd(t, m, append(replies, again, says("Done."), says("Done."), says("Done."))...)
	if all := strings.Join(*said, "\n"); strings.Contains(all, "returned") || p.i != 6 || len(m.readTries(m.readSpec().ID)) != 2 {
		t.Fatalf("%q after %d replies, %+v\n%s", why, p.i, m.readTries(m.readSpec().ID), all)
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
	if against, refused := m.triedFor(plan, "A1", command, now); against != "A1" || refused != "" {
		t.Errorf("%q, %q", against, refused)
	}
	if _, refused := m.triedFor(plan, "", command, now); refused == "" {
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
	closed, why, p := workToTheEnd(t, m, reads("a.txt"), first, write, says("Repaired."), reads("a.txt"), says("NOTHING OPEN"), says("It is finished."))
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
	if got, _, err := m.objectTo(ctx, plan, point, "No.", nil); err != nil || !got.IsError || asked != 0 || !strings.Contains(got.Content, "it stands") {
		t.Fatalf("%+v %v, asked %d", got, err, asked)
	}
	if err := m.keepAnswer(plan.ID, now, "A1", pointAnswer{Test: "false"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.objectTo(ctx, plan, point, "No.", nil); err != nil || asked != 1 || readAnswers(m.reviewPath(plan.ID, now) + ".answers")["A1"].Rounds != 1 {
		t.Fatalf("%v, asked %d", err, asked)
	}
}
