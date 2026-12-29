package main

import (
	"context"
	"encoding/json"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// The project's record lives in its own MRCODE.md: the owner's rules stay
// byte for byte, the approved plan, notes and each step are written after
// them, the model never edits the record, and writing it never un-proves work.
func TestTheProjectKeepsItsRecordInMRCODE(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	file := filepath.Join(m.root, tools.OwnRules)
	rules := "# Rules\n\n- Keep the colours calm.\n"
	if err := os.WriteFile(file, []byte(rules), 0644); err != nil {
		t.Fatal(err)
	}
	project, err := tools.NewProject(m.root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	project.StateDir = m.stateDir
	m.project = project
	before := project.Workspace(context.Background())

	plan := "# Days\n- [ ] **1** list days\n      check: true\n"
	record, err := m.lockPlan([]byte(plan), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, cmd := m.handleMemory("/memory add use the blue logo"); cmd != nil {
		t.Fatal("a note started a command")
	}
	if err := m.recordExecution(provider.Execution{Plan: record.ID, Task: "1", Status: "passed"}); err != nil {
		t.Fatal(err)
	}
	if err := m.recordExecution(provider.Execution{Plan: record.ID, Task: "1", Status: "passed"}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(file)
	text := string(data)
	if !strings.HasPrefix(text, rules) {
		t.Fatalf("the owner's rules changed:\n%s", text)
	}
	for _, want := range []string{tools.RecordStart, "Plan approved: Days (1 task)", "Task 1 proven: list days", "use the blue logo", "### Open plan\n" + strings.TrimSpace(plan), tools.RecordEnd} {
		if !strings.Contains(text, want) {
			t.Fatalf("MRCODE.md is missing %q:\n%s", want, text)
		}
	}
	if strings.Count(text, "Task 1 proven") != 1 {
		t.Fatalf("a check that passed again was logged twice:\n%s", text)
	}
	if after := project.Workspace(context.Background()); after != before {
		t.Fatal("writing the record changed the project's state, so proof would stop counting")
	}
	if got := ownRulesText(m.root); strings.Contains(got, "Open plan") || !strings.Contains(got, "Keep the colours calm") {
		t.Fatalf("the rules sent to the model: %q", got)
	}
	if notes := m.projectNotes(); !strings.Contains(notes, "use the blue logo") {
		t.Fatalf("the notes are not read back: %q", notes)
	}

	edit := func(args map[string]string) bool {
		raw, _ := json.Marshal(args)
		for _, tool := range project.Tools() {
			name := "edit_file"
			if _, whole := args["content"]; whole {
				name = "write_file"
			}
			if tool.Spec().Name == name {
				result, err := tool.Call(context.Background(), raw)
				return err == nil && !result.IsError
			}
		}
		t.Fatal("no edit_file tool")
		return false
	}
	if edit(map[string]string{"path": tools.OwnRules, "old": "### Open plan\n# Days", "new": "### Open plan\n# Weeks"}) {
		t.Fatal("the model changed the approved plan in MRCODE.md")
	}
	if edit(map[string]string{"path": tools.OwnRules, "content": rules}) {
		t.Fatal("the model wiped the record")
	}
	if !edit(map[string]string{"path": tools.OwnRules, "old": "calm", "new": "warm"}) {
		t.Fatal("the model could not change a rule above the record")
	}

	// A hand edit of the plan in the file is told once and never followed.
	data, _ = os.ReadFile(file)
	if err := os.WriteFile(file, []byte(strings.Replace(string(data), "**1** list days", "**1** list weeks", 1)), 0644); err != nil {
		t.Fatal(err)
	}
	if m.recordDrift() == "" || m.recordDrift() != "" {
		t.Fatal("a changed plan in MRCODE.md is told once")
	}
	if text, _, _, _ := m.openPlan(); !strings.Contains(text, "list days") {
		t.Fatal("the hand edit changed the approved plan")
	}

	if err := m.closePlan("proven"); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(file)
	if !strings.Contains(string(data), "Plan closed: Days (proven)") || !strings.Contains(string(data), "### Open plan\nNone open.") {
		t.Fatalf("closing is not recorded:\n%s", data)
	}
	m.projectTrusted = true
	if err := m.removeInstruction(tools.OwnRules); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(file)
	if strings.Contains(string(data), "warm") || !strings.Contains(string(data), "Plan closed: Days") {
		t.Fatalf("removing the rules must keep the record:\n%s", data)
	}
}

// A rule for every project asks below trusted, and the owner's own choices
// decide it like every other step.
func TestARuleForEveryProjectFollowsTheOwner(t *testing.T) {
	m := testModel()
	if m.decide(generalRuleAction, "a rule") != "ask" {
		t.Fatal("saving a rule for every project went ahead at ask each time")
	}
	m.permissionMode = "trusted"
	if m.decide(generalRuleAction, "a rule") != "allow" {
		t.Fatal("trusted did not let it go ahead")
	}
}

// A project with no MRCODE.md gets one at its first recorded step, and that
// file alone never changes the project's state.
func TestTheFirstRecordKeepsTheProof(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	project, err := tools.NewProject(m.root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.root, "main.go"), []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}
	before := project.Workspace(context.Background())
	if _, err := m.lockPlan([]byte("# Days\n- [ ] **1** list days\n      check: true\n"), ""); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(m.root, tools.OwnRules)); err != nil || !strings.HasPrefix(string(data), tools.RecordStart) {
		t.Fatalf("no record was written: %v\n%s", err, data)
	}
	if project.Workspace(context.Background()) != before {
		t.Fatal("creating MRCODE.md for the record changed the project's state")
	}
}

// Once the owner approved a design, a plan ends with its live test as a
// user, serving every requirement; a plan without a design is not held to it.
func TestADesignedPlanEndsWithALiveTest(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	base := "# Days\n## Requirements\n- **R1** It lists the days.\n  - WHEN it runs THEN the person reads the seven days\n## Design\n- One file.\n## Tasks\n- [ ] **1** list days\n      serves: R1\n      touches: days.go\n      scope: print the days\n      check: go run .\n"
	live := base + "- [ ] **2** live test as a user\n      serves: R1\n      touches: days.go\n      scope: run it as a person does\n      as a user: open the terminal, run it, read the days\n      check: go run . | grep -c Monday\n"
	fault := func(body string) error {
		_, plan := spec.Draft(body)
		return m.liveTestFault(body, plan)
	}
	if err := fault(base); err != nil {
		t.Fatalf("a plan without a design was held to a live test: %v", err)
	}
	if err := writeState(m.beginPath("design.md"), []byte("# Days\n## Live test as a user\nRun it and read the days."), false); err != nil {
		t.Fatal(err)
	}
	if err := writeState(m.beginPath("design.md"), []byte("# Days\n## How you will see it running\nRun it."), false); err != nil {
		t.Fatal(err)
	}
	if err := fault(base); err != nil {
		t.Fatalf("a design approved before the live test existed held the plan to one: %v", err)
	}
	if err := writeState(m.beginPath("design.md"), []byte("# Days\n## Live test as a user\nRun it and read the days."), false); err != nil {
		t.Fatal(err)
	}
	if err := fault(base); err == nil || !strings.Contains(err.Error(), "as a user") {
		t.Fatalf("a designed plan without its live test was taken: %v", err)
	}
	if err := fault(live); err != nil {
		t.Fatalf("a designed plan with its live test was refused: %v", err)
	}
	partial := strings.Replace(live, "serves: R1\n      touches: days.go\n      scope: run it", "serves: —\n      touches: days.go\n      scope: run it", 1)
	if err := fault(partial); err == nil {
		t.Fatal("a live test serving no requirement was taken")
	}
}

// A server not yet connected says what connecting it takes, from what is
// really on this computer, never a key's value.
func TestAServerSaysWhatItNeeds(t *testing.T) {
	t.Setenv("MRCODE_TEST_SET", "secret-value")
	cases := []struct {
		profile mcpProfile
		want    []string
		never   string
	}{
		{mcpProfile{URL: "https://example.test/mcp"}, []string{"signs in through your browser"}, "set "},
		{mcpProfile{URL: "https://example.test/mcp", TokenEnv: "MRCODE_TEST_UNSET"}, []string{"MRCODE_TEST_UNSET", "asked once"}, ""},
		{mcpProfile{URL: "https://example.test/mcp", TokenEnv: "MRCODE_TEST_SET"}, []string{"MRCODE_TEST_SET", "sent to example.test"}, "asked once"},
		// A key in a header goes to the server's address: the card names both.
		{mcpProfile{URL: "https://elsewhere.test/mcp", Headers: map[string]string{"Authorization": "Bearer ${MRCODE_TEST_SET}"}}, []string{"sends MRCODE_TEST_SET to elsewhere.test"}, "no key"},
		{mcpProfile{Command: []string{"mrcode-no-such-program"}}, []string{"not installed here"}, ""},
		{mcpProfile{Command: []string{"sh"}, Env: map[string]string{"KEY": "${MRCODE_TEST_UNSET2}"}}, []string{"runs sh", "MRCODE_TEST_UNSET2"}, ""},
	}
	for _, c := range cases {
		said := c.profile.toConnect()
		for _, want := range c.want {
			if !strings.Contains(said, want) {
				t.Errorf("%+v said %q, want %q", c.profile, said, want)
			}
		}
		if c.never != "" && strings.Contains(said, c.never) {
			t.Errorf("%+v said %q", c.profile, said)
		}
		if strings.Contains(said, "secret-value") {
			t.Fatal("a key's value was shown")
		}
	}
}

// A plan may quote the record's own marks, as a check that reads MRCODE.md
// does. The record stays one copy however often it is written, and a file
// already stacked by an older Mr. Code is put back to one copy.
func TestARecordThatQuotesItsMarksStaysOneCopy(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	file := filepath.Join(m.root, tools.OwnRules)
	rules := "# Rules\n\n- Keep the colours calm.\n"
	project, err := tools.NewProject(m.root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	project.StateDir = m.stateDir
	m.project = project
	quoted := "      check: node -e \"const s=require('fs').readFileSync('MRCODE.md','utf8');if(s.indexOf('" + tools.RecordStart + "')<0||s.indexOf('" + tools.RecordEnd + "')<0)throw 1\"\n"
	plan := "# Days\n- [ ] **1** list days\n" + quoted + "- [ ] **2** show days\n      check: true\n"

	// What an older Mr. Code left: the rules, a cut piece of the plan, then
	// copies of the record stacked one after another.
	copyOf := func(log ...string) string {
		return tools.RecordStart + "\n## Mr. Code's record\n\nWritten by Mr. Code.\n\n### Log\n" + strings.Join(log, "\n") + "\n\n### Open plan\n" + strings.TrimSpace(plan) + "\n" + tools.RecordEnd + "\n"
	}
	stacked := rules + "\n" + copyOf("- 2026-12-19 · Plan approved: Days (2 tasks)") + "')<0)throw 1\"\n- [ ] **2** show days\n" + tools.RecordEnd + "\n\n" +
		copyOf("- 2026-12-19 · Plan approved: Days (2 tasks)", "- 2026-12-19 · Task 1 proven: list days")
	if _, err := m.lockPlan([]byte(plan), ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(stacked), 0644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := m.saveRecord("Task 2 proven: show days", ""); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(file)
	text := string(data)
	if !strings.HasPrefix(text, rules+"\n"+tools.RecordStart+"\n") {
		t.Fatalf("the owner's rules did not come back alone above the record:\n%s", text)
	}
	alone := func(mark string) int { return strings.Count("\n"+text, "\n"+mark+"\n") }
	if alone(tools.RecordStart) != 1 || alone(tools.RecordEnd) != 1 {
		t.Fatalf("the record is not one copy:\n%s", text)
	}
	if !strings.Contains(text, "### Open plan\n"+strings.TrimSpace(plan)+"\n"+tools.RecordEnd+"\n") {
		t.Fatalf("the plan is not whole in the record:\n%s", text)
	}
	for _, line := range []string{"Plan approved: Days (2 tasks)", "Task 1 proven: list days"} {
		if strings.Count(text, line) != 1 {
			t.Fatalf("%q should be logged once:\n%s", line, text)
		}
	}
	if strings.Count(text, "Task 2 proven: show days") != 3 {
		t.Fatalf("the log lost or merged lines it had to keep:\n%s", text)
	}
}

// Where the project stands on its way to live is one line, read in every
// conversation, beside the owner's own notes.
func TestTheWayToLiveIsKeptWithTheProject(t *testing.T) {
	m := testModel()
	m.root, m.stateDir = t.TempDir(), t.TempDir()
	if err := m.saveRecord("", "Use tabs."); err != nil {
		t.Fatal(err)
	}
	keep := m.keepNoteTool()
	for _, at := range []string{"Preview seen. Next: push.", "Pushed. Deploy put off by the owner."} {
		if got := callTool(t, keep, map[string]string{"way_to_live": at}); got.IsError {
			t.Fatal(got.Content)
		}
	}
	notes := m.projectNotes()
	if strings.Contains(notes, "Next: push") || !strings.Contains(notes, liveNote+"Pushed. Deploy put off") || !strings.Contains(notes, "Use tabs.") {
		t.Fatal(notes)
	}
}

// A key he found and wrote in his notes is not readable in MRCODE.md, and the
// owner's own rules above the record are left as they are.
func TestTheRecordHoldsNoKey(t *testing.T) {
	m, root := workerModel(t, "")
	key, rules := "sk-proj-"+strings.Repeat("Ab3dE9", 8), "# Rules\n\n- Calm colours.\n"
	putFile(t, root, tools.OwnRules, rules)
	if err := m.saveRecord("Built with "+key, "the page sends "+key); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(root, tools.OwnRules))
	if text := string(data); strings.Contains(text, key) || !strings.HasPrefix(text, rules) || !strings.Contains(text, "the page sends ") {
		t.Fatal(text)
	}
}
