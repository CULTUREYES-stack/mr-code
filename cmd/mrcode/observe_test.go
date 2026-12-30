package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

func needsShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
}

// needsPython lets a computer without python3 pass the test over; the build
// servers have it, so there it is a failure.
func needsPython(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		if os.Getenv("CI") != "" && runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		t.Skip("uses python3")
	}
}

// measuredWork is an open task on calc.sh, whose first content is kept, with
// the finished work in place.
func measuredWork(t *testing.T, before, after, result string) (*model, spec.Spec, *[]string) {
	t.Helper()
	m, root := workerModel(t, "- [ ] **1** Faster sum\n  touches: calc.sh\n  scope: the same sum, sooner\n  check: grep -q now calc.sh\n  measure: sh calc.sh\n  result: "+result+"\n")
	m.project.ApproveCommand = approveAll
	put := func(text string) {
		if err := os.WriteFile(filepath.Join(root, "calc.sh"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	plan := m.readSpec()
	if err := plan.Validate(); err != nil {
		t.Fatal(err)
	}
	put(before)
	m.rememberFilesAtStart(context.Background(), plan, plan.Tasks[0])
	put(after)
	said := &[]string{}
	m.notify = func(text string) { *said = append(*said, text) }
	return m, plan, said
}

// A check that ends well proves work on speed or results only when what it
// gives stayed right, and when what is claimed of its time was measured.
func TestWorkIsMeasuredBesideItsCheck(t *testing.T) {
	needsShell(t)
	const old = "echo sum 100.0\necho time load: 700 ms\nsleep 0.7\n"
	for name, c := range map[string]struct {
		before, after, result string
		passed                bool
		status, said          string
	}{
		"faster and the same": {old, "#now\necho sum 100.0\necho time load: 100 ms\nsleep 0.1\n", "exactly, 40% faster", true, "passed", "time in load: 700 ms before, 100 ms now"},
		"within what is said": {old, "#now\necho sum 100.4\n", "within 0.5%", true, "passed", "1 numbers, the furthest 0.4% off, 0.5% allowed"},
		"a wrong result":      {old, "#now\necho sum 101\n", "within 0.5%, 40% faster", false, "unverified", `line 1 is "sum 101", not "sum 100.0"`},
		"other words":         {old, "#now\necho total 100.0\n", "within 5%", false, "unverified", `"total 100.0"`},
		"not faster":          {old, "#now\necho sum 100.0\necho time load: 690 ms\necho time adding: 10 ms\nsleep 0.7\n", "exactly, 40% faster", false, "unverified", "Most of it is in load (690 ms). Look there first"},
		"it fails":            {old, "#now\necho no input; exit 4\n", "exactly", false, "unverified", "does not run on the finished work. It said: "},
		"nothing before":      {"exit 1\n", "#now\necho sum 100.0\n", "exactly", false, unprovenStatus, "name a reference"},
		"too much to compare": {old, "#now\nyes 'sum 100.0' | head -c 9000000\n", "within 0.5%", false, "unverified", "more than can be compared whole"},
		"nothing printed":     {"true\n", "#now\n", "exactly", false, unprovenStatus, "no output"},
	} {
		t.Run(name, func(t *testing.T) {
			m, plan, said := measuredWork(t, c.before, c.after, c.result)
			passed, out, err := m.checkTask(context.Background(), plan, plan.Tasks[0], "mrcode")
			run, _, _ := m.lastCheck(plan.ID, "1")
			if err != nil || passed != c.passed || run.Status != c.status || !strings.Contains(out, c.said) {
				t.Fatalf("passed %t as %q, %v\n%s", passed, run.Status, err, out)
			}
			if c.passed && !strings.Contains(strings.Join(*said, "\n"), c.said) {
				t.Errorf("the owner was not told: %q", *said)
			}
			board, _ := m.evaluateSpec(context.Background(), plan)
			if strings.Contains(board.Details, "seen: same result") != c.passed {
				t.Errorf("the board: %s", board.Details)
			}
			// The same files are not measured twice; another file is.
			if !c.passed {
				return
			}
			*said = nil
			if again, _, _ := m.checkTask(context.Background(), plan, plan.Tasks[0], "final"); !again || strings.Contains(strings.Join(*said, "\n"), "measuring") {
				t.Errorf("measured again: %q", *said)
			}
			_ = os.WriteFile(filepath.Join(m.root, "other.txt"), []byte("x"), 0o600)
			if _, _, err := m.checkTask(context.Background(), plan, plan.Tasks[0], "final"); err != nil || !strings.Contains(strings.Join(*said, "\n"), "measuring") {
				t.Errorf("not measured on the new files: %q", *said)
			}
		})
	}
}

// A "#" that a program prints is a mark like any other, never a number.
func TestAPrintedMarkIsNoNumber(t *testing.T) {
	for _, pair := range [][2]string{{"5", "#"}, {"#", "5"}, {"a 1 #", "a # 1"}} {
		if said, same := compareOutput(measured{text: pair[0]}, measured{text: pair[1]}, spec.Result{Within: 9}); same {
			t.Errorf("%q and %q are the same: %s", pair[0], pair[1], said)
		}
	}
}

// The scripts a command runs through others are read too.
func TestAScriptIsReadThroughTheOnesItRuns(t *testing.T) {
	m := testModel()
	m.root = t.TempDir()
	pack := `{"scripts": {"build": "npm run bundle && npm run build", "bundle": "concurrently \"npm:pack-it\"", "pack-it": "tar x", "postbuild": "npm publish", "other": "rm"}}`
	if err := os.WriteFile(filepath.Join(m.root, "package.json"), []byte(pack), 0o600); err != nil {
		t.Fatal(err)
	}
	if text := m.scriptText("npm run build"); !strings.Contains(text, "npm publish") || !strings.Contains(text, "tar x") || strings.Contains(text, "rm") {
		t.Errorf("read %q", text)
	}
}

func TestATestFolderHoldsTests(t *testing.T) {
	for name, want := range map[string]bool{"test/cart.js": true, "pkg/tests/cart.mjs": true, "src/cart.js": false, "test/data.json": false, "latest/cart.js": false} {
		if testFile(name) != want {
			t.Errorf("%s: %v", name, !want)
		}
	}
}

// What cannot be compared is never taken for proven.
func TestWorkThatCannotBeComparedIsNotProven(t *testing.T) {
	needsShell(t)
	m, plan, _ := measuredWork(t, "echo 1\n", "#now\necho 1\n", "exactly")
	if err := os.Remove(m.filesAtStartPath(plan.ID, "1")); err != nil {
		t.Fatal(err)
	}
	if passed, out, _ := m.checkTask(context.Background(), plan, plan.Tasks[0], "mrcode"); passed || !strings.Contains(out, "were not kept") || !strings.Contains(out, "NEEDS_OWNER") {
		t.Fatalf("%t %s", passed, out)
	}
	// A run that writes into the project says nothing of these files.
	m, plan, _ = measuredWork(t, "echo 1\n", "#now\necho 1\n", "exactly")
	task := plan.Tasks[0]
	task.Measure = "sh " + filepath.Join(m.root, "calc.sh")
	if seen, _ := m.observe(context.Background(), plan, task); !seen.Unseen || !strings.Contains(seen.Why, "whole path") {
		t.Errorf("%+v", seen)
	}
	// A key in a reference goes by name on both sides, and nowhere else.
	key := "sk-" + strings.Repeat("a1", 12)
	if err := os.WriteFile(filepath.Join(m.root, "ref.txt"), []byte("id "+key+"\nsum 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, sum := range []string{"1", "2"} {
		task.Measure, task.Result = "sh other.sh", "exactly ref.txt"
		if err := os.WriteFile(filepath.Join(m.root, "other.sh"), []byte("echo id "+key+"\necho sum "+sum+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		seen, _ := m.observe(context.Background(), plan, task)
		if (seen.Why == "") != (sum == "1") || strings.Contains(seen.Why+strings.Join(seen.Facts, ""), key) {
			t.Errorf("sum %s: %+v", sum, seen)
		}
	}
	m.sessionRules = append(m.sessionRules, approvalRule{Tool: "run command", Pattern: "sh calc.sh", Action: "deny"})
	if seen, _ := m.observe(context.Background(), plan, plan.Tasks[0]); !seen.Unseen || !strings.Contains(seen.Why, "rules stop") {
		t.Errorf("%+v", seen)
	}
}

// Work said to run on the graphics card is unproven where none can be seen,
// and proven where it is seen working.
func TestAClaimOnTheGPUIsSeenOrUnproven(t *testing.T) {
	needsShell(t)
	path := os.Getenv("PATH")
	nap := fmt.Sprintf("1.%d", os.Getpid()) // this run's own process, and no other
	for card, want := range map[string]string{"": "No graphics card", "?": "No graphics card", "0 0": "was not seen working", "87 40": ""} {
		bin := t.TempDir()
		script := "#!/bin/sh\nexit 9\n"
		if card == "?" {
			script = "#!/bin/sh\necho 'another table'; echo '1 2 3 4 5 6'\n"
		} else if card != "" {
			script = "#!/bin/sh\necho '# gpu pid type sm mem command'\nfor p in $(pgrep -f 'sleep " + nap + "'); do echo \"0 $p C " + card + " python\"; done\n"
		}
		if err := os.WriteFile(filepath.Join(bin, "nvidia-smi"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
		m, plan, _ := measuredWork(t, "echo 1\n", "#now\necho 1\nsleep "+nap+"\n", "exactly, on the GPU")
		passed, out, err := m.checkTask(context.Background(), plan, plan.Tasks[0], "mrcode")
		run, _, _ := m.lastCheck(plan.ID, "1")
		if err != nil || passed != (want == "") || !passed && (run.Status != unprovenStatus || !strings.Contains(out, want)) || passed && !strings.Contains(out, "seen working on the graphics card") {
			t.Errorf("%q: passed %t as %q, %v\n%s", card, passed, run.Status, err, out)
		}
	}
}

func openPort(t *testing.T) string {
	t.Helper()
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	return held.Addr().String()
}

// The real program, with nobody there: a service that answers closes the plan,
// one that ends its check well but answers wrong does not, and neither does a
// claim on a graphics card that is not here.
func TestAnUnwatchedRunSeesTheWork(t *testing.T) {
	needsShell(t)
	needsPython(t)
	at := openPort(t)
	host, port, _ := net.SplitHostPort(at)
	serve := "  runs: python3 -m http.server --bind " + host + " " + port + "\n  answers: http://" + at + "/page is well\n"
	for name, c := range map[string]struct {
		seen, text, said string
		code             int
	}{
		"answers":       {serve, "all is well", "/page answered 200: all is well", 0},
		"answers wrong": {serve, "all is lost", `did not answer with "is well"`, 1},
		"no card":       {"  measure: wc -w page\n  result: exactly, on the GPU\n", "all is well", "so the task is unproven", 1},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := exec.LookPath("nvidia-smi"); err == nil && name == "no card" {
				t.Skip("this computer has a graphics card")
			}
			ownSettings(t)
			m, root := projectWithPlan(t, "- [ ] **1** Serve a page\n  touches: page\n  scope: the page says how it is\n  check: grep -q all page\n"+c.seen)
			if err := os.WriteFile(filepath.Join(root, "page"), []byte("nothing was here\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			tried := false
			server := localModel(t, func(n int, body string) []frame {
				switch {
				case n == 1:
					return callsTool("s", "start_work", frame{})
				case n == 2:
					return callsTool("w", "write_file", frame{"path": "page", "content": c.text})
				case !tried && c.code == 0 && strings.Contains(body, "try_to_break") && n > 3:
					tried = true
					return callsTool("t", tryTool, frame{"mistake": "It is empty.", "command": "test -s page"})
				}
				return saysText("Done.")
			})
			m.baseURL, m.modelName = server, "local"
			if err := m.saveProvider(); err != nil {
				t.Fatal(err)
			}
			out := runProgram(t, root, server, nil, "--trusted", "-c", "run", "go on")
			if out.code != c.code || !strings.Contains(out.stderr+out.stdout, c.said) {
				t.Fatalf("%+v", out)
			}
			if _, _, _, open := m.openPlan(); open != (c.code != 0) {
				t.Errorf("open %t", open)
			}
		})
	}
}

// A plan for a kind of work an exit code does not show says how it is seen, or
// why not; other work is not asked.
func TestAPlanSaysHowTheWorkIsSeen(t *testing.T) {
	m, _ := workerModel(t, "")
	large := changeSize{Study: true}
	plan := func(lines, left string) string {
		return "# X\n## Requirements\n- **R1** It works.\n## Design\n### Not in this plan\n" + left + "\n## Tasks\n- [ ] **1** Do it\n  serves: R1\n  touches: a.txt\n  scope: it\n  check: true\n" + lines
	}
	const serves, compares = "  runs: ./serve\n  answers: http://localhost:8080/ ok\n", "  measure: ./sum\n  result: within 1%\n"
	for name, c := range map[string]struct {
		kind, body, want string
		judged           changeSize
	}{
		"service":           {"service", plan("", ""), "runs: the command", large},
		"used by others":    {"service", plan("", ""), "runs: the command", changeSize{Uses: []string{"api.py"}}},
		"service seen":      {"service", plan(serves, ""), "", large},
		"service measured":  {"service", plan(compares, ""), "runs: the command", large},
		"small fix":         {"service", plan("", ""), "", changeSize{}},
		"said why not":      {"service", plan("", "- Not observed: it needs the bank's own network."), "", large},
		"said nothing":      {"service", plan("", "- Not observed:"), "runs: the command", large},
		"ML":                {"ML", plan("", ""), "measure: a command", large},
		"data measured":     {"data", plan(compares, ""), "", large},
		"library":           {"library", plan("", ""), "", large},
		"mixed":             {"mixed", plan("", ""), "nobody sees the finished work", large},
		"mixed seen":        {"mixed", plan(serves, ""), "", large},
		"mixed measured":    {"mixed", plan(compares, ""), "", large},
		"mixed for speed":   {"mixed", plan(serves, ""), "by how much", changeSize{Faster: true}},
		"for speed":         {"library", plan("", ""), "by how much", changeSize{Faster: true}},
		"speed not claimed": {"app", plan(compares, ""), "by how much", changeSize{Faster: true}},
		"speed claimed":     {"app", plan("  measure: ./sum\n  result: within 1%, 10% faster\n", ""), "", changeSize{Faster: true}},
	} {
		m.setProjectKind(c.kind, "owner", "")
		if got := m.observedFault(c.body, spec.Parse(c.body), c.judged); (got == "") != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
	m.setProjectKind("library", "owner", "")
	if m.observedShape() != "" {
		t.Error("a library's plan is told of it")
	}
	m.setProjectKind("service", "owner", "")
	if !strings.Contains(m.planShape(), "answers: http") {
		t.Error("a service's plan is not told how")
	}
}

// The way a task is seen is part of what the owner approved: it is on the
// card, it is refused when it can never run, and changing it asks for new proof.
func TestHowATaskIsSeenIsPartOfThePlan(t *testing.T) {
	m, root := workerModel(t, "")
	task := func(lines string) spec.Spec {
		return spec.Parse("- [ ] **1** Do it\n  touches: a.txt\n  scope: it\n  check: true\n" + lines)
	}
	fault := func(plan spec.Spec) error { return m.taskFault(plan, plan.Tasks[0]) }
	for lines, why := range map[string]string{
		"  runs: cat .env\n  answers: http://localhost:1/ ok\n": "protected file",
		"  runs: ./serve\n  answers: http://example.com/ ok\n":  "not on this computer",
		"  measure: ./sum\n  result: exactly ref.txt\n":         "is not there",
		"  measure: ./sum\n  result: exactly ../ref.txt\n":      "outside the project",
	} {
		if err := fault(task(lines)); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%q: %v", lines, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "ref.txt"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fault(task("  measure: ./sum\n  result: exactly ref.txt\n")); err != nil {
		t.Error(err)
	}
	old, now := task("  measure: ./sum\n  result: within 1%\n"), task("  measure: ./sum\n  result: within 90%\n")
	if whyAgain(old, now, now.Tasks[0], nil) == "" || whyAgain(old, old, old.Tasks[0], nil) != "" {
		t.Error("a looser result keeps the old proof")
	}
	if said := planDetails(old, now); !strings.Contains(said, "within 1%") || !strings.Contains(said, "within 90%") {
		t.Errorf("the owner is not shown it: %q", said)
	}
	pair := func(lines string) spec.Spec {
		return spec.Parse("- [ ] **1** Do it\n  touches: a.txt\n  scope: it\n  check: true\n" + lines + "- [ ] **2** Do that\n  touches: b.txt\n  scope: that\n  check: true\n")
	}
	beside := func(plan spec.Spec) string {
		return sideBySide(plan, taskBoard{NextID: "1", Ready: []string{"1", "2"}}, []string{"1", "2"}, atOnce{most: 2})
	}
	if why := beside(pair("")); why != "" {
		t.Fatal(why)
	}
	if why := beside(pair("  measure: ./sum\n  result: within 1%\n")); !strings.Contains(why, "checked alone") {
		t.Errorf("measured beside another: %q", why)
	}
	data, _ := json.Marshal(sighting{Asked: old.Tasks[0].Observed(), Facts: []string{"x"}})
	if err := writeState(m.sightingPath("p", "1"), data, false); err != nil {
		t.Fatal(err)
	}
	if _, found := m.lastSighting("p", now.Tasks[0]); found {
		t.Error("what was seen for another result is used")
	}
}

// Work judged as asked for speed stays so when its plan comes: sent without a
// measurement it is saved, and Main is told.
func TestMainIsToldAPlanForSpeedIsUnmeasured(t *testing.T) {
	m, _ := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "session-a.json")
	m.setProjectKind("data", "owner", "")
	chose(t, m, fullPlanKind)
	callTool(t, m.judgeChangeTool(), map[string]any{"files": []string{"a.txt"}, "unknown": []string{}, "can_undo": true, "undo": "edit it back", "faster": true})
	send := func(lines string) string {
		body := strings.Replace(fullPlan("- [ ] **1** Fix it\n  touches: a.txt\n  scope: sooner\n  check: git hash-object a.txt\n"+lines), "- Not observed: there is nothing to start or measure.", "- Nothing.", 1)
		return callTool(t, m.proposePlanTool(func(int) {}), map[string]any{"plan": body, "straight": "a small change", "unknown": []string{}, "can_undo": true, "undo": "edit it back"}).Content
	}
	if got := send(""); !strings.Contains(got, "saved with") || !strings.Contains(got, "nothing compares") || !strings.Contains(got, "by how much") {
		t.Fatal(got)
	}
	if got := send("  measure: cat a.txt\n  result: exactly, 10% faster\n"); !strings.Contains(got, "saved with") || strings.Contains(got, "nothing compares") {
		t.Fatal(got)
	}
}

// A service is started, asked and stopped as part of its task's proof, and
// what could not be seen is told apart from what is wrong.
func TestAServiceIsSeenAsPartOfItsProof(t *testing.T) {
	needsShell(t)
	needsPython(t)
	busy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("all is well")) }))
	defer busy.Close()
	key := "sk-" + strings.Repeat("a1", 12)
	for name, c := range map[string]struct {
		page, before, at, status, said string
	}{
		"answers":            {"all is well " + key, "", "", "passed", "answered 200: all is well"},
		"answers wrong":      {"all is lost " + key, "cat page >&2; ", "", "unverified", "did not answer with"},
		"something is there": {"all is well", "", busy.Listener.Addr().String(), unprovenStatus, "Something else already answers"},
		"it changes files":   {"all is well", "date > made.txt; ", "", "unverified", "changed the project's own files"},
		"it ends":            {"all is well", "exit 3; ", "", "unverified", "did not stay up"},
	} {
		t.Run(name, func(t *testing.T) {
			at := cmp.Or(c.at, openPort(t))
			host, port, _ := net.SplitHostPort(at)
			m, root := workerModel(t, "- [ ] **1** Serve\n  touches: page\n  scope: it answers\n  check: grep -q all page\n  runs: "+c.before+"python3 -m http.server --bind "+host+" "+port+"\n  answers: http://"+at+"/page all is well\n")
			m.project.ApproveCommand = approveAll
			if err := os.WriteFile(filepath.Join(root, "page"), []byte(c.page), 0o600); err != nil {
				t.Fatal(err)
			}
			var said []string
			m.notify = func(text string) { said = append(said, text) }
			plan := m.readSpec()
			passed, out, err := m.checkTask(context.Background(), plan, plan.Tasks[0], "mrcode")
			run, _, _ := m.lastCheck(plan.ID, "1")
			if err != nil || passed != (c.status == "passed") || run.Status != c.status || !strings.Contains(out, c.said) {
				t.Fatalf("passed %t as %q, %v\n%s", passed, run.Status, err, out)
			}
			kept, _ := os.ReadFile(m.sightingPath(plan.ID, "1"))
			if all := out + string(kept) + run.Said + strings.Join(said, "\n"); strings.Contains(all, key) {
				t.Errorf("a key is shown or kept: %s", all)
			}
			if c.at == "" {
				if conn, err := net.Dial("tcp", at); err == nil {
					conn.Close()
					t.Error("it still runs")
				}
			}
		})
	}
	// A plan approved without these lines goes on as it was.
	m, _ := workerModel(t, oneNote)
	m.setProjectKind("service", "owner", "")
	m.project.ApproveCommand = approveAll
	if err := os.WriteFile(filepath.Join(m.root, "a.txt"), []byte("corrected\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if passed, out, err := m.checkTask(context.Background(), m.readSpec(), m.readSpec().Tasks[0], "mrcode"); err != nil || !passed {
		t.Errorf("an open plan is held: %s %v", out, err)
	}
}

// A program that ends by itself is seen by what it prints.
func TestAProgramThatEndsIsSeenByWhatItPrints(t *testing.T) {
	m, _, _ := noteDone(t)
	for says, right := range map[string]bool{"corrected": true, "another word": false} {
		seen, err := m.seePrinting(context.Background(), "git grep --no-index -h corrected a.txt", []tools.Ask{{Says: says}})
		if err != nil || (seen.Why == "") != right {
			t.Errorf("%q: %+v %v", says, seen, err)
		}
	}
	plan := func(answers string) string {
		return "# X\n## Tasks\n- [ ] **1** A\n  touches: a.txt\n  scope: s\n  check: c\n  runs: ./tool\n" + answers
	}
	if got := spec.Parse(plan("  answers: prints \"ok\"\n")).Tasks; len(got) != 1 || len(got[0].Answers) != 1 {
		t.Fatalf("%+v", got)
	}
	// In every way it is written, the plan can be saved.
	for _, says := range []string{`prints "ok"`, "prints Hello, Ada!", "prints `Hello, Ada!`"} {
		parsed := spec.Parse(plan("  answers: " + says + "\n"))
		if err := m.taskFault(parsed, parsed.Tasks[0]); err != nil {
			t.Errorf("%s: %v", says, err)
		}
	}
	elsewhere := spec.Parse(plan("  answers: https://example.com/ hello\n"))
	if m.taskFault(elsewhere, elsewhere.Tasks[0]) == nil {
		t.Error("an address elsewhere passes")
	}
}

// An app whose design has a live test is walked as a user instead.
func TestAnAppWithALiveTestIsNotAskedToRunTwice(t *testing.T) {
	m, _ := workerModel(t, oneNote)
	m.setProjectKind("app", "owner", "")
	if m.seenBy(changeSize{}) != "runs" || m.observedShape() == "" {
		t.Fatal("an app with no live test is seen by nobody")
	}
	if err := writeState(m.beginPath("design.md"), []byte("# X\n## Live test as a user\nOpen it."), false); err != nil {
		t.Fatal(err)
	}
	if m.seenBy(changeSize{}) != "" || m.observedShape() != "" {
		t.Fatal("asked twice")
	}
}

// A command shared with a task that also measures runs once: that task goes
// first, and its run answers for the others.
func TestAMeasuredCheckAnswersForTheOthers(t *testing.T) {
	needsShell(t)
	m, plan, _ := measuredWork(t, "echo sum 100.0\n", "#now\necho sum 100.0\n", "exactly")
	plain := plan.Tasks[0]
	plain.ID, plain.Measure, plain.Result = "0", "", ""
	plan.Tasks = []spec.Task{plain, plan.Tasks[0]}
	var steps []string
	m.passing = func(text string) { steps = append(steps, text) }
	if out, err := m.finalProof(t.Context(), plan); err != nil || !strings.Contains(out, "Final proof passed.") {
		t.Fatal(out, err)
	}
	if said := strings.Join(steps, "\n"); strings.Contains(said, "Checking task 0") || !strings.Contains(said, "Task 0's check is task 1's") {
		t.Errorf("the check ran twice:\n%s", said)
	}
	if run, ran, err := m.lastCheck(plan.ID, "0"); err != nil || !ran || run.Status != "passed" || run.By != "final" {
		t.Errorf("task 0 has no receipt: %+v %v", run, err)
	}
}
