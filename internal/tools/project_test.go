package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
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
	for _, path := range []string{outsideFile, "../outside"} {
		if read, _ := p.read(context.Background(), json.RawMessage(fmt.Sprintf(`{"path":%q}`, path))); !read.IsError || strings.Contains(read.Content, "matches-query") {
			t.Fatalf("%s outside the project was read without the owner's yes: %+v", path, read)
		}
	}
	if _, err := p.read(context.Background(), json.RawMessage(`{"path":"escape/secret"}`)); err == nil {
		t.Fatal("symlink escape accepted")
	}
	search, err := p.search(context.Background(), json.RawMessage(`{"query":"matches-query"}`))
	if err != nil || !strings.HasPrefix(search.Content, "No matches") {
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
	if err := os.Mkdir(filepath.Join(root, "garden-app"), 0700); err != nil {
		t.Fatal(err)
	}
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := p.list(context.Background(), json.RawMessage(`{"path":"garden"}`))
	if err != nil || !strings.Contains(result.Content, "Close matches: garden-app/") {
		t.Fatalf("missing folder did not offer the existing name: %+v (%v)", result, err)
	}
	result, err = p.list(context.Background(), json.RawMessage(fmt.Sprintf(`{"path":%q}`, filepath.Join(root, "garden"))))
	if err != nil || !strings.Contains(result.Content, "Close matches: garden-app/") {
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
	// The next lines are reached past it, and a page never cuts a letter.
	if err := os.WriteFile(filepath.Join(root, "mixed.txt"), []byte("\nab\r\n"+strings.Repeat("م", 30)+"\nlast\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := p.readText(context.Background(), pathArgs{Path: "mixed.txt", Offset: 4}, 10); err != nil || got.Content != "last" {
		t.Fatalf("after a long line: %+v (%v)", got, err)
	}
	if got, err := p.readText(context.Background(), pathArgs{Path: "mixed.txt"}, 10); err != nil || !strings.HasPrefix(got.Content, "\nab\n[Line 3 ") || !strings.Contains(got.Content, "byte_offset=5, or with offset=4") {
		t.Fatalf("up to a long line: %+v (%v)", got, err)
	}
	from := int64(5)
	if got, err := p.readText(context.Background(), pathArgs{Path: "mixed.txt", ByteOffset: &from}, 11); err != nil || !strings.HasPrefix(got.Content, "مممممم"[:10]+"\n") || !strings.Contains(got.Content, "byte_offset=15") {
		t.Fatalf("a letter was cut: %+v (%v)", got, err)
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
		if action != "run command" || !strings.Contains(detail, "Command: echo safe") {
			t.Fatalf("approval payload %q %q", action, detail)
		}
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.runCommand(context.Background(), json.RawMessage(`{"command":"echo safe"}`))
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

// A command written for a check runs as a command too: Debian's sh has no
// pipefail, and Bash runs it there.
func TestACommandRunsInTheShellOfACheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PowerShell runs both there")
	}
	p, err := NewProject(t.TempDir(), func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.runCommand(context.Background(), json.RawMessage(`{"command":"set -euo pipefail\necho \"it's $((1+1))\""}`))
	if err != nil || !strings.Contains(got.Content, "it's 2") {
		t.Fatalf("result=%+v err=%v", got, err)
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
	if _, err := os.Stat(filepath.Join(p.Root, "forbidden")); !os.IsNotExist(err) {
		t.Fatal("a refused command ran")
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
	command := `test -z "$OPENROUTER_API_KEY$MR_CODE_API_KEY" && test "$MRCODE_TEST_BUILD_VALUE" = keep`
	result, err := p.RunCommand(context.Background(), command, 0)
	if err != nil || result.Execution == nil || result.Execution.ExitCode == nil || *result.Execution.ExitCode != 0 {
		t.Fatalf("command did not preserve the build variable while stripping credentials: %s (%v)", result.Content, err)
	}
}

// Every read path follows read_file's rules: @file mentions and batch_read
// refuse secrets and escapes and help with a missing path; an edit by an
// absolute path inside the project works.
func TestOneReadPathAndAbsoluteEdits(t *testing.T) {
	root := t.TempDir()
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.ApproveCommand = approveAll
	_ = os.WriteFile(filepath.Join(root, ".env"), []byte("KEY=secret"), 0600)
	_ = os.WriteFile(filepath.Join(root, "notes.txt"), []byte("one\ntwo\nthree\n"), 0600)
	if _, err := p.ReadMention(context.Background(), ".env", 0, 0); err == nil {
		t.Fatal("a mention read a secret file")
	}
	p.ApproveCommand = func(context.Context, string, string) (bool, error) { return false, nil }
	if _, err := p.ReadMention(context.Background(), "a/../../outside", 0, 0); err == nil {
		t.Fatal("a mention left the project without the owner's yes")
	}
	p.ApproveCommand = approveAll
	if body, err := p.ReadMention(context.Background(), "notes.txt", 2, 1); err != nil || !strings.Contains(body, "two") || strings.Contains(body, "three") {
		t.Fatalf("a mention range: %q %v", body, err)
	}
	batch := p.batchReadTool()
	result, err := batch.Call(context.Background(), []byte(`{"paths":["note.txt",".env"]}`))
	if err != nil || !strings.Contains(result.Content, "Close matches: notes.txt") || !strings.Contains(result.Content, "blocked: protected file") {
		t.Fatalf("batch_read: %q %v", result.Content, err)
	}
	abs, _ := json.Marshal(map[string]string{"path": filepath.Join(root, "new.txt"), "content": "hi\n"})
	if _, err := p.edit(context.Background(), abs); err != nil {
		t.Fatalf("an absolute path inside the project was refused: %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "new.txt")); string(data) != "hi\n" {
		t.Fatalf("absolute write: %q", data)
	}
}

// web_fetch follows a redirect on the same site, reports a move to another
// site, and returns a page as readable text.
func TestWebFetchFollowsTheSiteAndReadsText(t *testing.T) {
	old := webTransport
	webTransport = http.DefaultTransport
	defer func() { webTransport = old }()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("elsewhere")) }))
	defer other.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/old":
			http.Redirect(w, r, "/new", http.StatusMovedPermanently)
		case "/away":
			http.Redirect(w, r, strings.Replace(other.URL, "127.0.0.1", "localhost", 1)+"/x", http.StatusFound)
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><head><style>.a{}</style><script>var x=1</script></head><body><h1>Title</h1><p>Hello <a href="https://example.com/docs">docs</a></p></body></html>`))
		}
	}))
	defer server.Close()
	p := &Project{Root: t.TempDir(), ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	fetch := p.webFetchTool()
	got, err := fetch.Call(context.Background(), []byte(`{"url":"`+server.URL+`/old"}`))
	if err != nil || !strings.Contains(got.Content, "Title\n") || !strings.Contains(got.Content, "Hello docs (https://example.com/docs)") || strings.Contains(got.Content, "var x") || strings.Contains(got.Content, "<p>") {
		t.Fatalf("same-site redirect and text: %q %v", got.Content, err)
	}
	got, err = fetch.Call(context.Background(), []byte(`{"url":"`+server.URL+`/away"}`))
	if err != nil || !strings.Contains(got.Content, "moved to another site") {
		t.Fatalf("another site: %q %v", got.Content, err)
	}
}

// A web request never reaches this computer, a private network or the place a
// cloud machine hands out its keys: the dialer refuses each address it would
// connect to, so a redirect or a fresh DNS answer cannot slip past.
func TestAWebPageOnThisComputerOrAPrivateNetworkIsNeverRead(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("local")) }))
	defer local.Close()
	p := &Project{Root: t.TempDir(), ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	fetch := p.webFetchTool()
	for _, page := range []string{local.URL, strings.Replace(local.URL, "127.0.0.1", "localhost", 1), "http://169.254.169.254/latest/meta-data", "http://[::ffff:169.254.169.254]/", "http://100.100.100.200/"} {
		if _, err := fetch.Call(context.Background(), []byte(`{"url":"`+page+`"}`)); err == nil || !strings.Contains(err.Error(), "never read") {
			t.Errorf("%s: %v", page, err)
		}
	}
	dial := webTransport.(*http.Transport).DialContext
	for _, at := range []string{"127.0.0.1:80", "localhost:80", "[::1]:80", "10.0.0.1:80", "192.168.1.1:80", "172.16.0.1:80", "172.31.255.255:80", "169.254.169.254:80", "100.100.100.200:80", "[fd00:ec2::254]:80"} {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		conn, err := dial(ctx, "tcp", at)
		cancel()
		if conn != nil {
			conn.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "never read") {
			t.Errorf("dial %s: %v", at, err)
		}
	}
}

// Several parts of files come in one answer, and a search can show what is
// around a match, so one reply does what took many.
func TestSeveralPartsInOneAnswer(t *testing.T) {
	root := t.TempDir()
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&text, "line%02d\n", i)
	}
	_ = os.WriteFile(filepath.Join(root, "a.txt"), []byte(text.String()), 0600)
	_ = os.WriteFile(filepath.Join(root, "b.txt"), []byte("only\n"), 0600)
	got, err := p.batchReadTool().Call(context.Background(), []byte(`{"paths":["a.txt:3-4","a.txt:30-31","b.txt"]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"line03", "line04", "line30", "line31", "only"} {
		if !strings.Contains(got.Content, want) {
			t.Errorf("%s is missing", want)
		}
	}
	if strings.Contains(got.Content, "line05") || strings.Contains(got.Content, "line32") {
		t.Error("more than the parts asked for")
	}
	found, err := p.search(context.Background(), []byte(`{"query":"line1[05]","pattern":true,"around":3}`))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for i := 7; i <= 18; i++ {
		mark := "-"
		if i == 10 || i == 15 {
			mark = ":"
		}
		want = append(want, fmt.Sprintf("a.txt%s%d%sline%02d", mark, i, mark, i))
	}
	if found.Content != strings.Join(want, "\n") {
		t.Errorf("around a match:\n%s", found.Content)
	}
}

// What a page, a git comparison and a batch leave out is only what they must.
func TestNothingIsLeftOutUnsaid(t *testing.T) {
	if got := htmlText("<p>before<svg/><template/>after</p><svg><path/></svg><p>end</p>"); !strings.Contains(got, "after") || !strings.Contains(got, "end") {
		t.Errorf("the page after an empty drawing is lost: %q", got)
	}
	specs := strings.Join(secretPathspecs(), "\n")
	for name, hidden := range map[string]bool{"token.json": true, "secrets.yaml": true, "token.go": false, "token.*": false} {
		if strings.Contains(specs, "**/"+name) != hidden {
			t.Errorf("%s is hidden from git: %v", name, !hidden)
		}
	}
	p, err := NewProject(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for i := range 12 {
		names = append(names, fmt.Sprintf("f%d.txt", i))
		if err := os.WriteFile(filepath.Join(p.Root, names[i]), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := use(t, p, "batch_read", map[string]any{"paths": names}); !strings.Contains(got, "--- f11.txt ---\nx") {
		t.Errorf("not every file was read: %q", got)
	}
	// What the model has no room for is named.
	raw, _ := json.Marshal(map[string]any{"paths": names})
	if got, err := p.batchReadTool().Call(agent.WithRoom(t.Context(), 1<<10+30), raw); err != nil || !strings.Contains(got.Content, "no room left in this result: f2.txt, f3.txt") {
		t.Errorf("files were left out unsaid: %q %v", got.Content, err)
	}
	if err := os.Mkdir(filepath.Join(p.Root, "build"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := use(t, p, "find_files", map[string]any{"pattern": "*.zig"}); !strings.Contains(got, "not listed") || !strings.Contains(got, "build") {
		t.Errorf("a folder was passed over unsaid: %q", got)
	}
}

// The lines a change took out and put in go to the screen, not to the model.
func TestAChangeShowsItsLinesToTheOwnerOnly(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\nold\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := &Project{Root: root, ApproveCommand: func(context.Context, string, string) (bool, error) { return true, nil }}
	result, err := p.edit(context.Background(), json.RawMessage(`{"path":"a.txt","old":"old","new":"new"}`))
	if err != nil || result.IsError {
		t.Fatalf("%v %+v", err, result)
	}
	if !strings.HasPrefix(result.Change, "@@ ") || !strings.Contains(result.Change, "\n-old\n+new\n") {
		t.Errorf("the owner's lines: %q", result.Change)
	}
	if strings.Contains(result.Content, "@@") || strings.Contains(result.Content, "-old") {
		t.Errorf("the model got them too: %q", result.Content)
	}
}
