package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestProjectReadWriteApprovalAndTraversal(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("alpha"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "secret")
	if err := os.WriteFile(outsideFile, []byte("matches-query"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(root, "outside-link")); err != nil {
		t.Fatal(err)
	}
	approved := false
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return approved, nil })
	if err != nil {
		t.Fatal(err)
	}
	read, err := p.read(context.Background(), json.RawMessage(`{"path":"a.txt"}`))
	if err != nil || read.Content != "alpha" {
		t.Fatalf("read=%+v err=%v", read, err)
	}
	read, err = p.read(context.Background(), json.RawMessage(fmt.Sprintf(`{"path":%q}`, filepath.Join(root, "a.txt"))))
	if err != nil || read.Content != "alpha" {
		t.Fatalf("an absolute path inside the project was rejected: %+v err=%v", read, err)
	}
	if _, err := p.read(context.Background(), json.RawMessage(fmt.Sprintf(`{"path":%q}`, outsideFile))); err == nil {
		t.Fatal("an absolute path outside the project was accepted")
	}
	if _, err := p.read(context.Background(), json.RawMessage(`{"path":"../outside"}`)); err == nil {
		t.Fatal("traversal accepted")
	}
	if _, err := p.read(context.Background(), json.RawMessage(`{"path":"escape/secret"}`)); err == nil {
		t.Fatal("symlink escape accepted")
	}
	search, err := p.search(context.Background(), json.RawMessage(`{"query":"matches-query"}`))
	if err != nil || search.Content != "" {
		t.Fatalf("search reached a file outside the project: %+v %v", search, err)
	}
	arg := json.RawMessage(`{"path":"new.txt","content":"created"}`)
	if _, err := p.edit(context.Background(), arg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("write occurred without approval")
	}
	approved = true
	if _, err := p.edit(context.Background(), arg); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, "new.txt"))
	if err != nil || string(got) != "created" {
		t.Fatalf("written=%q err=%v", got, err)
	}
}

func TestProjectReadPagesLargeFilesWithoutLoadingWholeFile(t *testing.T) {
	root := t.TempDir()
	var lines strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&lines, "line-%d\n", i)
	}
	if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte(lines.String()), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	page, err := p.readText(context.Background(), pathArgs{Path: "large.txt", Offset: 40, Limit: 2}, 16)
	if err != nil || !strings.Contains(page.Content, "line-40\nline-41") || !strings.Contains(page.Content, "Continue with offset=42") {
		t.Fatalf("large-file page=%q err=%v", page.Content, err)
	}
	first, err := p.readText(context.Background(), pathArgs{Path: "large.txt"}, 24)
	if err != nil || !strings.Contains(first.Content, "line-1") || !strings.Contains(first.Content, "Continue with offset=") {
		t.Fatalf("bounded first page=%q err=%v", first.Content, err)
	}
}

func TestListFilesSuggestsTheProjectFolderName(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "falah-app"), 0700); err != nil {
		t.Fatal(err)
	}
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := p.list(context.Background(), json.RawMessage(`{"path":"falah"}`))
	if err != nil || !strings.Contains(result.Content, `Did you mean "falah-app"?`) {
		t.Fatalf("missing folder did not offer the existing name: %+v (%v)", result, err)
	}
	result, err = p.list(context.Background(), json.RawMessage(fmt.Sprintf(`{"path":%q}`, filepath.Join(root, "falah"))))
	if err != nil || !strings.Contains(result.Content, `Did you mean "falah-app"?`) {
		t.Fatalf("a guessed absolute folder did not recover to the actual name: %+v (%v)", result, err)
	}
}

func TestProjectReadContinuesThroughAnOversizedLine(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "long.txt"), []byte("abcdefghijklmnopqrstuvwxyz"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "crlf.txt"), []byte("head\r\nabcdefghijklmnopqrstuvwxyz"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := p.readText(context.Background(), pathArgs{Path: "long.txt"}, 10)
	if err != nil || !strings.Contains(first.Content, "byte_offset=0") {
		t.Fatalf("long line did not give a continuation: %+v (%v)", first, err)
	}
	crlf, err := p.readText(context.Background(), pathArgs{Path: "crlf.txt", Offset: 2}, 10)
	if err != nil || !strings.Contains(crlf.Content, "byte_offset=6") {
		t.Fatalf("CRLF continuation position was wrong: %+v (%v)", crlf, err)
	}
	zero := int64(0)
	page, err := p.readText(context.Background(), pathArgs{Path: "long.txt", ByteOffset: &zero}, 10)
	if err != nil || !strings.Contains(page.Content, "abcdefghij") || !strings.Contains(page.Content, "byte_offset=10") {
		t.Fatalf("first byte page=%q err=%v", page.Content, err)
	}
	last := int64(20)
	page, err = p.readText(context.Background(), pathArgs{Path: "long.txt", ByteOffset: &last}, 10)
	if err != nil || !strings.Contains(page.Content, "uvwxyz") || strings.Contains(page.Content, "Continue with byte_offset") {
		t.Fatalf("last byte page=%q err=%v", page.Content, err)
	}
}

func TestCommandExecutionApprovalAndTimeout(t *testing.T) {
	p, err := NewProject(t.TempDir(), func(_ context.Context, action, detail string) (bool, error) {
		if action != "run command" || !strings.Contains(detail, "Command: printf safe") {
			t.Fatalf("approval payload %q %q", action, detail)
		}
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.runCommand(context.Background(), json.RawMessage(`{"command":"printf safe"}`))
	// The result carries the sandbox note first, because an owner reading output
	// should know what protected it.
	if err != nil || !strings.Contains(got.Content, "safe") {
		t.Fatalf("result=%+v err=%v", got, err)
	}
	// The exit code follows the output, so a quiet success and a quiet failure
	// cannot be confused.
	if !strings.Contains(got.Content, "(exit 0)") {
		t.Fatalf("the result does not state the exit code: %q", got.Content)
	}
	calls := 0
	p.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
		calls++
		if !strings.Contains(detail, "Command: sleep 2") {
			t.Fatalf("approval payload %q", detail)
		}
		return true, nil
	}
	p.CommandTimeout = 20 * time.Millisecond
	_, err = p.runCommand(context.Background(), json.RawMessage(`{"command":"sleep 2"}`))
	if err == nil || calls != 1 {
		t.Fatalf("expected timeout, err=%v approvals=%d", err, calls)
	}
}

func TestCommandDeniedDoesNotExecute(t *testing.T) {
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return false, nil })
	if err != nil {
		t.Fatal(err)
	}
	result, err := p.runCommand(context.Background(), json.RawMessage(`{"command":"touch forbidden"}`))
	if err != nil || !result.IsError {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestModelCommandDoesNotInheritProviderCredentials(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "fixture")
	t.Setenv("MR_CODE_API_KEY", "fixture")
	t.Setenv("MRCODE_TEST_BUILD_VALUE", "keep")
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("uses the POSIX command runner")
	}
	result, err := p.RunCommand(context.Background(), `test -z "$OPENROUTER_API_KEY$MR_CODE_API_KEY" && test "$MRCODE_TEST_BUILD_VALUE" = keep`, 0)
	if err != nil || result.Execution == nil || result.Execution.ExitCode == nil || *result.Execution.ExitCode != 0 {
		t.Fatalf("command did not preserve the build variable while stripping credentials: %s (%v)", result.Content, err)
	}
}

func TestComputerToolsAreRegistered(t *testing.T) {
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range p.Tools() {
		names[tool.Spec().Name] = true
	}
	for _, wanted := range []string{"computer_screenshot", "computer_click", "computer_type", "computer_hotkey", "computer_launch"} {
		if !names[wanted] {
			t.Fatal("computer tool not registered: " + wanted)
		}
	}
}

func TestComputerActionDeniedByOwner(t *testing.T) {
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return false, nil })
	if err != nil {
		t.Fatal(err)
	}
	result, err := p.computerClick(context.Background(), json.RawMessage(`{"x":100,"y":200}`))
	if err != nil || !result.IsError {
		t.Fatalf("denied click should error: %+v %v", result, err)
	}
	result, err = p.computerLaunch(context.Background(), json.RawMessage(`{"app":"TextEdit"}`))
	if err != nil || !result.IsError {
		t.Fatalf("denied launch should error: %+v %v", result, err)
	}
}
