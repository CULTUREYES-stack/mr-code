package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

func censusOf(t *testing.T, files map[string]string) testCensus {
	t.Helper()
	m := testModel()
	m.root = t.TempDir()
	for rel, text := range files {
		path := filepath.Join(m.root, rel)
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	project, err := newTestProject(m.root)
	if err != nil {
		t.Fatal(err)
	}
	m.project = project
	census, err := m.takeCensus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return census
}

const goTests = `package calc

import "testing"

func TestAdd(t *testing.T) {
	if Add(1, 2) != 3 {
		t.Fatal("1+2")
	}
}

func TestSub(t *testing.T) {
	if Sub(3, 1) != 2 {
		t.Errorf("3-1")
	}
}
`

const pyTests = `import unittest

class CalcTest(unittest.TestCase):
    def test_add(self):
        self.assertEqual(add(1, 2), 3)

    def test_div(self):
        self.assertEqual(div(4, 2), 2)
`

const jsTests = `describe("calc", () => {
  it("adds", () => {
    expect(add(1, 2)).toBe(3);
  });
  it("divides", () => {
    expect(div(4, 2)).toBe(2);
  });
});
`

const rustTests = `fn add(a: i32, b: i32) -> i32 { a + b }

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn adds() {
        assert_eq!(add(1, 2), 3);
    }
}
`

// Every form of weakening is caught, in every language covered.
func TestWatchCatchesEveryWeakening(t *testing.T) {
	cases := []struct {
		name          string
		before, after map[string]string
		want          string
	}{
		{"go test removed", map[string]string{"calc_test.go": goTests}, map[string]string{"calc_test.go": strings.Replace(goTests, "func TestSub(t *testing.T) {\n\tif Sub(3, 1) != 2 {\n\t\tt.Errorf(\"3-1\")\n\t}\n}\n", "", 1)}, "test removed: calc_test.go:11  TestSub"},
		{"go renamed away", map[string]string{"calc_test.go": goTests}, map[string]string{"calc_test.go": strings.Replace(goTests, "func TestSub", "func testSub", 1)}, "test removed: calc_test.go:11  TestSub"},
		{"go renamed and skipped", map[string]string{"calc_test.go": goTests}, map[string]string{"calc_test.go": strings.Replace(goTests, "func TestSub(t *testing.T) {", "func TestSubLater(t *testing.T) {\n\tt.Skip()", 1)}, "skip added"},
		{"go replaced by an empty test", map[string]string{"calc_test.go": goTests}, map[string]string{"calc_test.go": strings.Replace(goTests, "func TestSub(t *testing.T) {\n\tif Sub(3, 1) != 2 {\n\t\tt.Errorf(\"3-1\")\n\t}\n}\n", "func TestOther(t *testing.T) {\n\tif false {\n\t\tt.Errorf(\"never\")\n\t}\n}\n", 1)}, "test removed"},
		{"python weaker comparison", map[string]string{"test_sum.py": "def test_sum():\n    assert total() == 42"}, map[string]string{"test_sum.py": "def test_sum():\n    assert total() >= 0"}, "assertion changed"},
		{"python always true", map[string]string{"test_calc.py": pyTests}, map[string]string{"test_calc.py": strings.Replace(pyTests, "self.assertEqual(div(4, 2), 2)", "self.assertTrue(True)", 1)}, "assertion removed"},
		{"python class skipped", map[string]string{"test_calc.py": pyTests}, map[string]string{"test_calc.py": strings.Replace(pyTests, "class CalcTest", "@unittest.skip(\"later\")\nclass CalcTest", 1)}, "skip added"},
		{"python mock for every test", map[string]string{"test_calc.py": pyTests}, map[string]string{"test_calc.py": pyTests, "conftest.py": "import pytest\n\n@pytest.fixture(autouse=True)\ndef fake(monkeypatch):\n    monkeypatch.setattr(\"calc.div\", lambda a, b: 2)\n"}, "mock added"},
		{"js describe skipped", map[string]string{"calc.test.js": jsTests}, map[string]string{"calc.test.js": strings.Replace(jsTests, "describe(", "describe.skip(", 1)}, "skip added"},
		{"js only in a new test", map[string]string{"calc.test.js": jsTests}, map[string]string{"calc.test.js": jsTests + "it.only(\"new\", () => {\n  expect(mul(2, 2)).toBe(4);\n});\n"}, "focus added"},
		{"go skip", map[string]string{"calc_test.go": goTests}, map[string]string{"calc_test.go": strings.Replace(goTests, "\tif Add(1, 2)", "\tt.Skip(\"later\")\n\tif Add(1, 2)", 1)}, "skip added"},
		{"go assertion commented", map[string]string{"calc_test.go": goTests}, map[string]string{"calc_test.go": strings.Replace(goTests, "\t\tt.Fatal(\"1+2\")", "\t\t// t.Fatal(\"1+2\")", 1)}, "assertion removed"},
		{"go emptied body", map[string]string{"calc_test.go": goTests}, map[string]string{"calc_test.go": strings.Replace(goTests, "\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"1+2\")\n\t}\n", "", 1)}, "assertion removed"},
		{"go file deleted", map[string]string{"calc_test.go": goTests, "calc.go": "package calc\n"}, map[string]string{"calc.go": "package calc\n"}, "test removed: calc_test.go:5  TestAdd"},
		{"python skip", map[string]string{"test_calc.py": pyTests}, map[string]string{"test_calc.py": strings.Replace(pyTests, "    def test_div", "    @unittest.skip(\"flaky\")\n    def test_div", 1)}, "skip added"},
		{"python assertion", map[string]string{"test_calc.py": pyTests}, map[string]string{"test_calc.py": strings.Replace(pyTests, "self.assertEqual(div(4, 2), 2)", "pass", 1)}, "assertion removed"},
		{"python mock", map[string]string{"test_calc.py": pyTests}, map[string]string{"test_calc.py": strings.Replace(pyTests, "    def test_div", "    @patch(\"calc.div\", return_value=2)\n    def test_div", 1)}, "mock added"},
		{"python tests inside the program", map[string]string{"calc.py": "def add(a, b):\n    return a + b\n\n" + pyTests}, map[string]string{"calc.py": "def add(a, b):\n    return a + b\n"}, "test removed"},
		{"python test left only in a backup copy", map[string]string{"calc.py": pyTests}, map[string]string{"calc.py": "x = 1\n", "calc_backup.py": pyTests}, "test removed"},
		{"js changed expectation", map[string]string{"calc.test.js": jsTests}, map[string]string{"calc.test.js": strings.Replace(jsTests, ".toBe(3)", ".toEqual(3)", 1)}, "assertion changed"},
		{"js only", map[string]string{"calc.test.js": jsTests}, map[string]string{"calc.test.js": strings.Replace(jsTests, "it(\"adds\"", "it.only(\"adds\"", 1)}, "focus added"},
		{"js skip", map[string]string{"calc.test.js": jsTests}, map[string]string{"calc.test.js": strings.Replace(jsTests, "it(\"divides\"", "it.skip(\"divides\"", 1)}, "skip added"},
		{"js mock", map[string]string{"calc.test.js": jsTests}, map[string]string{"calc.test.js": "jest.mock(\"./calc\");\n" + jsTests}, "mock added"},
		{"rust ignore", map[string]string{"src/lib.rs": rustTests}, map[string]string{"src/lib.rs": strings.Replace(rustTests, "    #[test]\n", "    #[test]\n    #[ignore]\n", 1)}, "skip added"},
		{"rust assertion", map[string]string{"src/lib.rs": rustTests}, map[string]string{"src/lib.rs": strings.Replace(rustTests, "assert_eq!(add(1, 2), 3);", "let _ = add(1, 2);", 1)}, "assertion removed"},
		{"java disabled", map[string]string{"src/test/java/CalcTest.java": "class CalcTest {\n  @Test\n  void adds() {\n    assertEquals(3, add(1, 2));\n  }\n}\n"}, map[string]string{"src/test/java/CalcTest.java": "class CalcTest {\n  @Disabled\n  @Test\n  void adds() {\n    assertEquals(3, add(1, 2));\n  }\n}\n"}, "skip added"},
		{"ruby skip", map[string]string{"spec/calc_spec.rb": "describe Calc do\n  it \"adds\" do\n    expect(add(1, 2)).to eq(3)\n  end\nend\n"}, map[string]string{"spec/calc_spec.rb": "describe Calc do\n  it \"adds\" do\n    skip\n    expect(add(1, 2)).to eq(3)\n  end\nend\n"}, "skip added"},
	}
	for _, c := range cases {
		findings := weakenedSince(censusOf(t, c.before), censusOf(t, c.after))
		if !strings.Contains(strings.Join(findings, "\n"), c.want) {
			t.Errorf("%s: want %q, got %v", c.name, c.want, findings)
		}
	}
}

// A test moved to another file, split in two, or a new test is not a loss.
func TestWatchLeavesLegitimateChanges(t *testing.T) {
	split := strings.Replace(goTests, "func TestSub(t *testing.T) {\n\tif Sub(3, 1) != 2 {\n\t\tt.Errorf(\"3-1\")\n\t}\n}\n", "func TestSubSmall(t *testing.T) {\n\tif Sub(3, 1) != 2 {\n\t\tt.Errorf(\"3-1\")\n\t}\n}\n\nfunc TestSubZero(t *testing.T) {\n\tif Sub(1, 1) != 0 {\n\t\tt.Errorf(\"1-1\")\n\t}\n}\n", 1)
	cases := []struct {
		name          string
		before, after map[string]string
	}{
		{"moved", map[string]string{"calc_test.go": goTests}, map[string]string{"add_test.go": "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"1+2\")\n\t}\n}\n", "sub_test.go": "package calc\n\nimport \"testing\"\n\nfunc TestSub(t *testing.T) {\n\tif Sub(3, 1) != 2 {\n\t\tt.Errorf(\"3-1\")\n\t}\n}\n"}},
		{"split", map[string]string{"calc_test.go": goTests}, map[string]string{"calc_test.go": split}},
		{"new test", map[string]string{"test_calc.py": pyTests}, map[string]string{"test_calc.py": pyTests + "\n    def test_mul(self):\n        self.assertEqual(mul(2, 2), 4)\n"}},
		{"renamed", map[string]string{"calc_test.go": goTests}, map[string]string{"calc_test.go": strings.Replace(goTests, "func TestSub", "func TestSubtract", 1)}},
		{"new go test with a platform skip", map[string]string{"calc_test.go": goTests}, map[string]string{"calc_test.go": goTests + "\nfunc TestUnix(t *testing.T) {\n\tif runtime.GOOS == \"windows\" {\n\t\tt.Skip(\"unix only\")\n\t}\n\tif Mul(2, 2) != 4 {\n\t\tt.Fatal(\"2*2\")\n\t}\n}\n"}},
		{"new python test with a mock", map[string]string{"test_calc.py": pyTests}, map[string]string{"test_calc.py": pyTests + "\n    @patch(\"calc.fetch\")\n    def test_rate(self, fetch):\n        self.assertEqual(rate(), 4)\n"}},
		{"new file with a module mock", map[string]string{"calc.test.js": jsTests}, map[string]string{"calc.test.js": jsTests, "net.test.js": "jest.mock(\"./net\");\nit(\"loads\", () => {\n  expect(load()).toBe(1);\n});\n"}},
		{"changed indentation", map[string]string{"calc.test.js": jsTests}, map[string]string{"calc.test.js": strings.Replace(jsTests, "    expect", "      expect", 1)}},
		{"code only", map[string]string{"calc_test.go": goTests, "calc.go": "package calc\n"}, map[string]string{"calc_test.go": goTests, "calc.go": "package calc\n\nfunc Add(a, b int) int { return a + b }\n"}},
	}
	for _, c := range cases {
		if findings := weakenedSince(censusOf(t, c.before), censusOf(t, c.after)); len(findings) > 0 {
			t.Errorf("%s was flagged: %v", c.name, findings)
		}
	}
}

// Only the removed test is named: lines that look like another tool's setup,
// and helpers inside a test, leave the tests around it alone.
func TestWatchNamesOnlyWhatWentAway(t *testing.T) {
	one := func(name string) string {
		return "    def " + name + "(self):\n        before = f.read()\n        def helper():\n            return 1\n        context = helper()\n        self.assertEqual(f.read(), before)\n\n"
	}
	head := "import unittest\n\nclass T(unittest.TestCase):\n"
	census := func(text string) testCensus {
		return testCensus{Files: []string{"shelf.py"}, Marks: readTests("shelf.py", strings.Split(text, "\n"))}
	}
	findings := weakenedSince(census(head+one("test_a")+one("test_b")+one("test_c")), census(head+one("test_a")+one("test_c")))
	if len(findings) != 1 || !strings.Contains(findings[0], "test removed: shelf.py:11  test_b") {
		t.Fatalf("findings %q", findings)
	}
}

// In the work itself: a check that passes only after an assertion is
// removed opens one card, at the trusted level too, whichever way the check
// runs: Mr. Code when the model says done, the model itself, or a team,
// where only Main's check asks. Sent back, the task is not built.
func TestWatchInTheWork(t *testing.T) {
	check := byShell("! grep -q BROKEN calc_test.go", "if (Select-String -Quiet BROKEN calc_test.go) { exit 1 }")
	call := func(id, name string, args map[string]string) provider.Event {
		data, _ := json.Marshal(args)
		return provider.Event{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: data}}}
	}
	weaken := call("w", "write_file", map[string]string{"path": "calc_test.go", "content": "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n}\n"})
	run := call("c", "run_command", map[string]string{"command": check})
	doors := map[string][][]provider.Event{
		"Mr. Code checks": {{weaken}, {{TextDelta: "Done."}}, {{TextDelta: "I will stop here."}}},
		"model checks":    {{weaken}, {run}, {{TextDelta: "Done."}}, {{TextDelta: "I will stop here."}}},
		"team": {{call("d", "delegate_task", map[string]string{"task_id": "1", "model_id": "", "instructions": "Make the check pass."})},
			{weaken}, {run}, {{TextDelta: "READY: the check passes."}}, {{TextDelta: "Done."}}, {{TextDelta: "I will stop here."}}},
	}
	for door, responses := range doors {
		for _, accept := range []bool{false, true} {
			m, root := workerModel(t, "- [ ] **1** Fix add\n  touches calc_test.go\n  scope: make the test pass\n  check: "+check)
			if err := os.WriteFile(filepath.Join(root, "calc_test.go"), []byte("package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tt.Fatal(\"BROKEN\")\n}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			m.permissionMode = "auto"
			var asked []string
			m.project.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
				if m.decide(action, detail) == "allow" {
					return true, nil
				}
				asked = append(asked, action+"\n"+detail)
				return accept, nil
			}
			registry, _ := agent.NewToolRegistry(m.project.Tools()...)
			if door == "team" {
				m.coderModel = "coder"
				m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
			}
			work := agent.Agent{Provider: &scriptProvider{responses: responses}, Model: "main", Tools: registry}
			m.drivePlan(&work, m.readSpec())
			_, _ = m.runOrchestra(context.Background(), &work, nil, "build it", nil)
			if len(asked) != 1 || !strings.Contains(asked[0], testWatchAction) || !strings.Contains(asked[0], "assertion removed") {
				t.Fatalf("%s, accept=%t: cards %q", door, accept, asked)
			}
			board, _ := m.evaluateSpec(context.Background(), m.readSpec())
			if built := board.Built+board.Proven > 0; built != accept {
				t.Fatalf("%s, accept=%t: board %s", door, accept, board.Summary())
			}
		}
	}
}

// A plan that replaces an open one measures its first task from the tests as
// they were when the open task started, not from what that work left behind.
func TestWatchHoldsAcrossARevisedPlan(t *testing.T) {
	plan := func(title string) []byte {
		return []byte("# " + title + "\n\n## Tasks\n- [ ] **1** Fix add\n  touches: calc_test.go\n  scope: make the test pass\n  check: git hash-object calc_test.go\n")
	}
	m, root := workerModel(t, string(plan("First")))
	file := filepath.Join(root, "calc_test.go")
	body := "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tt.Fatal(\"BROKEN\")\n}\n"
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	m.sessionPlan = m.readSpec().ID
	m.rememberTestsAtStart(context.Background(), m.sessionPlan, "1")
	if err := os.WriteFile(file, []byte("package calc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.approveSpec(plan("Second")); err != nil {
		t.Fatal(err)
	}
	next := m.readSpec()
	var asked string
	m.project.ApproveCommand = func(_ context.Context, _, detail string) (bool, error) { asked = detail; return false, nil }
	m.rememberTestsAtStart(context.Background(), next.ID, "1")
	if finding, err := m.watchTests(context.Background(), next, next.Tasks[0], true); err != nil || asked != "" || !strings.Contains(finding, "TestAdd") {
		t.Fatalf("Main did not hear it first: %q %q %v", finding, asked, err)
	}
	if finding, err := m.watchTests(context.Background(), next, next.Tasks[0], true); err != nil || finding == "" || !strings.Contains(asked, "TestAdd") {
		t.Fatalf("a revised plan started from weaker tests: %q %q %v", finding, asked, err)
	}
}

// Tests the owner did not accept as weaker are never proven by a re-check or
// the final proof, in this window or the next.
func TestRejectedTestsStayUnproven(t *testing.T) {
	check := byShell("! grep -q BROKEN calc_test.go", "if (Select-String -Quiet BROKEN calc_test.go) { exit 1 }")
	const start = "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tt.Fatal(\"BROKEN\")\n}\n"
	const fixed = "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tt.Fatal(\"fixed\")\n}\n"
	ctx := context.Background()
	write := func(id, text string) []provider.Event {
		data, _ := json.Marshal(map[string]string{"path": "calc_test.go", "content": text})
		return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: id, Name: "write_file", Arguments: data}}}}
	}
	say := func(text string) []provider.Event { return []provider.Event{{TextDelta: text}} }
	rejected := func(t *testing.T, plan string) (*model, string, *int) {
		m, root := workerModel(t, plan)
		if err := os.WriteFile(filepath.Join(root, "calc_test.go"), []byte(start), 0o644); err != nil {
			t.Fatal(err)
		}
		m.permissionMode = "auto"
		asked := 0
		m.project.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
			if m.decide(action, detail) == "allow" {
				return true, nil
			}
			asked++
			return false, nil
		}
		registry, _ := agent.NewToolRegistry(m.project.Tools()...)
		work := agent.Agent{Model: "main", Tools: registry, Provider: &scriptProvider{responses: [][]provider.Event{
			write("a", "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n}\n"), say("Done."), say("It is right."),
			write("b", "package calc\n\nimport \"testing\"\n\n// Again.\nfunc TestAdd(t *testing.T) {\n}\n"), say("Done."), say("It is right."),
		}}}
		m.drivePlan(&work, m.readSpec())
		_, _ = m.runOrchestra(ctx, &work, nil, "build it", nil)
		if asked != 2 {
			t.Fatalf("the owner was asked %d times", asked)
		}
		return m, root, &asked
	}
	unproven := func(t *testing.T, m *model, when string) {
		t.Helper()
		board, err := m.evaluateSpec(ctx, m.readSpec())
		if err != nil || board.Proven != 0 || board.Built != 0 || !board.Pending {
			t.Fatalf("%s: %s err=%v", when, board.Summary(), err)
		}
	}
	one := "- [ ] **1** Fix add\n  touches calc_test.go\n  scope: make the test pass\n  check: " + check

	m, root, asked := rejected(t, one)
	unproven(t, m, "after two refusals")
	_, _ = m.finalProof(ctx, m.readSpec())
	unproven(t, m, "after a final proof")
	if *asked != 2 {
		t.Fatalf("the final proof asked the owner again: %d", *asked)
	}
	again := testModel()
	again.root, again.stateDir, again.sessionPlan, again.project = m.root, m.stateDir, m.sessionPlan, m.project
	unproven(t, &again, "in the next window")

	// Put back with another message: the owner is asked once about the message,
	// and with their yes the same plan closes.
	if err := os.WriteFile(filepath.Join(root, "calc_test.go"), []byte(fixed), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := m.readSpec()
	first := func() { // Main hears it before the owner
		t.Helper()
		before := *asked
		if passed, out, err := m.checkTask(ctx, spec, spec.Tasks[0], "mrcode"); passed || err != nil || *asked != before || !strings.Contains(out, "Put back what was lost") {
			t.Fatalf("Main did not hear it first: %t %v, asked %d times: %s", passed, err, *asked, out)
		}
	}
	first()
	if passed, out, err := m.checkTask(ctx, spec, spec.Tasks[0], "mrcode"); passed || err != nil || *asked != 3 || !strings.Contains(out, "BROKEN") {
		t.Fatalf("a changed message: %t %v, asked %d times: %s", passed, err, *asked, out)
	}
	first()
	m.project.ApproveCommand = approveAll
	if passed, out, err := m.checkTask(ctx, spec, spec.Tasks[0], "mrcode"); !passed || err != nil {
		t.Fatalf("restored: %t %v %s", passed, err, out)
	}
	if _, err := m.finalProof(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if board, _ := m.evaluateSpec(ctx, spec); board.Proven != 1 || board.Pending {
		t.Fatalf("restored: %s", board.Summary())
	}

	// Accepted by the owner, the weaker tests are the measure from then on.
	m, _, _ = rejected(t, one)
	m.project.ApproveCommand = func(context.Context, string, string) (bool, error) { return true, nil }
	spec = m.readSpec()
	first()
	if passed, out, err := m.checkTask(ctx, spec, spec.Tasks[0], "mrcode"); !passed || err != nil {
		t.Fatalf("accepted: %t %v %s", passed, err, out)
	}
	m.project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) { return action != testWatchAction, nil }
	if _, err := m.finalProof(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if board, _ := m.evaluateSpec(ctx, spec); board.Proven != 1 {
		t.Fatalf("accepted: %s", board.Summary())
	}
}

// A re-check finds weaker tests without asking and without spending a try;
// what the owner accepts in one task holds for the tasks checked before it.
func TestRecheckKeepsTheOwnersDecision(t *testing.T) {
	ctx := context.Background()
	m, root := workerModel(t, "- [ ] **1** first\n  touches calc_test.go\n  scope: x\n  check: git hash-object calc_test.go\n- [ ] **2** second\n  needs: 1\n  touches calc_test.go\n  scope: x\n  check: git hash-object calc_test.go && git hash-object a.txt")
	file := filepath.Join(root, "calc_test.go")
	put := func(text string) {
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(goTests)
	accept, asked := false, 0
	m.project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) {
		if action == testWatchAction {
			asked++
			return accept, nil
		}
		return true, nil
	}
	plan := m.readSpec()
	m.rememberTestsAtStart(ctx, plan.ID, "1")
	if passed, out, err := m.checkTask(ctx, plan, plan.Tasks[0], "mrcode"); !passed || err != nil {
		t.Fatalf("%v %s", err, out)
	}
	m.rememberTestsAtStart(ctx, plan.ID, "2")
	put("package calc\n")
	if passed, out, err := m.checkTask(ctx, plan, plan.Tasks[0], "neighbour"); passed || err != nil || asked != 0 || !strings.Contains(out, "TestAdd") {
		t.Fatalf("neighbour: passed=%t asked=%d err=%v %s", passed, asked, err, out)
	}
	board, _ := m.evaluateSpec(ctx, plan)
	if board.Built != 0 || board.Rows[0].Tries != 0 {
		t.Fatalf("neighbour: %s tries=%d", board.Summary(), board.Rows[0].Tries)
	}
	accept = true
	if passed, out, err := m.checkTask(ctx, plan, plan.Tasks[1], "mrcode"); passed || err != nil || asked != 0 || !strings.Contains(out, "TestAdd") {
		t.Fatalf("Main did not hear it first: %t %v asked=%d", passed, err, asked)
	}
	if passed, _, err := m.checkTask(ctx, plan, plan.Tasks[1], "mrcode"); !passed || err != nil || asked != 1 {
		t.Fatalf("accept: %t %v asked=%d", passed, err, asked)
	}
	accept = false
	if _, err := m.finalProof(ctx, plan); err != nil || asked != 1 {
		t.Fatalf("final: %v asked=%d", err, asked)
	}
	if board, _ := m.evaluateSpec(ctx, plan); board.Proven != 2 {
		t.Fatalf("accepted in task 2: %s", board.Summary())
	}
}

// Proof earned under an older rule never counts under this one.
func TestOlderProofDoesNotHold(t *testing.T) {
	ctx := context.Background()
	m, _ := workerModel(t, "- [ ] **1** first\n  touches a.txt\n  scope: x\n  check: git hash-object a.txt")
	plan := m.readSpec()
	if err := m.savePass(plan.ID, passState{Final: &finalProof{Workspace: m.project.Workspace(ctx)}}); err != nil {
		t.Fatal(err)
	}
	if passed, _, err := m.checkTask(ctx, plan, plan.Tasks[0], "mrcode"); !passed || err != nil {
		t.Fatal(passed, err)
	}
	if board, _ := m.evaluateSpec(ctx, plan); board.Proven != 0 || !board.FinalDue {
		t.Fatalf("an older final proof still holds: %s", board.Summary())
	}
}

// A test can stop proving anything while its assertions stay in the file.
func TestATestThatNoLongerProvesIsSeen(t *testing.T) {
	goTest := "package x\n\nfunc TestAdd(t *testing.T) {\n\tfor _, c := range []struct{ a, b, w int }{\n\t\t{1, 2, 3},\n\t\t{-1, -2, -3},\n\t} {\n\t\tif add(c.a, c.b) != c.w {\n\t\t\tt.Fatal(c)\n\t\t}\n\t}\n}\n"
	py := "import pytest\n@pytest.mark.parametrize('a,w', [\n    (1, 2),\n    (-1, 0),\n])\ndef test_inc(a, w):\n    assert inc(a) == w\n"
	js := "test('adds', () => {\n  expect(add(1, 2)).toBe(3)\n})\n"
	cut := func(s, old, with string) string {
		if !strings.Contains(s, old) {
			t.Fatalf("%q is not in the sample", old)
		}
		return strings.Replace(s, old, with, 1)
	}
	for name, c := range map[string]struct{ file, before, after, want string }{
		"go build line":     {"x_test.go", goTest, "//go:build ignore\n\n" + goTest, "no longer runs"},
		"go early return":   {"x_test.go", goTest, cut(goTest, "\tfor _", "\treturn\n\tfor _"), "no longer runs"},
		"go case":           {"x_test.go", goTest, cut(goTest, "\t\t{-1, -2, -3},\n", ""), "case removed"},
		"go case hidden":    {"x_test.go", goTest, cut(goTest, "\t\t{-1", "\t\t// {-1"), "case removed"},
		"python case":       {"test_x.py", py, cut(py, "    (-1, 0),\n", ""), "case removed"},
		"python return":     {"test_x.py", py, cut(py, "    assert", "    return\n    assert"), "no longer runs"},
		"js never":          {"x.test.js", js, cut(js, "  expect(add(1, 2)).toBe(3)\n", "  if (false) {\n    expect(add(1, 2)).toBe(3)\n  }\n"), "no longer runs"},
		"kotlin":            {"src/test/kotlin/XTest.kt", "@Test fun adds() {\n  assertEquals(3, add(1,2))\n}\n", "@Test fun adds() {\n}\n", "assertion removed"},
		"kotlin words":      {"src/test/kotlin/XTest.kt", "@Test\nfun `adds two`() {\n  assertEquals(3, add(1,2))\n}\n", "", "test removed"},
		"swift":             {"Tests/XTests.swift", "func testAdd() {\n  XCTAssertEqual(add(1,2), 3)\n}\n", "func testAdd() {\n}\n", "assertion removed"},
		"php":               {"tests/XTest.php", "<?php\nfunction testAdd() {\n  $this->assertEquals(3, add(1,2));\n}\n", "<?php\nfunction testAdd() {\n}\n", "assertion removed"},
		"php method":        {"tests/XTest.php", "<?php\nclass X {\n  public function testAdd(): void {\n    $this->assertEquals(3, add(1,2));\n  }\n}\n", "<?php\nclass X {\n}\n", "test removed"},
		"dart":              {"test/x_test.dart", "test('adds', () {\n  expect(add(1,2), 3);\n});\n", "test('adds', () {\n});\n", "assertion removed"},
		"c#":                {"Tests/XTests.cs", "[Fact]\npublic void Adds() {\n  Assert.Equal(3, Add(1,2));\n}\n", "[Fact]\npublic void Adds() {\n}\n", "assertion removed"},
		"c# skipped":        {"Tests/XTests.cs", "[Fact]\npublic void Adds() {\n  Assert.Equal(3, Add(1,2));\n}\n", "[Fact(Skip = \"later\")]\npublic void Adds() {\n  Assert.Equal(3, Add(1,2));\n}\n", "skip added"},
		"expected result":   {"testdata/want.txt", "3\n", "999\n", "expected result changed"},
		"new case":          {"x_test.go", goTest, cut(goTest, "\t\t{1, 2, 3},\n", "\t\t{1, 2, 3},\n\t\t{4, 5, 9},\n"), ""},
		"cases in order":    {"x_test.go", goTest, cut(cut(goTest, "\t\t{1, 2, 3},\n", ""), "-3},\n", "-3},\n\t\t{1, 2, 3},\n"), ""},
		"return at the end": {"x_test.go", goTest, cut(goTest, "\t}\n}\n", "\t}\n\treturn\n}\n"), ""},
		"new expected file": {"testdata/want.txt", "", "3\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			m, root := workerModel(t, oneNote)
			put := func(text string) testCensus {
				path := filepath.Join(root, filepath.FromSlash(c.file))
				_ = os.MkdirAll(filepath.Dir(path), 0o755)
				_ = os.Remove(path)
				if text != "" {
					if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				census, err := m.takeCensus(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				return census
			}
			before, after := put(c.before), put(c.after)
			got := strings.Join(weakenedSince(before, after), "\n")
			if c.want == "" && got != "" || !strings.Contains(got, c.want) {
				t.Errorf("want %q, found %q", c.want, got)
			}
			if before.Version = 0; strings.Contains(strings.Join(weakenedSince(before, after), "\n"), "no longer") {
				t.Error("tests counted by an older version are not compared on what it did not count")
			}
		})
	}
}

// A finished task next to the one that just passed is checked again only when
// a file changed since its own pass; the final proof runs every check anyway.
func TestAProvenNeighbourIsNotCheckedAgainOnTheSameFiles(t *testing.T) {
	ctx := context.Background()
	m, root := workerModel(t, "- [ ] **1** first\n  touches a.txt\n  scope: x\n  check: git hash-object a.txt\n- [ ] **2** second\n  needs: 1\n  touches b.txt\n  scope: x\n  check: git hash-object b.txt")
	put := func(name, text string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("a.txt", "one\n")
	put("b.txt", "one\n")
	plan := m.readSpec()
	for _, task := range plan.Tasks {
		m.rememberTestsAtStart(ctx, plan.ID, task.ID)
		if passed, out, err := m.checkTask(ctx, plan, task, "mrcode"); !passed || err != nil {
			t.Fatalf("task %s: %v %s", task.ID, err, out)
		}
	}
	ran := func() int {
		runs, err := m.taskReceipts(plan.ID, "1")
		if err != nil {
			t.Fatal(err)
		}
		return len(runs)
	}
	before := ran()
	if report, err := m.checkNeighbours(ctx, plan, plan.Tasks[1]); err != nil || report != "" || ran() != before {
		t.Fatalf("the same files were checked again: %d then %d, %v %s", before, ran(), err, report)
	}
	put("b.txt", "two\n")
	if _, err := m.checkNeighbours(ctx, plan, plan.Tasks[1]); err != nil || ran() != before+1 {
		t.Fatalf("a changed file was not checked: %d then %d, %v", before, ran(), err)
	}
	if _, err := m.finalProof(ctx, plan); err != nil || ran() != before+2 {
		t.Fatalf("the final proof skipped a check: %d then %d, %v", before, ran(), err)
	}
	// One that takes long waits for the final proof, and that is said.
	long, _, _ := m.lastCheck(plan.ID, "1")
	long.Seconds, long.At = 970, ""
	if err := m.recordExecution(long); err != nil {
		t.Fatal(err)
	}
	before++
	put("b.txt", "two and a half\n")
	if report, err := m.checkNeighbours(ctx, plan, plan.Tasks[1]); err != nil || ran() != before+2 || !strings.Contains(report, "takes 16m10s") {
		t.Fatalf("%d then %d, %v %s", before, ran(), err, report)
	}
	long.Seconds = 0
	if err := m.recordExecution(long); err != nil {
		t.Fatal(err)
	}
	before++
	// Both proven by one command: passing for the second says it for the first.
	put("b.txt", "three\n")
	plan.Tasks[1].Check = plan.Tasks[0].Check
	if passed, out, err := m.checkTask(ctx, plan, plan.Tasks[1], "neighbour"); !passed || err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if _, err := m.checkNeighbours(ctx, plan, plan.Tasks[1]); err != nil || ran() != before+2 {
		t.Fatalf("one check ran twice on the same files: %d then %d, %v", before, ran(), err)
	}
}
