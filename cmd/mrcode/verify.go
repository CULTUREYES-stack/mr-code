package main

import (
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
	"strings"
	"sync"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// useHome makes every folder a system calls home, settings or cache this one.
func useHome(set func(name, value string), home string) {
	set("HOME", home)
	set("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	set("USERPROFILE", home)
	set("AppData", filepath.Join(home, "AppData", "Roaming"))
	set("LocalAppData", filepath.Join(home, "AppData", "Local"))
}

// verifyResult is one thing that was actually run, in words the owner can read.
type verifyResult struct {
	Name   string
	State  checkState
	Detail string
}

type checkState string

const (
	checkPassed  checkState = "passed"
	checkFailed  checkState = "failed"
	checkSkipped checkState = "skipped" // it cannot run on this system
)

// verify runs the installed program on this machine: it starts, its sandbox
// closes the network, a real build runs through the same command path the
// model uses, and a plan goes from draft to proof. A local stand-in answers
// for the model: how a real model behaves is proven by real runs, not here.
func verify() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	root, err := os.MkdirTemp("", "mrcode-verify-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)

	results := []verifyResult{
		checkBinaryStarts(exe),
		checkSandboxBlocksNetwork(),
		checkRealBuild(root),
	}
	results = append(results, checkJourney(exe, root)...)

	return report(results)
}

// report prints what each check showed and records a run with no failure.
func report(results []verifyResult) error {
	count := map[checkState]int{}
	fmt.Println("Mr. Code — checking itself")
	fmt.Println()
	for _, r := range results {
		count[r.State]++
		mark := map[checkState]string{checkPassed: "✓", checkFailed: "✗", checkSkipped: "–"}[r.State]
		fmt.Printf("  %s %-34s %s\n", mark, r.Name, r.Detail)
	}
	fmt.Println()
	fmt.Printf("%d passed, %d failed, %d skipped on this machine.\n", count[checkPassed], count[checkFailed], count[checkSkipped])
	fmt.Println("The plan and conversation checks use a local stand-in for the model; no real model was tested.")
	if failures := count[checkFailed]; failures > 0 {
		fmt.Println("This build does not behave as promised.")
		return fmt.Errorf("%d check(s) failed", failures)
	}
	if err := recordSelfCheck(); err != nil {
		return fmt.Errorf("everything passed, but that could not be saved: %w", err)
	}
	return nil
}

// checkBinaryStarts reports whether the program runs at all.
func checkBinaryStarts(exe string) verifyResult {
	out, err := exec.Command(exe, "--version").Output()
	if err != nil {
		return verifyResult{"starts", checkFailed, "the program did not run: " + err.Error()}
	}
	return verifyResult{"starts", checkPassed, strings.TrimSpace(string(out))}
}

// checkSandboxBlocksNetwork reports whether an approved command can reach the
// network. This is the promise that matters most, so it is checked, not claimed.
func checkSandboxBlocksNetwork() verifyResult { return checkSandboxOn(runtime.GOOS) }

func checkSandboxOn(system string) verifyResult {
	if os.Getenv("MRCODE_SANDBOX") == "off" {
		return verifyResult{"sandbox closes the network", checkSkipped, "skipped: you turned the sandbox off"}
	}
	if system == "windows" {
		// Mr. Code tried it already, to know what this Windows holds.
		switch tools.HeldHere() {
		case tools.SandboxWindows:
			return verifyResult{"sandbox closes the network", checkPassed, "sandboxed: tried here, network closed"}
		case tools.SandboxOpenNet:
			return verifyResult{"sandbox closes the network", checkSkipped, "skipped: this Windows leaves the network open to a sandboxed command"}
		}
		return verifyResult{"sandbox closes the network", checkFailed, "not sandboxed: the sandbox did not start here"}
	}
	if _, err := exec.LookPath("curl"); err != nil {
		return verifyResult{"sandbox closes the network", checkSkipped, "skipped: curl is not installed here"}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	p := &tools.Project{Root: os.TempDir(), ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	r, err := p.RunCommand(context.Background(), "curl -fs --max-time 3 "+server.URL+" >/dev/null && echo REACHED || echo BLOCKED", 10*time.Second)
	if err != nil {
		return verifyResult{"sandbox closes the network", checkFailed, describe(err, r.Content)}
	}
	note := strings.SplitN(strings.TrimSpace(r.Content), "\n", 2)[0]
	if strings.Contains(note, "not sandboxed") {
		return verifyResult{"sandbox closes the network", checkFailed, note}
	}
	if strings.Contains(r.Content, "REACHED") {
		return verifyResult{"sandbox closes the network", checkFailed, "a sandboxed command reached the local network fixture"}
	}
	if !strings.Contains(r.Content, "BLOCKED") {
		return verifyResult{"sandbox closes the network", checkFailed, note}
	}
	return verifyResult{"sandbox closes the network", checkPassed, note}
}

// checkRealBuild compiles a small program through the same tool path the agent
// uses, and reports what protection that build had.
func checkRealBuild(root string) verifyResult {
	if _, err := exec.LookPath("go"); err != nil {
		return verifyResult{"a real build runs", checkSkipped, "skipped: Go is not installed here"}
	}
	dir, err := os.MkdirTemp(root, "build-")
	if err != nil {
		return verifyResult{"a real build runs", checkFailed, err.Error()}
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example\n\ngo 1.21\n"), 0600); err != nil {
		return verifyResult{"a real build runs", checkFailed, err.Error()}
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0600); err != nil {
		return verifyResult{"a real build runs", checkFailed, err.Error()}
	}
	p := &tools.Project{Root: dir, ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	r, err := p.RunCommand(context.Background(), "go build ./...", 90*time.Second)
	if err != nil {
		return verifyResult{"a real build runs", checkFailed, describe(err, r.Content)}
	}
	return verifyResult{"a real build runs", checkPassed, "compiled · " + strings.SplitN(strings.TrimSpace(r.Content), "\n", 2)[0]}
}

// checkJourney runs the program the way a person does, in a home of its own: a
// plan is drafted, approved, worked and proven, the conversation is picked up
// again, and proof that no longer holds is refused. It stops at the first step
// that fails, since each one builds on the last.
func checkJourney(exe, parent string) (results []verifyResult) {
	check := "test -f b.txt"
	if runtime.GOOS == "windows" {
		check = "Get-Item b.txt"
	}
	plan := "# One file\n\n## Requirements\n\n- **R1** The file is there\n  - **C1** WHEN the work ends THEN b.txt exists because: you asked for it proof: 1\n\n## Design\n\nOne plain file.\n- Approved data: —\n\n### Not in this plan\n- Not observed: there is nothing to start or measure.\n\n## Tasks\n\n- [ ] **1** Write b.txt\n  serves: R1\n  needs: —\n  touches: b.txt\n  scope: one file\n  check: " + check + "\n"

	step := "a draft changes nothing"
	broke := func(err error) []verifyResult {
		return append(results, verifyResult{step, checkFailed, err.Error()})
	}
	base, err := os.MkdirTemp(parent, "journey-")
	if err == nil {
		base, err = filepath.EvalSymlinks(base)
	}
	root := filepath.Join(base, "project")
	if err == nil {
		err = os.Mkdir(root, 0o700)
	}
	if err != nil {
		return broke(err)
	}
	var restore []func()
	useHome(func(name, value string) {
		old, had := os.LookupEnv(name)
		restore = append(restore, func() {
			if had {
				os.Setenv(name, old)
			} else {
				os.Unsetenv(name)
			}
		})
		os.Setenv(name, value)
	}, filepath.Join(base, "home"))
	defer func() {
		for _, undo := range restore {
			undo()
		}
	}()

	stand := &standIn{}
	server := httptest.NewServer(http.HandlerFunc(stand.answer))
	defer server.Close()
	// run gives the program the model's replies in order and holds the step to
	// its exit code and to what must be true afterwards.
	run := func(code int, done string, holds func(output string) bool, replies []string, args ...string) bool {
		stand.next(replies)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "MR_CODE_BASE_URL="+server.URL+"/v1", "MR_CODE_MODEL=stand-in", "MR_CODE_API_KEY=local")
		output, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			results = broke(err)
			return false
		}
		if got := cmd.ProcessState.ExitCode(); got != code || !holds(string(output)) {
			results = broke(fmt.Errorf("exit %d: %s", got, describe(errors.New("no output"), string(output))))
			return false
		}
		results = append(results, verifyResult{step, checkPassed, done})
		return true
	}

	file := filepath.Join(root, "b.txt")
	dir, err := sessionDir(root)
	if err != nil {
		return broke(err)
	}
	// The owner's own word to go without a study.
	if err := writeState(filepath.Join(dir, "start", "skipped"), []byte("a check of Mr. Code itself"), false); err != nil {
		return broke(err)
	}
	// The question which plan waits for the owner, and nothing else changes.
	if !run(4, "the question which plan waits for the owner", func(string) bool {
		drafts, _ := filepath.Glob(filepath.Join(dir, "*.draft.md"))
		_, hasQuestion := os.Stat(filepath.Join(dir, "start", chooseQuestionFile))
		_, err := os.Stat(file)
		return len(drafts) == 0 && hasQuestion == nil && os.IsNotExist(err)
	}, []string{callReply("set_project_kind", map[string]any{"kind": "data", "why": "one text file"}), callReply("choose_plan", map[string]any{"kind": "full", "found": "One new file.", "why": "It shows the whole way."})}, "run", "--trusted", "plan a file") {
		return results
	}
	// The owner's pick on the question card in the window.
	if err := writeState(filepath.Join(dir, "start", chosenFile), []byte(fullPlanKind), false); err != nil {
		return broke(err)
	}
	if err := os.Remove(filepath.Join(dir, "start", chooseQuestionFile)); err != nil {
		return broke(err)
	}
	step = "a draft changes nothing"
	if !run(4, "the plan waits for approval", func(string) bool {
		drafts, _ := filepath.Glob(filepath.Join(dir, "*.draft.md"))
		_, err := os.Stat(file)
		return len(drafts) == 1 && os.IsNotExist(err)
	}, []string{callReply("propose_plan", map[string]any{"plan": plan, "straight": "a one-file check of Mr. Code itself", "unknown": []string{}, "can_undo": true, "undo": "delete the file"}), textReply("The plan is ready.")}, "-c", "run", "--trusted", "go on") {
		return results
	}

	step = "a turn works and proves the plan"
	project, err := tools.NewProject(root, nil)
	if err != nil {
		return broke(err)
	}
	m := &model{root: root, stateDir: dir, project: project}
	if _, err := m.lockPlan([]byte(plan), ""); err != nil {
		return broke(err)
	}
	start := callReply("start_work", map[string]string{})
	if !run(0, "file written, checked, tried, plan closed", func(string) bool {
		closed, _ := filepath.Glob(filepath.Join(dir, "closed", "*", "plan.json"))
		_, err := os.Stat(file)
		return err == nil && len(closed) == 1 && m.readSpec().ID == ""
	}, []string{start, callReply("write_file", map[string]string{"path": "b.txt", "content": "made"}), textReply("Done."),
		callReply(tryTool, map[string]string{"mistake": "The file is empty.", "command": "git hash-object b.txt"}), textReply("Done.")}, "run", "--trusted", "write the file") {
		return results
	}

	step = "a conversation is picked up again"
	before, _ := m.savedSessions()
	if !run(0, "same conversation, nothing lost", func(output string) bool {
		after, err := m.savedSessions()
		return err == nil && len(after) == len(before) && strings.Contains(output, "Picked up.") && stand.heard("write the file") && stand.heard("write_file")
	}, []string{textReply("Picked up.")}, "-c", "run", "where were we") {
		return results
	}

	step = "proof that went stale is refused"
	if err := os.Remove(file); err != nil {
		return broke(err)
	}
	if _, err := m.lockPlan([]byte(plan), ""); err != nil {
		return broke(err)
	}
	claim := textReply("Everything is complete.")
	run(1, "the file was gone, so the plan stays open", func(string) bool {
		board, err := m.evaluateSpec(context.Background(), m.readSpec())
		return err == nil && board.Pending && board.Proven == 0
	}, []string{start, claim, claim, claim, textReply("NEEDS_OWNER: The file was removed. Should it be restored?")}, "run", "--trusted", "finish the plan")
	return results
}

// standIn answers as a model would, with the replies it was given, in order;
// the last one is repeated.
type standIn struct {
	mu      sync.Mutex
	replies []string
	asked   string
}

func (s *standIn) next(replies []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies, s.asked = replies, ""
}

// heard reports whether the last request held these words.
func (s *standIn) heard(words string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Contains(s.asked, words)
}

func (s *standIn) answer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fmt.Fprint(w, `{"data":[{"id":"stand-in"}]}`)
		return
	}
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = string(body)
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", s.replies[0])
	if len(s.replies) > 1 {
		s.replies = s.replies[1:]
	}
}

func textReply(text string) string {
	return reply(map[string]any{"content": text}, "stop")
}

func callReply(name string, args any) string {
	data, _ := json.Marshal(args)
	return reply(map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": name, "type": "function", "function": map[string]any{"name": name, "arguments": string(data)}}}}, "tool_calls")
}

func reply(delta map[string]any, finish string) string {
	data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": finish}}})
	return string(data)
}

// describe turns an error and output into one line the owner can act on.
func describe(err error, output string) string {
	if err == nil {
		return "ok"
	}
	text := strings.TrimSpace(output)
	if at := strings.LastIndexByte(text, '\n'); at >= 0 {
		text = text[at+1:]
	}
	if text == "" {
		text = err.Error()
	}
	return text
}

// verifyHint is the one line a session should end with, when the product has not
// checked itself since the last change. Silence would be the invention of
// confidence; a line in the transcript is a fact the owner can act on.
func verifyHint() string {
	data, _ := os.ReadFile(selfCheckPath())
	build, when, _ := strings.Cut(string(data), " ")
	checked, err := time.Parse(time.RFC3339, when)
	if err != nil || build != version {
		return "this build has never checked itself · run `mrcode verify`"
	}
	age := time.Since(checked).Truncate(time.Hour)
	if age > 24*time.Hour {
		return fmt.Sprintf("last self-check was %d days ago · run `mrcode verify`", max(1, int(age.Hours()/24)))
	}
	return ""
}

// selfCheckPath is one for this computer: it is the program that was checked,
// not a project.
func selfCheckPath() string { return filepath.Join(filepath.Dir(settingsPath()), "verified") }

// recordSelfCheck stamps a real run, so a later hint can tell the truth about
// when the product last proved itself.
func recordSelfCheck() error {
	if settingsPath() == "" {
		return errors.New("no settings folder here")
	}
	return writeState(selfCheckPath(), []byte(version+" "+time.Now().UTC().Format(time.RFC3339)), false)
}
