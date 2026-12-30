package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

const oneNote = "- [ ] **1** Fix content\n  touches a.txt\n  scope: a.txt says corrected\n  check: git hash-object a.txt"

func tryCall(mistake, command string) []provider.Event {
	args, _ := json.Marshal(map[string]string{"mistake": mistake, "command": command})
	return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "try", Name: tryTool, Arguments: args}}}}
}

func says(text string) []provider.Event { return []provider.Event{{TextDelta: text}} }

func reads(path string) []provider.Event {
	args, _ := json.Marshal(map[string]string{"path": path})
	return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "read", Name: "read_file", Arguments: args}}}}
}

// workToTheEnd runs the plan's work with the tools it really has, and says
// whether the plan was closed as proven.
func workToTheEnd(t *testing.T, m *model, replies ...[]provider.Event) (closed bool, why string, p *scriptProvider) {
	t.Helper()
	registry, err := agent.NewToolRegistry(m.workToolset()...)
	if err != nil {
		t.Fatal(err)
	}
	p = &scriptProvider{responses: replies}
	work := agent.Agent{Provider: p, Model: "main", Tools: registry}
	j, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	m.drivePlan(&work, j.Spec)
	turn, err := m.runOrchestra(context.Background(), &work, nil, "finish the job", func(agent.JudgeEvent) {})
	m.finishPlan(context.Background(), j, &turn, &err)
	if err != nil {
		why = err.Error()
	}
	return j.board.Closed, why, p
}

func noteDone(t *testing.T) (*model, string, *[]string) {
	m, root := workerModel(t, oneNote)
	m.project.ApproveCommand = approveAll
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("corrected\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var said []string
	m.notify = func(text string) { said = append(said, text) }
	if passed, out, err := m.checkTask(context.Background(), m.readSpec(), m.readSpec().Tasks[0], "mrcode"); err != nil || !passed {
		t.Fatalf("%s %v", out, err)
	}
	return m, root, &said
}

// Passing checks do not close a plan: someone tries to break the work first,
// and a try that breaks it, or changes it, keeps it open.
func TestAPlanClosesOnlyAfterTriesThatHeld(t *testing.T) {
	report := says("It is finished.")
	for name, c := range map[string]struct {
		replies [][]provider.Event
		closed  bool
		why     string
	}{
		"held":              {[][]provider.Event{tryCall("The word is missing.", "git grep --no-index -q corrected a.txt"), report}, true, ""},
		"reminded, then":    {[][]provider.Event{report, tryCall("The word is missing.", "git grep --no-index -q corrected a.txt"), report}, true, ""},
		"never tried":       {[][]provider.Event{report, report, report}, false, "nobody has tried to break it"},
		"it broke":          {[][]provider.Event{tryCall("It is not in Arabic.", "git grep --no-index -q marhaba a.txt"), report, report, report}, false, "It is not in Arabic."},
		"mended command":    {[][]provider.Event{tryCall("Wrong word.", "git grep --no-index -q x a.txt"), tryCall("Wrong word.", "git grep --no-index -q corr a.txt"), report}, true, ""},
		"no report":         {[][]provider.Event{tryCall("The word is missing.", "git grep --no-index -q corrected a.txt")}, false, "nobody has looked at the finished work yet. /work goes on from there"},
		"command not there": {[][]provider.Event{tryCall("Anything.", "no-such-program-here"), report, report, report}, false, "nobody has tried to break it"},
	} {
		t.Run(name, func(t *testing.T) {
			m, _, said := noteDone(t)
			closed, why, p := workToTheEnd(t, m, c.replies...)
			if closed != c.closed || !strings.Contains(why, c.why) || p.i != len(c.replies) {
				t.Fatalf("closed %t, %q after %d of %d replies\n%s", closed, why, p.i, len(c.replies), strings.Join(*said, "\n"))
			}
			if c.closed && !slices.ContainsFunc(*said, func(s string) bool {
				return strings.HasPrefix(s, "Tried to break it: ") && strings.Contains(s, " It held")
			}) {
				t.Errorf("the owner does not see what was tried: %q", *said)
			}
		})
	}
}

func TestATryThatChangesTheProjectIsNotAProof(t *testing.T) {
	m, _, _ := noteDone(t)
	if closed, _, _ := workToTheEnd(t, m, tryCall("Anything.", "echo broken > a.txt"), says("Done."), says("Done."), says("Done.")); closed {
		t.Fatal("a plan was closed on files a try had changed")
	}
}

// A try that leaves a file behind is told which one, Main can put the project
// back with undo off too, and the tries go on to the end.
func TestWhatATryLeftBehindCanBePutBack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the commands are sh")
	}
	again := tryCall("It is empty.", "grep -q . a.txt")
	for name, c := range map[string]struct {
		leaves, clean string
		changed       string
		closed        bool
		left          []string
	}{
		"a new file":         {"echo x > exp.txt; grep -q . a.txt", "rm exp.txt", "exp.txt", true, []string{"a.txt"}},
		"changes more files": {"echo x > exp.txt; grep -q . a.txt", "rm exp.txt; echo y > other.txt", "exp.txt", false, []string{"a.txt", "other.txt"}},
		"a changed file":     {"echo x >> a.txt; grep -q . a.txt", "cp kept.txt a.txt", "a.txt", true, []string{"a.txt"}},
		"a deleted file":     {"rm a.txt", "cp kept.txt a.txt", "a.txt", true, []string{"a.txt"}},
	} {
		t.Run(name, func(t *testing.T) {
			m, root, _ := noteDone(t)
			m.project.StateDir = ""
			// Copied back, since each system's shell writes its own line ends,
			// from the project, since the sandbox hides other folders.
			if err := os.WriteFile(filepath.Join(root, "kept.txt"), []byte("corrected\n"), 0600); err != nil {
				t.Fatal(err)
			}
			closed, why, p := workToTheEnd(t, m, tryCall("It is empty.", c.leaves), again, tryCall("It is empty.", c.clean), again, says("It is finished."), says("Done."), says("Done."), says("Done."))
			if closed != c.closed {
				t.Fatalf("closed=%v: %s", closed, why)
			}
			var heard strings.Builder
			for _, message := range p.last.Messages {
				heard.WriteString(message.Content + "\n")
			}
			if !strings.Contains(heard.String(), c.changed+". "+putBack) {
				t.Fatalf("not told how to go on:\n%s", heard.String())
			}
			for _, file := range c.left {
				if _, err := os.Stat(filepath.Join(root, file)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// asksAfter runs something before one of the replies.
type asksAfter struct {
	*scriptProvider
	at  int
	run func()
}

func (p *asksAfter) Stream(ctx context.Context, r provider.Request) (provider.Stream, error) {
	if p.i == p.at {
		p.run()
	}
	return p.scriptProvider.Stream(ctx, r)
}

// A file changed by someone else while the report is written: tried again on
// the new files, the final proof runs again too, and the plan closes.
func TestAFileChangedDuringTheReportIsProvenAgain(t *testing.T) {
	m, root, _ := noteDone(t)
	held, report := tryCall("The word is missing.", "git grep --no-index -q corrected a.txt"), says("It is finished.")
	registry, err := agent.NewToolRegistry(m.workToolset()...)
	if err != nil {
		t.Fatal(err)
	}
	p := &asksAfter{&scriptProvider{responses: [][]provider.Event{held, report, held, report, report, report}}, 1, func() { putFile(t, root, "a.txt", "corrected by another\n") }}
	work := agent.Agent{Provider: p, Model: "main", Tools: registry}
	j, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	m.drivePlan(&work, j.Spec)
	turn, err := m.runOrchestra(context.Background(), &work, nil, "finish the job", func(agent.JudgeEvent) {})
	m.finishPlan(context.Background(), j, &turn, &err)
	if !j.board.Closed {
		t.Fatalf("it stayed open after %d replies: %v", p.i, err)
	}
}

// An advisor that paused, said nothing, failed or opened no file has not read
// the finished work: with none that did, the plan stays open and says why.
func TestThePlanStaysOpenUntilAnAdvisorReadIt(t *testing.T) {
	held := tryCall("The word is missing.", "git grep --no-index -q corrected a.txt")
	m, _, said := noteDone(t)
	m.judgeModels = []string{"advisor"}
	m.reviewTools, _ = agent.NewToolRegistry(m.project.Tools()...)
	closed, why, _ := workToTheEnd(t, m, says("All good, nothing to add."))
	if closed || !strings.Contains(why, "not every advisor read the finished work: advisor (") || !strings.Contains(strings.Join(*said, "\n"), "was not read by advisor") {
		t.Fatalf("closed %t, %q, said %q", closed, why, *said)
	}
	closed, why, p := workToTheEnd(t, m, reads("a.txt"), says("The word is there.\nNOTHING OPEN"), held, says("It is finished."))
	if !closed || p.i != 4 {
		t.Fatalf("closed %t, %q after %d replies", closed, why, p.i)
	}
	// With no advisors set, the choice is the owner's and nothing waits.
	m, _, _ = noteDone(t)
	if closed, why, _ := workToTheEnd(t, m, held, says("It is finished.")); !closed {
		t.Fatal(why)
	}
}

// One advisor who fails costs only its own reading: what the others said of the
// same files is kept, also when the owner replaces the one who failed.
func TestOnlyTheMissingAdvisorIsAskedAgain(t *testing.T) {
	m, _, _ := noteDone(t)
	m.judgeModels = []string{"good", "slow"}
	var asked []string
	slow := true
	ctx := context.WithValue(t.Context(), wholeReviewKey{}, func(ctx context.Context, _, _ string) agent.Reading {
		ids, _ := ctx.Value(missingKey{}).([]string)
		asked = append(asked, strings.Join(ids, "+"))
		reading := agent.Reading{By: map[string]string{}}
		for _, id := range ids {
			if id == "slow" && slow {
				reading.Unread = append(reading.Unread, "slow (no answer)")
				continue
			}
			reading.By[id] = id + ": read by " + id
			reading.Said += reading.By[id] + "\n"
			reading.Read++
		}
		return reading
	})
	plan := m.readSpec()
	if note := m.closing(ctx, plan); note != "" {
		t.Fatalf("closed without one of them:\n%s", note)
	}
	m.judgeModels = []string{"good", "other"}
	if note := m.closing(ctx, plan); !strings.Contains(note, "read by good") || !strings.Contains(note, "read by other") {
		t.Fatalf("a reading is lost:\n%s", note)
	}
	m.judgeModels = []string{"good"}
	if note := m.closing(ctx, plan); !strings.Contains(note, "read by good") {
		t.Fatalf("a reading is lost:\n%s", note)
	}
	if got := strings.Join(asked, " | "); got != "good+slow | other" {
		t.Fatalf("asked %q", got)
	}
	m.judgeModels, slow = []string{"good", "slow"}, false
	if note := m.closing(ctx, plan); !strings.Contains(note, "read by slow") || asked[len(asked)-1] != "slow" {
		t.Fatalf("asked %q:\n%s", asked, note)
	}
}

// The owner's card says when their advisors could not read what is on it, and
// a reading that did not happen is asked for again.
func TestTheCardSaysWhoDidNotReadIt(t *testing.T) {
	m, _ := workerModel(t, fullPlan(oneNote))
	if err := m.closePlan("test"); err != nil {
		t.Fatal(err)
	}
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.setProjectKind("data", "owner", "")
	chose(t, m, fullPlanKind)
	asked, reading := 0, agent.Reading{Said: "advisor could not answer: Paused", Unread: []string{"advisor (Paused: the same thing came back 3 times)"}}
	ctx := context.WithValue(context.Background(), wholeReviewKey{}, func(context.Context, string, string) agent.Reading { asked++; return reading })
	args, _ := json.Marshal(map[string]string{"plan": sampleDraft, "straight": "a small change"})
	propose := func() {
		if got, err := m.proposePlanTool(func(int) {}).Call(ctx, args); err != nil || got.IsError {
			t.Fatalf("%+v %v", got, err)
		}
	}
	read := func() {
		if _, err := readBeside(t, m, m.proposePlanTool(func(int) {}), ctx, args); err != nil {
			t.Fatal(err)
		}
	}
	read()
	propose()
	card, waiting := m.waitingDraft()
	if view := strings.Join(m.specCardView(card, 96), "\n"); !waiting || !strings.Contains(view, "Not read by") || !strings.Contains(view, "advisor") || strings.Contains(view, "Paused") || !strings.Contains(card.Unread, "Paused: the same thing") {
		t.Fatalf("waiting %t\n%s", waiting, view)
	}
	reading = agent.Reading{Said: "task 1 is too big", Read: 1}
	read()
	// Nothing to correct: the same plan goes on without being written again.
	was := string(card.blueprint)
	args, _ = json.Marshal(map[string]any{"as_read": true, "straight": "a small change"})
	propose()
	if card, _ = m.waitingDraft(); asked != 2 || card.Unread != "" || strings.TrimSpace(string(card.blueprint)) != strings.TrimSpace(was) {
		t.Fatalf("asked %d times, card says %q:\n%s", asked, card.Unread, card.blueprint)
	}
}

// A run nobody watches is held to the same: with its checks green and no try
// made, the plan stays open and the run says so.
func TestAnUnwatchedRunIsHeldToTheSame(t *testing.T) {
	ownSettings(t)
	_, root := projectWithPlan(t, "- [ ] **1** Make a file\n  touches: a.txt\n  scope: one file\n  check: git hash-object a.txt\n")
	run := func(after ...frame) runResult {
		return runProgram(t, root, localModel(t, func(n int, _ string) []frame {
			switch n {
			case 1:
				return callsTool("s", "start_work", frame{})
			case 2:
				return callsTool("w", "write_file", frame{"path": "a.txt", "content": "made"})
			case 4:
				if len(after) > 0 {
					return callsTool("t", tryTool, after[0])
				}
			}
			return saysText("Done.")
		}), nil, "--trusted", "-c", "run", "go on")
	}
	if out := run(); out.code != 5 || !strings.Contains(out.stderr, "nobody has tried to break it. running it again with -c") {
		t.Fatalf("closed with no try: %+v", out)
	}
	if out := run(frame{"mistake": "The file is empty.", "command": "git grep --no-index -q . a.txt"}); out.code != 0 || !strings.Contains(out.stderr, "closed") {
		t.Fatalf("a try that held did not close it: %+v", out)
	}
}

// Work nobody watches may find the plan wrong: the change waits for the
// owner's yes, and nothing of it is built.
func TestAPlanChangedInAnUnwatchedRunWaits(t *testing.T) {
	ownSettings(t)
	m, root := projectWithPlan(t, fullPlan("- [ ] **1** Make a file\n  touches: a.txt\n  scope: one file\n  check: git hash-object a.txt\n"))
	was := m.readSpec().ID
	heard := false
	out := runProgram(t, root, localModel(t, func(n int, sent string) []frame {
		switch n {
		case 1:
			return callsTool("s", "start_work", frame{})
		case 2:
			// One accepted condition is gone: the model hears it, no card waits.
			return callsTool("l", "propose_plan", frame{"plan": "## Requirements\n- **R1** A file is there.\n  - **C7** WHEN the work ends THEN a.txt exists because: you asked for it proof: 1\n\n## Design\nOne file.\n\n## Tasks\n- [ ] **1** Make a file\n  touches: a.txt\n  scope: one file\n  serves: R1\n  check: git --version\n", "why": "Less."})
		case 3:
			heard = strings.Contains(sent, "it drops C1")
			return callsTool("p", "propose_plan", frame{"plan": "## Requirements\n- **R1** A file is there.\n  - **C1** WHEN the work ends THEN a.txt exists because: you asked for it proof: 1\n\n## Design\nOne file, nothing else changes.\n\n## Not in this plan\nAnything else.\n\n## Tasks\n- [ ] **1** Make a file\n  touches: a.txt\n  scope: one file\n  serves: R1\n  check: git --version\n", "why": "The check could not pass."})
		}
		return saysText("NEEDS_OWNER: the check changed.")
	}), nil, "--trusted", "-c", "run", "go on")
	if !heard {
		t.Fatal("the model was not told that a condition was lost")
	}
	drafts, _ := filepath.Glob(filepath.Join(m.stateDir, "*.draft.md"))
	if out.code == 0 || out.timedOut || len(drafts) != 1 || m.readSpec().ID != was || !strings.Contains(m.readSpec().Tasks[0].Check, "hash-object") {
		t.Fatalf("drafts=%d check=%q %+v", len(drafts), m.readSpec().Tasks[0].Check, out)
	}
	if out.code != 4 || !strings.Contains(out.stderr, "waits for your approval") {
		t.Fatalf("not told that it waits for the owner: %+v", out)
	}
}

// The same at the end of the work, where a try left a file behind and the plan
// that mends it is sent: whoever runs it hears that it waits, however the
// model ends its reply.
func TestAMendingPlanAtTheEndWaitsForTheOwner(t *testing.T) {
	for _, last := range []string{"The mending plan waits for you.", "NEEDS_OWNER: a plan that mends it."} {
		ownSettings(t)
		_, root := projectWithPlan(t, "- [ ] **1** Make a file\n  touches: a.txt\n  scope: one file\n  check: git hash-object a.txt\n")
		out := runProgram(t, root, localModel(t, func(n int, _ string) []frame {
			switch n {
			case 1:
				return callsTool("s", "start_work", frame{})
			case 2:
				return callsTool("w", "write_file", frame{"path": "a.txt", "content": "made"})
			case 4:
				return callsTool("t", tryTool, frame{"mistake": "It is empty.", "command": "echo x > exp.txt; git grep --no-index -q . a.txt"})
			case 5:
				return callsTool("p", "propose_plan", frame{"plan": "## Requirements\n- **R1** A file is there.\n  - **C1** WHEN the work ends THEN a.txt exists because: you asked for it proof: 1\n\n## Design\nOne file, nothing else changes.\n\n## Not in this plan\nAnything else.\n\n## Tasks\n- [ ] **1** Make a file\n  touches: a.txt\n  scope: one file\n  serves: R1\n  check: git hash-object a.txt\n- [ ] **2** Take the stray file away\n  touches: exp.txt\n  scope: one file\n  serves: R1\n  check: test ! -e exp.txt\n", "why": "A stray file is left."})
			case 3:
				return saysText("Done.")
			}
			return saysText(last)
		}), nil, "--trusted", "-c", "run", "go on")
		if out.code != 4 || !strings.Contains(out.stderr, "a revised plan waits for your approval") {
			t.Fatalf("%q: %+v", last, out)
		}
	}
}

// A try for one requirement does not close a plan that promised more, and a
// task's own check is no try. One run of the whole work answers for all.
func TestEveryRequirementIsTried(t *testing.T) {
	m, _, _ := noteDone(t)
	plan := strings.Replace(fullPlan(oneNote), "\n## Design", "\n- **R2** It never says hello.\n  - WHEN it is read THEN hello is not there.\n\n## Design", 1)
	plan = strings.Replace(plan, "serves: R1", "serves: R1, R2", 1)
	if err := os.WriteFile(filepath.Join(m.stateDir, "blueprint.md"), []byte(plan), 0600); err != nil {
		t.Fatal(err)
	}
	m.sessionPlan = m.readSpec().ID
	if passed, out, err := m.checkTask(context.Background(), m.readSpec(), m.readSpec().Tasks[0], "mrcode"); err != nil || !passed {
		t.Fatalf("%s %v", out, err)
	}
	try := func(requirement, command string) []provider.Event {
		args, _ := json.Marshal(map[string]string{"mistake": "Something about " + requirement + command, "requirement": requirement, "command": command})
		return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "try", Name: tryTool, Arguments: args}}}}
	}
	first := try("R1", "git grep --no-index -q corrected a.txt")
	closed, why, _ := workToTheEnd(t, m, first, try("R2", "git grep --no-index -q corrected a.txt"), try("R2", "git hash-object a.txt"), try("R9", "git grep --no-index -q . a.txt"), says("Done."), says("Done."), says("Done."), says("Done."))
	if closed || !strings.Contains(why, "nobody has tried to break R2") {
		t.Fatalf("closed %t, %q", closed, why)
	}
	if closed, why, _ := workToTheEnd(t, m, try("r2", "git grep --no-index -q -v hello a.txt"), says("Done.")); !closed {
		t.Fatal(why)
	}
}

// An advisor's test runs when Main sends it. Main can object: its author keeps,
// rewrites or withdraws it, and what came back is Main's to move on.
func TestAnAdvisorsTestIsNotMainsToChange(t *testing.T) {
	send := func(more ...string) []provider.Event {
		args := map[string]string{"requirement": "A1"}
		for i := 0; i < len(more); i += 2 {
			args[more[i]] = more[i+1]
		}
		return callsFor(tryTool, args)
	}
	run, object, soft := send(), send("objection", "Nobody asked for Arabic."), "git grep --no-index -q corr a.txt"
	broken, done := "git grep --no-index -q marhaba a.txt", says("It is finished.")
	for name, c := range map[string]struct {
		test    string
		replies [][]provider.Event
		closed  bool
		why     string
	}{
		"it holds":                        {"git grep --no-index -q corrected a.txt", [][]provider.Event{run, done}, true, ""},
		"it holds, and nobody sent it":    {"git grep --no-index -q corrected a.txt", [][]provider.Event{done, done, done}, false, "The word may be missing."},
		"Main sends a softer one":         {broken, [][]provider.Event{run, send("command", soft), done, done, done}, false, "The word may be missing."},
		"Main runs it again":              {broken, [][]provider.Event{run, run, done, done, done}, false, "The word may be missing."},
		"its author keeps it":             {broken, [][]provider.Event{run, object, reads("a.txt"), says("KEEP: they did."), object, done, done, done}, false, "The word may be missing."},
		"its author rewrites it":          {broken, [][]provider.Event{run, object, reads("a.txt"), says("TEST: " + soft), run, done}, true, ""},
		"rewritten, and nobody sent it":   {broken, [][]provider.Event{run, object, reads("a.txt"), says("TEST: " + soft), done, done, done}, false, "The word may be missing."},
		"rewritten, and Main leaves it":   {broken, [][]provider.Event{run, object, reads("a.txt"), says("TEST: " + soft), send("leave", "It is right."), done, done, done}, false, "The word may be missing."},
		"rewritten, and Main has his own": {broken, [][]provider.Event{run, object, reads("a.txt"), says("TEST: git grep --no-index -q corrected a.txt"), send("command", soft), done, done, done}, false, "The word may be missing."},
		"its author withdraws it":         {broken, [][]provider.Event{run, object, reads("a.txt"), says("WITHDRAWN: right as it is."), tryCall("Wrong word.", soft), done}, true, ""},
		"its answer had no colon":         {broken, [][]provider.Event{run, object, reads("a.txt"), says("TESTset -e"), says("TEST: " + soft), run, done}, true, ""},
		"its answer had no command":       {broken, [][]provider.Event{run, object, reads("a.txt"), says("TEST:\n\nThe objection is right.\n\nWhy: x"), says("WITHDRAWN: right as it is."), tryCall("Wrong word.", soft), done}, true, ""},
		"never readable, asked once more": {broken, [][]provider.Event{run, object, reads("a.txt"), says("TESTset -e"), says("TESTset -e"), send("objection", "Arabic is not in the plan."), reads("a.txt"), says("TEST: " + soft), run, done}, true, ""},
		"its author opens no file":        {broken, [][]provider.Event{run, object, says("WITHDRAWN"), says("WITHDRAWN"), done, done, done}, false, "The word may be missing."},
		"it cannot run, then it can":      {"no-such-program-here", [][]provider.Event{run, object, reads("a.txt"), says("TEST: " + soft), run, done}, true, ""},
		"it cannot run, and Main has one": {"no-such-program-here", [][]provider.Event{run, send("command", soft), done}, true, ""},
		"it still cannot run":             {"no-such-program-here", [][]provider.Event{run, object, reads("a.txt"), says("TEST: no-such-program-either"), run, done, done, done}, false, "their test cannot be used: it did not run to its end"},
		"it looks at nothing":             {"git --version", [][]provider.Event{run, done, done, done}, false, "it also passes in an empty folder"},
	} {
		t.Run(name, func(t *testing.T) {
			m, _, _ := noteDone(t)
			m.judgeModels = []string{"advisor"}
			m.reviewTools, _ = agent.NewToolRegistry(m.project.Tools()...)
			reading := [][]provider.Event{reads("a.txt"), says("The word is there."), says("- **OPEN:** The word may be missing.\n  TEST: `" + c.test + "`\nSuggestion: a title.")}
			closed, why, p := workToTheEnd(t, m, append(reading, c.replies...)...)
			if closed != c.closed || !strings.Contains(why, c.why) {
				heard := ""
				for _, message := range p.last.Messages {
					heard += message.Role + ": " + clipRunes(message.Content, 300) + "\n"
				}
				t.Fatalf("closed %t, %q after %d replies\n%s", closed, why, p.i, heard)
			}
		})
	}
}

// A reading of the finished work names every requirement and tests it.
func TestAReadingWithoutTestsIsSentBack(t *testing.T) {
	for reply, want := range map[string]string{
		"All good.": "R1, R2",
		"OPEN: R1 may fail twice.\nTEST: go test ./...":                        "R2",
		"OPEN: R1 and R2 may fail twice.":                                      "TEST:",
		"m: OPEN: R1, R2 may fail twice.\n\n**TEST:** `go test ./...`":         "",
		"1. OPEN: R1 may fail.\n   TEST: a\n2. OPEN: R2 may fail.\n   TEST: b": "",
	} {
		err := lacksTests(reply, []string{"R1", "R2"})
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: %v, want %q", reply, err, want)
		}
	}
}

// Until the last look is done, no screen says proven, and each requirement
// says what shows it is true and what is missing.
func TestNothingReadsAsProvenBeforeTheLastLook(t *testing.T) {
	ownSettings(t)
	m, root := projectWithPlan(t, "# One\n\n## Requirements\n- **R1** The word is there.\n  - WHEN it ends THEN a.txt says corrected\n\n## Design\nOne file.\n\n## Tasks\n- [ ] **1** Fix it\n  serves: R1\n  touches: a.txt\n  scope: one file\n  check: git grep --no-index -q corrected a.txt\n")
	m.mustTry = true
	m.project.ApproveCommand = approveAll
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("corrected\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, plan := context.Background(), m.readSpec()
	if passed, out, err := m.checkTask(ctx, plan, plan.Tasks[0], "mrcode"); err != nil || !passed {
		t.Fatal(out, err)
	}
	if out, err := m.finalProof(ctx, plan); err != nil {
		t.Fatal(out, err)
	}
	board, err := m.evaluateSpec(ctx, plan)
	if err != nil || board.Pending || board.Proven != 0 || board.Summary() != "1/1 built · last look next" || !strings.Contains(board.Details, "never seen to fail without the work · not tried yet") {
		t.Fatalf("%v %q\n%s", err, board.Summary(), board.Details)
	}
	result, err := m.tryToBreakTool().Call(ctx, json.RawMessage(`{"mistake":"Another word.","requirement":"R1","command":"git grep --no-index -q corr a.txt"}`))
	if err != nil || result.IsError {
		t.Fatal(result.Content, err)
	}
	board, _ = m.evaluateSpec(ctx, plan)
	if board.Proven != 1 || !strings.Contains(board.Details, "held: Another word.") {
		t.Fatalf("%q\n%s", board.Summary(), board.Details)
	}
}

// What he said he did not know, on the card, is asked for again at the end, of
// Main and of the advisors; a try with a part missing hears which.
func TestWhatWasNotKnownIsAskedForAtTheEnd(t *testing.T) {
	m, _ := workerModel(t, workerBlueprint)
	if err := m.closePlan("test"); err != nil {
		t.Fatal(err)
	}
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.setProjectKind("data", "owner", "")
	chose(t, m, fullPlanKind)
	got := callTool(t, m.proposePlanTool(func(int) {}), map[string]any{"plan": sampleDraft, "straight": "a small change", "unknown": []string{"who reads the file"}, "can_undo": true, "undo": "git"})
	card, waiting := m.waitingDraft()
	if got.IsError || !waiting {
		t.Fatalf("%+v", got)
	}
	if err := m.approveSpec(card.blueprint); err != nil {
		t.Fatal(err)
	}
	asked := ""
	ctx := context.WithValue(t.Context(), wholeReviewKey{}, func(_ context.Context, _, body string) agent.Reading {
		asked = body
		return agent.Reading{Said: "Fine.", Read: 1}
	})
	for who, words := range map[string]string{"Main": m.closing(ctx, m.readSpec()), "the advisors": asked} {
		if !strings.Contains(words, "- who reads the file") {
			t.Errorf("%s: not asked for:\n%s", who, words)
		}
	}
	for missing, args := range map[string]map[string]string{
		"Missing: command.":             {"mistake": "It is empty."},
		"Missing: mistake.":             {"command": "test -s a.txt"},
		"Missing: mistake and command.": {},
	} {
		if got := callTool(t, m.tryToBreakTool(), args); !strings.Contains(got.Content, missing) {
			t.Errorf("%v: %s", args, got.Content)
		}
	}
}

// A fault in the code found at the end is a repair: shown by a try, mended in
// its task, proven again, with the plan as the owner approved it. With nothing
// shown to be broken, no file changes.
func TestABreakIsRepairedWithoutAPlan(t *testing.T) {
	write := callsFor("write_file", map[string]string{"path": "a.txt", "content": "corrected and signed\n"})
	signed := tryCall("It is not signed.", "git grep --no-index -q signed a.txt")
	for shown, first := range map[bool][]provider.Event{true: signed, false: reads("a.txt")} {
		m, root := workerModel(t, strings.Replace(oneNote, "git hash-object a.txt", "git grep --no-index -q corrected a.txt", 1))
		m.project.ApproveCommand = approveAll
		var said []string
		m.notify = func(text string) { said = append(said, text) }
		open := m.readSpec()
		plan := open.ID
		m.rememberFilesAtStart(t.Context(), open, open.Tasks[0])
		putFile(t, root, "a.txt", "corrected\n")
		if passed, out, err := m.checkTask(t.Context(), open, open.Tasks[0], "mrcode"); err != nil || !passed {
			t.Fatalf("%s %v", out, err)
		}
		closed, why, p := workToTheEnd(t, m, first, write, says("Repaired."), signed, says("It is finished."), says("Done."), says("Done."), says("Done."))
		data, _ := os.ReadFile(filepath.Join(root, "a.txt"))
		if strings.Contains(string(data), "signed") != shown || closed != shown {
			t.Errorf("shown %t: closed %t, %q, file %q\n%s", shown, closed, why, data, strings.Join(said, "\n"))
		}
		if m.readSpec().ID != plan && !closed || m.draftWaits() {
			t.Errorf("shown %t: the plan was changed", shown)
		}
		heard := ""
		for _, message := range p.last.Messages {
			heard += message.Content
		}
		if !shown && !strings.Contains(heard, "The code is wrong: show it with") {
			t.Errorf("not told the way:\n%s", heard)
		}
	}
}

// Once every check passed, a command still runs: to read, or to keep the app
// open for the owner. One that spoils a file is caught by the checks.
func TestCommandsRunOnFinishedWork(t *testing.T) {
	for command, kept := range map[string]bool{"cat a.txt": true, "echo spoiled > a.txt": false} {
		ran := filepath.ToSlash(filepath.Join(t.TempDir(), "ran"))
		m, root := workerModel(t, strings.Replace(oneNote, "git hash-object a.txt", "git grep --no-index -q corrected a.txt", 1))
		m.project.ApproveCommand = approveAll
		open := m.readSpec()
		m.rememberFilesAtStart(t.Context(), open, open.Tasks[0])
		putFile(t, root, "a.txt", "corrected\n")
		if passed, out, err := m.checkTask(t.Context(), open, open.Tasks[0], "mrcode"); err != nil || !passed {
			t.Fatalf("%s %v", out, err)
		}
		closed, why, _ := workToTheEnd(t, m, tryCall("It is empty.", "test -s a.txt"), callsFor("run_command", map[string]string{"command": command + " && echo yes > '" + ran + "'"}), says("It is finished."), says("Done."), says("Done."), says("Done."))
		if _, err := os.Stat(ran); err != nil || closed != kept {
			t.Errorf("%s: %v, closed %t, %q", command, err, closed, why)
		}
	}
}

// A try whose own script was wrong is settled by the corrected one Main names,
// whatever words it ran under before. One that still breaks settles nothing.
func TestACorrectedTrySettlesTheWrongOne(t *testing.T) {
	m, _, said := noteDone(t)
	m.mustTry = true
	plan := m.readSpec()
	if out, err := m.finalProof(t.Context(), plan); err != nil {
		t.Fatal(out, err)
	}
	run := func(mistake, command, replaces string) string {
		t.Helper()
		raw, _ := json.Marshal(map[string]string{"mistake": mistake, "command": command, "replaces": replaces})
		got, err := m.tryToBreakTool().Call(t.Context(), raw)
		if err != nil {
			t.Fatal(err)
		}
		return got.Content
	}
	gap := func() string {
		gap, _ := m.reviewEvidence(plan, m.project.Workspace(t.Context()))
		return gap
	}
	right := "git grep --no-index -q corrected a.txt && test -s a.txt"
	run("The whole note, read too early.", "git grep --no-index -q never-there a.txt", "")
	run("The whole note, read in time.", right, "")
	if !strings.Contains(gap(), "read too early") {
		t.Fatalf("the one that broke is forgotten: %q", gap())
	}
	if got := run("", right, "Another note"); !strings.Contains(got, "read too early") || gap() == "" {
		t.Errorf("a try nobody made is replaced: %s", got)
	}
	if run("", "git grep --no-index -q not-there-either a.txt", "The whole note"); !strings.Contains(gap(), "read too early") {
		t.Errorf("one that breaks settled it: %q", gap())
	}
	if got := run("", right, "the whole note"); gap() != "" || !strings.Contains(strings.Join(*said, "\n"), "held with another command") {
		t.Errorf("not settled, or not told: %q\n%s", gap(), got)
	}
}

func callsFor(name string, args any) []provider.Event {
	data, _ := json.Marshal(args)
	return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: name, Name: name, Arguments: data}}}}
}

// After a repair Mr. Code runs the earlier tries himself: what still works
// counts, and what the repair broke is shown to Main.
func TestARepairIsJudgedByWhatTheWorkDoes(t *testing.T) {
	m, root, _ := noteDone(t)
	m.mustTry = true
	plan := m.readSpec()
	for what, command := range map[string]string{"It says corrected.": "git grep --no-index -q corrected a.txt", "It has a line.": "git grep --no-index -q . a.txt"} {
		if got, _, err := m.tryCommand(t.Context(), plan, breakTry{What: what}, command, nil); err != nil || !strings.Contains(got.Content, "It held") {
			t.Fatalf("%+v %v", got, err)
		}
	}
	if again := m.tryAgain(t.Context(), plan); again != "" {
		t.Fatalf("run again on the same files: %s", again)
	}
	for text, broke := range map[string]bool{"corrected, in other words\n": false, "wrong\n": true} {
		putFile(t, root, "a.txt", text)
		again := m.tryAgain(t.Context(), plan)
		if strings.Count(again, "\n- ") != 2 || strings.Contains(again, "It broke.") != broke {
			t.Errorf("%q: %s", text, again)
		}
		if gap, _ := m.reviewEvidence(plan, m.project.Workspace(t.Context())); (gap != "") != broke {
			t.Errorf("%q leaves %q", text, gap)
		}
	}
}

// One run of the whole work, with the advisors' tests in the same go, answers
// for every requirement, and says all that broke.
func TestOneRunTriesTheWholeWork(t *testing.T) {
	for name, points := range map[string]string{"alone": "", "with the advisors' tests": "A1, A2"} {
		t.Run(name, func(t *testing.T) {
			m, _, _ := noteDone(t)
			plan := strings.Replace(fullPlan(oneNote), "\n## Design", "\n- **R2** It never says hello.\n  - WHEN it is read THEN hello is not there.\n\n## Design", 1)
			plan = strings.Replace(plan, "serves: R1", "serves: R1, R2", 1)
			if err := os.WriteFile(filepath.Join(m.stateDir, "blueprint.md"), []byte(plan), 0600); err != nil {
				t.Fatal(err)
			}
			m.sessionPlan = m.readSpec().ID
			if passed, out, err := m.checkTask(t.Context(), m.readSpec(), m.readSpec().Tasks[0], "mrcode"); err != nil || !passed {
				t.Fatalf("%s %v", out, err)
			}
			now := m.project.Workspace(t.Context())
			if points != "" {
				review := "OPEN: R1 the word is there.\nTEST: git grep --no-index -q corrected a.txt\nOPEN: R2 no hello.\nTEST: git grep --no-index -q marhaba a.txt\n"
				if err := writeState(m.reviewPath(m.readSpec().ID, now), []byte(review), false); err != nil {
					t.Fatal(err)
				}
			}
			args, _ := json.Marshal(map[string]string{"mistake": "The note end to end.", "command": "git grep --no-index -c corr a.txt", "points": points})
			whole := []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "try", Name: tryTool, Arguments: args}}}}
			closed, why, p := workToTheEnd(t, m, whole, says("Done."), says("Done."), says("Done."))
			if closed != (points == "") {
				t.Fatalf("closed %t: %s", closed, why)
			}
			if points == "" {
				return
			}
			var heard strings.Builder
			for _, message := range p.last.Messages {
				heard.WriteString(message.Content + "\n")
			}
			for _, want := range []string{"It held", "A1: ", "A2: ", "It broke"} {
				if !strings.Contains(heard.String(), want) {
					t.Fatalf("%q is missing:\n%s", want, heard.String())
				}
			}
			_, details := m.reviewEvidence(m.readSpec(), now)
			if !strings.Contains(details, "The whole work · held: The note end to end.") || strings.Contains(details, "not tried yet") {
				t.Fatal(details)
			}
		})
	}
}

// A try that broke is never quietly replaced by a softer one: the owner, the
// board and the report hear of both.
func TestABrokenTryIsNotQuietlyReplaced(t *testing.T) {
	m, root, _ := noteDone(t)
	m.mustTry = true
	plan, said := m.readSpec(), ""
	m.notify = func(text string) { said += text + "\n" }
	try := breakTry{What: "A private word ships."}
	if got, _, err := m.tryCommand(t.Context(), plan, try, "git grep --no-index -q never-there a.txt", nil); err != nil || !strings.Contains(got.Content, "It broke") {
		t.Fatalf("%+v %v", got, err)
	}
	got, _, err := m.tryCommand(t.Context(), plan, try, "git grep --no-index -q corrected a.txt", nil)
	_, details := m.reviewEvidence(plan, m.project.Workspace(t.Context()))
	for who, heard := range map[string]string{"Main": got.Content, "the owner": said, "the board": details} {
		if err != nil || !strings.Contains(heard, "held with another command") || !strings.Contains(heard, "never-there") {
			t.Errorf("%s: %v\n%s", who, err, heard)
		}
	}
	// A change to any file does not hide it; the same command holding does.
	putFile(t, root, "a.txt", "corrected again\n")
	if got, _, err := m.tryCommand(t.Context(), plan, try, "git grep --no-index -q again a.txt", nil); err != nil || !strings.Contains(got.Content, "this one broke before") {
		t.Errorf("%+v %v", got, err)
	}
	putFile(t, root, "a.txt", "corrected, never-there\n")
	if got, _, err := m.tryCommand(t.Context(), plan, try, "git grep --no-index -q never-there a.txt", nil); err != nil || strings.Contains(got.Content, "broke before") {
		t.Errorf("%+v %v", got, err)
	}
}

// What a fix leaves as it is, is asked for in the last run and shown on the
// board, tried or not.
func TestWhatStaysIsTriedAtTheEnd(t *testing.T) {
	m, _ := projectWithPlan(t, "# Tuesday is missing\n\n## Findings\n- The list skips Tuesday: `days.go` holds six names.\n\n## Located\n- `days.go:4` the list itself.\n\n## Stays as it is\n- The order of the days, which `main.go` reads.\n\n## Tasks\n- [ ] **1** put Tuesday back\n  needs: \u2014\n  touches: days.go\n  scope: line 4\n  check: git grep --no-index -q Tuesday days.go\n")
	putFile(t, m.root, "days.go", "Tuesday\n")
	plan, now := m.readSpec(), m.project.Workspace(t.Context())
	if note := m.closing(t.Context(), plan); !strings.Contains(note, "still working as before: The order of the days") {
		t.Fatalf("Main is not told what must stay:\n%s", note)
	}
	if _, details := m.reviewEvidence(plan, now); !strings.Contains(details, "Stays 1 The order of the days") || !strings.Contains(details, "not tried yet") {
		t.Fatalf("before a run: %s", details)
	}
	if err := writeState(m.triesPath(plan.ID), []byte(`[{"What":"All of it.","Command":"x","Workspace":"`+now+`","Held":true}]`), false); err != nil {
		t.Fatal(err)
	}
	if _, details := m.reviewEvidence(plan, now); strings.Contains(details, "not tried yet") || !strings.Contains(details, "Stays 1") {
		t.Fatalf("after it: %s", details)
	}
}
