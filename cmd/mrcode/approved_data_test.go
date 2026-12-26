package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

func dataPlan(names string) string {
	return strings.Replace(fullPlan("- [ ] **1** Count them\n  touches: a.txt\n  scope: count the rows\n  check: git hash-object a.txt\n"),
		"- Plain files, nothing else changes.", "- Plain files, nothing else changes.\n- **Approved data:** "+names, 1)
}

func putFile(t *testing.T, root, rel, text string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The program itself: a shard changed after the yes stops the work before a
// model is asked for anything. Put back, the same work goes on, and stops again
// at the next start when it changes once more.
func TestChangedDataStopsTheWorkBeforeItCosts(t *testing.T) {
	ownSettings(t)
	m, root := projectWithPlan(t, "")
	putFile(t, root, ".gitignore", "rows/\n")
	putFile(t, root, "rows/one.csv", "1,2\n")
	putFile(t, root, "rows/two.csv", "3,4\n")
	m.messages = []provider.Message{{Role: "user", Content: "Make it."}, {Role: "assistant", Content: "Here is the plan."}}
	if err := m.approveSpec([]byte(dataPlan("`rows/`"))); err != nil {
		t.Fatal(err)
	}
	asked, change := 0, ""
	server := localModel(t, func(int, string) []frame {
		asked++
		switch asked {
		case 1:
			return callsTool("s", "start_work", frame{})
		case 2:
			if change != "" {
				putFile(t, root, "rows/two.csv", change)
			}
			return callsTool("w", "write_file", frame{"path": "a.txt", "content": "2 rows"})
		case 4:
			return triesFile()
		}
		return saysText("Done.")
	})
	m.baseURL, m.modelName = server, "local"
	if err := m.saveProvider(); err != nil {
		t.Fatal(err)
	}
	stopped := func(when string, most int) {
		t.Helper()
		out := runProgram(t, root, server, nil, "-p", "--trusted", "-c", "continue")
		if out.code != 2 || asked > most || !strings.Contains(out.stderr, "approved it") {
			t.Fatalf("%s: asked %d times: %+v", when, asked, out)
		}
		if data, err := os.ReadFile(filepath.Join(root, "rows", "one.csv")); err != nil || string(data) != "1,2\n" {
			t.Fatalf("%s: the data itself: %q %v", when, data, err)
		}
	}
	putFile(t, root, "rows/two.csv", "3,5\n")
	stopped("changed before the start", 1)
	if _, err := os.Stat(filepath.Join(root, "a.txt")); err == nil {
		t.Fatal("it was built on data nobody approved")
	}
	putFile(t, root, "rows/two.csv", "3,4\n")
	asked, change = 0, "7,7\n"
	stopped("changed while it worked", 2)
	putFile(t, root, "rows/two.csv", "3,4\n")
	asked, change = 0, ""
	if out := runProgram(t, root, server, nil, "-p", "--trusted", "-c", "continue"); out.code != 0 || !strings.Contains(out.stderr, "the same as you approved") {
		t.Fatalf("put back: %+v", out)
	}
}

// The owner's yes makes the data as it is now the approved data; a no is asked
// once in the same work.
func TestTheOwnerAnswersForChangedData(t *testing.T) {
	m, root := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "s.json")
	putFile(t, root, "rows/one.csv", "1,2\n")
	if err := m.approveSpec([]byte(dataPlan("rows/*.csv"))); err != nil {
		t.Fatal(err)
	}
	plan, answer, cards := m.readSpec(), false, []string{}
	m.project.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
		if action != changedDataAction {
			return true, nil
		}
		cards = append(cards, detail)
		return answer, nil
	}
	if err := m.dataHeld(t.Context(), plan, true); err != nil || len(cards) != 0 {
		t.Fatalf("nothing changed: %v %q", err, cards)
	}
	putFile(t, root, "rows/one.csv", "1,3\n")
	putFile(t, root, "rows/new.csv", "1,3\n")
	for range 2 {
		if err := m.dataHeld(t.Context(), plan, false); !errors.Is(err, errDataChanged) || len(cards) != 1 || cards[0] != "rows/one.csv: its content\nrows/new.csv: it is new" {
			t.Fatalf("%v %q", err, cards)
		}
	}
	if passed, _, err := m.checkTask(t.Context(), plan, plan.Tasks[0], "mrcode"); passed || !errors.Is(err, errDataChanged) {
		t.Fatalf("a check ran on it: %v", err)
	}
	if _, err := m.finalProof(t.Context(), plan); !errors.Is(err, errDataChanged) {
		t.Fatalf("the final proof ran on it: %v", err)
	}
	m.dataNo, answer = "", true
	for range 2 {
		if err := m.dataHeld(t.Context(), plan, false); err != nil || len(cards) != 2 {
			t.Fatalf("after the yes: %v %q", err, cards)
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(filepath.Join(root, "rows", "one.csv"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := m.dataHeld(t.Context(), plan, false); err != nil || !strings.Contains(cards[len(cards)-1], "who may use it, 0644 and now 0600") {
			t.Fatalf("its rights: %v %q", err, cards)
		}
	}
	// A revised plan's card says what changed since the last yes, and approves
	// what it shows.
	putFile(t, root, "rows/one.csv", "8,8\n")
	revised := strings.Replace(dataPlan("rows/*.csv"), "count the rows", "count all the rows", 1)
	text, err := m.showData(t.Context(), revised, plan.ID)
	if err != nil || !strings.Contains(text, "2 files") || !strings.Contains(text, "Changed since you last approved it: rows/one.csv: its content") {
		t.Fatalf("the card says %q %v", text, err)
	}
	putFile(t, root, "rows/one.csv", "9,9\n")
	if err := m.approveSpec([]byte(revised)); err != nil {
		t.Fatal(err)
	}
	answer = false
	if err := m.dataHeld(t.Context(), m.readSpec(), false); !errors.Is(err, errDataChanged) {
		t.Fatalf("changed between the card and the yes: %v", err)
	}
}

// Nobody on the team edits approved data, a handoff waits for it, and a Coder
// ends its turn when it changes.
func TestTheTeamLeavesApprovedDataAlone(t *testing.T) {
	m, root := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "s.json")
	putFile(t, root, "rows/one.csv", "1,2\n")
	if err := m.approveSpec([]byte(dataPlan("rows/"))); err != nil {
		t.Fatal(err)
	}
	m.project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) { return action != changedDataAction, nil }
	registry, err := agent.NewToolRegistry(m.workToolset()...)
	if err != nil {
		t.Fatal(err)
	}
	if m.reviewTools, err = agent.NewToolRegistry(registry.Lookup("read_file")); err != nil {
		t.Fatal(err)
	}
	m.coderModel = "coder"
	call := func(id, name, args string) []provider.Event {
		return []provider.Event{{ToolCalls: []provider.ToolCall{{ID: id, Name: name, Arguments: []byte(args)}}}}
	}
	p := &scriptProvider{responses: [][]provider.Event{
		call("d", "delegate_task", `{"task_id":"1","model_id":"","instructions":"Count them."}`),
		call("e", "write_file", `{"path":"rows/one.csv","content":"0"}`),
		call("r", "run_command", `{"command":"git --version > rows/one.csv"}`),
		call("w", "write_file", `{"path":"a.txt","content":"1"}`),
		{{TextDelta: "READY: done."}},
		{{TextDelta: "Done."}},
	}}
	work := agent.Agent{Provider: p, Model: "main", Tools: registry}
	m.drivePlan(&work, m.readSpec())
	if _, err := m.runOrchestra(context.Background(), &work, nil, "finish the job", nil); !errors.Is(err, errDataChanged) {
		t.Fatalf("the work went on: %v", err)
	}
	if p.i != 3 {
		t.Errorf("models were asked %d times, want 3: none after the data changed", p.i)
	}
	if built, err := os.ReadFile(filepath.Join(root, "a.txt")); err != nil || string(built) != "hello\n" {
		t.Errorf("something was built on it: %q %v", built, err)
	}
	if !m.keptData(m.readSpec().ID, "rows/one.csv") || m.keptData(m.readSpec().ID, "a.txt") {
		t.Error("what is approved data is not told apart")
	}
}

// A plan for data says which data it reads; that data is there and no task
// changes it.
func TestAPlanSaysWhichDataItReads(t *testing.T) {
	m, root := workerModel(t, "")
	putFile(t, root, "rows/one.csv", "1,2\n")
	for name, c := range map[string]struct {
		kind, body, want string
		small            bool
	}{
		"said":            {"data", dataPlan("`rows/one.csv`"), "", false},
		"said none":       {"ML", dataPlan("—"), "", false},
		"not said":        {"calculation", strings.Replace(dataPlan("x"), "- **Approved data:** x", "", 1), "does not say which data", false},
		"not said, small": {"data", strings.Replace(dataPlan("x"), "- **Approved data:** x", "", 1), "", true},
		"an app":          {"app", strings.Replace(dataPlan("x"), "- **Approved data:** x", "", 1), "", false},
		"not there":       {"data", dataPlan("rows/two.csv"), "no file is there", false},
		"a task's file":   {"data", strings.Replace(dataPlan("rows/one.csv"), "touches: a.txt", "touches: rows/", 1), "task 1 may change rows/one.csv", false},
	} {
		m.setProjectKind(c.kind, "owner", "")
		if got, err := m.dataFault(t.Context(), c.body, spec.Parse(c.body), changeSize{Study: !c.small}); err != nil || (got == "") != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
	for kind, told := range map[string]bool{"data": true, "mixed": true, "service": false, "app": false} {
		m.setProjectKind(kind, "owner", "")
		if got := strings.Contains(m.observedShape(), "Approved data:"); got != told {
			t.Errorf("%s is told: %t", kind, got)
		}
	}
	if b := spec.ReadBlueprint(dataPlan("`rows/`, `more.csv`")); !slices.Equal(b.Data, []string{"rows/", "more.csv"}) || !b.SaysData {
		t.Errorf("read as %q", b.Data)
	}
}

// Where a date and size say nothing, the start of the work and the final proof
// read every file again. With the owner at the screen, no model is asked first.
func TestTheStartAndTheEndReadTheDataAgain(t *testing.T) {
	m, root := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "s.json")
	putFile(t, root, "rows/one.csv", "1,2\n")
	if err := m.approveSpec([]byte(dataPlan("rows/"))); err != nil {
		t.Fatal(err)
	}
	plan := m.readSpec()
	putFile(t, root, "rows/one.csv", "2,1\n")
	now, err := m.project.Inputs(t.Context(), []string{"rows/"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	kept, _ := readApprovedData(m.approvedDataPath(plan.ID))
	file := kept.Files["rows/one.csv"]
	file.Stamp = now["rows/one.csv"].Stamp
	kept.Files["rows/one.csv"] = file
	if err := keepData(m.approvedDataPath(plan.ID), kept); err != nil {
		t.Fatal(err)
	}
	m.project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) { return action != changedDataAction, nil }
	if err := m.dataHeld(t.Context(), plan, false); err != nil {
		t.Fatalf("the quick look: %v", err)
	}
	if _, err := m.finalProof(t.Context(), plan); !errors.Is(err, errDataChanged) {
		t.Fatalf("the final proof: %v", err)
	}
	registry, err := agent.NewToolRegistry(m.workToolset()...)
	if err != nil {
		t.Fatal(err)
	}
	p := &scriptProvider{responses: [][]provider.Event{{{TextDelta: "Done."}}}}
	work := agent.Agent{Provider: p, Tools: registry}
	m.drivePlan(&work, plan)
	if _, err := work.RunTurn(context.Background(), nil, "go on"); !errors.Is(err, errDataChanged) || p.i != 0 {
		t.Fatalf("the start: a model was asked %d times: %v", p.i, err)
	}
}
