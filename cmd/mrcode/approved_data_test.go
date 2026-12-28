package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/spec"
)

func dataPlan(names string) string {
	return strings.Replace(fullPlan("- [ ] **1** Count them\n  touches: a.txt\n  scope: count the rows\n  check: git hash-object a.txt\n"),
		"- **Approved data:** —", "- **Approved data:** "+names, 1)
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

// The program itself: a shard changed after the yes stops the work as it
// starts, after the one request that reads the owner's words, and stops it
// again before the next request when it changes on the way. Put back, the same
// work goes on.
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
	var mu sync.Mutex
	asked, change := 0, ""
	server := localModel(t, func(int, string) []frame {
		mu.Lock()
		defer mu.Unlock()
		asked++
		switch asked {
		case 1:
			return callsTool("s", "start_work", frame{})
		case 2:
			if change != "" {
				if err := os.WriteFile(filepath.Join(root, "rows", "two.csv"), []byte(change), 0o644); err != nil {
					t.Error(err)
				}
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
	set := func(n int, to string) {
		mu.Lock()
		defer mu.Unlock()
		asked, change = n, to
	}
	stopped := func(when string, most int) {
		t.Helper()
		out := runProgram(t, root, server, nil, "-p", "--trusted", "-c", "continue")
		mu.Lock()
		defer mu.Unlock()
		if out.code != 2 || asked > most || !strings.Contains(out.stderr, "The approved data changed: rows/two.csv: its content") {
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
	set(0, "7,7\n")
	stopped("changed while it worked", 2)
	putFile(t, root, "rows/two.csv", "3,4\n")
	set(0, "")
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
			return action != putDataBackAction, nil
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
	var said []string
	m.notify = func(text string) { said = append(said, text) }
	for range 2 {
		if err := m.dataHeld(t.Context(), plan, false); err != nil || len(cards) != 2 {
			t.Fatalf("after the yes: %v %q", err, cards)
		}
	}
	if got := strings.Join(said, "\n"); !strings.Contains(got, "Taken as the approved data from now on: rows/one.csv: its content") {
		t.Errorf("new data was taken in silence: %q", got)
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
	text, err := m.showData(t.Context(), revised, plan.ID, nil)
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

// A no to the change offers the kept copy; what it replaces is kept to one
// side, the work goes on, and the copy goes with the plan.
func TestApprovedDataIsPutBack(t *testing.T) {
	m, root := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "s.json")
	for name, text := range map[string]string{"one": "1,2\n", "two": "3,4\n", "same": "3,4\n"} {
		putFile(t, root, "rows/"+name+".csv", text)
	}
	text, err := m.showData(t.Context(), dataPlan("rows/*.csv"), "", nil)
	if err != nil || !strings.Contains(text, "A copy is kept until the plan closes.") {
		t.Fatalf("the card says %q %v", text, err)
	}
	if err := m.approveSpec([]byte(dataPlan("rows/*.csv"))); err != nil {
		t.Fatal(err)
	}
	copies := func() int { list, _ := os.ReadDir(m.dataCopies()); return len(list) }
	if copies() != 2 {
		t.Fatalf("%d copies of two contents", copies())
	}
	plan, putBack, asked := m.readSpec(), true, []string{}
	m.project.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
		asked = append(asked, action)
		if action == putDataBackAction && !strings.Contains(detail, m.dataAside()) {
			t.Errorf("the card does not say where what is there goes: %q", detail)
		}
		return action == putDataBackAction && putBack, nil
	}
	spoil := func() {
		putFile(t, root, "rows/one.csv", "9,9\n")
		putFile(t, root, "rows/new.csv", "7,7\n")
		if err := os.Remove(filepath.Join(root, "rows", "two.csv")); err != nil {
			t.Fatal(err)
		}
	}
	spoil()
	if err := m.dataHeld(t.Context(), plan, false); err != nil || !slices.Equal(asked, []string{changedDataAction, putDataBackAction}) {
		t.Fatalf("%v, asked %q", err, asked)
	}
	for name, want := range map[string]string{"one": "1,2\n", "two": "3,4\n", "new": ""} {
		if got, _ := os.ReadFile(filepath.Join(root, "rows", name+".csv")); string(got) != want {
			t.Errorf("%s is %q", name, got)
		}
	}
	for name, want := range map[string]string{"one": "9,9\n", "new": "7,7\n"} {
		found, _ := filepath.Glob(filepath.Join(m.dataAside(), "*", "rows", name+".csv"))
		if len(found) != 1 {
			t.Fatalf("%s was not kept to one side", name)
		}
		if got, _ := os.ReadFile(found[0]); string(got) != want {
			t.Errorf("%s to one side is %q", name, got)
		}
	}
	// A run nobody watches, and a no, leave the data as it is.
	spoil()
	for _, m.headless = range []bool{true, false} {
		asked, putBack, m.dataNo = nil, m.headless, ""
		if err := m.dataHeld(t.Context(), plan, false); !errors.Is(err, errDataChanged) || slices.Contains(asked, putDataBackAction) == m.headless {
			t.Fatalf("unwatched %v: %v, asked %q", m.headless, err, asked)
		}
		if got, _ := os.ReadFile(filepath.Join(root, "rows", "one.csv")); string(got) != "9,9\n" {
			t.Fatalf("unwatched %v: it was put back: %q", m.headless, got)
		}
	}
	// Nor is it offered without every copy, or when the folder is another one.
	refused := func(why string) {
		t.Helper()
		asked, m.dataNo = nil, ""
		if err := m.dataHeld(t.Context(), plan, false); !errors.Is(err, errDataChanged) || !slices.Equal(asked, []string{changedDataAction}) {
			t.Fatalf("%s: %v, asked %q", why, err, asked)
		}
	}
	if err := os.Rename(m.dataCopies(), m.dataCopies()+"-gone"); err != nil {
		t.Fatal(err)
	}
	refused("no copies")
	if err := os.Rename(m.dataCopies()+"-gone", m.dataCopies()); err != nil {
		t.Fatal(err)
	}
	rows, moved := filepath.Join(root, "rows"), filepath.Join(root, "moved")
	if err := os.Rename(rows, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, rows); err == nil {
		refused("another folder")
		if err := os.Remove(rows); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(moved, rows); err != nil {
		t.Fatal(err)
	}
	// A yes to the data as it is now makes that the copy.
	var said []string
	m.notify = func(text string) { said = append(said, text) }
	m.project.ApproveCommand = func(context.Context, string, string) (bool, error) { return true, nil }
	m.dataNo = ""
	if err := m.dataHeld(t.Context(), plan, false); err != nil {
		t.Fatal(err)
	}
	kept, _ := readApprovedData(m.approvedDataPath(plan.ID))
	for name, file := range kept.Files {
		if _, err := os.Stat(filepath.Join(m.dataCopies(), file.Sum)); err != nil {
			t.Errorf("%s has no copy: %v", name, err)
		}
	}
	if got := strings.Join(said, "\n"); !strings.Contains(got, "it is new. A copy is kept") {
		t.Errorf("the yes does not say whether a copy is kept: %q", got)
	}
	if copies() != 3 {
		t.Errorf("%d copies of three contents", copies())
	}
	if err := m.closePlan("closed by a test"); err != nil {
		t.Fatal(err)
	}
	if copies() != 0 {
		t.Errorf("%d copies outlive the plan", copies())
	}
	if _, err := os.Stat(m.dataAside()); err != nil {
		t.Errorf("what was replaced went with the plan: %v", err)
	}
	old := dataCopyMB
	t.Cleanup(func() { dataCopyMB = old })
	dataCopyMB = 0
	if text, err := m.showData(t.Context(), dataPlan("rows/*.csv"), "", nil); err != nil || !strings.Contains(text, "No copy of it is kept: data_copy_mb") || copies() != 0 {
		t.Errorf("no copy was wanted: %q %v, %d copies", text, err, copies())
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
	m.project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) {
		return action != changedDataAction && action != putDataBackAction, nil
	}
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
		"not said":        {"calculation", strings.Replace(dataPlan("x"), "- **Approved data:** x\n", "", 1), "does not say which data", false},
		"not said, small": {"data", strings.Replace(dataPlan("x"), "- **Approved data:** x\n", "", 1), "", true},
		"an app":          {"app", strings.Replace(dataPlan("x"), "- **Approved data:** x\n", "", 1), "", false},
		"not there":       {"data", dataPlan("rows/two.csv"), "no file is there", false},
		"a task's file":   {"data", strings.Replace(dataPlan("rows/one.csv"), "touches: a.txt", "touches: rows/", 1), "task 1 may change rows/one.csv", false},
	} {
		m.setProjectKind(c.kind, "owner", "")
		if _, got, err := m.dataFault(t.Context(), c.body, spec.Parse(c.body), changeSize{Study: !c.small}); err != nil || (got == "") != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
	m.setProjectKind("data", "owner", "")
	unsaid := strings.Replace(dataPlan("x"), "- **Approved data:** x\n", "", 1)
	if _, got, _ := m.dataFault(t.Context(), unsaid, spec.Parse(unsaid), changeSize{Uses: []string{"report.py"}}); !strings.Contains(got, "does not say which data") {
		t.Errorf("a small change others use may leave its data out: %q", got)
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
	m.project.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) {
		return action != changedDataAction && action != putDataBackAction, nil
	}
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

// The whole way for data: with an approved study and design, a plan that does
// not name its data is sent back once, and with its lines it reaches the owner.
func TestAStudiedDataPlanCarriesItsLines(t *testing.T) {
	ownSettings(t)
	m, root := projectWithPlan(t, "")
	putFile(t, root, "rows/one.csv", "1,2\n")
	m.setProjectKind("data", "owner", "")
	design, _, _ := strings.Cut(serviceDesign, "\n## Live test")
	for file, text := range map[string]string{"study.md": sampleStudy, "design.md": design} {
		if err := writeState(m.beginPath(file), []byte(text), false); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.keepJudged(changeSize{Size: "large", Facts: "It reads every row.", Study: true}); err != nil {
		t.Fatal(err)
	}
	whole := askedFor(carry(dataPlan("`rows/`\n- **Ships:** a.txt, never `rows/`, made by `git hash-object -w a.txt`, used by `git hash-object a.txt`"), "K1", "F1"), "send the plan")
	var mu sync.Mutex
	told, sent := false, 0
	server := localModel(t, func(_ int, body string) []frame {
		mu.Lock()
		defer mu.Unlock()
		told = told || sent == 0 && strings.Contains(body, "- Approved data: `files, folders or patterns`")
		if strings.Contains(body, "Plan saved with") {
			return saysText("The plan is ready.")
		}
		if sent++; sent == 1 {
			return callsTool("p", "propose_plan", frame{"plan": strings.Replace(whole, "- **Approved data:** `rows/`\n", "", 1)})
		}
		return callsTool("p2", "propose_plan", frame{"plan": whole})
	})
	m.baseURL, m.modelName = server, "local"
	if err := m.saveProvider(); err != nil {
		t.Fatal(err)
	}
	out := runProgram(t, root, server, nil, "-p", "--trusted", "send the plan")
	mu.Lock()
	defer mu.Unlock()
	if out.code != 4 || !told || sent != 2 || !strings.Contains(out.stdout, "**Approved data:** `rows/`") || !strings.Contains(out.stdout, "used by `git hash-object a.txt`") {
		t.Fatalf("told %t, sent %d: %+v", told, sent, out)
	}
	if kept, found := readApprovedData(m.waitingDataPath()); !found || len(kept.Files) != 1 {
		t.Errorf("the card's data: %+v", kept)
	}
}

// A plan approved before its data was recorded has it recorded as work starts.
func TestDataNotRecordedIsRecordedAtTheStart(t *testing.T) {
	m, root := workerModel(t, "")
	m.sessionPath = filepath.Join(m.stateDir, "s.json")
	putFile(t, root, "rows/one.csv", "1,2\n")
	if err := m.approveSpec([]byte(dataPlan("rows/"))); err != nil {
		t.Fatal(err)
	}
	plan := m.readSpec()
	if err := os.Remove(m.approvedDataPath(plan.ID)); err != nil {
		t.Fatal(err)
	}
	if err := m.dataHeld(t.Context(), plan, true); err != nil {
		t.Fatal(err)
	}
	if kept, found := readApprovedData(m.approvedDataPath(plan.ID)); !found || len(kept.Files) != 1 {
		t.Fatalf("%+v", kept)
	}
}
