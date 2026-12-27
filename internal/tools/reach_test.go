package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// The stand-in server reads one function to a line from the files on disk.
var standInFunction = regexp.MustCompile(`^function (\w+)`)

func standInText(uri string) (string, []string) {
	file := (&Project{}).locationFile(lspLocation{URI: uri})
	data, _ := os.ReadFile(file)
	return file, strings.Split(string(data), "\n")
}

func standInSymbols(uri string) []any {
	_, lines := standInText(uri)
	out := []any{}
	for i, line := range lines {
		if name := standInFunction.FindStringSubmatch(line); name != nil {
			at := func(from, to int) map[string]any {
				return map[string]any{"start": map[string]any{"line": i, "character": from}, "end": map[string]any{"line": i, "character": to}}
			}
			out = append(out, map[string]any{"name": name[1], "kind": 12, "range": at(0, len(line)), "selectionRange": at(9, 9+len(name[1]))})
		}
	}
	return out
}

func standInReferences(uri string, line int) []any {
	out := []any{}
	if os.Getenv("MRCODE_STAND_IN_LSP") == "silent" {
		return out // as a server that is still reading the project
	}
	_, lines := standInText(uri)
	name := regexp.MustCompile(`\b` + standInFunction.FindStringSubmatch(lines[line])[1] + `\b`)
	root, _ := os.Getwd()
	_ = filepath.WalkDir(root, func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		data, _ := os.ReadFile(file)
		for i, text := range strings.Split(string(data), "\n") {
			if at := name.FindStringIndex(text); at != nil && !strings.HasPrefix(text, "function "+text[at[0]:max(at[0], at[1]-1)]) {
				out = append(out, map[string]any{"uri": fileURI(file), "range": map[string]any{"start": map[string]any{"line": i, "character": at[0]}}})
			}
		}
		return nil
	})
	return out
}

func standInProject(t *testing.T, mode string, files map[string]string) *Project {
	t.Helper()
	t.Setenv("MRCODE_STAND_IN_LSP", mode)
	was := lspServerFor
	lspServerFor = func(ext string) ([]string, string, bool) {
		if mode == "" {
			return []string{"no-such-server"}, "text", ext == ".js"
		}
		return []string{os.Args[0]}, "text", ext == ".js"
	}
	root := t.TempDir()
	// After the folder, so the servers are gone before it is removed.
	t.Cleanup(func() { stopLanguageServers(); lspServerFor = was })
	for name, text := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	p.Trusted = func() bool { return true }
	return p
}

// One shared helper: who calls it, and who calls those, by the server and by
// name. A server that names nobody takes nobody away and is never "nobody".
func TestASharedHelperNamesItsCallers(t *testing.T) {
	files := map[string]string{
		"src/colors.js": "function red() { return base() }\n", "src/base.js": "function base() { return 1 }\n",
		"src/page.js": "import { red } from './colors.js'\nfunction show() { return red() }\n", "src/app.js": "import { show } from './page.js'\nfunction start() { return show() }\n",
		// No import names it, so only the server sees this one.
		"other/late.js": "function late() { return red() }\n", "other/alone.js": "function alone() { return 2 }\n", ".env": "red()\n",
	}
	nobody := func(string) bool { return false }
	for _, tc := range []struct {
		mode    string
		direct  []string
		callers []string
		note    string
	}{
		{"1", []string{"other/late.js", "src/page.js"}, []string{"other/late.js:1 late uses red", "src/page.js:2 show uses red", "src/app.js:2 start uses show"}, ""},
		{"silent", []string{"src/page.js"}, nil, "That is not proof"},
		{"", []string{"src/page.js"}, nil, "found by name only: no-such-server is not installed."},
	} {
		t.Run("server "+tc.mode, func(t *testing.T) {
			p := standInProject(t, tc.mode, files)
			got, err := p.UsedBy(context.Background(), []string{"src/colors.js"}, nobody)
			if err != nil {
				t.Fatal(err)
			}
			var callers []string
			for _, c := range got.Callers {
				callers = append(callers, c.String())
			}
			if !slices.Equal(got.Direct, tc.direct) || !slices.Equal(got.Further, []string{"src/app.js"}) || !slices.Equal(callers, tc.callers) {
				t.Fatalf("direct %v, further %v, callers %v", got.Direct, got.Further, callers)
			}
			if notes := strings.Join(got.Notes, " "); tc.note == "" && notes != "" || !strings.Contains(notes, tc.note) {
				t.Fatalf("notes: %q", notes)
			}
		})
	}
}

// What changed on disk since the server last answered is told to it: an
// edited file, a new one and one that is gone.
func TestTheReachIsOfTheFilesAsTheyAreNow(t *testing.T) {
	p := standInProject(t, "1", map[string]string{"a.js": "function red() {}\n", "b.js": "function show() { red() }\n", "c.js": "function gone() { red() }\n"})
	said := func() string {
		got, err := p.UsedBy(context.Background(), []string{"a.js"}, func(string) bool { return false })
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(got.Callers)
	}
	if got := said(); got != "[b.js:1 show uses red c.js:1 gone uses red]" {
		t.Fatal(got)
	}
	time.Sleep(20 * time.Millisecond)
	_ = os.Remove(filepath.Join(p.Root, "c.js"))
	_ = os.WriteFile(filepath.Join(p.Root, "b.js"), []byte("\nfunction paint() { red() }\n"), 0600)
	_ = os.WriteFile(filepath.Join(p.Root, "d.js"), []byte("function added() { red() }\n"), 0600)
	if got := said(); got != "[b.js:2 paint uses red d.js:1 added uses red]" {
		t.Fatal(got)
	}
	out, err := p.lspNavigate(context.Background(), "d.js", "references", 1, 10)
	if err != nil || !strings.Contains(out, "not proof") {
		t.Fatalf("nothing found reads as nobody: %q %v", out, err)
	}
}

// Past the callers that are followed, the reading by name goes on and says so.
func TestManyCallersAreFollowedByNameAfterTheFirst(t *testing.T) {
	was := followed
	defer func() { followed = was }()
	followed = 1
	p := standInProject(t, "1", map[string]string{
		"a.js": "function red() {}\n", "b.js": "import './a.js'\nfunction one() { red() }\n", "c.js": "import './a.js'\nfunction two() { red() }\n",
		"d.js": "import './c.js'\nfunction last() { two() }\n"})
	got, err := p.UsedBy(context.Background(), []string{"a.js"}, func(string) bool { return false })
	if err != nil || fmt.Sprint(got.Callers) != "[b.js:2 one uses red c.js:2 two uses red]" || !slices.Equal(got.Further, []string{"d.js"}) || !strings.Contains(strings.Join(got.Notes, " "), "followed the first 1 callers") {
		t.Fatalf("%+v %v", got, err)
	}
	wasDeclared := declaredFirst
	defer func() { declaredFirst = wasDeclared }()
	declaredFirst = 1
	got, err = p.UsedBy(context.Background(), []string{"a.js", "c.js"}, func(string) bool { return false })
	if err != nil || !slices.Contains(got.Direct, "d.js") || !strings.Contains(strings.Join(got.Notes, " "), "was asked about the first 1 of the 2 files that change") {
		t.Fatalf("%+v %v", got, err)
	}
}

// A slow server never holds the study or hides who was found by name.
func TestASlowServerLeavesTheNamesFound(t *testing.T) {
	p := standInProject(t, "slow", map[string]string{"a.js": "function red() {}\n", "b.js": "import './a.js'\n"})
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	got, err := p.UsedBy(ctx, []string{"a.js"}, func(string) bool { return false })
	if err != nil || !slices.Equal(got.Direct, []string{"b.js"}) || !strings.Contains(strings.Join(got.Notes, " "), "did not finish in time") {
		t.Fatalf("%+v %v", got, err)
	}
}

// Only in a large project, and only when the exact text is nowhere, the files
// that hold most of its words are named; private ones never.
func TestWordsFindAFileWhenTheTextDoesNot(t *testing.T) {
	was := largeProject
	defer func() { largeProject = was }()
	p := standInProject(t, "", map[string]string{
		"pay/retry.py": "x = 1\ndef retry_failed_payment(order):\n    pass\n", "pay/list.py": "# payment list\n", "web/a.py": "y = 2\n", ".env": "retry failed payments\n",
	})
	ask := func(query string) string {
		raw, _ := json.Marshal(map[string]string{"query": query})
		got, err := p.search(context.Background(), raw)
		if err != nil {
			t.Fatal(err)
		}
		return got.Content
	}
	if got := ask("retrying failed payments"); strings.Contains(got, "retry.py") {
		t.Fatalf("a small project was guessed at: %s", got)
	}
	largeProject = 2
	if near := p.Closest(context.Background(), "retrying failed payments"); !strings.Contains(near, "pay/retry.py") || strings.Contains(near, ".env") {
		t.Fatalf("the judgement is not told what is closest: %q", near)
	}
	got := ask("retrying failed payments")
	if !strings.Contains(got, "No matches") || !strings.Contains(got, "not checked for meaning:\npay/retry.py:2:def retry_failed_payment(order):") || strings.Contains(got, ".env") {
		t.Fatal(got)
	}
	raw, _ := json.Marshal(map[string]string{"query": "retrying failed payments", "files": "web/*"})
	if got, _ := p.search(context.Background(), raw); strings.Contains(got.Content, "pay/") {
		t.Fatalf("files outside the ones asked for: %s", got.Content)
	}
	if got := ask("payment list"); strings.Contains(got, "not checked") {
		t.Fatalf("the exact text was there: %s", got)
	}
}
