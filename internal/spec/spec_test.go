package spec

import (
	"strings"
	"testing"
)

func TestDraftReadsFencedModelReply(t *testing.T) {
	body := "SPEC — Receipt CLI\n\n1. OBJECTIVE\nApply the discount once.\n\n3. TASKS\n\n" +
		"- [ ] **1** Receipt discount CLI and tests\n" +
		"      needs — nothing (first task)\n" +
		"      touches go.mod, main.go, main_test.go\n" +
		"      scope: implement the receipt CLI.\n" +
		"      check: go test ./...\n"
	fenced := "Project is empty. Spec below.\n\n" + "```\n" + body + "```"
	draft, parsed := Draft(fenced)
	if draft != body || len(parsed.Tasks) != 1 || parsed.Tasks[0].Check != "go test ./..." {
		t.Fatalf("draft=%q tasks=%+v", draft, parsed.Tasks)
	}
	if len(Parse(fenced).Tasks) != 0 || Parse(draft).ID != parsed.ID {
		t.Fatal("the reviewed draft must use the same blueprint parser and hash")
	}
	for _, invalid := range []string{fenced + "\n" + fenced, "Example:\n```go\n" + body + "```"} {
		if _, parsed := Draft(invalid); len(parsed.Tasks) != 0 {
			t.Fatal("an ambiguous or code example was accepted as a draft")
		}
	}
}

// TestTaskParse proves the engine reads the owner's own blueprint: every task
// with its wires, scopes and checks. A task without a check is kept and marked
// unproved rather than silently dropped.
func TestTaskParse(t *testing.T) {
	text := `# Tasks

- [ ] **1.1 Read tasks**
      needs —
      touches internal/spec/
      scope: parse name, needs, touches, scope and check.
      check: go test ./internal/spec

- [ ] **1.2 Order is enforced**
      needs 1.1
      touches cmd/mrcode/job.go
      scope: no task starts early.
      check: go test ./cmd/mrcode -run TestTaskOrder

- [ ] **1.3 A decision without a command**
      needs 1.1
      touches DESIGN.md
      scope: preference, owner judges.
`
	s := Parse(text)
	if len(s.Tasks) != 3 {
		t.Fatalf("read %d tasks, want 3", len(s.Tasks))
	}
	first := s.Tasks[0]
	if first.ID != "1.1" || first.Name != "Read tasks" {
		t.Fatalf("first task is %+v", first)
	}
	if len(first.Needs) != 0 {
		t.Fatalf("a dash means no wire, got %v", first.Needs)
	}
	if len(first.Touches) != 1 || first.Touches[0] != "internal/spec/" {
		t.Fatalf("touches = %v", first.Touches)
	}
	if first.Check == "" || first.Unproved {
		t.Fatalf("first task should be proved by a command: %+v", first)
	}
	second := s.Tasks[1]
	if len(second.Needs) != 1 || second.Needs[0] != "1.1" {
		t.Fatalf("second task needs 1.1, got %v", second.Needs)
	}
	third := s.Tasks[2]
	if !third.Unproved {
		t.Fatal("a task without a check must be marked unproved, not dropped")
	}
	if s.ID == "" {
		t.Fatal("no spec id")
	}
}

// TestWiresOrdersTheWork covers the agenda: what must be proven first, and what
// stands on a task.
func TestWiresOrdersTheWork(t *testing.T) {
	text := `- [ ] **1** root
      needs —
      check: true
- [ ] **2** second
      needs 1
      check: true
- [ ] **3** third
      needs 2
      check: true
- [ ] **9** beside
      needs 1
      check: true
`
	s := Parse(text)
	if got := s.Standing("3"); len(got) != 2 || got[0] != "1" || got[1] != "2" {
		t.Fatalf("standing for 3 = %v, want [1 2]", got)
	}
	if got := s.Depending("2"); len(got) != 1 || got[0] != "3" {
		t.Fatalf("depending on 2 = %v, want [3]", got)
	}
	if got := s.Depending("1"); len(got) != 3 {
		t.Fatalf("depending on 1 = %v, want 2, 3 and 9", got)
	}
}

// TestModelWrittenForms covers the shapes models actually write: a name inside
// the bold, a name after it, backticks around paths, and prose inside a check.
// A plan that cannot be read cannot be approved, so the reader must tolerate
// what the planner really produces.
func TestModelWrittenForms(t *testing.T) {
	text := "### Tasks\n" +
		"- [ ] **1** Implement days of the week\n" +
		"      needs — (no dependencies)\n" +
		"      touches `main.go`\n" +
		"      scope: Write a Go program.\n" +
		"      check: Run `go run main.go` and verify the output lists the days.\n"
	s := Parse(text)
	if len(s.Tasks) != 1 {
		t.Fatalf("read %d tasks", len(s.Tasks))
	}
	task := s.Tasks[0]
	if task.Name != "Implement days of the week" {
		t.Fatalf("name = %q", task.Name)
	}
	if len(task.Needs) != 0 {
		t.Fatalf("a dash with a note must still mean no wire, got %v", task.Needs)
	}
	if len(task.Touches) != 1 || task.Touches[0] != "main.go" {
		t.Fatalf("touches = %v, want main.go without backticks", task.Touches)
	}
	if task.Check != "go run main.go" {
		t.Fatalf("check = %q, want the command from the backticks", task.Check)
	}
}

func TestModelScopeLabelKeepsTheActualFilename(t *testing.T) {
	draft := "- [ ] **1** Write greeting\n  touches the files it may change: greeting.txt\n  scope: keep one line\n  check: grep -qx FLOW_AUDIT_OK greeting.txt"
	spec := Parse(draft)
	task, ok := spec.Task("1")
	if !ok || len(task.Touches) != 1 || !task.AllowsPath("greeting.txt") || task.AllowsPath("other.txt") {
		t.Fatalf("the approved file scope was misread: %+v", task)
	}
}

// A check may be a script in a fenced block right under "check:"; a fence
// elsewhere is still not a check.
func TestCheckCanBeAScriptBlock(t *testing.T) {
	s := Parse("# x\n\n- [ ] **1** build\n      touches: a.py\n      scope: s\n      check:\n      ```sh\n      python3 a.py\n      test -f out\n      ```\n- [ ] **2** docs\n      touches: README.md\n      ```\n      not a check\n      ```\n")
	if got := s.Tasks[0].Check; got != "python3 a.py\ntest -f out" {
		t.Fatalf("script check = %q", got)
	}
	if s.Tasks[1].Check != "" {
		t.Fatalf("a fence that is not under check: became one: %q", s.Tasks[1].Check)
	}
}

// A script block opened on the check line itself is read whole, as it is
// opened under it; a fence that never closes fails validation.
func TestCheckBlockOpenedOnTheCheckLine(t *testing.T) {
	plan := "# p\n\n- [ ] **1** count\n      touches: note.py\n      check: ```\n             python3 -m unittest -q\n             test \"$(echo 1 | wc -l | tr -d ' ')\" = 1\n             ```\n- [ ] **2** next\n      check: true\n"
	s := Parse(plan)
	if len(s.Tasks) != 2 || s.Tasks[0].Check != "python3 -m unittest -q\ntest \"$(echo 1 | wc -l | tr -d ' ')\" = 1" || s.Tasks[1].Check != "true" {
		t.Fatalf("%+v", s.Tasks)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	stray := Spec{Tasks: []Task{{ID: "1", Check: "```"}}}
	if err := stray.Validate(); err == nil || !strings.Contains(err.Error(), "fence") {
		t.Fatalf("a lone fence passed validation: %v", err)
	}
}

// A check written as one command whose quote spans lines is read to the
// closing quote; a quote that never closes fails validation.
// "check: |" with the script set in under it is how YAML writes one.
func TestCheckAsAnIndentedBlock(t *testing.T) {
	s := Parse("# p\n\n- [ ] **1** build\n      touches: a.ts\n      check: |\n        set -eu\n        cat > b.ts <<'EOF'\n        const x = {\n          a: 1,\n        };\n        EOF\n\n        test -f b.ts\n      scope: the file\n- [ ] **2** next\n      check: true\n")
	want := "set -eu\ncat > b.ts <<'EOF'\nconst x = {\n  a: 1,\n};\nEOF\n\ntest -f b.ts"
	if len(s.Tasks) != 2 || s.Tasks[0].Check != want || s.Tasks[0].Scope != "the file" || s.Tasks[1].Check != "true" {
		t.Fatalf("%+v", s.Tasks)
	}
}

func TestCheckWithAQuoteOverSeveralLines(t *testing.T) {
	plan := "# p\n\n- [ ] **1** count\n      touches: wc.py\n      check: sh -e -c '\nprintf \"a b\\n\" > /tmp/in\n[ \"$(python3 wc.py /tmp/in)\" = \"2\" ]\n'\n- [ ] **2** next\n      check: true\n"
	s := Parse(plan)
	want := "sh -e -c '\nprintf \"a b\\n\" > /tmp/in\n[ \"$(python3 wc.py /tmp/in)\" = \"2\" ]\n'"
	if len(s.Tasks) != 2 || s.Tasks[0].Check != want || s.Tasks[1].Check != "true" {
		t.Fatalf("%+v", s.Tasks)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	commented := Parse("# p\n\n- [ ] **1** a\n      check: ```\n      # don't cache\n      true\n      ```\n")
	if err := commented.Validate(); err != nil || commented.Tasks[0].Check != "# don't cache\ntrue" {
		t.Fatalf("a comment's apostrophe broke the check: %v %q", err, commented.Tasks[0].Check)
	}
	broken := Parse("# p\n\n- [ ] **1** a\n      check: sh -c 'echo\n- [ ] **2** b\n      check: true\n")
	if len(broken.Tasks) != 2 {
		t.Fatalf("an open quote swallowed the next task: %+v", broken.Tasks)
	}
	if err := broken.Validate(); err == nil || !strings.Contains(err.Error(), "quote") {
		t.Fatalf("an open quote passed validation: %v", err)
	}
}

// A scope note that wraps onto a line starting with a field's word stays a note.
func TestAWrappedScopeNoteDoesNotReplaceTheCheck(t *testing.T) {
	plan := Parse("- [ ] **1 Login**\n  touches: login.go\n  check: go test ./login\n  scope: the form only, and\n  check that the old page still opens\n- [ ] **2 Next**\n  scope: small\n  check go vet ./...\n")
	if len(plan.Tasks) != 2 || plan.Tasks[0].Check != "go test ./login" || plan.Tasks[0].Scope != "the form only, and check that the old page still opens" || plan.Tasks[1].Check != "go vet ./..." {
		t.Fatalf("%+v", plan.Tasks)
	}
}

// A plan whose order cannot be worked out says which task is at fault.
func TestAPlanThatCannotBeOrderedIsRefused(t *testing.T) {
	task := func(id, needs string) string {
		return "- [ ] **" + id + "** work\n  needs: " + needs + "\n  touches: a.go\n  check: true\n"
	}
	for text, want := range map[string]string{
		task("1", "2") + task("2", "1"): "circular dependency",
		task("1", "1"):                  "circular dependency",
		task("1", "") + task("1", ""):   "task 1 more than once",
		task("1", "7"):                  "depends on missing task 7",
	} {
		if err := Parse(text).Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", text, err, want)
		}
	}
	if err := Parse(task("1", "") + task("2", "1")).Validate(); err != nil {
		t.Errorf("a plan in order was refused: %v", err)
	}
}

// Files the owner allowed are added to that task alone; no other word moves.
func TestFilesAreAddedToTheirTaskOnly(t *testing.T) {
	text := "# P\n- [ ] **1** one\n  touches: a.go\n  check: true\n- [ ] **2** two\n  touches: b.go,\n  check: true\n"
	want := strings.Replace(text, "b.go,", "b.go, c.go, d/e.go", 1)
	if got := AddTouches(text, "2", []string{"c.go", "d/e.go"}); got != want {
		t.Fatalf("got:\n%s", got)
	}
	if got := AddTouches(text, "9", []string{"c.go"}); got != text {
		t.Fatalf("a task that is not there changed the plan:\n%s", got)
	}
}
