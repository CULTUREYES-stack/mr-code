package tools

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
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
	closest := func() string { return p.Closest(context.Background(), "retry when network drops") }
	if got := closest(); !strings.Contains(got, "far off:\nnet/link.py:") || strings.Contains(got, ".pem") {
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

// Words are cut as the model's own library cuts them, and what they mean
// points where it points there; at is that direction, a byte for each number.
func TestMeaningReadsAsItsModelDoes(t *testing.T) {
	for _, tc := range []struct {
		text   string
		tokens []int32
		at     string
	}{
		{"give up if the answer takes too long", []int32{1510, 1042, 1068, 999, 2440, 2141, 1208, 1149}, "79d2d2fd1d1db621ec0d0ef4e9e9f325faf6bc11212155ca2152f6abd440cfb4ac04db09da09090e01bfee7fc913ed0ec7db3828213d0999d1472601cd081701fadededbdb11fedd19c6fdfd28e3fd39e1d439352cd9a40bd20000ea32312a502ed9c1f6ef3cf3c3fcdcffec221dc0080316b7caedf0f7eb12b2c203c0084415de23f5d6190143000b1110fdec0c3bfcd90ce4f300e231c028f7e12d0f1021f91ad43cecfbed20d3d2cd44fd1a4dd318f2ceb009e9340df62031ee1ada1cf4fe2df6de16ddfccb3526f930ec00cde4fff5181abe0306edbeb1190eef04fbf30618f2d101f0082be10e090911fbe0f22604d83738f6d3021a110dda1e11020adf"},
		{"Caf\u00e9 na\u00efve \u00c5\u00c9 \u0130stanbul \u1e9e", []int32{6671, 14746, 28350, 8963, 99}, "42e29c39cc7f22171ff3eaaddd2fe71730ec210cfefa2ce41350ddeae614dcc8f33df4ee32aaf1033cfe0a0fecea10f7ee16032de40be91710ca0dece8321ce00002ddf82119efebd4121cf71410edee06fa2c132510e2f5070be6c6e029ef2dbffe260d0cca31fbf8220e1fe2e6f7def2eee70903301def0ef3c90b23d3db0dfcd8e2e205edd1e6150a190f09e41306ff3be6ff1ef20408f8f5ca28fbef13ebf800c804122313ec11fcf41207fbece5e317190416111e1507160123f711e6fcf529d6ef010803f710f83305fceef5ed0208f61506fb150c0b1114e932112dfd06fa00f237d6021fdd00e807eed8ea0a2d1df32d07ec04121ef124e60cfe08fc"},
		{"\u0645\u0631\u062d\u0628\u0627 \u0643\u064a\u0641 \u0627\u0644\u062d\u0627\u0644\u060c \u0627\u0644\u062a\u0642\u0648\u064a\u0645", []int32{298, 16152, 28823, 28819, 24576, 296, 13501, 28836, 273, 22676, 28823, 24576, 22676, 271, 273, 22676, 28820, 28837, 28839, 13501, 21195}, "7fadc3f3001dfd050408fcf0f80de7ff012a05d116020622fee810f9d800f2dbd92610fb23fa170507f8f700fb1521dc251506f0fe10ddf911f3ffdceceae7ee0c0a0213fc0e0a0006110817eb051706ed0ee3ee00f7001005f402f101ff09ec0213f801ea11fff802e3031d1905f9e8ec2df5ffe1210e04f409f904f90a1107f40d1f1af3f714f4eff502fc0700fcedeb01e9f11b060dfff20aee26f6f50c00101301fd15d9ede1e72d010ef702fce4e3f2ed05fb04e0110215070010fce20c14fbee1bf4f8041e10f6080103faff09fe05040ae5e30519141efcee101606ec0013f904fd14fafff5e3fafd05f0fe12e8ff03fafcecf9f2180a0506f806ffef"},
		{"\u65e5\u672c\u8a9e\u306e\u30b3\u30fc\u30c9 \u51fd\u6570\u8c03\u7528", []int32{867, 879, 953, 674, 29233, 29268, 29243, 59326, 30809, 40839, 30921}, "6f81ed16de02f81bec0e001a04e10612f601ffe6faf6ef060cf912ee11fb08090af50c120214faef010c07fe03050d090c04f702f5fafefcf8f111fae408f0f102fb0bf6f8060802050bfb0bff010eeefd05ee0300fdfe0efdfefb070cf2e908fe00fa03f103040b0108080ef5f8020b01070802f8080807fef9fc08f702f30103fc0a0302020bfd02fb06010bf501f8f7f7fbf9fdfc02fdf9f9faf30201fcec0105fa02f7f306f9fbf90205f3050dfffffa07090609fe090407fd030312fd000c0afff50204fcf606090305f7fbee1201060404eefcfb03f80afefef908fffd00f600fe05f7fe00fdfbfc00ff030702f4020c0402fcfc040e010904f3f80105"},
		{"x\u200by\u00adz\tq\r\n\u0007k", []int32{30342, 56, 50}, "ed81c7b9f34c3df2d70b0dfccf9b19c072020d93caf3e7299223a1f6ffdbe2e151eafa3744c7fc6867c52ef0dde7f2d9d0f14cb12d10c2f8e101f6de2d242c1b27c333f8c4c41ace281deddd27f2d831f7ddf90c3fefecfbe6e508132b21f8ff3704cbf0f459d3eaf5d6f1ed141fe6f2faecfef006eb2f1629d822fd0724fc07fca4f0fde9020d3111f70d07f9e00beccff409f50129eae60f0fed17f4ecf0eb2707f72f25e21ffa0c2fdffff601ee0cedd5e104e1101421101715f30a040928d4faf5f7cfcdf2eb201afe0007c7f81bf426ff0b12eee807f11aede804e409f419f119f3f123f1fdf2f5fe0207f0f2f314ea2013fae6fcf711e907081e050d15"},
		{"_private__name $var #tag `q` ~x^y", []int32{38, 1800, 38, 38, 1174, 5, 12078, 4, 5418, 39, 56, 39, 69, 63, 37, 64}, "3fede3fcfc08d81ade021b0c03b512cbeae6e1ddbf4aaad9b618fe66370609b07fc4463626a72a361faf15173d2e111931e4f51ff0e59fdde7f82a08dc4e46053fe03e03e8dd2102d74137d80ae5d32ac72b3a9ceb2c17ed0002e005e52dfd2a0a54b8ed19f4112be1e70be9e236f2d8ed08e0e2f4acbd064ee61a1cf2f4b9b40621fd05d8241425fbe043dfdbdf04f82bdc3fec11ec0b1bd1faf41cfee41e35dfbef71e13e41b170d37cffb040ad707f808f0e5d4cd242ee7db1305eee30ccafe11fe070b53010410fe2ff0f5171cd81e2a15fe09de0fbeb23e1b0cb1c01912cb2df7c417520afc1ad9a4f714ea15d732e8362a17cfc508edd133201a240b1b"},
	} {
		if got := openMeaning().tokens(tc.text); !slices.Equal(got, tc.tokens) {
			t.Errorf("%q: tokens %v, want %v", tc.text, got, tc.tokens)
		}
		at, err := hex.DecodeString(tc.at)
		if err != nil {
			t.Fatal(err)
		}
		dot, long := 0.0, 0.0
		for i, x := range openMeaning().of(tc.text) {
			dot += float64(x) * float64(int8(at[i]))
			long += float64(int8(at[i])) * float64(int8(at[i]))
		}
		if like := dot / math.Sqrt(long); like < 0.96 {
			t.Errorf("%q: %.3f like the original, want 0.96", tc.text, like)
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
		{"ghost", "", "ghost: asked for as ~3.1 in package.json. No file read here says which version that is.\nNo installed copy was found here.", "Its page"},
		{"serde", "", "serde 1.0.200, from back/Cargo.lock\nNo installed copy was found here.\nIts page for this version: https://docs.rs/serde/1.0.200", ""},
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

// What decides a version is what the project really uses; what cannot be
// decided is said so, never guessed.
func TestALibrarysVersionIsNeverGuessed(t *testing.T) {
	t.Setenv("GOMODCACHE", t.TempDir())
	t.Setenv("CARGO_HOME", t.TempDir())
	t.Setenv("VIRTUAL_ENV", "")
	p := standInProject(t, "", map[string]string{
		"package.json":                           `{"dependencies":{"semver":"^7.5.0","pad":"1.0.0","react":"^18"}}`,
		"yarn.lock":                              "semver@^5.0.0:\n  version \"5.7.2\"\n\nsemver@^7.5.0:\n  version \"7.6.0\"\n\ntwo@a:\n  version \"1.0.0\"\n\ntwo@b:\n  version \"2.0.0\"\n",
		"node_modules/@types/react/package.json": `{"name":"@types/react","version":"17.0.2"}`,
		"apps/web/package.json":                  `{"dependencies":{"semver":"^7.5.0"}}`,
		"Cargo.toml":                             "syn = \"2\"\n",
		"Cargo.lock":                             "name = \"syn\"\nversion = \"1.0.109\"\n\nname = \"syn\"\nversion = \"2.0.48\"\n",
		"go.mod":                                 "module a\n\nexclude (\n\texample.com/lib v1.0.0\n)\n\nrequire (\n\texample.com/lib v1.2.3\n\texample.com/near v1.0.0\n)\n\nreplace example.com/near => ./near\n",
		"near/near.go":                           "package near\n\n// Warm heats it.\nfunc Warm() {}\n",
		"requirements.txt":                       "types-requests>=2.31\n",
		"build.gradle":                           "implementation 'com.google.guava:guava:33.0.0-jre'\n",
		"src/helpers/a.go":                       "package helpers\n",
		"examples/a/pubspec.yaml":                "  tint: 1.0.0\n", "examples/b/pubspec.yaml": "  tint: 1.1.0\n", "examples/c/pubspec.yaml": "  tint: 1.2.0\n", "examples/d/pubspec.yaml": "  tint: 1.3.0\n",
	})
	for _, tc := range []struct{ name, says, not string }{
		{"semver", "semver 7.6.0, from yarn.lock (asked for as ^7.5.0 in package.json)", "5.7.2"},
		{"two", "two: yarn.lock holds 1.0.0 and 2.0.0. Which one this code uses is not known.", "versions/"},
		{"pad", "pad 1.0.0, from package.json", "No file read here"},
		{"react", "react: asked for as ^18 in package.json. No file read here says which version that is.\nOnly its type declarations are installed, version 17.0.2.", "react 17"},
		{"syn", "syn 2.0.48, from Cargo.lock", "1.0.109"},
		{"example.com/lib", "example.com/lib v1.2.3, from go.mod", "v1.0.0"},
		{"example.com/near", "the project uses ./near in its place, says go.mod", "pkg.go.dev"},
		{"requests", "requests is not named in", "2.31"},
		{"com.google.guava", "com.google.guava is not named in", ""},
		{"com.google.guava:guava", "guava 33.0.0-jre, from build.gradle", ""},
		{"helpers", "helpers is not named in", "pkg.go.dev"},
		{"tint", "Other folders have it too: 1.3.0 in examples/d.", ""},
	} {
		got, err := p.library(context.Background(), tc.name, "")
		if err != nil || !strings.Contains(got.Content, tc.says) || tc.not != "" && strings.Contains(got.Content, tc.not) {
			t.Errorf("%s: %v\n%s\nwant %s, never %q", tc.name, err, got.Content, tc.says, tc.not)
		}
	}
}

// A lock file speaks for a folder only with a version that fits it, and two
// files that disagree are both told.
func TestALockFileSpeaksOnlyForWhatFits(t *testing.T) {
	t.Setenv("VIRTUAL_ENV", "")
	p := standInProject(t, "", map[string]string{
		IgnoreFile:                 "private/\n",
		"package.json":             `{"dependencies":{"left-pad":"^9.0.0","semver":"^7.5.0","react":">=16.8.0","debug":"npm:other@4.0.0","local":"file:../local"}}`,
		"apps/py/uv.lock":          "name = \"certifi\"\nversion = \"3.7\"\n",
		"apps/py/requirements.txt": "certifi==3.6\n",
		"package-lock.json":        `{"packages":{"node_modules/left-pad":{"version":"9.9.9"},"node_modules/semver":{"version":"5.7.2"}}}`,
		"apps/web/package.json":    `{"dependencies":{"left-pad":"^9.1.0"}}`,
		"examples/a/package.json":  `{"dependencies":{"left-pad":"1.0.0"}}`,
		"examples/b/package.json":  `{"dependencies":{"left-pad":"^2.0.0"}}`,
		"requirements.txt":         "idna==3.6\n",
		"requirements-dev.txt":     "idna==2.10\n",
		"go.mod":                   "module a\n\nrequire example.com/pay v1.0.0\n\nreplace example.com/pay => ./private/lib\n",
		"private/lib/pay.go":       "package pay\n",
	})
	for _, tc := range []struct{ name, about, says, not string }{
		{"left-pad", "", "left-pad 9.9.9, from package-lock.json", "in apps/web"},
		{"left-pad", "", "left-pad 1.0.0, from examples/a/package.json", ""},
		{"left-pad", "", "asked for as ^2.0.0 in examples/b/package.json", ""},
		{"semver", "", "semver: package-lock.json holds 5.7.2, which does not fit. The version this code uses is not known. (asked for as ^7.5.0", "semver 5.7.2"},
		{"idna", "", "idna: requirements.txt and requirements-dev.txt say 3.6 and 2.10. Which one this code uses is not known.", "idna 3.6,"},
		{"react", "", "react: asked for as >=16.8.0 in package.json.", ""},
		{"debug", "", "debug: asked for as npm:other@4.0.0 in package.json.", ""},
		{"local", "", "local: asked for as file:../local in package.json.", ""},
		{"certifi", "", "certifi: apps/py/uv.lock holds 3.7, which does not fit.", "certifi 3.7"},
		{"example.com/pay", "", "Its copy is private, so it is not read.", p.Root},
		{"example.com/pay", "refund", "Its copy is private, so it is not read.", p.Root},
		{`os\..\..\private`, "", "is no library's name", ""},
	} {
		got, err := p.library(context.Background(), tc.name, tc.about)
		if err != nil || !strings.Contains(got.Content, tc.says) || tc.not != "" && strings.Contains(got.Content, tc.not) {
			t.Errorf("%s: %v\n%s\nwant %s, never %q", tc.name, err, got.Content, tc.says, tc.not)
		}
	}
}

// What the owner hides stays hidden when it is a library, and a name is never
// a way to another folder.
func TestALibraryNeverOpensWhatTheOwnerHides(t *testing.T) {
	outside := t.TempDir()
	t.Setenv("GOMODCACHE", outside)
	secret := "// Refund gives the hidden money back.\n"
	p := standInProject(t, "", map[string]string{
		IgnoreFile:                          "node_modules/billing/\nvendor/\nprivate/\nnode_modules/open/inner/\n",
		"package.json":                      `{"dependencies":{"billing":"^1.0.0","open":"^1.0.0"}}`,
		"node_modules/billing/package.json": `{"version":"9.9.9"}`,
		"node_modules/billing/README.md":    secret,
		"node_modules/open/package.json":    `{"version":"1.1.0"}`,
		"node_modules/open/README.md":       "Refund is easy.\n",
		"node_modules/open/inner/a.js":      secret,
		"go.mod":                            "module a\n\ngo 1.25\n\nrequire example.com/pay v1.0.0\n",
		"vendor/example.com/pay/pay.go":     "package pay\n\n" + secret + "func Refund() {}\n",
		"private/notes.md":                  secret,
	})
	p.ApproveCommand = func(context.Context, string, string) (bool, error) { return false, nil }
	up := "os/" + strings.Repeat("../", 30) + strings.TrimPrefix(filepath.ToSlash(p.Root), "/") + "/private"
	for _, name := range []string{"billing", "open", "example.com/pay", up, "../private", "/etc"} {
		for _, about := range []string{"", "Refund"} {
			got, err := p.library(context.Background(), name, about)
			if err != nil || strings.Contains(got.Content, "hidden") || strings.Contains(got.Content, "9.9.9") {
				t.Errorf("%s, %q: %v\n%s", name, about, err, got.Content)
			}
		}
	}
	// The version of a copy outside is not told before the owner's yes.
	away := filepath.Join(outside, "env", "lib", "python3.12", "site-packages", "flask-3.0.2.dist-info")
	if err := os.MkdirAll(away, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VIRTUAL_ENV", filepath.Join(outside, "env"))
	_ = os.WriteFile(filepath.Join(p.Root, "requirements.txt"), []byte("flask>=2\n"), 0600)
	if got, err := p.library(context.Background(), "flask", ""); err != nil || strings.Contains(got.Content, "3.0.2") || !strings.Contains(got.Content, "The owner said no") {
		t.Errorf("%v %s", err, got.Content)
	}
}

func TestARangeFitsAsItIsMeant(t *testing.T) {
	for _, tc := range []struct {
		asked, version string
		yes            bool
	}{{"~4.17.0", "4.17.21", true}, {"~4.17.0", "4.18.0", false}, {"^7.5.0", "7.6.1", true}, {"^7.5.0", "7.4.9", false}, {"^0.2.1", "0.3.0", false}, {"2", "2.9.1", true}, {">=16.8.0", "15.0.0", false}, {">=3.0,<4", "2.9", false}, {">=3.0,<4", "3.7", true}, {">= 1.0 < 2", "2.0.0", false}, {"~=3.6", "3.7", true}, {"~=3.6.1", "3.7", false}, {"~> 7.1", "7.2.0", true}, {"!=2.0", "2.0.0", false}, {"~1.2", "1.9.0", true}, {"1.x", "1.4.2", true}} {
		if yes, judged := fits(tc.asked, tc.version); yes != tc.yes || !judged {
			t.Errorf("%s, %s: %v %v", tc.asked, tc.version, yes, judged)
		}
	}
}

// A library a project names with no version is still named, and its installed
// copy is read.
func TestALibraryWithNoVersionIsStillNamed(t *testing.T) {
	t.Setenv("VIRTUAL_ENV", "")
	t.Setenv("CARGO_HOME", t.TempDir())
	t.Setenv("GEM_HOME", t.TempDir())
	p := standInProject(t, "", map[string]string{
		"requirements.txt": "# web\nflask\nrequests[socks]  # net\nyarl\n",
		".venv/lib/python3.12/site-packages/yarl-1.9.4.dist-info/METADATA": "Name: yarl\n\nYarl reads addresses.\n",
		"Gemfile":         "gem 'rails'\n",
		"Cargo.toml":      "[workspace.dependencies]\nserde = \"1.0\"\n",
		"part/Cargo.toml": "[dependencies]\nserde = { workspace = true }\nrand.workspace = true\n",
		"b/package.json":  `{"dependencies":{"react":">=16.8.0"}}`,
		"b/yarn.lock":     "react@>=16.8.0:\n  version \"15.0.0\"\n",
	})
	for name, says := range map[string]string{
		"flask":    "flask: requirements.txt names it and says no version.\nNo installed copy was found here.",
		"requests": "requests: requirements.txt names it and says no version.",
		"yarl":     "yarl 1.9.4, installed",
		"rails":    "rails: Gemfile names it and says no version.",
		"serde":    "asked for as 1.0 in Cargo.toml",
		"rand":     "rand: part/Cargo.toml names it and says no version.",
		"django":   "django is not named in",
		"react":    "react: b/yarn.lock holds 15.0.0, which does not fit.",
	} {
		got, err := p.library(context.Background(), name, "")
		if err != nil || !strings.Contains(got.Content, says) {
			t.Errorf("%s: %v\n%s\nwant %s", name, err, got.Content, says)
		}
	}
}

// A library kept in a private place is refused without asking the owner, and
// an empty description is not shown as words.
func TestALibraryInAPrivatePlaceIsRefused(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	p := standInProject(t, "", map[string]string{
		"requirements.txt": "flask\nbare\n",
		".venv/lib/python3.12/site-packages/bare-1.0.dist-info/METADATA": "Name: bare\nVersion: 1.0\n",
	})
	asked := 0
	p.ApproveCommand = func(context.Context, string, string) (bool, error) { asked++; return true, nil }
	for _, tc := range []struct {
		env, says string
		asks      int
	}{{".ssh/env", "Its copy is private, so it is not read.", 0}, {"env", "Flask serves pages.", 1}} {
		asked = 0
		env := filepath.Join(home, filepath.FromSlash(tc.env))
		info := filepath.Join(env, "lib", "python3.12", "site-packages", "flask-3.0.2.dist-info")
		if err := os.MkdirAll(info, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(info, "METADATA"), []byte("Name: flask\n\nFlask serves pages.\n"), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("VIRTUAL_ENV", env)
		got, err := p.library(context.Background(), "flask", "")
		if err != nil || !strings.Contains(got.Content, tc.says) || asked != tc.asks {
			t.Errorf("%s: %v, asked %d times\n%s", tc.env, err, asked, got.Content)
		}
	}
	if got, err := p.library(context.Background(), "bare", ""); err != nil || !strings.Contains(got.Content, "bare 1.0") || strings.Contains(got.Content, "METADATA, lines") {
		t.Errorf("%v\n%s", err, got.Content)
	}
}
