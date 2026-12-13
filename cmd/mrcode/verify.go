package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

// verifyResult is one thing that was actually run, in words the owner can read.
type verifyResult struct {
	Name   string
	Passed bool
	Detail string
}

// verify drives the real installed binary through the journey a person takes —
// start, a turn, an approved write, a check, quit, resume — against a local
// stand-in provider, and reports each step.
//
// It is the answer to "a human can't test everything": this runs the whole
// product, not a function of it, and says in plain words what happened. It does
// not prove how a particular model behaves; it proves the harness around it.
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
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello\n"), 0600); err != nil {
		return err
	}

	results := []verifyResult{
		checkSandboxBlocksNetwork(),
		checkBinaryStarts(exe),
		checkFaultIsCorrected(exe, root),
	}
	results = append(results, checkWholeJourney(exe, root)...)

	failures := 0
	fmt.Println("Mr. Code — checking itself")
	fmt.Println()
	for _, r := range results {
		mark := "✓"
		if !r.Passed {
			mark = "✗"
			failures++
		}
		fmt.Printf("  %s %-34s %s\n", mark, r.Name, r.Detail)
	}
	fmt.Println()
	if failures > 0 {
		fmt.Printf("%d of %d checks failed. This build does not behave as promised.\n", failures, len(results))
		return fmt.Errorf("%d check(s) failed", failures)
	}
	if dir, err := sessionDir(mustGetwd()); err == nil {
		recordSelfCheck(dir)
	}
	fmt.Printf("All %d checks passed on this machine.\n", len(results))
	fmt.Println("Verified with a local fixture provider.")
	return nil
}

// checkBinaryStarts reports whether the program runs at all.
func checkBinaryStarts(exe string) verifyResult {
	out, err := exec.Command(exe, "--version").Output()
	if err != nil {
		return verifyResult{"starts", false, "the program did not run: " + err.Error()}
	}
	return verifyResult{"starts", true, strings.TrimSpace(string(out))}
}

// checkSandboxBlocksNetwork reports whether an approved command can reach the
// network. This is the promise that matters most, so it is checked, not claimed.
func checkSandboxBlocksNetwork() verifyResult {
	if os.Getenv("MRCODE_SANDBOX") == "off" {
		return verifyResult{"sandbox closes the network", false, "the owner turned the sandbox off"}
	}
	if _, err := exec.LookPath("curl"); err != nil {
		return verifyResult{"sandbox closes the network", false, "curl is unavailable"}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	p := &tools.Project{Root: os.TempDir(), ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	r, err := p.RunCommand(context.Background(), "curl -fs --max-time 3 "+server.URL+" >/dev/null && echo REACHED || echo BLOCKED", 10*time.Second)
	if err != nil {
		return verifyResult{"sandbox closes the network", false, describe(err, r.Content)}
	}
	note := strings.SplitN(strings.TrimSpace(r.Content), "\n", 2)[0]
	if strings.Contains(note, "not sandboxed") {
		return verifyResult{"sandbox closes the network", false, note}
	}
	if strings.Contains(r.Content, "REACHED") {
		return verifyResult{"sandbox closes the network", false, "a sandboxed command reached the local network fixture"}
	}
	return verifyResult{"sandbox closes the network", strings.Contains(r.Content, "BLOCKED"), note}
}

// checkWholeJourney runs the product the way a person uses it: one headless turn
// that must read a file, write one, and run a check — then quit and resume.
func checkWholeJourney(exe, root string) []verifyResult {
	var out []verifyResult
	const initialPrompt = "write b.txt then check it"
	const resumePrompt = "continue the saved verification"
	const resumeReply = "The original prompt and tool results are present."
	const proofPrompt = "run the locked workspace check"
	const stalePrompt = "claim completion after the workspace changed"
	const proofCommand = "test -f b.txt"

	// A stand-in provider that answers like a real one: it asks for a tool, gets
	// the result, then reports. It is local, so nothing leaves the machine.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		toolResults := 0
		correctedThreeTimes := false
		var prompt string
		hasInitialPrompt := false
		for _, msg := range body.Messages {
			if msg.Role == "tool" {
				toolResults++
			}
			if text, ok := msg.Content.(string); ok && msg.Role == "system" {
				correctedThreeTimes = strings.Contains(text, "Recovery attempt 3.")
			}
			if text, ok := msg.Content.(string); ok && msg.Role == "user" {
				hasInitialPrompt = hasInitialPrompt || text == initialPrompt
				prompt = text
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch {
		case prompt == stalePrompt && correctedThreeTimes:
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"NEEDS_OWNER: The fixture file was removed. Should it be restored?"}}]}`+"\n\n")
		case prompt == stalePrompt:
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Everything is complete."}}]}`+"\n\n")
		case prompt == proofPrompt && toolResults == 0:
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"check","function":{"name":"run_command","arguments":"{\"command\":\"test -f b.txt\"}"}}]}}]}`+"\n\n")
		case prompt == resumePrompt:
			if hasInitialPrompt && toolResults == 2 {
				fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", resumeReply)
			}
		case toolResults == 0:
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"w1","function":{"name":"write_file","arguments":"{\"path\":\"b.txt\",\"content\":\"created\"}"}}]}}]}`+"\n\n")
		case toolResults == 1:
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"r1","function":{"name":"run_command","arguments":"{\"command\":\"test -f b.txt\"}"}}]}}]}`+"\n\n")
		default:
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Wrote b.txt and the check passed."}}]}`+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	env := append(os.Environ(),
		"MR_CODE_BASE_URL="+server.URL,
		"MR_CODE_MODEL=verify-model",
		"MR_CODE_API_KEY=local",
	)
	run := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, args...)
		cmd.Dir = root
		cmd.Env = env
		output, err := cmd.CombinedOutput()
		return string(output), err
	}

	// 1. A turn that writes a file and runs a check.
	output, err := run("--exec="+initialPrompt, "--trusted")
	written := false
	if _, statErr := os.Stat(filepath.Join(root, "b.txt")); statErr == nil {
		written = true
	}
	out = append(out, verifyResult{
		"a turn writes a file", written && err == nil,
		describe(err, output),
	})

	canonicalRoot, rootErr := filepath.EvalSymlinks(root)
	dir, dirErr := sessionDir(canonicalRoot)
	before, beforeErr := (&model{stateDir: dir}).savedSessions()
	resumed, resumeErr := run("-c", "--exec="+resumePrompt)
	after, afterErr := (&model{stateDir: dir}).savedSessions()
	sameID := len(before) > 0 && len(after) == len(before) && after[0].id == before[0].id
	out = append(out, verifyResult{
		"resumes the same session",
		err == nil && rootErr == nil && dirErr == nil && beforeErr == nil && resumeErr == nil &&
			afterErr == nil && sameID && strings.Contains(string(resumed), resumeReply),
		describe(resumeErr, resumed),
	})

	if rootErr == nil && dirErr == nil {
		project, projectErr := tools.NewProject(canonicalRoot, nil)
		m := &model{root: canonicalRoot, stateDir: dir, project: project}
		plan := "- [ ] **1** Verify the fixture file\n      check: " + proofCommand
		planErr := writeState(filepath.Join(dir, "blueprint.md"), []byte(plan), false)
		if projectErr == nil && planErr == nil {
			provenOutput, proofErr := run("--exec="+proofPrompt, "--trusted", "--json")
			board, boardErr := m.evaluateSpec(context.Background(), m.readSpec())
			passed := proofErr == nil && boardErr == nil && board.Total == 1 && board.Proven == 1
			out = append(out, verifyResult{"proves the locked task", passed, describe(proofErr, provenOutput)})

			removeErr := os.Remove(filepath.Join(root, "b.txt"))
			_, claimErr := run("--exec="+stalePrompt, "--trusted", "--json")
			stale, staleErr := m.evaluateSpec(context.Background(), m.readSpec())
			var exitErr *exec.ExitError
			refused := errors.As(claimErr, &exitErr) && exitErr.ExitCode() == 1
			out = append(out, verifyResult{"rejects a stale completion claim",
				passed && removeErr == nil && refused && staleErr == nil && stale.Pending && len(stale.Stale) == 1,
				stale.Summary()})
		} else {
			out = append(out, verifyResult{"proves the locked task", false, errors.Join(projectErr, planErr).Error()})
		}
	}

	// 3. A real build runs inside the sandbox. This is the check that would have
	// caught a sandbox that stopped every compiler: `test -f` passed while
	// `go build` failed, and the owner would have found it instead of this.
	out = append(out, checkRealBuild(root))
	return out
}

// checkRealBuild compiles a small program through the same tool path the agent
// uses, so the sandbox, the timeout and the evidence are all exercised.
func checkRealBuild(root string) verifyResult {
	if _, err := exec.LookPath("go"); err != nil {
		return verifyResult{"a real build runs", false, "Go is unavailable"}
	}
	dir, err := os.MkdirTemp(root, "build-")
	if err != nil {
		return verifyResult{"a real build runs", false, err.Error()}
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example\n\ngo 1.21\n"), 0600); err != nil {
		return verifyResult{"a real build runs", false, err.Error()}
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0600); err != nil {
		return verifyResult{"a real build runs", false, err.Error()}
	}
	p := &tools.Project{Root: dir, ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	r, err := p.RunCommand(context.Background(), "go build ./... && echo BUILT", 90*time.Second)
	if err != nil || !strings.Contains(r.Content, "BUILT") {
		return verifyResult{"a real build runs", false, describe(err, r.Content)}
	}
	return verifyResult{"a real build runs", true, "compiled inside the sandbox"}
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
func verifyHint(stateDir string) string {
	checked, err := os.Stat(filepath.Join(stateDir, "verified"))
	if err != nil {
		return "this build has never checked itself · run `mrcode verify`"
	}
	age := time.Since(checked.ModTime()).Truncate(time.Hour)
	if age > 24*time.Hour {
		return fmt.Sprintf("last self-check was %v ago · run `mrcode verify`", age)
	}
	return ""
}

// recordSelfCheck stamps a real run, so a later hint can tell the truth about
// when the product last proved itself.
func recordSelfCheck(stateDir string) {
	if stateDir == "" {
		return
	}
	_ = writeState(filepath.Join(stateDir, "verified"), []byte(time.Now().UTC().Format(time.RFC3339)), false)
}

// mustGetwd is the folder the command was run in.
func mustGetwd() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	return dir
}

// checkFaultIsCorrected is the check that proves Mr. Code is the driver. A
// stand-in provider first answers with a tool call written as text, then — only
// if Mr. Code corrects it — sends a real tool call. A driver that just refuses
// would end the work; a driver that does its job gets the file written.
func checkFaultIsCorrected(exe, root string) verifyResult {
	var turns int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		turns++
		w.Header().Set("Content-Type", "text/event-stream")
		if turns == 1 {
			// The fault: a tool call as words.
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"!function_call:{\"call\": \"write_file\", \"arguments\": {\"path\": \"fixed.txt\", \"content\": \"x\"}}"}}]}`+"\n\n")
		} else {
			// Corrected: a real tool call.
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"w1","function":{"name":"write_file","arguments":"{\"path\":\"fixed.txt\",\"content\":\"x\"}"}}]}}]}`+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--exec=create fixed.txt", "--trusted")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "MR_CODE_BASE_URL="+server.URL, "MR_CODE_MODEL=fault-model", "MR_CODE_API_KEY=local")
	output, err := cmd.CombinedOutput()
	written := false
	if _, statErr := os.Stat(filepath.Join(root, "fixed.txt")); statErr == nil {
		written = true
	}
	switch {
	case turns < 2:
		return verifyResult{"a fault is corrected", false, "the model was never asked again, so no work was done"}
	case !written:
		return verifyResult{"a fault is corrected", false, describe(err, string(output))}
	}
	return verifyResult{"a fault is corrected", true, "corrected, and the file was written"}
}
