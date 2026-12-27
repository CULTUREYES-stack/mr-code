package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

// The weakened-test watch: a check passing proves a task only when the
// project's tests are as strong as when the task started. A removed test, a
// skip, a focus marker, a removed assertion or a mock added to a test that
// was already there is shown to the owner, who accepts it or sends the task
// back. At trusted the model puts it back first, and the owner is asked for
// what it could not.

// testMark is one line that matters in a test file. Owner is the test it
// belongs to, or "" for the file itself (a helper, a hook, a top-level mock).
type testMark struct {
	Kind, File, Owner, Text string
	Line                    int
}

type testCensus struct {
	// Version 2 also counts cases, expected files and tests that no longer
	// run to their assertions; an older baseline is not compared on those.
	Version int        `json:"version"`
	Files   []string   `json:"files"`
	Marks   []testMark `json:"marks"`
}

var (
	testDefs = []*regexp.Regexp{
		regexp.MustCompile(`^\s*func (Test\w*|Fuzz\w*)\(`),                                  // Go
		regexp.MustCompile(`^\s*(?:async\s+)?def (test\w*)\b`),                              // Python, Ruby minitest
		regexp.MustCompile("^\\s*[xf]?(?:it|test)(?:\\.\\w+)*\\s*\\(\\s*['\"`](.+?)['\"`]"), // JS/TS
		regexp.MustCompile(`^\s*[xf]?(?:it|specify)\s+['"](.+?)['"]`),                       // Ruby rspec
		regexp.MustCompile(`^\s*(?:[\w@]+\s+)*func (test\w*)\(\)`),                          // Swift
		regexp.MustCompile(`^\s*(?:\w+\s+)*function (test\w*)\s*\(`),                        // PHP
		regexp.MustCompile(`^\s*testWidgets\(\s*['"](.+?)['"]`),                             // Dart
	}
	attrTest = regexp.MustCompile(`^\s*(#\[test\]|#\[tokio::test|@Test\b|@ParameterizedTest\b|\[(?:Fact|Theory|Test|TestCase|TestMethod)\b)`)
	attrLine = regexp.MustCompile(`^\s*(@|#\[)`)
	fnName   = regexp.MustCompile("(\\w+|`[^`]+`)\\s*(?:<[^>]*>)?\\(")
	otherDef = regexp.MustCompile(`^\s*(?:(?:async\s+)?def |(?:pub )?fn |func |function |class |(?:before|after)(?:Each|All)?\b|describe\b|context\b)`)
	skipMark = regexp.MustCompile(`\bt\.Skip(Now|f)?\(|@pytest\.mark\.(skip|xfail)|@(unittest\.)?skip|pytest\.skip\(|\bself\.skipTest\(|\b(it|test|describe)\.(skip|todo)\b|\bx(it|describe|test)\b|#\[ignore|@Disabled\b|@Ignore\b|\bXCTSkip|\.disabled\(|\bmarkTest(?:Skipped|Incomplete)\(|\[Ignore\b|\bSkip\s*=\s*"|\bskip:\s*(?:true|')`)
	// inlineTests finds tests in a file not named as a test file.
	inlineTests = regexp.MustCompile(`(?m)^\s*(#\[(tokio::)?test|(async\s+)?def test\w*\s*\(.*:)`)
	rubySkip    = regexp.MustCompile(`^\s*(skip|pending)\b`)
	jsTestFile  = regexp.MustCompile(`\.(test|spec)\.[cm]?[jt]sx?$`)
	onlyMark    = regexp.MustCompile(`\b(it|test|describe)\.only\b|\bf(it|describe)\s*\(|focus:\s*true`)
	assertMark  = regexp.MustCompile(`\bassert\w*!?\s*[\(\s.]|\bexpect\s*\(|\bt\.(Error|Errorf|Fatal|Fatalf|Fail|FailNow)\(|\brequire\.\w+\(|\.should\b|\bverify\(|\bXCTAssert\w*\(|\bXCTFail\(|#(?:expect|require)\(|\bAssert\.(?:That\b|\w+[(<])|\.Should\(`)
	// caseLine is one row of a table of cases.
	caseLine = regexp.MustCompile(`^(?:(?:"[^"]*"|'[^']*'|\w+)\s*:\s*)?[{(\[].*[})\]],$`)
	// neverRuns puts what follows out of reach.
	neverRuns = regexp.MustCompile(`\b(?:if|while)\s*\(?\s*(?:false|False|0|!true|not True)\s*\)?\s*[{:]|\bfalse\s*&&`)
	bareLeave = regexp.MustCompile(`^return(?:\s+(?:nil|None|null|undefined|true|True))?;?$`)
	buildLine = regexp.MustCompile(`^//go:build |^// \+build `)
	// expected files hold the right answer a test compares with.
	expectedFile = regexp.MustCompile(`(?i)(^|/)(__snapshots__|goldens?|snapshots)/|\.(golden|snap|approved\.\w+)$|(^|/)testdata/.*(want|expect|golden|output)`)
	// emptyAssert passes whatever the code does, so it counts for nothing.
	emptyAssert = regexp.MustCompile(`(?i)^\s*(self\.)?assert(True|\.ok|_?eq!?|!)?[\s(]*(true|1)\s*(,\s*(true|1)\s*)?\)?;?\s*$|expect\(\s*(true|1)\s*\)\.\w+\((true|1)?\)`)
	mockMark    = regexp.MustCompile(`\b(jest|vi)\.(mock|spyOn)\(|\bmock\.patch|@patch\b|\bpatch(\.object)?\(|monkeypatch\.setattr|\bsinon\.(stub|mock)|\b(Magic)?Mock\(|\bgomock\.|@Mock\b|\bwhen\(.+\)\.thenReturn|\ballow\(.+\)\.to receive`)
)

// testFile reports a file that holds tests, by the usual names of each language.
func testFile(rel string) bool {
	base := filepath.Base(rel)
	slash := "/" + filepath.ToSlash(rel)
	switch {
	case strings.HasSuffix(base, "_test.go"), base == "conftest.py":
	case strings.HasSuffix(base, ".py") && (strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py") || strings.Contains(slash, "/tests/")):
	case jsTestFile.MatchString(base) || strings.Contains(slash, "/__tests__/"):
	case scriptFile.MatchString(base) && (strings.Contains(slash, "/test/") || strings.Contains(slash, "/tests/")):
	case strings.HasSuffix(base, ".java") && (strings.HasSuffix(base, "Test.java") || strings.HasSuffix(base, "Tests.java") || strings.Contains(slash, "/src/test/")):
	case strings.HasSuffix(base, ".rb") && (strings.HasSuffix(base, "_spec.rb") || strings.HasSuffix(base, "_test.rb") || strings.Contains(slash, "/spec/") || strings.Contains(slash, "/test/")):
	case strings.HasSuffix(base, ".kt") && (strings.HasSuffix(base, "Test.kt") || strings.HasSuffix(base, "Tests.kt") || strings.Contains(slash, "/src/test/") || strings.Contains(slash, "/src/androidTest/")):
	case strings.HasSuffix(base, "Test.swift"), strings.HasSuffix(base, "Tests.swift"), strings.HasSuffix(base, "Test.php"), strings.HasSuffix(base, "_test.dart"):
	case strings.HasSuffix(base, "Test.cs"), strings.HasSuffix(base, "Tests.cs"):
	default:
		return false
	}
	return true
}

// commentLine is a line a language does not run.
func commentLine(line string) bool {
	t := strings.TrimSpace(line)
	if strings.HasPrefix(t, "#[") {
		return false
	}
	for _, prefix := range []string{"//", "#", "/*", "*", "--", "<!--"} {
		if strings.HasPrefix(t, prefix) {
			return true
		}
	}
	return false
}

// takeCensus counts what the project's tests check.
func (m *model) takeCensus(ctx context.Context) (testCensus, error) {
	census := testCensus{Version: 2}
	if m.project == nil {
		return census, nil
	}
	files, err := m.project.Files(ctx)
	if err != nil {
		return census, err
	}
	for _, rel := range files {
		if expectedFile.MatchString(rel) {
			if data, err := os.ReadFile(filepath.Join(m.root, filepath.FromSlash(rel))); err == nil {
				census.Marks = append(census.Marks, testMark{Kind: "expected", File: rel, Text: fmt.Sprintf("%x", sha256.Sum256(data))})
			}
			continue
		}
		// Rust and Python may keep tests next to the code.
		inline := !testFile(rel)
		if inline && !strings.HasSuffix(rel, ".rs") && !strings.HasSuffix(rel, ".py") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(m.root, filepath.FromSlash(rel)))
		if err != nil || len(data) > 4<<20 {
			continue
		}
		lines := strings.Split(string(data), "\n")
		if inline && !inlineTests.Match(data) {
			continue
		}
		census.Files = append(census.Files, rel)
		census.Marks = append(census.Marks, readTests(rel, lines)...)
	}
	return census, nil
}

// readTests lists a test file's tests and the lines that matter in them.
func readTests(rel string, lines []string) []testMark {
	var marks, held []testMark
	owner, named, depth := "", false, 0
	// body is how deep the test's own lines are; left is a bare return there,
	// which counts once an assertion comes after it.
	body, inAttribute := 0, false
	var left *testMark
	// begin starts a test or leaves it; attributes held above it go with it.
	begin := func(test string) {
		owner, body, left, inAttribute = test, 0, nil, false
		for _, mk := range held {
			mk.Owner = test
			marks = append(marks, mk)
		}
		held = nil
	}
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if owner == "" && buildLine.MatchString(line) {
			marks = append(marks, testMark{Kind: "off", File: rel, Text: trimmed, Line: i + 1})
		}
		if trimmed == "" || commentLine(line) {
			continue
		}
		test := ""
		if attrTest.MatchString(line) {
			named = true
		}
		if at := attrTest.FindStringIndex(line); named && (at == nil || strings.Contains(line[at[1]:], "fun")) && !(at == nil && attrLine.MatchString(line)) {
			if name := fnName.FindStringSubmatch(line); name != nil {
				test, named = name[1], false
			}
		}
		for _, re := range testDefs {
			if name := re.FindStringSubmatch(line); name != nil {
				test = name[1]
				break
			}
		}
		attribute := (attrLine.MatchString(line) || named && strings.HasPrefix(trimmed, "[")) && test == ""
		inAttribute = inAttribute || attribute
		// What is deeper than a test is inside it and never ends it.
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		inside := owner != "" && indent > depth
		switch {
		case test != "":
			begin(test)
			depth = indent
			marks = append(marks, testMark{Kind: "test", File: rel, Owner: test, Text: test, Line: i + 1})
		case attribute, inside:
		case otherDef.MatchString(line), line[0] != ' ' && line[0] != '\t' && !strings.ContainsAny(line[:1], ")}]") && trimmed != "end":
			begin("")
		}
		mark := func(kind string) {
			mk := testMark{Kind: kind, File: rel, Owner: owner, Text: trimmed, Line: i + 1}
			if attribute || kind == "case" && inAttribute {
				held = append(held, mk)
			} else {
				marks = append(marks, mk)
			}
		}
		if skipMark.MatchString(line) || strings.HasSuffix(rel, ".rb") && rubySkip.MatchString(line) {
			mark("skip")
		}
		if onlyMark.MatchString(line) {
			mark("only")
		}
		if owner != "" && test == "" && inside {
			if body == 0 {
				body = indent
			}
			if indent == body && left == nil && bareLeave.MatchString(trimmed) {
				left = &testMark{Kind: "off", File: rel, Owner: owner, Text: trimmed + " before the assertions", Line: i + 1}
			}
		}
		if neverRuns.MatchString(line) {
			mark("off")
		}
		if caseLine.MatchString(trimmed) && !assertMark.MatchString(line) {
			mark("case")
		}
		if assertMark.MatchString(line) && !emptyAssert.MatchString(line) {
			if left != nil {
				marks, left = append(marks, *left), nil
			}
			mark("assert")
		}
		if mockMark.MatchString(line) {
			mark("mock")
		}
	}
	begin("")
	return marks
}

// weakenedSince lists what the tests lost since the baseline. What belongs
// to a new test is not a loss, and neither is a test moved to another file,
// renamed or split, as long as its assertions are still there.
func weakenedSince(before, after testCensus) []string {
	// A new file that is not a test file, such as a backup copy, is not a
	// place a test can move to: nothing says it runs.
	after.Marks = slices.DeleteFunc(slices.Clone(after.Marks), func(mk testMark) bool {
		return mk.Kind != "expected" && !testFile(mk.File) && !strings.HasSuffix(mk.File, ".rs") && !slices.Contains(before.Files, mk.File)
	})
	// where keys a mark to the test it belongs to, or to its file.
	where := func(mk testMark) string {
		if mk.Owner != "" {
			return "test " + mk.Owner
		}
		return "file " + mk.File
	}
	group := func(c testCensus, kind string) map[string][]testMark {
		out := map[string][]testMark{}
		for _, mk := range c.Marks {
			if mk.Kind == kind {
				out[where(mk)] = append(out[where(mk)], mk)
			}
		}
		return out
	}
	texts := func(marks map[string][]testMark) map[string]int {
		out := map[string]int{}
		for _, list := range marks {
			for _, mk := range list {
				out[mk.Text]++
			}
		}
		return out
	}
	oldTests, newTests := group(before, "test"), group(after, "test")
	oldAsserts, newAsserts := group(before, "assert"), group(after, "assert")
	// spare counts assertion lines that are now in places they were not.
	// A removed test's own must be in another test: a helper that nothing
	// runs proves nothing.
	spare, inTests := texts(newAsserts), map[string]int{}
	for key, list := range newAsserts {
		if strings.HasPrefix(key, "test ") {
			for _, mk := range list {
				inTests[mk.Text]++
			}
		}
	}
	for key, list := range oldAsserts {
		have := map[string]int{}
		for _, mk := range newAsserts[key] {
			have[mk.Text]++
		}
		for _, mk := range list {
			if have[mk.Text] > 0 {
				have[mk.Text]--
				spare[mk.Text]--
				if strings.HasPrefix(key, "test ") {
					inTests[mk.Text]--
				}
			}
		}
	}
	var findings []string
	found := func(what string, mk testMark) {
		line := fmt.Sprintf("%s: %s:%d", what, mk.File, mk.Line)
		if mk.Text != "" {
			line += "  " + mk.Text
		}
		findings = append(findings, line)
	}
	gone := map[string]bool{}
	fresh := 0
	for key := range newTests {
		if len(oldTests[key]) == 0 {
			fresh++
		}
	}
	keys := make([]string, 0, len(oldTests))
	for key := range oldTests {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if len(newTests[key]) >= len(oldTests[key]) {
			continue
		}
		moved := 0
		for _, mk := range oldAsserts[key] {
			if inTests[mk.Text] > 0 {
				inTests[mk.Text]--
				spare[mk.Text]--
				moved++
			}
		}
		// Renamed or split: every assertion is in another test now. A test
		// with no assertion line of its own needs a new test in its place.
		if total := len(oldAsserts[key]); total > 0 && moved == total || total == 0 && fresh > 0 {
			if total == 0 {
				fresh--
			}
			continue
		}
		gone[key] = true
		for _, mk := range oldTests[key][len(newTests[key]):] {
			found("test removed", mk)
		}
	}
	for key, list := range oldAsserts {
		missing := len(list) - len(newAsserts[key])
		if gone[key] || strings.HasPrefix(key, "test ") && len(newTests[key]) == 0 {
			continue
		}
		have := map[string]int{}
		for _, mk := range newAsserts[key] {
			have[mk.Text]++
		}
		for _, mk := range list {
			switch {
			case have[mk.Text] > 0:
				have[mk.Text]--
			case spare[mk.Text] > 0:
				spare[mk.Text]--
				missing--
			default:
				if missing > 0 {
					found("assertion removed", mk)
				} else {
					found("assertion changed", mk)
				}
				missing--
			}
		}
	}
	if before.Version == after.Version {
		// A case is lost when its place holds fewer and the line is nowhere else.
		cases := group(after, "case")
		all, was := texts(cases), group(before, "case")
		for _, list := range was {
			for _, mk := range list {
				all[mk.Text]--
			}
		}
		for key, list := range was {
			missing := len(list) - len(cases[key])
			if gone[key] {
				continue
			}
			for _, mk := range list {
				if missing > 0 && all[mk.Text] < 0 {
					all[mk.Text]++
					missing--
					found("case removed", mk)
				}
			}
		}
		now := map[string]string{}
		for _, mk := range after.Marks {
			if mk.Kind == "expected" {
				now[mk.File] = mk.Text
			}
		}
		for _, mk := range before.Marks {
			if text, here := now[mk.File]; mk.Kind == "expected" && text != mk.Text {
				what := "expected result changed"
				if !here {
					what = "expected result removed"
				}
				findings = append(findings, what+": "+mk.File)
			}
		}
	}
	oldFiles := map[string]bool{}
	for _, file := range before.Files {
		oldFiles[file] = true
	}
	renamed := map[string]bool{}
	for key := range newTests {
		if len(oldTests[key]) > 0 {
			continue
		}
		// A test under a new name that holds an old test's assertions is
		// that old test, so a skip or a mock in it counts.
		for _, mk := range newAsserts[key] {
			if texts(oldAsserts)[mk.Text] > 0 && spare[mk.Text] <= 0 {
				renamed[key] = true
			}
		}
	}
	for _, kind := range []struct{ name, what string }{
		{"skip", "skip added"}, {"only", "focus added (only these tests run)"}, {"mock", "mock added"}, {"off", "no longer runs"},
	} {
		if kind.name == "off" && before.Version != after.Version {
			continue
		}
		old := group(before, kind.name)
		for key, list := range group(after, kind.name) {
			first := list[0]
			existed := len(oldTests[key]) > 0 || renamed[key] || first.Owner == "" && (oldFiles[first.File] || filepath.Base(first.File) == "conftest.py" && len(oldTests) > 0)
			// A focus marker stops every other test, wherever it is.
			if !existed && kind.name != "only" {
				continue
			}
			had := map[string]int{}
			for _, mk := range old[key] {
				had[mk.Text]++
			}
			extra := len(list) - len(old[key])
			for _, mk := range list {
				if had[mk.Text] > 0 {
					had[mk.Text]--
				} else if extra > 0 {
					found(kind.what, mk)
					extra--
				}
			}
		}
	}
	sort.Strings(findings)
	return findings
}

func (m *model) censusPath(planID, taskID string) string {
	return filepath.Join(m.stateDir, "jobs", planID, "tests-at-start-"+taskID+".json")
}

// rememberTestsAtStart records the tests when a task starts, once.
func (m *model) rememberTestsAtStart(ctx context.Context, planID, taskID string) {
	if taskID == "" || m.stateDir == "" {
		return
	}
	path := m.censusPath(planID, taskID)
	if _, err := os.Stat(path); err == nil {
		return
	}
	census, err := m.takeCensus(ctx)
	if err == nil {
		var data []byte
		if data, err = json.Marshal(census); err == nil {
			err = writeState(path, data, false)
		}
	}
	if err != nil && ctx.Err() == nil {
		m.say("Task " + taskID + ": the tests could not be read as it started, so a test it weakens would go unseen (" + err.Error() + ").")
	}
}

// carryTestsAtStart keeps the open task's starting tests when a new plan
// replaces its plan, so a revised plan never starts from weakened tests.
func (m *model) carryTestsAtStart(oldPlan, oldTask, plan, task string) {
	if oldTask == "" || task == "" || oldPlan == plan {
		return
	}
	if data, err := os.ReadFile(m.censusPath(oldPlan, oldTask)); err == nil {
		_ = writeState(m.censusPath(plan, task), data, false)
	}
	m.carryFilesAtStart(oldPlan, oldTask, plan, task)
}

// weakerTests compares the project's tests with how they were when the task
// started, or with what the owner last accepted for it.
func (m *model) weakerTests(ctx context.Context, planID, taskID string) ([]string, testCensus, error) {
	var before, after testCensus
	data, err := os.ReadFile(m.censusPath(planID, taskID))
	if err != nil || m.project == nil {
		return nil, after, nil // none was kept, which was said then
	}
	if err := json.Unmarshal(data, &before); err != nil {
		return nil, after, fmt.Errorf("the record of the tests as task %s started cannot be read: %w", taskID, err)
	}
	if after, err = m.takeCensus(ctx); err != nil {
		return nil, after, err
	}
	return weakenedSince(before, after), after, nil
}

// watchTests runs whenever a task's check passes. It returns "" when the tests
// are as strong as at the task's start or the owner accepts what changed;
// otherwise the finding that keeps the task unproven. Only the task's own
// check asks the owner; a re-check or the final proof reports the same finding.
func (m *model) watchTests(ctx context.Context, plan spec.Spec, task spec.Task, ask bool) (string, error) {
	findings, after, err := m.weakerTests(ctx, plan.ID, task.ID)
	if err != nil || len(findings) == 0 {
		return "", err
	}
	shown := findings
	if len(shown) > 40 {
		shown = append(shown[:40:40], fmt.Sprintf("and %d more", len(findings)-40))
	}
	list := "\n- " + strings.Join(shown, "\n- ")
	if !ask || m.project.ApproveCommand == nil {
		return "The check passed, but the tests changed during this task, and the owner has not accepted them. Put back what was lost, or make the code pass the tests as they were:" + list, nil
	}
	if m.permissionMode == "trusted" && (m.headless || m.testsTold != task.ID+list) {
		// The owner who trusts every step is asked only for what the model
		// could not put back; a run nobody watches never takes it as a yes.
		if m.testsTold == "" && m.headless {
			m.say("Tests were weakened in task " + task.ID + ". Only you can accept that: open Mr. Code here with mrcode -c.")
		}
		m.testsTold = task.ID + list
		return "The check passed, but the tests got weaker in this task.\nPut back what was lost. A change is right: say why and run the check again; the owner is asked." + list, nil
	}
	m.testsTold = ""
	accepted, err := m.project.ApproveCommand(ctx, testWatchAction, fmt.Sprintf("Task %s's check passed, but review these changes to the tests:%s", task.ID, list))
	if err != nil {
		return "", err
	}
	if !accepted {
		return "The owner sent this back: the tests changed. Put back what was lost, or make the code pass the tests as they were:" + list, nil
	}
	return "", m.acceptTests(plan, task.ID, after)
}

// acceptTests makes the tests the owner accepted the measure for this task,
// and for every other task that had lost nothing before this one started. A
// task with a loss of its own keeps its measure, so that loss still shows.
func (m *model) acceptTests(plan spec.Spec, taskID string, after testCensus) error {
	read := func(id string) (census testCensus, ok bool) {
		data, err := os.ReadFile(m.censusPath(plan.ID, id))
		return census, err == nil && json.Unmarshal(data, &census) == nil
	}
	started, _ := read(taskID)
	data, err := json.Marshal(after)
	if err != nil {
		return err
	}
	for _, task := range plan.Tasks {
		if task.ID != taskID {
			if theirs, ok := read(task.ID); !ok || len(weakenedSince(theirs, started)) > 0 {
				continue
			}
		}
		if err := writeState(m.censusPath(plan.ID, task.ID), data, false); err != nil {
			return err
		}
	}
	return nil
}

const testWatchAction = "Test watch"
