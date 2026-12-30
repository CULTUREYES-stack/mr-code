package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// testEditor is a code editor talking to the real program.
type testEditor struct {
	t      *testing.T
	in     io.WriteCloser
	lines  chan map[string]any
	n      int
	answer string // to a permission; empty leaves it open
	asked  chan struct{}
	ended  chan error
}

func newTestEditor(t *testing.T, model string) *testEditor {
	t.Helper()
	exe, err := builtProgram()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "acp")
	cmd.Dir = t.TempDir()
	cmd.Env = append(cmd.Environ(), "MR_CODE_BASE_URL="+model, "MR_CODE_MODEL=local", "MR_CODE_API_KEY=test-key", "MRCODE_NO_UPDATE=1", "NOD_TAILSCALE_BIN=")
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	e := &testEditor{t: t, in: in, lines: make(chan map[string]any, 1000), answer: "allow", asked: make(chan struct{}, 10), ended: make(chan error, 1)}
	go func() {
		read := bufio.NewReader(out)
		for {
			line, err := read.ReadBytes('\n')
			if err != nil {
				break
			}
			var l map[string]any
			if json.Unmarshal(line, &l) != nil {
				l = map[string]any{"broken": string(line)}
			}
			l["raw"] = string(line)
			e.lines <- l
		}
		close(e.lines)
		e.ended <- cmd.Wait()
	}()
	t.Cleanup(func() { _ = in.Close(); _ = cmd.Process.Kill() })
	return e
}

func (e *testEditor) send(v map[string]any) {
	v["jsonrpc"] = "2.0"
	data, _ := json.Marshal(v)
	_, _ = e.in.Write(append(data, '\n'))
}

// call sends a request and returns its answer and all that came before it.
func (e *testEditor) call(method string, params map[string]any) (answer map[string]any, said string) {
	e.t.Helper()
	e.n++
	e.send(map[string]any{"id": e.n, "method": method, "params": params})
	limit := time.After(40 * time.Second)
	for {
		select {
		case l, ok := <-e.lines:
			if !ok {
				e.t.Fatalf("%s: the program closed\n%s", method, said)
			}
			if l["broken"] != nil {
				e.t.Fatalf("not a line of the protocol: %q", l["broken"])
			}
			raw := l["raw"].(string)
			delete(l, "raw")
			e.t.Log("LINE " + strings.TrimSpace(raw))
			if l["method"] == nil && l["id"] == float64(e.n) {
				return l, said
			}
			said += raw
			if l["method"] == "session/request_permission" {
				select {
				case e.asked <- struct{}{}:
				default:
				}
				if e.answer != "" {
					e.send(map[string]any{"id": l["id"], "result": map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": e.answer}}})
				}
			}
		case <-limit:
			e.t.Fatalf("%s was not answered\n%s", method, said)
		}
	}
}

func (e *testEditor) open(root string, servers ...any) string {
	e.t.Helper()
	a, said := e.call("session/new", map[string]any{"cwd": root, "mcpServers": append([]any{}, servers...)})
	result, _ := a["result"].(map[string]any)
	id, _ := result["sessionId"].(string)
	if id == "" || said != "" { // an editor may drop what comes before the answer
		e.t.Fatalf("no chat, or words before it: %v\n%s", a, said)
	}
	return id
}

// says sends a message, holds the turn to how it must end, and returns what
// was shown.
func (e *testEditor) says(id, text, end string) string {
	e.t.Helper()
	a, said := e.call("session/prompt", map[string]any{"sessionId": id, "prompt": []any{map[string]any{"type": "text", "text": text}}})
	result, _ := a["result"].(map[string]any)
	if result["stopReason"] != end {
		e.t.Fatalf("%q ended with %v, not %q\n%s", text, a, end, said)
	}
	return said
}

// scriptedModel answers with what the test put next, else with a greeting.
func scriptedModel(t *testing.T) (url string, next func(replies ...[]frame), heard func(string) bool) {
	var mu sync.Mutex
	var script [][]frame
	var bodies strings.Builder
	url = localModel(t, func(_ int, body string) []frame {
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(body, namePrompt[:40]) { // asked in the background, at any moment
			return saysText("A short name")
		}
		bodies.WriteString(body)
		if len(script) == 0 {
			return saysText("Hello from the model.")
		}
		reply := script[0]
		script = script[1:]
		return reply
	})
	return url, func(replies ...[]frame) {
			mu.Lock()
			defer mu.Unlock()
			script = replies
		}, func(words string) bool {
			mu.Lock()
			defer mu.Unlock()
			return strings.Contains(bodies.String(), words)
		}
}

func holds(t *testing.T, said string, words ...string) {
	t.Helper()
	for _, w := range words {
		if !strings.Contains(said, w) {
			t.Fatalf("%q is missing in:\n%s", w, said)
		}
	}
}

// ready opens a chat and answers the first question of a new project.
func (e *testEditor) ready(root string, servers ...any) string {
	e.t.Helper()
	id := e.open(root, servers...)
	holds(e.t, e.says(id, "hello", "end_turn"), "Use this project's own files?", "1. Use them")
	holds(e.t, e.says(id, "1", "end_turn"), "Hello from the model")
	return id
}

func TestAnEditorHoldsAWholeConversation(t *testing.T) {
	needsShell(t)
	root := t.TempDir()
	model, next, _ := scriptedModel(t)
	run := callsTool("c", "run_command", frame{"command": "echo made > made.txt"})
	e := newTestEditor(t, model)
	a, _ := e.call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}})
	if a["result"].(map[string]any)["protocolVersion"] != float64(1) {
		t.Fatalf("%v", a)
	}
	id := e.ready(root)
	made := filepath.Join(root, "made.txt")

	next(run, saysText("It is handled."))
	e.answer = "decline"
	holds(t, e.says(id, "make the file", "end_turn"), "session/request_permission", `"reject_once"`, "It is handled.")
	if _, err := os.Stat(made); err == nil {
		t.Fatal("a refused command ran")
	}
	// An answer that was never offered is a no.
	next(run, saysText("It is handled."))
	e.answer = "sure"
	e.says(id, "make the file", "end_turn")
	if _, err := os.Stat(made); err == nil {
		t.Fatal("an answer that was not offered counted as a yes")
	}
	next(run, saysText("It is handled."))
	e.answer = "allow"
	e.says(id, "make the file", "end_turn")
	if _, err := os.Stat(made); err != nil {
		t.Fatal("the allowed command did not run")
	}

	// Stop: the work ends and the turn says so.
	next([]frame{nil})
	time.AfterFunc(time.Second, func() {
		e.send(map[string]any{"method": "session/cancel", "params": map[string]any{"sessionId": id}})
	})
	e.says(id, "wait here", "cancelled")

	// Closed and opened again: the whole chat comes back, each message once.
	e.call("session/close", map[string]any{"sessionId": id})
	if a, _ := e.call("session/prompt", map[string]any{"sessionId": id, "prompt": []any{map[string]any{"type": "text", "text": "x"}}}); a["error"] == nil {
		t.Fatal("a closed chat took a message")
	}
	a, said := e.call("session/load", map[string]any{"sessionId": id, "cwd": root, "mcpServers": []any{}})
	if a["error"] != nil || strings.Count(said, `"user_message_chunk"`) < 4 || !strings.Contains(said, "Hello from the model") {
		t.Fatalf("%v\n%s", a, said)
	}
	holds(t, e.says(id, "hello again", "end_turn"), "Hello from the model")
	if a, _ := e.call("session/load", map[string]any{"sessionId": "session-none", "cwd": root, "mcpServers": []any{}}); a["error"].(map[string]any)["code"] != float64(acpNoSession) {
		t.Fatalf("%v", a)
	}

	_ = e.in.Close()
	select {
	case err := <-e.ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("it stays open after the editor closed")
	}
}

// An editor may approve by itself, so what cannot be undone is written out too.
func TestAnEditorNeverApprovesWhatCannotBeUndone(t *testing.T) {
	for command, step := range map[string]bool{"go test ./...": true, "git push": false, "rm -rf notes": false, `sh -c "rm x"`: false, "zsh -lc 'rm x'": false, "git rm a.txt": false, "sh -c 'git -C r push'": false, "sh -c 'go test ./...'": true, "git rm --cached a.txt": true} {
		detail := "Command: " + command
		a := approvalMsg{tool: "run command", irreversible: isIrreversible("run command", detail)}
		a.rules, a.rule = ruleScope("run command", detail)
		ask := remoteAsk{Kind: "approve", Irreversible: a.irreversible}
		for _, choice := range a.approvalChoices() {
			ask.Options = append(ask.Options, remoteOption{Value: choice})
		}
		if isStep(ask) != step {
			t.Errorf("%s: asked in the editor's own way is %t", command, !step)
		}
	}
}

// Some editors approve by themselves, so a plan is never asked as a
// permission: it is written out, and only the owner's next message answers it.
func TestAnEditorNeverApprovesAPlan(t *testing.T) {
	root := t.TempDir()
	plan := fullPlan("- [ ] **1** Write a.txt\n  needs: —\n  touches: a.txt\n  scope: one file\n  check: git --version\n")
	model, next, heard := scriptedModel(t)
	e := newTestEditor(t, model)
	studied(t, root)
	id := e.ready(root)
	next(callsTool("k", "set_project_kind", frame{"kind": "data", "why": "one text file"}), callsTool("w", "choose_plan", frame{"kind": "full", "found": "One file.", "why": "The whole way.", "owner_said": "plan a file"}), callsTool("p", "propose_plan", frame{"plan": plan, "straight": "a one-file plan the owner asked for", "unknown": []string{}, "can_undo": true, "undo": "delete the file"}), saysText("The plan is ready."))
	said := e.says(id, "plan a file", "end_turn")
	holds(t, said, "No map and design", "1. Yes, straight to the plan", "Answer with a number")
	if !strings.Contains(said, "session/request_permission") {
		said = e.says(id, "1", "end_turn")
	}
	holds(t, said, "Write a.txt", "Approve this plan?", "Answer with a number")
	if strings.Contains(said, "session/request_permission") {
		t.Fatalf("a plan was asked as a permission:\n%s", said)
	}
	// Other words are a message, and approve nothing.
	if said = e.says(id, "2 files would be better", "end_turn"); strings.Contains(said, `"sessionUpdate":"plan"`) {
		t.Fatalf("words approved the plan:\n%s", said)
	}
	if !heard("2 files would be better") {
		t.Fatal("the message did not reach the model")
	}
	// Opened again with the plan waiting: the card shows by itself, and a message
	// is answered in its own turn.
	e.call("session/close", map[string]any{"sessionId": id})
	if a, _ := e.call("session/load", map[string]any{"sessionId": id, "cwd": root, "mcpServers": []any{}}); a["error"] != nil {
		t.Fatalf("%v", a)
	}
	next(saysText("Two it is."))
	holds(t, e.says(id, "two files, please", "end_turn"), "Approve this plan?", "Two it is.")
	holds(t, e.says(id, "/plan review", "end_turn"), "Write a.txt", "Answer with a number")
	time.AfterFunc(4*time.Second, func() { // the work itself is not this test's
		e.send(map[string]any{"method": "session/cancel", "params": map[string]any{"sessionId": id}})
	})
	_, said = e.call("session/prompt", map[string]any{"sessionId": id, "prompt": []any{map[string]any{"type": "text", "text": "1"}}})
	holds(t, said, `"sessionUpdate":"plan"`, `"content":"Write a.txt"`)
}

// The editor's own servers work in its chat and are not kept.
func TestAnEditorsServerIsForItsChatOnly(t *testing.T) {
	root, exe := t.TempDir(), must(os.Executable())
	model, next, heard := scriptedModel(t)
	e := newTestEditor(t, model)
	id := e.ready(root, map[string]any{"name": "Look Up", "command": exe, "args": []string{"stdio"}, "env": []any{
		map[string]any{"name": "MR_CODE_TEST_STDIO", "value": "1"}, map[string]any{"name": "FIXTURE_SERVICE_TOKEN", "value": "test-token-of-the-editor"},
	}})
	if !heard("mcp_look-up_lookup") {
		t.Fatal("the model was not given the editor's server")
	}
	next(callsTool("l", "mcp_look-up_lookup", frame{}), saysText("The server answered."))
	holds(t, e.says(id, "look it up", "end_turn"), "stdio connected with its token", "The server answered.")
	_ = filepath.WalkDir(testHome, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if data, _ := os.ReadFile(path); strings.Contains(string(data), "test-token-of-the-editor") {
				t.Errorf("the editor's key was kept in %s", path)
			}
		}
		return nil
	})
}

// A number alone answers a card, with words after a colon; a message that only
// begins with one is a message.
func TestWhatAnswersANumberedCard(t *testing.T) {
	for text, want := range map[string][]string{"1": {"1", ""}, " 2 ": {"2", ""}, "1: use blue": {"1", "use blue"}, "2 files would be better": nil, "1.": nil, "yes": nil} {
		got := cardNumber.FindStringSubmatch(text)
		if got != nil {
			got = got[1:]
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: %q", text, got)
		}
	}
	for address, want := range map[string]string{"file:///a/b%20c.txt": "/a/b c.txt", "file:///C:/x/y.go#L3": "C:/x/y.go#L3", "https://a.b/c": "https://a.b/c"} {
		if got := filePath(address); got != want {
			t.Errorf("%q: %q", address, got)
		}
	}
}
