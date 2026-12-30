package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// The owner writes while Mr. Code runs a task's check, the final proof and the
// last look. Main answers each time while it still runs, no file changes
// meanwhile, and the work ends proven.
func TestMainAnswersWhileMrCodesOwnChecksRun(t *testing.T) {
	m, root := workerModel(t, strings.Replace(oneNote, "check: git hash-object a.txt", "check: "+byShell("sleep 1.5 && git grep --no-index -q corrected a.txt", "Start-Sleep 1.5; git grep --no-index -q corrected a.txt"), 1))
	m.project.ApproveCommand = approveAll
	m.judgeModels = []string{"adviser"}
	registry, err := agent.NewToolRegistry(m.workToolset()...)
	if err != nil {
		t.Fatal(err)
	}
	m.reviewTools, _ = agent.NewToolRegistry(registry.Lookup("read_file"))
	steer := make(chan string, 16)
	m.steer = steer
	var mu sync.Mutex
	wrote := map[string]bool{}
	write := func(moment string) {
		mu.Lock()
		defer mu.Unlock()
		if !wrote[moment] {
			wrote[moment] = true
			steer <- "owner asks during " + moment
		}
	}
	m.notify = func(text string) {
		switch {
		case strings.HasPrefix(text, "Final proof: every"):
			write("the final proof")
		case strings.Contains(text, "leep 1.5"):
			write("the check")
		}
	}
	answered := map[string]bool{}
	looked := make(chan struct{})
	built, read, tried, refused := false, false, false, false
	call := func(name string, args map[string]string) provider.Stream {
		data, _ := json.Marshal(args)
		return &scriptStream{events: []provider.Event{{ToolCalls: []provider.ToolCall{{ID: "c" + name, Name: name, Arguments: data}}}}}
	}
	work := agent.Agent{Model: "main", Tools: registry, Steer: steer, Provider: orchestraScript(func(request provider.Request) (provider.Stream, error) {
		said := requestText(request)
		if request.Model == "adviser" {
			if !strings.Contains(said, "corrected") || !read {
				read = true
				return call("read_file", map[string]string{"path": "a.txt"}), nil
			}
			write("the last look")
			select {
			case <-looked:
			case <-time.After(20 * time.Second):
				t.Error("Main did not answer during the last look")
			}
			return &scriptStream{events: says("OPEN: R1 the word may be missing\nTEST: git grep --no-index -q corrected a.txt")}, nil
		}
		if !built {
			built = true
			return call("write_file", map[string]string{"path": "a.txt", "content": "corrected\n"}), nil
		}
		heard := "" // two messages can come in one step
		for _, moment := range []string{"the check", "the final proof", "the last look"} {
			if strings.Contains(said, "during "+moment) && !answered[moment] {
				if !m.checkLaneActive() {
					t.Errorf("Main heard the owner only after %s", moment)
				}
				if moment == "the check" && !refused {
					refused = true
					return call("write_file", map[string]string{"path": "a.txt", "content": "changed under the check\n"}), nil
				}
				answered[moment] = true
				if moment == "the last look" {
					close(looked)
				}
				heard += "Answer about " + moment + ". "
			}
		}
		if heard != "" {
			return &scriptStream{events: says(heard)}, nil
		}
		if strings.Contains(said, "Every check passed, together") {
			if !tried {
				tried = true
				return call(tryTool, map[string]string{"mistake": "The word is missing.", "command": "git grep --no-index -q corrected a.txt"}), nil
			}
			return &scriptStream{events: says("It is finished.")}, nil
		}
		return &scriptStream{events: says("The task is done.")}, nil
	})}
	j, err := m.loadJob()
	if err != nil {
		t.Fatal(err)
	}
	m.drivePlan(&work, j.Spec)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	turn, err := m.runOrchestra(ctx, &work, nil, "finish the job", func(agent.JudgeEvent) {})
	m.finishPlan(ctx, j, &turn, &err)
	if err != nil || !j.board.Closed || len(answered) != 3 {
		for _, message := range turn.Messages {
			t.Logf("%s %v: %.300s", message.Role, message.ToolCalls, message.Content)
		}
		t.Fatalf("closed %t, answered %v, %v", j.board.Closed, answered, err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(data) != "corrected\n" {
		t.Fatalf("a file changed under a running check: %q", data)
	}
	var all strings.Builder
	for _, message := range turn.Messages {
		if strings.Count(message.Content, "Recorded proof:") > 1 {
			t.Errorf("one note says the board twice:\n%s", message.Content)
		}
		all.WriteString(message.Content + "\n")
	}
	if n := strings.Count(all.String(), "Mr. Code ran task 1's check: it passed."); n != 1 {
		t.Fatalf("the check's result came %d times:\n%s", n, all.String())
	}
	if len(m.lanesActive()) != 0 {
		t.Fatal("something still runs after the turn")
	}
}

// A command a Coder left running tells that Coder when it ends; once the Coder
// is done, Main hears it.
func TestACodersCommandTellsTheCoder(t *testing.T) {
	m, _ := workerModel(t, oneNote)
	m.project.ApproveCommand = approveAll
	m.laneInit()
	m.busy, m.steer = true, make(chan string, 4)
	ended := make(chan tools.ShellView, 2)
	m.project.OnShellEnd = func(v tools.ShellView) { ended <- v }
	run := func() tools.ShellView {
		if _, err := m.project.RunCommand(tools.Background(tools.FromCoder(t.Context(), "1")), "echo built", 0); err != nil {
			t.Fatal(err)
		}
		select {
		case v := <-ended:
			return v
		case <-time.After(20 * time.Second):
			t.Fatal("the command never ended")
		}
		return tools.ShellView{}
	}
	line, unread := m.lanes.hears("1")
	m.shellEnded(run())
	if len(line) != 1 || len(m.steer) != 0 {
		t.Fatalf("the Coder got %d, Main %d", len(line), len(m.steer))
	}
	if left := unread(); !strings.Contains(left, "built") || strings.Contains(left, "from you") {
		t.Fatalf("what the Coder did not read: %q", left)
	}
	m.shellEnded(run())
	if len(m.steer) != 1 {
		t.Fatal("with the Coder gone, nobody heard it")
	}
}

// Many steps that change no file are told to Main, who decides. An edit, or a
// command that changed a file, starts the count again.
func TestMainHearsWhenManyStepsChangeNothing(t *testing.T) {
	m, root := workerModel(t, oneNote)
	m.laneInit()
	was := idleSteps
	idleSteps = 3
	defer func() { idleSteps = was }()
	steer := make(chan string, 4)
	defer m.lanes.listen(&laneTurn{ctx: t.Context(), steer: steer})()
	idle := m.idleWatch(t.Context(), "The Coder of task 1", "1")
	step := func(names ...string) {
		for _, name := range names {
			idle(provider.ToolCall{Name: name}, nil)
		}
	}
	step("read_file", "search_files", "write_file", "read_file", "read_file")
	if len(steer) != 0 {
		t.Fatal("told although a file was written")
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("by a command\n"), 0600); err != nil {
		t.Fatal(err)
	}
	step("run_command")
	if len(steer) != 0 {
		t.Fatal("told although a command changed a file")
	}
	step("read_file", "read_file", "search_files")
	if len(steer) != 1 {
		t.Fatalf("told %d times", len(steer))
	}
	note := <-steer
	if !strings.Contains(note, "The Coder of task 1: 3 steps in a row changed no file. The last ones: read_file, read_file, search_files.") || !slices.Equal(m.lanes.aboutNote(note), []string{"1"}) {
		t.Fatal(note)
	}
	step("write_file", "run_command", "run_command", "run_command", "run_command", "run_command", "run_command")
	if len(steer) != 1 {
		t.Fatalf("commands that change nothing: told %d times", len(steer))
	}
	<-steer
	// The first count after an edit is a count too.
	if step("write_file", "run_command", "run_command", "run_command", "run_command"); len(steer) != 1 {
		t.Fatalf("four commands that change nothing after an edit: told %d times", len(steer))
	}
	<-steer
	idleSteps = 0
	if step("read_file", "read_file", "read_file"); len(steer) != 0 {
		t.Fatal("told although the owner turned it off")
	}
}

// A check's long output keeps its first error and its end, and the rest is in a
// file: a cut one is never all that is left of it.
func TestALongCheckOutputKeepsItsStart(t *testing.T) {
	m, _ := workerModel(t, "")
	output := "first error\n" + strings.Repeat("noise\n", 12<<10) + "last line"
	said := m.shorten(output, m.checkRoom(1))
	path := regexp.MustCompile(`output-\w+\.txt`).FindString(said)
	if len(said) > 17<<10 || !strings.HasPrefix(said, "first error") || !strings.HasSuffix(said, "last line") || path == "" {
		t.Fatalf("%d bytes: %.80q", len(said), said)
	}
	if whole, err := os.ReadFile(filepath.Join(m.stateDir, "artifacts", path)); err != nil || len(whole) < len(output) {
		t.Fatalf("the file holds %d of %d bytes: %v", len(whole), len(output), err)
	}
}

// The board a model works from says number, name and state, never the checks.
func TestTheBoardInHandIsShort(t *testing.T) {
	row := taskRow{ID: "1", Name: "Orders page", State: "open", Check: "npm test", Seen: []string{"same result"}}
	b := taskBoard{Rows: []taskRow{row}, Details: rowLine(row) + "\nStill open: R2\n"}
	if got := b.brief(); got != "▸ 1 Orders page · open\nStill open: R2\n" {
		t.Fatalf("%q", got)
	}
	// Finished tasks are one line, and what they were repaired of is not said again.
	mended := "Task 2 · the fault was in the code: It read too late.\n"
	built := taskRow{ID: "2", Name: "Login", State: "built", Passed: true, Check: "npm test", Mended: []string{mended}}
	also := taskRow{ID: "3", Name: "Search", State: "built", Passed: true}
	open := "Task 1 · the fault was in the check: It never fails.\n"
	b = taskBoard{Rows: []taskRow{row, built, also}, Details: rowLine(row) + "\n" + rowLine(built) + "\n" + rowLine(also) + "\n" + mended + open}
	if got := b.brief(); got != "✓ Finished: 2, 3\n▸ 1 Orders page · open\n"+open {
		t.Fatalf("%q", got)
	}
	if !strings.Contains(b.Details, mended) {
		t.Fatal("/proof lost it")
	}
}

// What a Coder left running ends with its task; another's goes on.
func TestACodersShellsEndWithItsReport(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	m, _ := workerModel(t, workerBlueprint)
	m.project.ApproveCommand = approveAll
	defer m.project.CloseShells()
	for _, who := range []string{"1", "2"} {
		if _, err := m.project.RunCommand(tools.Background(tools.FromCoder(t.Context(), who)), "sleep 41"+who, 0); err != nil {
			t.Fatal(err)
		}
	}
	if said := m.endShellsOf("1"); !strings.Contains(said, "sleep 411") || strings.Contains(said, "sleep 412") {
		t.Fatalf("said %q", said)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		running := map[string]bool{}
		for _, v := range m.project.Shells() {
			running[v.Task] = v.Running
		}
		if !running["1"] && running["2"] {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("still running: %v", running)
		}
	}
}
