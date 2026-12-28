package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func beginTool(t *testing.T, m *model, name string) func(args any) (string, bool) {
	t.Helper()
	return func(args any) (string, bool) {
		for _, tool := range m.proposeBeginTools(nil, func(string) {}) {
			if tool.Spec().Name == name {
				got := callTool(t, tool, args)
				return got.Content, got.IsError
			}
		}
		t.Fatal("no tool " + name)
		return "", false
	}
}

const localeTask = "- [ ] **1** Change the default language\n      needs: —\n      touches: locale.json\n      scope: Arabic by default\n      check: git grep --no-index -q ar locale.json"

// The same request in two projects needs two studies: nothing reads the file
// of a preview, and three programs read the file of a service. A run without a
// screen is held to the same as one with the owner there.
func TestTheSameRequestIsStudiedByWhatTheProjectShows(t *testing.T) {
	brief := `## Study
- **What you want:** Arabic by default; every other language stays.
- **What it is made of:** one file.
- **What matters most:** that the file is really the one read.
- **How it was looked into:** read ` + "`locale.json`" + `.
- **What was found:** the default is en.
- **What it is for:** its own words, in ` + "`locale.json`" + `.
- **How it is today:** en, in ` + "`locale.json`" + `.
- **What follows:** go on.
- **Still open for you:** None.

`
	plan := strings.Replace(fullPlan(localeTask), shortStudyText, brief, 1)
	for _, tc := range []struct {
		name, kind string
		tree       map[string]string
		can        bool
		needs      []string
	}{
		{"a preview", "app", map[string]string{"locale.json": "{\"default\":\"en\"}\n", "index.html": "<h1>Hello</h1>\n"}, true, nil},
		{"a shared service", "service", map[string]string{
			"locale.json": "{\"default\":\"en\"}\n", "api/users.py": "open('locale.json')\n", "jobs/mail.py": "open('locale.json')\n", "bill/print.py": "open('locale.json')\n",
		}, false, []string{"Who uses it", "If it goes wrong", "Who calls it", "When a part fails"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			said := map[bool]string{}
			for _, headless := range []bool{false, true} {
				m, root := workerModel(t, "")
				writeTree(t, root, tc.tree)
				m.headless = headless
				m.setProjectKind(tc.kind, "owner", "")
				if err := m.saveSession(nil); err != nil {
					t.Fatal(err)
				}
				args := map[string]any{"plan": plan, "straight": "one edit", "unknown": []string{}, "can_undo": tc.can, "undo": "edit it back; mails already sent stay sent"}
				got := callTool(t, m.proposePlanTool(func(int) {}), args)
				if got.IsError != (len(tc.needs) > 0) {
					t.Fatalf("headless %t: %s", headless, got.Content)
				}
				for _, need := range tc.needs {
					if !strings.Contains(got.Content, need) {
						t.Fatalf("the study is not asked for %q: %s", need, got.Content)
					}
				}
				said[headless] = got.Content
				answer, _ := beginTool(t, m, "judge_change")(map[string]any{"files": []string{"locale.json"}, "unknown": []string{}, "can_undo": tc.can, "undo": "edit it back; mails already sent stay sent"})
				for _, need := range append([]string{"How it is today"}, tc.needs...) {
					if !strings.Contains(answer, "**"+need+":**") {
						t.Fatalf("judge_change does not say the study must find out %q: %s", need, answer)
					}
				}
				if len(tc.needs) == 0 && strings.Contains(answer, "Similar products") {
					t.Fatalf("a small edit is sent on a long study: %s", answer)
				}
			}
			if len(tc.needs) > 0 && said[false] != said[true] {
				t.Fatalf("not held to the same without a screen:\n%s\n%s", said[false], said[true])
			}
		})
	}
}

// An approved study that rests on nobody using a file is open again once the
// files show who does; the corrected one carries the plan, and it ends there.
func TestAStudyOpensAgainWhenItsFactIsWrong(t *testing.T) {
	for _, skips := range []bool{false, true} {
		m, root := workerModel(t, "")
		m.width, m.height = 100, 60
		m.setProjectKind("service", "owner", "")
		if err := m.saveSession(nil); err != nil {
			t.Fatal(err)
		}
		writeTree(t, root, map[string]string{"locale.json": "{\"default\":\"en\"}\n"})
		judge, study := beginTool(t, m, "judge_change"), beginTool(t, m, "propose_study")
		facts := map[string]any{"files": []string{"locale.json"}, "unknown": []string{}, "can_undo": true, "undo": "edit it back"}
		full := strings.Replace(sampleStudy, "## What follows", "- **What it is for:** the languages, `locale.json`.\n- **How it is today:** en, `locale.json`.\n## What follows", 1)
		approve := func(text string) {
			t.Helper()
			if got, bad := study(map[string]string{"text": text}); bad {
				t.Fatal(got)
			}
			card, _ := m.waitingBegin()
			m.specCard, m.draftReady = &card, true
			m.approveBegin(true)
			if m.beginText("study.md") == "" {
				t.Fatal("the study was not approved")
			}
		}
		if got, bad := judge(facts); bad {
			t.Fatal(got)
		}
		approve(full)
		writeTree(t, root, map[string]string{"api/users.py": "open('locale.json')\n"})
		// Judging again after the approval never moves what it rests on.
		if got, bad := judge(facts); bad {
			t.Fatal(got)
		}
		args := map[string]any{"plan": strings.Replace(fullPlan(localeTask), "\n\n## Design", "\n  - **C2** WHEN api/users.py reads it THEN it gets what it gets today. because: `api/users.py` uses it. proof: 1\n\n## Design", 1), "unknown": []string{}, "can_undo": true, "undo": "edit it back"}
		plan := m.proposePlanTool(func(int) {})
		got := callTool(t, plan, args)
		if !got.IsError || !strings.Contains(got.Content, "open again") || !strings.Contains(got.Content, "api/users.py") || !strings.Contains(got.Content, "**Who uses it:**") {
			t.Fatalf("a wrong fact passed: %+v", got)
		}
		if m.beginStage() != "study" || !strings.Contains(m.beginRule()+m.beginNote(), "api/users.py") {
			t.Fatalf("stage %q; the turn does not say why:\n%s", m.beginStage(), m.beginNote())
		}
		if m.beginText("study.md") != "" {
			t.Fatal("the study still stands")
		}
		if got := callTool(t, plan, args); !got.IsError {
			t.Fatal("the same plan passed the second time")
		}
		if skips {
			if err := m.skipBegin("the owner said so"); err != nil || strings.Contains(m.beginNote(), "open again") {
				t.Fatalf("skipped, and still said to be open: %v", err)
			}
		} else {
			if got, bad := judge(facts); bad {
				t.Fatal(got)
			}
			if got, bad := study(map[string]string{"text": full}); !bad || !strings.Contains(got, "Who uses it") {
				t.Fatalf("the corrected study may leave out who uses it: %s", got)
			}
			whole := strings.Replace(full, "- **How it is today:**", "- **Who uses it:** `api/users.py` keeps its en.\n- **How it is today:**", 1)
			if got, bad := study(map[string]string{"text": whole}); !bad || !strings.Contains(got, "nothing was tried") {
				t.Fatalf("what others use was not tried: %s", got)
			}
			if got, bad := beginTool(t, m, tryInCopy)(map[string]any{"command": "git grep --no-index -n en locale.json", "seconds": 30}); bad {
				t.Fatal(got)
			}
			if got, bad := study(map[string]string{"text": whole}); !bad || !strings.Contains(got, "names no command you ran") {
				t.Fatalf("the study does not say what showed it: %s", got)
			}
			approve(strings.Replace(whole, "en, `locale.json`", "en, `git grep --no-index -n en locale.json`", 1))
		}
		if got := callTool(t, plan, args); got.IsError {
			t.Fatalf("skipped %t: the plan is held for nothing: %s", skips, got.Content)
		}
	}
}

// A trial runs in a copy: the project stays as it is, a failure is a finding,
// it ends when its time is up, the owner's rules decide, and both cards show
// what was tried.
func TestATrialRunsInACopy(t *testing.T) {
	m, root := workerModel(t, "")
	m.setProjectKind("data", "owner", "")
	if err := m.saveSession(nil); err != nil {
		t.Fatal(err)
	}
	writeTree(t, root, map[string]string{"a.txt": "one\n"})
	asked, allow := "", true
	m.project.ApproveCommand = func(_ context.Context, _, detail string) (bool, error) {
		asked = detail
		return allow, nil
	}
	judge, try := beginTool(t, m, "judge_change"), beginTool(t, m, tryInCopy)
	facts := map[string]any{"files": []string{"a.txt"}, "unknown": []string{}, "can_undo": true, "undo": "edit it back"}
	if got, bad := judge(facts); bad {
		t.Fatal(got)
	}
	got, bad := try(map[string]any{"command": "git hash-object missing.txt", "seconds": 30})
	if bad || !strings.Contains(got, "now thrown away: exit ") || strings.Contains(got, "exit 0") {
		t.Fatal(got)
	}
	if !strings.Contains(asked, "In a copy of the project that is thrown away, for at most 30s") || !strings.HasSuffix(asked, "Command: git hash-object missing.txt") {
		t.Fatalf("the owner is not told where it runs: %s", asked)
	}
	if got, bad = try(map[string]any{"command": "echo two > a.txt", "seconds": 30}); bad || !strings.Contains(got, "exit 0") || strings.Contains(got, "project itself changed") {
		t.Fatal(got)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(data) != "one\n" {
		t.Fatalf("the trial changed the project: %q", data)
	}
	if got, _ = try(map[string]any{"command": "sleep 30", "seconds": 1}); !strings.Contains(got, "stopped after its 1 seconds") {
		t.Fatal(got)
	}
	// A command that names the project's own folder can still reach it; then
	// it is told, never hidden.
	if got, _ = try(map[string]any{"command": "echo three > '" + filepath.Join(root, "a.txt") + "'", "seconds": 30}); !strings.Contains(got, "project itself changed meanwhile: a.txt") {
		t.Fatal(got)
	}
	allow = false
	if got, bad = try(map[string]any{"command": "echo no", "seconds": 5}); !bad {
		t.Fatalf("ran without the owner's yes: %s", got)
	}
	if got, bad := judge(facts); bad {
		t.Fatal(got)
	}
	args := map[string]any{"plan": strings.ReplaceAll(fullPlan(localeTask), "locale.json", "a.txt"), "straight": "one edit", "unknown": []string{}, "can_undo": true, "undo": "edit it back"}
	if got := callTool(t, m.proposePlanTool(func(int) {}), args); got.IsError {
		t.Fatal(got.Content)
	}
	card, _ := m.waitingPlan()
	m.specCard, m.draftReady, m.height = &card, true, 0
	_, ask := m.remoteScreen()
	view := strings.Join(strings.Fields(strings.Join(m.specCardView(card, 160), " ")), " ")
	// What he tried is his own evidence: kept with the change, not on the card.
	if kept := m.beginText("size"); !strings.Contains(kept, "echo two > a.txt") || strings.Contains(view, "echo two") {
		t.Fatalf("what was tried is lost, or on the card: %q", kept)
	}
	for _, want := range []string{"short study", "The place is known"} {
		if want != "short study" && (ask == nil || !strings.Contains(strings.ToLower(ask.Text), strings.ToLower(want))) {
			t.Fatalf("the phone's card lacks %q: %+v", want, ask)
		}
		if !strings.Contains(strings.ToLower(view), strings.ToLower(want)) {
			t.Fatalf("the card lacks %q:\n%s", want, view)
		}
	}
}

// How the study is made follows what Main has shown and takes.
func TestTheStudyFitsTheModel(t *testing.T) {
	m, root := workerModel(t, "")
	writeTree(t, root, map[string]string{"a.txt": "one\n"})
	m.setProjectKind("app", "owner", "")
	m.modelName = "blind"
	m.modelCatalog = nil
	m.teamPlaces = map[string]backupModel{"blind": {Inputs: []string{"text"}}}
	facts := map[string]any{"files": []string{"a.txt"}, "unknown": []string{}, "can_undo": true, "undo": "edit it back"}
	if got, bad := beginTool(t, m, "judge_change")(facts); bad || !strings.Contains(got, "You take no pictures") {
		t.Fatal(got)
	}
	m.teamPlaces["blind"] = backupModel{Inputs: []string{"text", "image"}}
	if got, _ := beginTool(t, m, "judge_change")(facts); strings.Contains(got, "You take no pictures") {
		t.Fatal(got)
	}
}

// A part written in bold alone is read, and one kind of None counts.
func TestAStudyLineInBoldIsRead(t *testing.T) {
	names := beginParts["study"].sections
	if got := strings.TrimSpace(studyParts("**What you want:** a clock\n- more of it", names)["What you want"]); got != "a clock\n- more of it" {
		t.Errorf("%q", got)
	}
}

// Other products are looked at for something new, not for a change to what is
// there, and the owner is told what this change skips, not what others do.
func TestTheStudyAsksOnlyWhatThisChangeNeeds(t *testing.T) {
	names := func(judged changeSize) string { return needsText(studyNeeds(judged, "app")) }
	if edit := names(changeSize{Study: true, Changes: true}); strings.Contains(edit, "Similar products") || !strings.Contains(edit, "The people and their pains") {
		t.Fatal(edit)
	}
	if made := names(changeSize{Study: true, Makes: true}); !strings.Contains(made, "Similar products") {
		t.Fatal(made)
	}
	if said := notLookedInto(changeSize{Study: true, Changes: true}, "data"); strings.Contains(said, "people") || !strings.Contains(said, "The data itself") {
		t.Fatal(said)
	}
}

// Beside an open plan only what is new to it is studied: something unknown, or
// not to be undone.
func TestARevisedPlanIsStudiedOnlyForWhatIsNew(t *testing.T) {
	m, _ := workerModel(t, oneNote)
	for _, c := range []struct {
		judged changeSize
		held   bool
	}{{changeSize{Study: true, Changes: true}, false}, {changeSize{Study: true, Unknown: true}, true}, {changeSize{Study: true, Lasting: true}, true}} {
		if why, err := m.studyHolds("# X\n", c.judged); err != nil || (why != "") != c.held {
			t.Errorf("%+v: %q %v", c.judged, why, err)
		}
	}
}

// A design and its study are set beside each other, both ways, and it is told.
func TestADesignIsSetBesideItsStudy(t *testing.T) {
	study := "# X\n## What was found\n- **Who calls it:** the shop, `shop.go`\n- **Versions today:** None, plain text\n"
	if said := apartFromStudy(study, "- **D1** one table, from Who calls it. instead of: two."); said != "" {
		t.Fatal(said)
	}
	said := apartFromStudy(study, "- **D1** one table, it is simpler. instead of: two.")
	if !strings.Contains(said, "Who calls it") || !strings.Contains(said, "D1 names no finding") || strings.Contains(said, "Versions") {
		t.Fatal(said)
	}
}

// Nobody asked the owner what Mr. Code did not know, so their own plan is not
// called large for it.
func TestTheOwnersOwnPlanIsJudgedByFacts(t *testing.T) {
	m, _ := workerModel(t, oneNote)
	judged := m.judgeChange(t.Context(), []string{"a.txt"}, saidOfChange{owner: true})
	if card := judged.card(); strings.Contains(card, "did not say") {
		t.Fatal(card)
	}
}

// A model with no reported limit keeps the room it showed.
func TestAModelWithNoLimitKeepsTheRoomItShowed(t *testing.T) {
	m := testModel()
	registry, _ := agent.NewToolRegistry()
	small := orchestraScript(func(request provider.Request) (provider.Stream, error) {
		size := 0
		for _, message := range request.Messages {
			size += len(message.Content)
		}
		if size > 60000 {
			return nil, errors.New("maximum context length exceeded")
		}
		return &scriptStream{events: []provider.Event{{TextDelta: "Done."}}}, nil
	})
	var long []provider.Message
	for range 60 {
		long = append(long, provider.Message{Role: "user", Content: strings.Repeat("word ", 1000)}, provider.Message{Role: "assistant", Content: "Yes."})
	}
	work := agent.Agent{Provider: small, Model: "no-limit-told", Tools: registry, ContextBytes: m.contextBytes("no-limit-told")}
	if _, err := work.RunTurn(t.Context(), long, "Go on."); err != nil {
		t.Fatal(err)
	}
	if room := m.contextBytes("no-limit-told"); room >= roomFor(0) {
		t.Fatalf("the room it showed is forgotten: %d", room)
	}
}

// One record of what he really ran answers whether he saw it: in a copy or
// here, before the change is judged or after, in this chat, until the work is
// closed. The study names it; what never ran does not count.
func TestTheStudyNamesACommandThatRan(t *testing.T) {
	facts := map[string]any{"files": []string{"a.txt"}, "unknown": []string{"how it is read"}, "can_undo": true, "undo": "edit it back"}
	const copied, here = "git hash-object a.txt && echo one", "git grep --no-index -n one a.txt"
	for name, coder := range map[string]string{"alone": "", "with a Coder": "coder"} {
		m, root := workerModel(t, "")
		m.setProjectKind("data", "owner", "")
		if err := m.saveSession(nil); err != nil {
			t.Fatal(err)
		}
		writeTree(t, root, map[string]string{"a.txt": "one\n"})
		m.project.ApproveCommand = approveAll
		lacks := func(line string) string {
			judged, _ := m.judgedChange()
			judged.Changes, judged.Unknown = true, true
			text := strings.Replace(sampleStudy, "## What follows", "- **What it is for:** its notes, `a.txt`.\n- **What was not known:** it is read whole.\n- **How it is today:** "+line+"\n## What follows", 1)
			if err := studyFault(text, studyNeeds(judged, ""), m.ran()); err != nil {
				return err.Error()
			}
			return ""
		}
		if got := lacks("one, `" + here + "`."); !strings.Contains(got, "nothing was tried") {
			t.Fatalf("%s: a command that never ran passed: %q", name, got)
		}
		if got, bad := beginTool(t, m, tryInCopy)(map[string]any{"command": copied, "seconds": 30}); bad {
			t.Fatal(got)
		}
		registry, err := agent.NewToolRegistry(m.project.Tools()...)
		if err != nil {
			t.Fatal(err)
		}
		m.modelName, m.coderModel = "main", coder
		m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
		script := &scriptProvider{responses: [][]provider.Event{callsFor("run_command", map[string]string{"command": here}), says("Seen.")}}
		work := agent.Agent{Model: "main", Tools: registry, Provider: script}
		if _, err := m.runOrchestra(t.Context(), &work, nil, "look", nil); err != nil {
			t.Fatal(err)
		}
		if ran := m.ran(); len(ran) != 2 || !ran[0].InCopy || ran[1].InCopy || ran[1].Ended != "exit 0" {
			t.Fatalf("%s: the record: %+v", name, ran)
		}
		if _, judged := m.judgedChange(); judged {
			t.Fatalf("%s: what ran was taken for a judgement", name)
		}
		if got, bad := beginTool(t, m, "judge_change")(facts); bad {
			t.Fatal(got)
		}
		for line, passes := range map[string]bool{
			"one, `" + here + "`.":                        true,
			"one, `" + copied + "`.":                      true,
			"one, `git hash-object a.txt` in a copy.":     true,
			"one, `git grep --no-index`.":                 true,
			"None: it needs the owner's own machine.":     true,
			"one, `a.txt`.":                               false,
			"one, `git`.":                                 false,
			"one, `go test ./...`.":                       false,
			"one, `git hash-object a.txt && rm b.txt`.":   false,
			"one: git hash-object a.txt, in plain words.": false,
		} {
			got := lacks(line)
			if (got == "") != passes || !passes && (!strings.Contains(got, "names no command you ran") || !strings.Contains(got, "`"+here+"`")) {
				t.Errorf("%s: %s: %q", name, line, got)
			}
		}
		chat := m.sessionPath
		if m.sessionPath = "another"; len(m.ran()) != 0 {
			t.Errorf("%s: another chat's commands count", name)
		}
		m.sessionPath = chat
		if m.clearBegin(); len(m.ran()) != 0 {
			t.Errorf("%s: closed work's commands count", name)
		}
	}
}

// Every requirement stands on the owner's exact words, from this chat, from
// what they approved or from a file they gave. What the plan quotes nowhere
// comes back once, and Main decides.
func TestThePlanStandsOnTheOwnersWords(t *testing.T) {
	m, root := workerModel(t, "")
	writeTree(t, root, map[string]string{"notes.txt": "Each day has its colour.\n"})
	spoken := &ownerSpoke{}
	spoken.add("Hi. Print the days of the week, \"Monday\" first. Never show the private list, whatever folder it is in; see a.txt for the names.")
	spoken.add("ok go")
	spoken.add("曜日を印刷してください。非公開の一覧は絶対に表示しないでください。")
	ctx := context.WithValue(t.Context(), ownerSpokeKey{}, spoken)
	plan := func(asked ...string) string {
		out := "# Days\n\n## Requirements\n"
		for i, a := range asked {
			out += fmt.Sprintf("- **R%d** it is so%s\n  - **C%d** WHEN x THEN y because: z proof: 1\n", i+1, a, i+1)
		}
		return out
	}
	const days, list, names, print, hidden = ` asked: "Print the days of the week, "Monday" first"`, "\n  asked: “never show the private list, whatever folder it is in”", "\n  - asked: \"see a.txt for the names\"", ` asked: "曜日を印刷"`, ` asked: "非公開の一覧は絶対に表示しないでください"`
	for name, c := range map[string]struct {
		body, says string
	}{
		"whole":          {plan(days, list, names, print, hidden), ""},
		"from a file":    {plan(days, list, names, print, hidden, ` asked: "each day has its colour" — notes.txt:1`), ""},
		"no words":       {plan(days, "", list, names, print, hidden), "no owner's words under R2"},
		"other words":    {plan(days, ` asked: "never show the private list outside the client folder"`, list, names, print, hidden), "the owner did not write this: R2"},
		"not in a file":  {plan(days, list, names, print, hidden, ` asked: "each day has a sound" — notes.txt`), "the owner did not write this: R6"},
		"a point left":   {plan(days, names, print, hidden), "Never show the private list, whatever folder it is in"},
		"an end cut off": {plan(days, ` asked: "never show the private list"`, names, print, hidden), "Never show the private list, whatever folder it is in"},
		"left out, said": {plan(days, names, print, hidden) + "### Not in this plan\n- \"Never show the private list, whatever folder it is in\": there is none yet.\n", ""},
	} {
		_ = os.Remove(m.advisedPath())
		got := m.askedFault(ctx, c.body, "")
		if (got == "") != (c.says == "") || !strings.Contains(got, c.says) {
			t.Errorf("%s: %q", name, got)
		}
		if strings.Contains(got, "ok go") {
			t.Errorf("%s: a yes is taken for a wish: %q", name, got)
		}
	}
	left := plan(days, names, print, hidden)
	_ = os.Remove(m.advisedPath())
	if m.askedFault(ctx, left, "") == "" || m.askedFault(ctx, left, "") != "" {
		t.Error("what is quoted nowhere comes back once")
	}
	if !strings.Contains(unplacedWords(ctx, left), "private list") {
		t.Error("the advisors are not told what the plan left out")
	}
	// With advisors it goes with their reading, not as a step of its own.
	_ = os.Remove(m.advisedPath())
	if got := m.askedFault(context.WithValue(ctx, wholeReviewKey{}, true), left, ""); got != "" {
		t.Errorf("a step of its own beside the advisors: %q", got)
	}
	// A plan approved before keeps its requirements as they are; a new one is held.
	open := plan("", "")
	if got := m.askedFault(ctx, open, open); got != "" {
		t.Errorf("an approved requirement is asked for its words: %q", got)
	}
	if got := m.askedFault(ctx, plan("", "", ""), open); !strings.Contains(got, "under R3") {
		t.Errorf("a new requirement in an open plan is not held: %q", got)
	}
	if got := m.askedFault(ctx, plan("", "", ` asked: "it is so"`), open); got != "" {
		t.Errorf("in the work the approved plan's own words are not taken: %q", got)
	}
	if b := spec.ReadBlueprint(plan(days, list, names)); b.Requirements[0].Text != "it is so" || b.Requirements[1].Text != "it is so" || len(b.Requirements[2].Criteria) != 1 || b.Requirements[2].Asked == "" {
		t.Errorf("the card would show the quote as the requirement: %+v", b.Requirements)
	}
}
