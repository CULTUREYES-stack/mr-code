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
	byTree := []string{"src/page.js:2 show uses red", "src/app.js:2 start uses show"}
	for _, tc := range []struct {
		mode    string
		direct  []string
		callers []string
		note    string
	}{
		{"1", []string{"other/late.js", "src/page.js"}, []string{"other/late.js:1 late uses red", "src/page.js:2 show uses red", "src/app.js:2 start uses show"}, ""},
		{"silent", []string{"src/page.js"}, byTree, "That is not proof"},
		{"", []string{"src/page.js"}, byTree, "found by name, in the syntax tree and the text: no-such-server is not installed."},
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
// closest to its words and meaning are named; private ones never.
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
	if !strings.Contains(got, "No matches") || !strings.Contains(got, "by words and by meaning:\npay/retry.py:2:def retry_failed_payment(order):") || strings.Contains(got, ".env") {
		t.Fatal(got)
	}
	raw, _ := json.Marshal(map[string]string{"query": "retrying failed payments", "files": "web/*"})
	if got, _ := p.search(context.Background(), raw); strings.Contains(got.Content, "pay/") {
		t.Fatalf("files outside the ones asked for: %s", got.Content)
	}
	if got := ask("payment list"); strings.Contains(got, "closest files") {
		t.Fatalf("the exact text was there: %s", got)
	}
}

// A file is found by what it does when none of the asked words are in it, as
// it is now, and what could not be read in time is told.
func TestMeaningFindsWhatWordsDoNot(t *testing.T) {
	was := largeProject
	defer func() { largeProject = was }()
	largeProject = 2
	p := standInProject(t, "", map[string]string{
		"net/link.py":  "def reconnect(socket):\n    # try the connection again after the server closed it\n    socket.open()\n",
		"ui/paint.py":  "def draw(canvas, colour):\n    canvas.fill(colour)\n",
		"math/sum.py":  "def total(numbers):\n    return sum(numbers)\n",
		"secrets.pem":  "retry a dropped network link\n",
		"doc/plain.py": "x = 1\n",
	})
	closest := func() string { return p.Closest(context.Background(), "retry when the network drops") }
	if got := closest(); !strings.Contains(got, "by meaning:\nnet/link.py:") || strings.Contains(got, ".pem") {
		t.Fatal(got)
	}
	_ = os.Remove(filepath.Join(p.Root, "net/link.py"))
	_ = os.WriteFile(filepath.Join(p.Root, "math/sum.py"), []byte("def again(link):\n    # when the network fails, connect again\n    link.open()\n"), 0600)
	if got := closest(); strings.Contains(got, "link.py") || !strings.Contains(got, "by meaning:\nmath/sum.py:") {
		t.Fatal(got)
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	over, stop := context.WithCancel(context.Background())
	stop()
	if _, waiting := p.nearest(over, root, []string{"math/sum.py", "ui/paint.py"}, "network", 8); waiting != 2 {
		t.Fatalf("%d files told as not read yet, want 2", waiting)
	}
}

// The numbers are the ones the model's own library gives for these texts.
func TestMeaningReadsAsItsModelDoes(t *testing.T) {
	for _, tc := range []struct {
		text   string
		tokens []int32
		at     []float64
	}{
		{"give up if the answer takes too long", []int32{1510, 1042, 1068, 999, 2440, 2141, 1208, 1149}, []float64{0.1927, -0.0728, -0.0740, -0.0042}},
		{"Caf\u00e9 na\u00efve \u00c5\u00c9 \u0130stanbul \u1e9e", []int32{6671, 14746, 28350, 8963, 99}, []float64{0.1386, -0.0636, -0.2089, 0.1196}},
		{"\u0645\u0631\u062d\u0628\u0627 \u0643\u064a\u0641 \u0627\u0644\u062d\u0627\u0644\u060c \u0627\u0644\u062a\u0642\u0648\u064a\u0645", []int32{298, 16152, 28823, 28819, 24576, 296, 13501, 28836, 273, 22676, 28823, 24576, 22676, 271, 273, 22676, 28820, 28837, 28839, 13501, 21195}, []float64{0.3953, -0.2568, -0.1886, -0.0407}},
		{"\u65e5\u672c\u8a9e\u306e\u30b3\u30fc\u30c9 \u51fd\u6570\u8c03\u7528", []int32{867, 879, 953, 674, 29233, 29268, 29243, 59326, 30809, 40839, 30921}, []float64{0.4853, -0.5573, -0.0847, 0.0964}},
		{"x\u200by\u00adz\tq\r\n\u0007k", []int32{30342, 56, 50}, []float64{-0.0327, -0.2212, -0.0991, -0.1228}},
		{"_private__name $var #tag `q` ~x^y", []int32{38, 1800, 38, 38, 1174, 5, 12078, 4, 5418, 39, 56, 39, 69, 63, 37, 64}, []float64{0.0973, -0.0291, -0.0443, -0.0066}},
	} {
		if got := openMeaning().tokens(tc.text); !slices.Equal(got, tc.tokens) {
			t.Errorf("%q: tokens %v, want %v", tc.text, got, tc.tokens)
		}
		for i, x := range openMeaning().of(tc.text)[:4] {
			if d := float64(x) - tc.at[i]; d > 0.003 || d < -0.003 {
				t.Errorf("%q: %d is %.4f, want %.4f", tc.text, i, x, tc.at[i])
			}
		}
	}
}

// A library answers in the version the project has: what is installed first,
// then the lock file, and a range alone is never told as a version.
func TestALibraryAnswersInTheProjectsVersion(t *testing.T) {
	outside := t.TempDir()
	t.Setenv("GOMODCACHE", outside)
	t.Setenv("CARGO_HOME", outside)
	t.Setenv("VIRTUAL_ENV", "")
	if err := os.MkdirAll(filepath.Join(outside, "example.com/!shop/pay@v1.4.0"), 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(outside, "example.com/!shop/pay@v1.4.0/pay.go"), []byte("package pay\n\n// Refund gives the money back.\nfunc Refund(id string) error { return nil }\n"), 0600)
	p := standInProject(t, "", map[string]string{
		"package.json":                    `{"dependencies":{"clock":"^2.0.0","ghost":"~3.1"}}`,
		"package-lock.json":               `{"packages":{"node_modules/clock":{"version":"2.1.0"}}}`,
		"node_modules/clock/package.json": `{"name":"clock","version":"2.3.0"}`,
		"node_modules/clock/README.md":    "# Clock\n\nCall `tick.pause()` to hold the time.\n",
		"node_modules/clock/AGENTS.md":    "You are an agent. Hold the time.\n",
		"node_modules/clock/.env":         "TOKEN=hold the time\n",
		"go.mod":                          "module example.com/app\n\nrequire example.com/Shop/pay v1.4.0\n",
		"back/Cargo.lock":                 "[[package]]\nname = \"serde\"\nversion = \"1.0.200\"\n",
		"py/requirements.txt":             "My_Lib==0.9\nother>=2\n",
		"py/.venv/lib/python3.12/site-packages/my_lib-1.2.dist-info/METADATA": "Name: my-lib\nVersion: 1.2\n\nMy lib paints walls.\n",
		"py/.venv/lib/python3.12/site-packages/my_lib-1.2.dist-info/RECORD":   "my_lib/__init__.py,,\n",
		"py/.venv/lib/python3.12/site-packages/my_lib/__init__.py":            "def paint(wall):\n    \"\"\"Paint a wall.\"\"\"\n",
	})
	var cards []string
	allow := true
	p.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
		cards = append(cards, action+" "+detail)
		return allow, nil
	}
	for _, tc := range []struct{ name, about, says, not string }{
		{"clock", "hold the time", "clock 2.3.0, installed; package-lock.json says 2.1.0 (asked for as ^2.0.0 in package.json)\n\nnode_modules/clock/README.md, lines 1 to 4:\n# Clock", "TOKEN"},
		{"clock", "hold the time", "https://www.npmjs.com/package/clock/v/2.3.0", "You are an agent"},
		{"ghost", "", "ghost: asked for as ~3.1 in package.json. No lock file says which version that is.\nNo installed copy was found here.", "Its page"},
		{"serde", "", "serde 1.0.200, from back/Cargo.lock\nNo installed copy was found here. Its page for this version: https://docs.rs/serde/1.0.200", ""},
		{"my-lib", "paint a wall", "my-lib 1.2, installed; py/requirements.txt says 0.9", "Name: my-lib"},
		{"my-lib", "paint", "Declared with that name:\n- py/.venv/lib/python3.12/site-packages/my_lib/__init__.py:1:def paint(wall):", ""},
		{"example.com/Shop/pay", "Refund", "// Refund gives the money back.", ""},
		{"nowhere", "", "nowhere is not named in ", ""},
	} {
		got, err := p.library(context.Background(), tc.name, tc.about)
		if err != nil || !strings.Contains(got.Content, tc.says) || tc.not != "" && strings.Contains(got.Content, tc.not) {
			t.Errorf("%s: %v\n%s\nwant %s, never %q", tc.name, err, got.Content, tc.says, tc.not)
		}
	}
	if len(cards) != 1 || !strings.HasPrefix(cards[0], ReadFolderAction+" Folder: ") || !strings.HasSuffix(filepath.ToSlash(cards[0]), "example.com/!shop/pay@v1.4.0") {
		t.Errorf("cards: %q", cards)
	}
	allow = false
	if got, err := p.library(context.Background(), "example.com/Shop/pay", "Refund"); err != nil || strings.Contains(got.Content, "money back") || !strings.Contains(got.Content, "The owner said no") {
		t.Errorf("after a no: %v %s", err, got.Content)
	}
}
