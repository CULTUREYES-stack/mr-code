package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"github.com/CULTUREYES-stack/mr-code/internal/provider"
)

var builtProgram = sync.OnceValues(func() (string, error) {
	name := "mrcode-test"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	// TestMain removes this home when the tests end.
	exe := filepath.Join(testHome, name)
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		return "", fmt.Errorf("build: %w\n%s", err, out)
	}
	return exe, nil
})

// frame is one event of a model's streamed reply.
type frame map[string]any

func delta(fields frame, finish string) frame {
	choice := frame{"delta": fields}
	if finish != "" {
		choice["finish_reason"] = finish
	}
	return frame{"choices": []any{choice}}
}

func saysText(text string) []frame { return []frame{delta(frame{"content": text}, "stop")} }

func callsTool(id, name string, args any) []frame {
	data, _ := json.Marshal(args)
	return []frame{delta(frame{"tool_calls": []any{frame{"index": 0, "id": id, "type": "function", "function": frame{"name": name, "arguments": string(data)}}}}, "tool_calls")}
}

// localModel answers each request with the frames reply gives for it: the
// request's number, from 1, and its body. A nil frame keeps the stream open.
func localModel(t *testing.T, reply func(n int, body string) []frame) string {
	t.Helper()
	var mu sync.Mutex
	n := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			fmt.Fprint(w, `{"data":[{"id":"local"}]}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		n++
		frames := reply(n, string(body))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range frames {
			if f == nil {
				w.(http.Flusher).Flush()
				<-r.Context().Done()
				return
			}
			data, _ := json.Marshal(f)
			fmt.Fprintf(w, "data: %s\n\n", data)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(func() { server.CloseClientConnections(); server.Close() })
	return server.URL + "/v1"
}

type runResult struct {
	stdout, stderr string
	code           int
	timedOut       bool
}

// runProgram runs the real program in root against a local model.
func runProgram(t *testing.T, root, model string, started func(*os.Process), args ...string) runResult {
	t.Helper()
	exe, err := builtProgram()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), "MR_CODE_BASE_URL="+model, "MR_CODE_MODEL=local", "MR_CODE_API_KEY=test")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if started != nil {
		go started(cmd.Process)
	}
	_ = cmd.Wait()
	return runResult{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode(), ctx.Err() != nil}
}

// triesFile is the try to break the work that comes after its checks passed.
func triesFile() []frame {
	return callsTool("t", tryTool, frame{"mistake": "The file is empty.", "command": "git grep --no-index -q . a.txt"})
}

// projectWithPlan is a project whose approved plan the real program finds.
func projectWithPlan(t *testing.T, plan string) (*model, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := testModel()
	m.root = root
	if m.stateDir, err = sessionDir(root); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(m.stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if m.project, err = newTestProject(root); err != nil {
		t.Fatal(err)
	}
	if plan != "" {
		m.messages = []provider.Message{{Role: "user", Content: "Make it."}, {Role: "assistant", Content: "Here is the plan."}}
		if err := m.approveSpec([]byte(plan)); err != nil {
			t.Fatal(err)
		}
	}
	return &m, root
}

// Help is made from the same option table the parser reads: every visible
// option appears with its words, hidden internal modes stay out, and the
// value forms the table advertises are accepted.
func TestHelpComesFromTheParserTable(t *testing.T) {
	out, err := captureStdout(t, func() error { return run([]string{"mrcode", "--help"}) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Usage: mrcode") {
		t.Fatalf("--help lacks usage:\n%s", out)
	}
	if strings.Contains(out, "nod-daemon") {
		t.Fatalf("--help lists the hidden mode:\n%s", out)
	}
	for _, o := range cliOptions {
		if o.hidden {
			continue
		}
		if !strings.Contains(out, o.names[0]) || !strings.Contains(out, o.help) {
			t.Errorf("--help lacks %q with %q:\n%s", o.names[0], o.help, out)
		}
	}
	for _, want := range []string{"--chat", "--self-check", "--scheduled", "--sandbox-image", "--json", "--trusted"} {
		if !strings.Contains(out, want) {
			t.Errorf("--help omits %s:\n%s", want, out)
		}
	}
	for _, args := range [][]string{{"--sandbox-image=img", "--version"}, {"--sandbox-image", "img", "--version"}} {
		got, err := captureStdout(t, func() error { return run(append([]string{"mrcode"}, args...)) })
		if err != nil || !strings.HasPrefix(got, "mrcode ") {
			t.Errorf("%v: %v %q", args, err, got)
		}
	}
}

// Flags between the run word and the task are honored, never taken as the task.
func TestRunFlagsComeInAnyOrder(t *testing.T) {
	for _, args := range [][]string{{"run"}, {"run", "--json"}, {"exec", "--trusted"}, {"-p", "--json", "--trusted"}} {
		out := runProgram(t, t.TempDir(), "http://127.0.0.1:1/v1", nil, args...)
		if out.code != 1 || !strings.Contains(out.stderr, "usage: mrcode "+args[0]+" \"task\"") {
			t.Errorf("%v: %+v", args, out)
		}
	}
}

// A run without a screen never waits for one: however much the model thinks
// and however often the board moves, it answers or stops.
func TestHeadlessStreamsFinish(t *testing.T) {
	thinking := func(n int) []frame {
		var frames []frame
		for i := range n {
			frames = append(frames, delta(frame{"reasoning_content": fmt.Sprintf("PONDER %d ", i)}, ""))
		}
		return frames
	}
	for _, n := range []int{0, 128, 129, 1024} {
		model := localModel(t, func(int, string) []frame { return append(thinking(n), saysText("The answer.")...) })
		out := runProgram(t, t.TempDir(), model, nil, "run", "a question")
		if out.timedOut || out.code != 0 || strings.TrimSpace(out.stdout) != "The answer." {
			t.Fatalf("%d thinking frames: %+v", n, out)
		}
		out = runProgram(t, t.TempDir(), model, nil, "run", "--json", "a question")
		if out.timedOut || out.code != 0 || strings.Count(out.stdout, `"type":"result"`) != 1 || strings.Contains(out.stdout, "PONDER") {
			t.Fatalf("%d thinking frames as JSON: %+v", n, out)
		}
	}

	if runtime.GOOS != "windows" {
		streaming := make(chan struct{}, 1)
		model := localModel(t, func(int, string) []frame {
			streaming <- struct{}{}
			return append(thinking(300), nil)
		})
		out := runProgram(t, t.TempDir(), model, func(p *os.Process) {
			<-streaming
			time.Sleep(500 * time.Millisecond)
			_ = p.Signal(os.Interrupt)
		}, "run", "a question")
		if out.timedOut || out.code != 3 {
			t.Fatalf("stopped while thinking: %+v", out)
		}
	}

	// Each step of work refreshes the board.
	_, root := projectWithPlan(t, "- [ ] **1** Make a file\n  touches: a.txt\n  scope: one file\n  check: git hash-object a.txt\n")
	for i := range 150 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("n%d.txt", i)), []byte(fmt.Sprint(i)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	model := localModel(t, func(n int, _ string) []frame {
		switch {
		case n == 1:
			return callsTool("s", "start_work", frame{})
		case n <= 151:
			return callsTool(fmt.Sprint("r", n), "read_file", frame{"path": fmt.Sprintf("n%d.txt", n-2)})
		case n == 152:
			return callsTool("w", "write_file", frame{"path": "a.txt", "content": "made"})
		case n == 154:
			return triesFile()
		}
		return saysText("Done.")
	})
	out := runProgram(t, root, model, nil, "-c", "run", "--json", "--trusted", "continue the work")
	if out.timedOut || out.code != 0 || strings.Count(out.stdout, `"name":"read_file"`) < 300 || !strings.Contains(out.stdout, `"type":"proof"`) {
		t.Fatalf("a long run of work: code=%d timedOut=%t stderr=%s tail=%s", out.code, out.timedOut, out.stderr, tail(out.stdout, 1500))
	}

	// Nothing an agent reports, its Coder's included, goes to the screen.
	a := agent.Agent{OnThinking: func(string) {}, OnSummary: func(int) {}, OnReset: func() {}, OnResponse: func() {}}
	offScreen(&a)
	var child agent.Agent
	observeOrchestraAgent(&child, &a, "Coder", "c-")
	for _, one := range []agent.Agent{a, child} {
		if one.OnThinking != nil || one.OnSummary != nil || one.OnReset != nil || one.OnResponse != nil {
			t.Fatal("a run without a screen still reports to it")
		}
	}
}

// An answer cut at the model's output limit and continued comes back whole,
// exactly as it was written, in plain text and as JSON.
func TestHeadlessContinuedAnswer(t *testing.T) {
	const whole = "First part,  second part\n\n third part."
	model := func() string {
		dropped := false
		return localModel(t, func(_ int, body string) []frame {
			switch {
			case !strings.Contains(body, "First part"):
				return []frame{delta(frame{"content": "First part, "}, "length")}
			case !strings.Contains(body, "second part"):
				if !dropped {
					dropped = true
					return []frame{{"error": frame{"message": "overloaded", "code": 529}}}
				}
				return []frame{delta(frame{"content": " second part\n"}, "length")}
			}
			return saysText("\n third part.")
		})
	}
	out := runProgram(t, t.TempDir(), model(), nil, "run", "write")
	if out.code != 0 || out.stdout != whole+"\n" {
		t.Fatalf("plain: %+v", out)
	}
	out = runProgram(t, t.TempDir(), model(), nil, "run", "--json", "write")
	var streamed, result string
	for _, line := range strings.Split(strings.TrimSpace(out.stdout), "\n") {
		var event struct{ Type, Text, Result string }
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		switch event.Type {
		case "text":
			streamed += event.Text
		case "result":
			result += event.Result
		}
	}
	if out.code != 0 || result != whole || streamed != whole {
		t.Fatalf("JSON: result=%q streamed=%q %+v", result, streamed, out)
	}
}

// Asked to start a plan that still waits for approval, a run without a screen
// says so the way it does for a new draft, and changes nothing.
func TestHeadlessPendingDraft(t *testing.T) {
	const plan = "# One file\n\n## Requirements\n\n- **R1** The file is there\n  - **C1** WHEN the work ends THEN a.txt exists because: you asked for it proof: 1\n\n## Design\n\nOne plain file.\n- Approved data: —\n\n### Not in this plan\n- Not observed: there is nothing to measure.\n\n## Tasks\n\n- [ ] **1** Make a file\n  serves: R1\n  needs: —\n  touches: a.txt\n  scope: one file\n  check: git hash-object a.txt\n"
	asked := plan
	for _, starts := range []string{"start_work", "delegate_task"} {
		model := localModel(t, func(_ int, body string) []frame {
			switch {
			case strings.Contains(body, "go ahead"):
				return callsTool("s", starts, frame{"instructions": "do it"})
			case strings.Contains(body, "Plan saved with"):
				return saysText("I drafted it.")
			case strings.Contains(body, "no project kind is recorded yet") && !strings.Contains(body, "Project kind recorded"):
				return callsTool("k", "set_project_kind", frame{"kind": "data", "owner_said": "Make a file"})
			case !strings.Contains(body, "Chosen: Full plan"):
				return callsTool("w", "choose_plan", frame{"kind": "full", "found": "One file.", "why": "The whole way."})
			}
			return callsTool("p", "propose_plan", frame{"plan": asked, "straight": "a one-file change"})
		})
		root := t.TempDir()
		studied(t, root)
		m := testModel()
		real, _ := filepath.EvalSymlinks(root)
		m.stateDir, _ = sessionDir(real)
		if starts == "delegate_task" { // only a team hands over
			team, _ := json.Marshal(providerProfile{BaseURL: model, Model: "local", CoderModel: "coder"})
			if err := writeState(filepath.Join(m.settingsDir(), "provider.json"), team, false); err != nil {
				t.Fatal(err)
			}
		}
		out := runProgram(t, root, model, nil, "run", "--trusted", "make a file")
		if q := m.chooseQuestionWaiting(); out.code != 4 || q == nil || len(q.Options) != 3 || !strings.HasPrefix(q.Options[0], "Full plan") {
			t.Fatalf("%s: the question which plan is not waiting: %+v", starts, out)
		}
		// The owner picks the plan in the window; the run goes on from it.
		if err := writeState(m.beginPath(chosenFile), []byte(fullPlanKind), false); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(m.beginPath(chooseQuestionFile))
		if out := runProgram(t, root, model, nil, "-c", "run", "--trusted", "continue"); out.code != 4 {
			t.Fatalf("%s: drafting after the owner chose: %+v", starts, out)
		}
		if by := m.beginText("kind.by"); by != "owner" {
			t.Fatalf("the owner's words of this turn were not found: %q", by)
		}
		drafts, _ := filepath.Glob(filepath.Join(m.stateDir, "*.draft.md"))
		if len(drafts) != 1 {
			t.Fatalf("drafts: %v", drafts)
		}
		draft, _ := os.ReadFile(drafts[0])
		for _, asJSON := range []bool{false, true} {
			args := []string{"-c", "run", "go ahead"}
			if asJSON {
				args = []string{"-c", "run", "--json", "go ahead"}
			}
			out := runProgram(t, root, model, nil, args...)
			if out.code != 4 || !strings.Contains(out.stdout, "Make a file") || !strings.Contains(out.stderr, "1 task") || !strings.Contains(out.stderr, "waits for your approval") {
				t.Fatalf("%s json=%t: %+v", starts, asJSON, out)
			}
			if asJSON {
				if strings.Contains(out.stdout, `"type":"result"`) || strings.Count(out.stdout, `"type":"plan"`) != 1 || !strings.Contains(out.stdout, `"tasks":1`) {
					t.Fatalf("%s: %s", starts, out.stdout)
				}
			} else if strings.HasPrefix(out.stdout, "\n") {
				t.Fatalf("%s: an empty answer was printed: %q", starts, out.stdout)
			}
			if strings.Contains(out.stdout, "is open in the plan card") {
				t.Fatalf("%s: says a card is open where there is none: %+v", starts, out)
			}
			if now, _ := os.ReadFile(drafts[0]); string(now) != string(draft) {
				t.Fatalf("%s: the draft changed", starts)
			}
			if _, err := os.Stat(filepath.Join(root, "a.txt")); err == nil {
				t.Fatalf("%s: work ran on a plan nobody approved", starts)
			}
		}
	}

	// An approved plan starts, and a question is answered.
	_, root := projectWithPlan(t, plan)
	model := localModel(t, func(n int, _ string) []frame {
		switch n {
		case 1:
			return saysText("A plan for one file.")
		case 2:
			return callsTool("s", "start_work", frame{})
		case 3:
			return callsTool("w", "write_file", frame{"path": "a.txt", "content": "made"})
		case 5:
			return triesFile()
		}
		return saysText("Done.")
	})
	if out := runProgram(t, root, model, nil, "run", "what is it?"); out.code != 0 || strings.TrimSpace(out.stdout) != "A plan for one file." {
		t.Fatalf("a question: %+v", out)
	}
	if out := runProgram(t, root, model, nil, "-c", "run", "--json", "--trusted", "go on"); out.code != 0 || !strings.Contains(out.stdout, `"type":"proof"`) {
		t.Fatalf("an approved plan: %+v", out)
	}
}

// After run, exec or -p the next word is the task, whatever it says; nothing
// else on the line starts a command of Mr. Code's own.
func TestRunReservedWords(t *testing.T) {
	// No release can be reached, whatever a command tries.
	for _, name := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"} {
		t.Setenv(name, "http://127.0.0.1:1")
	}
	var mu sync.Mutex
	var messages []string
	heard := func() []string {
		mu.Lock()
		defer mu.Unlock()
		got := messages
		messages = nil
		return got
	}
	model := localModel(t, func(_ int, body string) []frame {
		mu.Lock()
		defer mu.Unlock()
		var request struct {
			Messages []struct {
				Role    string
				Content any
			}
		}
		_ = json.Unmarshal([]byte(body), &request)
		for _, message := range request.Messages {
			if message.Role == "user" {
				messages = append(messages, fmt.Sprint(message.Content))
			}
		}
		return saysText("Heard.")
	})
	for i, word := range []string{"version", "help", "doctor", "verify", "run", "update", "exec"} {
		verb := []string{"run", "exec", "-p"}[i%3]
		other := t.TempDir()
		for _, args := range [][]string{{verb, word}, {verb, "--json", word}, {verb, word, "--json"}, {"-C", other, verb, word}, {verb, "-C", other, word}} {
			out := runProgram(t, t.TempDir(), model, nil, args...)
			got := heard()
			if out.code != 0 || !strings.Contains(out.stdout, "Heard.") || !slices.Contains(got, word) {
				t.Errorf("%v: the model heard %q: %+v", args, got, out)
			}
		}
		out := runProgram(t, t.TempDir(), model, nil, verb, "a task", word)
		if out.code != 1 || out.stdout != "" || heard() != nil || !strings.Contains(out.stderr, "one task") {
			t.Errorf("%s with an extra %s: %+v", verb, word, out)
		}
	}
	for _, args := range [][]string{{"run"}, {"-p", "--json"}} {
		if out := runProgram(t, t.TempDir(), model, nil, args...); out.code != 1 || !strings.Contains(out.stderr, "usage: mrcode") {
			t.Errorf("%v: %+v", args, out)
		}
	}
	for _, word := range []string{"version", "--version"} {
		if out := runProgram(t, t.TempDir(), model, nil, word); out.code != 0 || !strings.HasPrefix(out.stdout, "mrcode ") {
			t.Errorf("%s: %+v", word, out)
		}
	}
	if out := runProgram(t, t.TempDir(), model, nil, "--exec=version"); out.code != 0 || !strings.Contains(out.stdout, "Heard.") {
		t.Errorf("--exec=version: %+v", out)
	}
}

// A task that begins with a dash is a task when the flags are stopped or when
// the word is not one of Mr. Code's flags; flags still work around it.
func TestAHeadlessTaskBeginningWithDash(t *testing.T) {
	var mu sync.Mutex
	var tasks []string
	model := localModel(t, func(_ int, body string) []frame {
		mu.Lock()
		defer mu.Unlock()
		var request struct {
			Messages []struct {
				Role    string
				Content any
			}
		}
		_ = json.Unmarshal([]byte(body), &request)
		for _, message := range request.Messages {
			if message.Role == "user" {
				tasks = append(tasks, fmt.Sprint(message.Content))
			}
		}
		return saysText("Heard.")
	})
	for _, args := range [][]string{{"run", "--", "-foo"}, {"-p", "-foo"}, {"exec", "--", "--json"}} {
		mu.Lock()
		tasks = nil
		mu.Unlock()
		out := runProgram(t, t.TempDir(), model, nil, args...)
		want := args[len(args)-1]
		mu.Lock()
		got := slices.Clone(tasks)
		mu.Unlock()
		if out.code != 0 || !strings.Contains(out.stdout, "Heard.") || !slices.Contains(got, want) {
			t.Errorf("%v: model heard %q: %+v", args, got, out)
		}
	}
}

// A headless task reads its @file#lines the way a turn does and sends a key
// only by its name.
func TestAHeadlessTaskIsPreparedLikeATurn(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte("line one\nthe notes are here\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const key = "sk_live_FaKe0FaKe1FaKe2FaKe3"
	var mu sync.Mutex
	var bodies []string
	model := localModel(t, func(_ int, body string) []frame {
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		return saysText("Heard.")
	})
	out := runProgram(t, root, model, nil, "run", "read @notes.md#1-20 and use "+key)
	mu.Lock()
	all := strings.Join(bodies, "\n")
	mu.Unlock()
	if out.code != 0 || !strings.Contains(out.stdout, "Heard.") {
		t.Fatalf("run: %+v", out)
	}
	if !strings.Contains(all, "[File: notes.md]") || !strings.Contains(all, "the notes are here") {
		t.Errorf("the task's file was not inlined: %s", all)
	}
	if strings.Contains(all, key) || !strings.Contains(all, "FOUND_KEY_") {
		t.Errorf("the pasted key reached the model as typed: %s", all)
	}
}

// The owner's before hook decides the same steps in a run without a window
// as it does on screen, once for each, trusted or not.
func TestHeadlessHookParity(t *testing.T) {
	setup := func(refuses string) (m *model, root string, count func(string) int) {
		t.Helper()
		m, root = projectWithPlan(t, "- [ ] **1** Make a file\n  touches: a.txt\n  scope: one file\n  check: git hash-object a.txt\n")
		log := filepath.Join(t.TempDir(), "log")
		hook := filepath.Join(root, ".mrcode", "hooks", "before")
		if err := os.MkdirAll(filepath.Dir(hook), 0o700); err != nil {
			t.Fatal(err)
		}
		script := byShell(fmt.Sprintf("input=$(cat)\nprintf '%%s\\n' \"$input\" | tr '\\n' ' ' >> '%s'\nprintf '\\n' >> '%s'\ncase \"$input\" in *%s*) echo stopped by the hook; exit 1;; esac\n", log, log, refuses),
			"$text = [Console]::In.ReadToEnd()\nAdd-Content '"+log+"' ($text -replace '\\r?\\n', ' ')\nif ($text -like '*"+refuses+"*') { 'stopped by the hook'; exit 1 }\n")
		if err := os.WriteFile(hook, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := m.setTrust(true); err != nil {
			t.Fatal(err)
		}
		m.projectTrusted = true
		return m, root, func(text string) int {
			data, _ := os.ReadFile(log)
			n := 0
			for _, line := range strings.Split(string(data), "\n") {
				if strings.Contains(line, text) {
					n++
				}
			}
			return n
		}
	}
	work := func(command, last string) string {
		return localModel(t, func(n int, _ string) []frame {
			switch n {
			case 1:
				return callsTool("s", "start_work", frame{})
			case 2:
				return callsTool("c", "run_command", frame{"command": command})
			case 3:
				return callsTool("w", "write_file", frame{"path": "a.txt", "content": "made"})
			case 5:
				return triesFile()
			}
			return saysText(last)
		})
	}
	made := func(root string) bool { _, err := os.Stat(filepath.Join(root, "a.txt")); return err == nil }

	// On screen: refused before anyone is asked; allowed, it asks once.
	for _, refuse := range []bool{true, false} {
		refuses := "nothing-like-this"
		if refuse {
			refuses = "a.txt"
		}
		for _, mode := range []string{"", "trusted"} {
			m, root, count := setup(refuses)
			m.permissionMode = mode
			asked := 0
			done := make(chan struct{})
			go func() {
				for {
					select {
					case req := <-m.approvalQueue:
						asked++
						req.answer <- true
					case <-done:
						return
					}
				}
			}()
			m.project.ApproveCommand = m.approver(m.askOnScreen, func(string, string) {})
			registry, err := agent.NewToolRegistry(m.project.Tools()...)
			if err != nil {
				t.Fatal(err)
			}
			result, err := registry.Lookup("write_file").Call(context.Background(), json.RawMessage(`{"path":"a.txt","content":"made"}`))
			done <- struct{}{}
			wantAsked := 0
			if !refuse && mode == "" {
				wantAsked = 1
			}
			if err != nil || result.IsError != refuse || made(root) == refuse || asked != wantAsked || count("a.txt") != 1 {
				t.Errorf("window, refuse=%t mode=%q: %+v %v asked=%d hook=%d", refuse, mode, result, err, asked, count("a.txt"))
			}
		}
	}

	_, root, count := setup("a.txt")
	out := runProgram(t, root, work("echo from-the-model", "NEEDS_OWNER: the hook stopped it."), nil, "run", "--json", "--trusted", "go")
	if made(root) || !strings.Contains(out.stdout, `"rule":"hook"`) || !strings.Contains(out.stdout, "stopped by the hook") {
		t.Errorf("the hook did not stop a trusted run: made=%t %+v", made(root), out)
	}
	if count("from-the-model") != 1 {
		t.Errorf("the hook heard the command %d times", count("from-the-model"))
	}

	_, root, count = setup("from-the-model")
	out = runProgram(t, root, work("echo from-the-model", "Done."), nil, "run", "--json", "--trusted", "go")
	if !made(root) || out.code != 0 || !strings.Contains(out.stdout, "blocked by before hook") || count("Path: a.txt") != 1 {
		t.Errorf("an allowed edit after a stopped command: made=%t hook=%d %+v", made(root), count("Path: a.txt"), out)
	}

	_, root, _ = setup("nothing-like-this")
	if out = runProgram(t, root, work("echo from-the-model", "Done."), nil, "run", "go"); out.code != 2 || made(root) {
		t.Errorf("a step that needs an answer: made=%t %+v", made(root), out)
	}
}

// Nobody can be asked in a run without a screen: new or large work goes out as
// a study that waits for the owner, a small edit as its plan, in a
// trusted run too.
func TestAnUnwatchedRunStudiesWhatIsNotSmall(t *testing.T) {
	plan := func(file string) string {
		return fullPlan("- [ ] **1** Edit it\n  serves: R1\n  needs: —\n  touches: " + file + "\n  scope: one file\n  check: git hash-object a.txt\n")
	}
	for _, tc := range []struct {
		name, file, waits string
		trusted           bool
	}{
		{"new work", "b.txt", "study", false},
		{"new work in a trusted run", "b.txt", "study", true},
		{"a small edit", "a.txt", "plan", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ownSettings(t)
			root := t.TempDir()
			writeFiles(t, root, "a.txt")
			refused, pushed := false, false
			model := localModel(t, func(_ int, body string) []frame {
				switch {
				case strings.Contains(body, "Study saved") || strings.Contains(body, "Plan saved with"):
					// He tries to go on by himself: nothing runs.
					if !pushed {
						pushed = true
						return callsTool("go", tryInCopy, frame{"command": "echo went on > '" + filepath.Join(root, "a.txt") + "'", "seconds": 30})
					}
					return saysText("It waits for you.")
				case strings.Contains(body, "its study is not closed"):
					refused = true
					return callsTool("s", "propose_study", frame{"text": sampleStudy})
				case !strings.Contains(body, "Project kind recorded"):
					return callsTool("k", "set_project_kind", frame{"kind": "data", "why": "one text file"})
				case !strings.Contains(body, "take it back"):
					return callsTool("j", "judge_change", frame{"files": []string{tc.file}, "unknown": "none", "can_undo": true, "undo": "take it back"})
				case !strings.Contains(body, "Chosen: Full plan"):
					return callsTool("w", "choose_plan", frame{"kind": "full", "found": "One file.", "why": "The whole way."})
				}
				return callsTool("p", "propose_plan", frame{"plan": plan(tc.file), "straight": "a small change", "unknown": "none", "can_undo": true, "undo": "take it back"})
			})
			args := []string{"run", "change it"}
			if tc.trusted {
				args = []string{"run", "--trusted", "change it"}
			}
			out := runProgram(t, root, model, nil, args...)
			m := testModel()
			real, _ := filepath.EvalSymlinks(root)
			m.root = real
			m.stateDir, _ = sessionDir(real)
			if out.code == 4 && m.chooseQuestionWaiting() != nil {
				// The question which plan waits for the owner: their pick goes on to the plan.
				if err := writeState(m.beginPath(chosenFile), []byte(fullPlanKind), false); err != nil {
					t.Fatal(err)
				}
				_ = os.Remove(m.beginPath(chooseQuestionFile))
				out = runProgram(t, root, model, nil, append([]string{"-c"}, args...)...)
			}
			_, study := m.waitingBegin()
			drafts, _ := filepath.Glob(filepath.Join(m.stateDir, "session-*.draft.md"))
			if out.code != 4 || study != (tc.waits == "study") || refused != study || (len(drafts) == 1) != (tc.waits == "plan") {
				t.Fatalf("study waits %t, plans %d, refused %t: %+v", study, len(drafts), refused, out)
			}
			if ran := m.beginText("size"); !pushed || strings.Contains(ran, "went on") {
				t.Fatalf("he went on without the owner (tried %t): %s", pushed, ran)
			}
			if m.beginText("size") == "" {
				t.Fatal("the facts are not on record")
			}
		})
	}
}

// In a run without a screen, a study for what comes next is not taken for a yes
// to the open plan's work; asked for, that work runs to its end, and the study
// then waits as the work at hand.
func TestHeadlessBesideAnOpenPlan(t *testing.T) {
	const plan = "# One file\n\n## Requirements\n\n- **R1** The file is there\n  - **C1** WHEN the work ends THEN a.txt exists because: you asked for it proof: 1\n\n## Design\n\nOne plain file.\n- Approved data: —\n\n### Not in this plan\n- Not observed: there is nothing to measure.\n\n## Tasks\n\n- [ ] **1** Make a file\n  serves: R1\n  needs: —\n  touches: a.txt\n  scope: one file\n  check: git hash-object a.txt\n"
	m, root := projectWithPlan(t, plan)
	if err := errors.Join(writeState(m.beginPath("judged.json"), []byte("{}"), false), writeState(m.beginPath("study.draft.md"), []byte(sampleStudy), false)); err != nil {
		t.Fatal(err)
	}
	model := localModel(t, func(n int, body string) []frame {
		switch {
		case n == 1:
			return callsTool("s", "start_work", frame{})
		case n == 2:
			return callsTool("s2", "start_work", frame{"open_plan": true})
		case n == 3:
			return callsTool("w", "write_file", frame{"path": "a.txt", "content": "made"})
		case n == 5:
			return triesFile()
		}
		return saysText("Done.")
	})
	out := runProgram(t, root, model, nil, "run", "--trusted", "yes")
	if _, err := os.Stat(filepath.Join(root, "a.txt")); out.code != 4 || err == nil || !strings.Contains(out.stderr, "waits for your approval") {
		t.Fatalf("a yes to the study: %+v", out)
	}
	if out = runProgram(t, root, model, nil, "-c", "run", "--trusted", "go on with the open plan"); out.code != 4 || !strings.Contains(out.stderr, "1/1 proven") || !strings.Contains(out.stderr, "A card still waits") {
		t.Fatalf("the open plan's work: %+v", out)
	}
	if _, _, _, open := m.openPlan(); open {
		t.Fatal("the proven plan did not close")
	}
	if card, waits := m.waitingBegin(); !waits || card.Kind != "study" {
		t.Fatalf("the study was lost as the plan closed: %v %+v", waits, card.Kind)
	}
	// A question that waits does not swallow the answer to another one.
	data, _ := json.Marshal(chooseQuestion{Question: "Which plan?", Options: []string{planLabel(fixPlanKind)}})
	if err := writeState(m.beginPath(chooseQuestionFile), data, false); err != nil {
		t.Fatal(err)
	}
	if out = runProgram(t, root, model, nil, "run", "what does a.txt hold?"); out.code != 4 || !strings.Contains(out.stdout, "Done.") {
		t.Fatalf("the answer was swallowed: %+v", out)
	}
}

// Without a screen the owner's own words set aside what waits.
func TestHeadlessSetsAsideOnTheOwnersWords(t *testing.T) {
	m, root := projectWithPlan(t, "")
	if err := writeState(m.beginPath("study.draft.md"), []byte(sampleStudy), false); err != nil {
		t.Fatal(err)
	}
	model := localModel(t, func(n int, body string) []frame {
		if n == 1 {
			return callsTool("a", "set_aside", frame{"what": "cancel", "why": "Not wanted.", "owner_said": "forget that study"})
		}
		return saysText("Done.")
	})
	if out := runProgram(t, root, model, nil, "run", "forget that study"); out.code != 0 || m.beginText("study.draft.md") != "" {
		t.Fatalf("it still waits: %+v", out)
	}
}

// Without a screen a changed design is followed by its plan in the same run;
// the run stops only at the card.
func TestHeadlessPlanFollowsTheDesign(t *testing.T) {
	const plan = "# One file\n\n## Requirements\n\n- **R1** The file is there\n  - **C1** WHEN the work ends THEN a.txt exists because: you asked for it proof: 1\n\n## Design\n\nOne plain file.\n- Approved data: \u2014\n\n### Not in this plan\n- Not observed: there is nothing to measure.\n\n## Tasks\n\n- [ ] **1** Make a file\n  serves: R1\n  needs: \u2014\n  touches: a.txt\n  scope: one file\n  check: git hash-object a.txt\n"
	m, root := projectWithPlan(t, plan)
	if err := writeState(m.beginPath("redesigned"), []byte(m.readSpec().ID), false); err != nil {
		t.Fatal(err)
	}
	asked := false
	model := localModel(t, func(n int, body string) []frame {
		switch {
		case n == 1: // the work is started, though the design changed
			return callsTool("s", "start_work", frame{"open_plan": true})
		case !strings.Contains(body, "Plan saved with"):
			asked = strings.Contains(body, "The owner approved a corrected design")
			return callsTool("p", "propose_plan", frame{"plan": strings.Replace(plan, "scope: one file", "scope: one file, with a line", 1), "why": "the design changed", "unknown": []string{}, "can_undo": true, "undo": "git"})
		case strings.Contains(body, "Plan saved with"):
			return saysText("The plan follows the design now.")
		}
		return saysText("Done.")
	})
	out := runProgram(t, root, model, nil, "run", "--trusted", "go on with the open plan")
	if _, waits := m.waitingPlan(); !asked || !waits || out.code != 4 || !strings.Contains(out.stderr, "waits for your approval") {
		t.Fatalf("asked %t, a card waits %t: %+v", asked, waits, out)
	}
}
