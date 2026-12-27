package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUsedByFindsWhoNamesAFile(t *testing.T) {
	for _, tc := range []struct {
		name, changed   string
		files           map[string]string
		direct, further []string
	}{
		{"an import and what imports that", "src/colors.js", map[string]string{
			"src/colors.js": "export const red = 1\n", "src/page.js": "import { red } from './colors'\n",
			"src/app.js": "import page from './page.js'\n", "src/other.js": "const x = 2\n", "other/page.js": "const y = 1\n",
		}, []string{"src/page.js"}, []string{"src/app.js"}},
		{"shared data", "config/languages.json", map[string]string{
			"config/languages.json": "{}\n", "web/a.py": "open('config/languages.json')\n", "web/b.py": "load(\"languages.json\")\n", "README.md": "see config/languages.json\n",
		}, []string{"web/a.py", "web/b.py"}, nil},
		{"a Go package", "internal/store/store.go", map[string]string{
			"go.mod": "module example.com/shop\n", "internal/store/store.go": "package store\nfunc Open() {}\n",
			"internal/store/more.go": "package store\nfunc again() { Open() }\n", "main.go": "package main\nimport \"example.com/shop/internal/store\"\nfunc main() { store.Open() }\n",
		}, []string{"internal/store/more.go", "main.go"}, nil},
		{"a type called as its file", "App/Player.swift", map[string]string{
			"App/Player.swift": "struct Player {}\n", "Screens/Home.swift": "let p = Player()\n", "Screens/Else.swift": "let q = 1\n",
		}, []string{"Screens/Home.swift"}, nil},
		{"a type in a file with another name", "App/Models.swift", map[string]string{
			"App/Models.swift": "struct Account {}\n", "Screens/Home.swift": "let a = Account()\n", "Screens/Else.swift": "// Account\nlet q = \"Account\"\n",
		}, []string{"Screens/Home.swift"}, nil},
		{"a C++ function behind its header", "core/draw.cpp", map[string]string{
			"core/api.h": "void paintAll(int n);\n", "core/draw.cpp": "#include \"api.h\"\nvoid paintAll(int n) { }\n", "app/main.cpp": "#include \"../core/api.h\"\nint main() { paintAll(2); }\n",
		}, []string{"app/main.cpp"}, nil},
		{"nobody", "pages/about.html", map[string]string{"pages/about.html": "<p>hi</p>\n", "pages/home.html": "<p>home</p>\n"}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for name, text := range tc.files {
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
			got, err := p.UsedBy(context.Background(), []string{tc.changed}, func(string) bool { return false })
			if err != nil || !slices.Equal(got.Direct, tc.direct) || !slices.Equal(got.Further, tc.further) {
				t.Fatalf("direct %s, further %s, %v", strings.Join(got.Direct, " "), strings.Join(got.Further, " "), err)
			}
		})
	}
}

// A text too large to open is told as not read; a picture is not a text.
func TestUsedByTellsWhatItCouldNotRead(t *testing.T) {
	root := t.TempDir()
	was := Limits.FileKB
	Limits.FileKB = 1
	defer func() { Limits.FileKB = was }()
	for name, text := range map[string]string{"a.csv": "1\n", "big.py": strings.Repeat("x = 1\n", 400), "photo.png": strings.Repeat("\x00\x01", 1000)} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := NewProject(root, func(context.Context, string, string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.UsedBy(context.Background(), []string{"a.csv"}, func(string) bool { return false })
	if err != nil || !slices.Equal(got.Unread, []string{"big.py"}) {
		t.Fatalf("%+v %v", got, err)
	}
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if _, err := p.UsedBy(ctx, []string{"a.csv"}, func(string) bool { return false }); err == nil {
		t.Fatal("a reading that was stopped looks finished")
	}
}

// The tree tells code from words in quotes and comments, and what the
// language's own list leaves out is still found.
func TestAnOutlineReadsCodeNotWords(t *testing.T) {
	for _, tc := range []struct{ file, text, declares, uses string }{
		{"a.py", "class Shop:\n    def open(self):\n        \"\"\"def fake(): old()\"\"\"\n        return light()\n", "Shop:1-4 open:2-4<Shop", "light<open"},
		{"a.ts", "export type Price = number\nconst sample = `function fake() {}`\n// old()\nexport function pay(p: Price) { return charge(p) }\n", "Price:1-1 sample:2-2 pay:4-4", "Price<pay charge<pay"},
		{"a.rs", "pub type Table = Vec<u8>;\npub fn load() -> Table { read_all() }\n", "Table:1-1 load:2-2", "Vec<Table Table<load read_all<load"},
		{"A.java", "class Till {\n  int count() {\n    return add();\n  }\n}\n", "Till:1-5 count:2-4<Till", "add<count"},
		{"a.go", "package a\n\nfunc (t Till) Add() {\n\tpay()\n}\n", "Add:3-5<Till", "a< Till<Add pay<Add"},
	} {
		o := readOutline(context.Background(), tc.file, []byte(tc.text))
		var declares, uses []string
		for _, d := range o.Declares {
			in := ""
			if d.In != "" {
				in = "<" + d.In
			}
			declares = append(declares, fmt.Sprintf("%s:%d-%d%s", d.Name, d.Line, d.End, in))
		}
		for _, u := range o.Uses {
			uses = append(uses, u.Name+"<"+u.In)
		}
		if got := strings.Join(declares, " "); got != tc.declares || o.Plain {
			t.Errorf("%s declares %s, want %s", tc.file, got, tc.declares)
		}
		for _, want := range strings.Fields(tc.uses) {
			if !slices.Contains(uses, want) {
				t.Errorf("%s uses %v, want %s", tc.file, uses, want)
			}
		}
		if slices.ContainsFunc(uses, func(u string) bool { return strings.HasPrefix(u, "old") || strings.HasPrefix(u, "fake") }) {
			t.Errorf("%s takes words for code: %v", tc.file, uses)
		}
	}
	// A file its tree cannot hold whole still tells what the patterns find.
	if o := readOutline(context.Background(), "a.go", []byte("package a\nfunc open() { ]]] }\nfunc Close() {}\n")); !slices.ContainsFunc(o.Declares, func(d declaration) bool { return d.Name == "Close" }) {
		t.Errorf("a broken file: %+v", o)
	}
}

// A member's name says little by itself: it counts where its type is used.
func TestAMemberIsAUserOnlyBesideItsType(t *testing.T) {
	p := standInProject(t, "", map[string]string{
		"zip.py":  "class Zip:\n    def decode(self):\n        return 1\n",
		"with.py": "from zip import Zip\ndef load():\n    return Zip().decode()\n",
		"text.py": "import zip\ndef read(b):\n    return b.decode()\n",
	})
	got, err := p.UsedBy(context.Background(), []string{"zip.py"}, func(string) bool { return false })
	if err != nil || fmt.Sprint(got.Callers) != "[with.py:3 load uses Zip with.py:3 load uses decode]" || fmt.Sprint(got.Direct) != "[text.py with.py]" {
		t.Fatal(got.Direct, got.Callers, err)
	}
}

// The map puts what most files use first, says who uses a name or a file,
// follows an edit and a removal, and never opens a private file.
func TestTheMapIsRankedAndOfNow(t *testing.T) {
	root := t.TempDir()
	put := func(name, text string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("alone.go", "package a\nfunc alone() {\n\tshared()\n}\n")
	put("page.go", "package a\nfunc page() {\n\tshared()\n}\n")
	put("z.go", "package a\nfunc shared() {}\n")
	put(".env", "shared()\nfunc secretOne() {}\n")
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	ask := func(filter string) string {
		raw, _ := json.Marshal(map[string]string{"filter": filter})
		got, err := p.projectMap(context.Background(), raw)
		if err != nil {
			t.Fatal(err)
		}
		return got.Content
	}
	if got := ask(""); !strings.HasPrefix(got, "z.go: 2 files use its names\nz.go:2:func shared() {}\n") || strings.Contains(got, "secretOne") {
		t.Fatal(got)
	}
	if got := ask("shared"); got != "z.go:2:func shared() {}\nUsed by, found by its name:\n- alone.go:3 alone uses shared\n- page.go:3 page uses shared" {
		t.Fatal(got)
	}
	if got := ask("alone.go"); !strings.Contains(got, "it declares: none found. A use made by name") || !strings.HasSuffix(got, "It uses:\n- z.go") {
		t.Fatal(got)
	}
	put("page.go", "package a\nfunc page() { }\nfunc fresh() {}\n")
	_ = os.Remove(filepath.Join(root, "alone.go"))
	if got := ask(""); !strings.Contains(got, "fresh") || strings.Contains(got, "alone") || strings.Contains(got, "files use") {
		t.Fatal(got)
	}
}

// A file of many short declarations takes time as it grows, not as its square,
// and a reading that is stopped ends.
func TestAFileOfManyDeclarationsIsReadInTime(t *testing.T) {
	var text strings.Builder
	text.WriteString("package a\n")
	for i := range 8000 {
		fmt.Fprintf(&text, "func f%d() {}\n", i)
	}
	began := time.Now()
	if o := readOutline(context.Background(), "a.go", []byte(text.String())); len(o.Declares) != 8000 {
		t.Errorf("%d declarations, want 8000", len(o.Declares))
	}
	if o := readOutline(context.Background(), "a.py", []byte(strings.Repeat("(", 20000)+"a\n")); !o.Plain {
		t.Error("one wide error was taken for code")
	}
	if took := time.Since(began); took > 8*time.Second {
		t.Errorf("it took %s", took)
	}
}

// A name that is only alike makes nobody a user, in a language where using
// another file takes a line that names it; and a place that could not be read
// as code is still searched for the name.
func TestTheSameNameElsewhereIsNoUser(t *testing.T) {
	p := standInProject(t, "", map[string]string{
		"go.mod":         "module example.com/a\n",
		"store/store.go": "package store\n\ntype Store struct{}\n\nfunc (s *Store) Close() {}\n\nfunc total() int { return 1 }\n",
		"web/web.go":     "package web\n\nimport \"net/http\"\n\nfunc Fetch(r *http.Response) { r.Body.Close() }\n",
		"cli/cli.go":     "package cli\n\nfunc Run() int {\n\ttotal := 1\n\treturn total\n}\n",
		"use/use.go":     "package use\n\nimport \"example.com/a/store\"\n\nfunc End(s *store.Store) { s.Close() }\n",
	})
	got, err := p.UsedBy(context.Background(), []string{"store/store.go"}, func(string) bool { return false })
	if err != nil || !slices.Equal(got.Direct, []string{"use/use.go"}) {
		t.Errorf("%v %v", got.Direct, err)
	}
	if len(got.Callers) != 2 || got.Callers[1].Uses != "Close" {
		t.Errorf("callers: %+v", got.Callers)
	}
	// Without such a line, a name the file gives a value itself is its own.
	p = standInProject(t, "", map[string]string{
		"A.swift": "func total() -> Int { return 1 }\n",
		"B.swift": "func run() {\n  let total = 1\n  print(total)\n}\n",
		"C.swift": "func go(total: Int) -> Int { return total }\n",
		"D.swift": "func real() -> Int { return total() }\n",
		"E.swift": "func both() -> Int {\n  let total = total()\n  return total\n}\n",
		"F.swift": "func one(total: Int) -> Int { return total }\nfunc two() -> Int { return add(total) }\n",
	})
	got, err = p.UsedBy(context.Background(), []string{"A.swift"}, func(string) bool { return false })
	if err != nil || !slices.Equal(got.Direct, []string{"D.swift", "E.swift", "F.swift"}) {
		t.Errorf("%v %v", got.Direct, err)
	}
	for _, c := range got.Callers {
		if c.File == "B.swift" || c.File == "C.swift" {
			t.Errorf("a local name is a caller: %+v", c)
		}
	}
}

// What is not known is said, and a file that declares nothing still tells what
// it uses.
func TestTheMapSaysWhatItDoesNotKnow(t *testing.T) {
	p := standInProject(t, "", map[string]string{
		"tool.zz":   "def Target\n",
		"call.zz":   "run Target\n",
		"main.py":   "import helper\nhelper.go()\n",
		"helper.py": "def go():\n    pass\n",
		"a/same.py": "def one():\n    pass\n",
		"b/same.py": "def two():\n    pass\n",
	})
	ask := func(filter string) string {
		raw, _ := json.Marshal(map[string]string{"filter": filter})
		got, err := p.projectMap(context.Background(), raw)
		if err != nil {
			t.Fatal(err)
		}
		return got.Content
	}
	if got := ask("Target"); !strings.Contains(got, "found by its name:\n- call.zz:1") {
		t.Error(got)
	}
	if got := ask("main.py"); !strings.Contains(got, "It uses:\n- helper.py") {
		t.Error(got)
	}
	if got := ask("same.py"); !strings.Contains(got, "is said for one file. These have this name: a/same.py, b/same.py") {
		t.Error(got)
	}
}

// With little time he keeps what he found and says there can be more; with
// nothing found it is not known, never none.
func TestUsersFoundBeforeTheTimeEndedAreKept(t *testing.T) {
	files := map[string]string{"lib/base.rb": "def helper\n  1\nend\n"}
	for i := range 1500 {
		files[fmt.Sprintf("lib/u%d.rb", i)] = "require_relative 'base'\n" + strings.Repeat("def go\n  helper\nend\n", 40)
	}
	p := standInProject(t, "", files)
	none := func(string) bool { return false }
	whole, err := p.UsedBy(context.Background(), []string{"lib/base.rb"}, none)
	if err != nil || len(whole.Direct) != 1500 {
		t.Fatalf("%d %v", len(whole.Direct), err)
	}
	for _, most := range []time.Duration{time.Millisecond, 100 * time.Millisecond, 300 * time.Millisecond, time.Second} {
		fresh, err := NewProject(p.Root, nil)
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithTimeout(context.Background(), most)
		got, err := fresh.UsedBy(ctx, []string{"lib/base.rb"}, none)
		stop()
		if err == nil && (len(got.Direct) == 0 || len(got.Direct) < 1500 && len(got.Notes) == 0) {
			t.Errorf("%s: %d users, %v", most, len(got.Direct), got.Notes)
		}
	}
}

// A type beside a name, a value given by default, and a use before or outside
// the place where a local name lives all mean the other file's thing.
func TestALocalNameNeverHidesARealUser(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		of    string
		want  []string
	}{
		{"C#", map[string]string{"m/Models.cs": "public class Account {\n  public static Account Load() { return null; }\n}\n", "p/Page.cs": "class Page {\n  void Show(Account given) {\n    var other = Account.Load();\n  }\n}\n", "q/Own.cs": "class Own {\n  void Go(int Account) {\n    var x = Account;\n  }\n}\n"}, "m/Models.cs", []string{"p/Page.cs"}},
		{"Java", map[string]string{"m/Models.java": "class Ledger {\n}\n", "v/View.java": "class View {\n  void go() {\n    final Ledger book = Factory.make();\n  }\n}\n"}, "m/Models.java", []string{"v/View.java"}},
		{"Go", map[string]string{"go.mod": "module a\n", "c/calc.go": "package c\n\nfunc total() int { return 1 }\n", "c/before.go": "package c\n\nfunc Run() int {\n\tn := total()\n\ttotal := n + 1\n\treturn total\n}\n", "c/block.go": "package c\n\nfunc In(a bool) int {\n\tif a {\n\t\ttotal := 1\n\t\t_ = total\n\t}\n\treturn total()\n}\n", "c/own.go": "package c\n\nfunc Own(total int) int { return total }\n"}, "c/calc.go", []string{"c/before.go", "c/block.go"}},
		{"OCaml", map[string]string{"a.ml": "let total x = x + 1\n", "b.ml": "open A\nlet run () = total 2\n"}, "a.ml", []string{"b.ml"}},
		{"Python", map[string]string{"py/models.py": "class Request:\n    pass\n", "py/handler.py": "def handle(req: Request):\n    other = Request()\n", "py/late.py": "def late(it=Request()):\n    return it\n"}, "py/models.py", []string{"py/handler.py", "py/late.py"}},
		{"C", map[string]string{"core/calc.c": "int total(void) {\n  return 1;\n}\n", "ui/view.c": "int view(void) {\n  int total = 3;\n  return total;\n}\n", "ui/real.c": "int real(void) {\n  return total();\n}\n"}, "core/calc.c", []string{"ui/real.c"}},
		{"C++", map[string]string{"core/set.cpp": "class Settings {\n};\n", "ui/use.cpp": "int go(const Settings& s) {\n  const Settings t = s;\n  return 1;\n}\n"}, "core/set.cpp", []string{"ui/use.cpp"}},
		{"Kotlin", map[string]string{"m/Total.kt": "fun total(): Int {\n  return 1\n}\n", "v/Own.kt": "fun own(total: Int): Int {\n  val n = total\n  return n\n}\n", "v/Real.kt": "fun real(): Int {\n  val total = total()\n  return total\n}\n"}, "m/Total.kt", []string{"v/Real.kt"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := standInProject(t, "", tc.files)
			got, err := p.UsedBy(context.Background(), []string{tc.of}, func(string) bool { return false })
			if err != nil || !slices.Equal(got.Direct, tc.want) {
				t.Errorf("%v %v, want %v", got.Direct, err, tc.want)
			}
		})
	}
}

// On a slow computer a file with no time for its tree is still looked through,
// and the answer says so.
func TestAFileReadTooSlowlyIsNotLeftOut(t *testing.T) {
	was := slowestTree
	t.Cleanup(func() { slowestTree = was })
	slowestTree = time.Nanosecond
	p := standInProject(t, "", map[string]string{"m/Models.cs": "public class Account {\n  public static int Load() { return 1; }\n}\n", "p/Page.cs": "class Page {\n  void Show(Account given) {\n  }\n}\n", "q/Other.cs": "class Other {\n}\n"})
	got, err := p.UsedBy(context.Background(), []string{"m/Models.cs"}, func(string) bool { return false })
	if err != nil || !slices.Equal(got.Direct, []string{"p/Page.cs"}) || !strings.Contains(strings.Join(got.Notes, " "), "could not be read as syntax trees") {
		t.Errorf("%v %v %v", got.Direct, got.Notes, err)
	}
}

// langCase is one language: what a file declares, who really uses it, and who
// only has a local thing of the same name.
type langCase struct {
	decl       string
	real, fake map[string]string
	declText   string
}

// In each language a real user is found, and a local name makes none.
func TestLocalNamesInEachLanguage(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	cases := map[string]langCase{
		"c": {"c_a/decl.c", map[string]string{
			"c_b/real.c":   "int show(struct Ledger *given) {\n    struct Ledger other = *given;\n    int n = tallyUp();\n    return n + other.n;\n}\n",
			"c_b/shadow.c": "int first(void) {\n    int n = tallyUp();\n    {\n        int tallyUp = n + 1;\n        return tallyUp;\n    }\n}\n",
			"c_b/ptr.c":    "int (*keep)(void) = tallyUp;\nint call(void) { return keep() + tallyUp(); }\n",
		}, map[string]string{
			"c_b/fake.c":  "int render(int tallyUp) {\n    return tallyUp;\n}\nint other(void) {\n    int tallyUp = 3;\n    return tallyUp;\n}\n",
			"c_b/fake2.c": "int loop(void) {\n    for (int tallyUp = 0; tallyUp < 3; tallyUp++) { }\n    int *Ledger = 0, tallyUp;\n    tallyUp = 2;\n    return tallyUp + (Ledger != 0);\n}\n",
		}, "int tallyUp(void) { return 1; }\nstruct Ledger { int n; };\n"},
		"cpp": {"cpp_a/decl.cpp", map[string]string{
			"cpp_b/real.cpp":  "int show(const Ledger& given) {\n    const Ledger& other = Ledger::open();\n    return other.n + given.n;\n}\n",
			"cpp_b/real2.cpp": "int two() {\n    auto n = tallyUp();\n    return n;\n}\n",
			"cpp_b/real3.cpp": "int three() {\n    Ledger book;\n    std::vector<Ledger> all;\n    return book.n;\n}\n",
		}, map[string]string{
			"cpp_b/fake.cpp": "int render(int tallyUp) { return tallyUp; }\nint other() {\n    auto tallyUp = 3;\n    int Ledger = 2;\n    return tallyUp + Ledger;\n}\n",
		}, "int tallyUp() { return 1; }\nstruct Ledger { int n; static Ledger open(); };\n"},
		"cs": {"cs_a/Models.cs", map[string]string{
			"cs_b/Page.cs":  "class Page {\n    void Show(Ledger given) {\n        var other = Ledger.Open();\n    }\n}\n",
			"cs_b/Page2.cs": "class Page2 {\n    Ledger book;\n    void Go() {\n        Ledger other = new Ledger();\n        foreach (Ledger one in all) { }\n    }\n}\n",
		}, map[string]string{
			"cs_b/Fake.cs": "class Fake {\n    int Render(int Ledger) {\n        return Ledger + 1;\n    }\n    int More() {\n        var Ledger = 3;\n        int other = Ledger;\n        return other;\n    }\n}\n",
		}, "class Ledger {\n    public static Ledger Open() { return null; }\n}\n"},
		"java": {"j_a/Models.java", map[string]string{
			"j_b/View.java": "class View {\n    void render() {\n        final Ledger book = Factory.make();\n        book.close();\n    }\n}\n",
			"j_b/Two.java":  "class Two {\n    void show(Ledger given) {\n        Ledger.open();\n    }\n}\n",
			"j_b/Tri.java":  "class Tri {\n    java.util.List<Ledger> all;\n    void go() {\n        for (Ledger one : all) { }\n        Object o = (Ledger) null;\n    }\n}\n",
		}, map[string]string{
			"j_b/Fake.java": "class Fake {\n    int render(int Ledger) {\n        int other = Ledger + 1;\n        return other;\n    }\n    int more() {\n        int Ledger = 3;\n        return Ledger;\n    }\n}\n",
		}, "class Ledger {\n    static Ledger open() { return null; }\n}\n"},
		"swift": {"sw_a/models.swift", map[string]string{
			"sw_b/pay.swift":    "func pay(from: Ledger) -> Int {\n    let copy = Ledger()\n    return 1\n}\n",
			"sw_b/second.swift": "func second() -> Int {\n    let n = tallyUp()\n    return n\n}\n",
		}, map[string]string{
			"sw_b/fake.swift": "func render(tallyUp: Int) -> Int {\n    return tallyUp\n}\nfunc more() -> Int {\n    let tallyUp = 3\n    var Ledger = 2\n    return tallyUp + Ledger\n}\n",
		}, "struct Ledger {}\nfunc tallyUp() -> Int { return 1 }\n"},
		"kotlin": {"kt_a/models.kt", map[string]string{
			"kt_b/pay.kt":    "fun pay(from: Ledger): Int {\n    val copy = Ledger()\n    return 1\n}\n",
			"kt_b/second.kt": "fun second(): Int {\n    val n = tallyUp()\n    return n\n}\n",
		}, map[string]string{
			"kt_b/fake.kt": "fun render(tallyUp: Int): Int {\n    return tallyUp\n}\nfun more(): Int {\n    val tallyUp = 3\n    return tallyUp\n}\n",
		}, "class Ledger\nfun tallyUp(): Int = 1\n"},
		"go": {"gopkg/decl.go", map[string]string{
			"gopkg/real.go":   "package calc\nfunc show(given Ledger) int {\n\tvar other Ledger\n\t_ = other\n\treturn 1\n}\n",
			"gopkg/shadow.go": "package calc\nfunc first() int {\n\tn := tallyUp()\n\ttallyUp := n + 1\n\treturn tallyUp\n}\n",
			"gopkg/top.go":    "package calc\ntype box struct{ l Ledger }\nvar keep = tallyUp\n",
			"gopkg/same.go":   "package calc\nfunc same() int {\n\ttallyUp := tallyUp()\n\treturn tallyUp\n}\n",
			"gopkg/lit.go":    "package calc\nfunc lit() any {\n\tx := Ledger{}\n\tvar y, z = tallyUp(), 2\n\treturn []any{x, y, z}\n}\n",
		}, map[string]string{
			"gopkg/fake.go":  "package calc\nfunc render(tallyUp int) int {\n\treturn tallyUp\n}\nfunc more() int {\n\ttallyUp := 3\n\tvar Ledger int\n\treturn tallyUp + Ledger\n}\n",
			"gopkg/fake2.go": "package calc\nfunc loop(xs []int) (Ledger int) {\n\tfor _, tallyUp := range xs {\n\t\tLedger += tallyUp\n\t}\n\treturn\n}\n",
			"gopkg/fake3.go": "package calc\nfunc clos() int {\n\tf := func(tallyUp, Ledger int) int { return tallyUp + Ledger }\n\treturn f(1, 2)\n}\n",
		}, "package calc\nfunc tallyUp() int { return 1 }\ntype Ledger struct{}\n"},
		"rust": {"rs/decl.rs", map[string]string{
			"rs/real.rs":   "fn show(given: &Ledger) -> i32 {\n    let other: Ledger = Ledger;\n    1\n}\n",
			"rs/shadow.rs": "fn first() -> i32 {\n    let n = tally_up();\n    let tally_up = n + 1;\n    tally_up\n}\n",
			"rs/same.rs":   "fn same() -> i32 {\n    let tally_up = tally_up();\n    tally_up\n}\n",
		}, map[string]string{
			"rs/fake.rs":  "fn render(tally_up: i32) -> i32 {\n    tally_up\n}\nfn more() -> i32 {\n    let mut tally_up = 3;\n    tally_up += 1;\n    tally_up\n}\n",
			"rs/fake2.rs": "fn pick(x: Option<i32>) -> i32 {\n    if let Some(tally_up) = x { tally_up } else { 0 }\n}\nfn clos() -> i32 {\n    let f = |tally_up: i32| tally_up + 1;\n    f(1)\n}\n",
		}, "pub fn tally_up() -> i32 { 1 }\npub struct Ledger;\n"},
		"python": {"py/decl.py", map[string]string{
			"py/real.py":   "def handle(req: Ledger):\n    other = Ledger()\n    return other\n",
			"py/second.py": "def first():\n    n = tally_up()\n    return n\n",
			"py/late.py":   "def late(total=tally_up()):\n    return total\n",
			"py/same.py":   "def same():\n    tally_up_now = tally_up\n    return tally_up_now()\n",
		}, map[string]string{
			"py/fake.py":  "def render(tally_up):\n    return tally_up\n",
			"py/fake2.py": "def more():\n    tally_up = 3\n    return tally_up\n",
			"py/fake3.py": "def loop(xs):\n    for tally_up in xs:\n        print(tally_up)\n    return [tally_up for tally_up in xs]\n",
		}, "def tally_up():\n    return 1\n\nclass Ledger:\n    pass\n"},
		"js": {"js/decl.js", map[string]string{
			"js/real.js":   "function show(given) {\n  const other = new Ledger()\n  return other\n}\n",
			"js/second.js": "function first() {\n  const n = tallyUp()\n  return n\n}\nfunction late(total = tallyUp()) { return total }\n",
			"js/obj.js":    "function pack() {\n  return { tallyUp, made: Ledger }\n}\n",
		}, map[string]string{
			"js/fake.js":  "function render(tallyUp) {\n  return tallyUp\n}\nfunction more() {\n  let tallyUp = 3\n  return tallyUp\n}\n",
			"js/fake2.js": "const arrow = (tallyUp) => tallyUp + 1\nfunction destr({ tallyUp }) { return tallyUp }\nfunction many() {\n  for (const tallyUp of [1]) { console.log(tallyUp) }\n  try { } catch (Ledger) { console.log(Ledger) }\n}\n",
		}, "function tallyUp() { return 1 }\nclass Ledger {}\n"},
		"ts": {"ts/decl.ts", map[string]string{
			"ts/real.ts":   "function show(given: Ledger): number {\n  const other: Ledger = new Ledger()\n  return 1\n}\n",
			"ts/second.ts": "function first(): number {\n  const n = tallyUp()\n  return n\n}\n",
			"ts/gen.ts":    "function gen(xs: Array<Ledger>): Ledger[] {\n  return xs as Ledger[]\n}\n",
		}, map[string]string{
			"ts/fake.ts": "function render(tallyUp: number): number {\n  return tallyUp\n}\nfunction more(): number {\n  let tallyUp: number = 3\n  return tallyUp\n}\nconst arrow = (tallyUp: number) => tallyUp + 1\n",
		}, "function tallyUp(): number { return 1 }\nclass Ledger {}\n"},
		"ruby": {"rb_a/decl.rb", map[string]string{
			"rb_b/real.rb":   "def show(given)\n  other = Ledger.new\n  other\nend\n",
			"rb_b/second.rb": "def second\n  tally_up + 1\nend\n",
		}, map[string]string{
			"rb_b/fake.rb": "def render(tally_up)\n  tally_up\nend\n\ndef more\n  tally_up = 3\n  tally_up\nend\n\n[1].each { |tally_up| puts tally_up }\n",
		}, "def tally_up\n  1\nend\n\nclass Ledger\nend\n"},
		"php": {"php_a/decl.php", map[string]string{
			"php_b/real.php":   "<?php\nfunction show(Ledger $given) {\n    $other = new Ledger();\n    return $other;\n}\n",
			"php_b/second.php": "<?php\nfunction second() {\n    return tallyUp();\n}\n",
		}, map[string]string{
			"php_b/fake.php": "<?php\nfunction render($tallyUp) {\n    return $tallyUp;\n}\nfunction more() {\n    $tallyUp = 3;\n    return $tallyUp;\n}\n",
		}, "<?php\nfunction tallyUp() { return 1; }\nclass Ledger {}\n"},
		"lua": {"lua_a/decl.lua", map[string]string{
			"lua_b/real.lua": "local function show()\n  return tallyUp()\nend\n",
		}, map[string]string{
			"lua_b/fake.lua": "local function render(tallyUp)\n  return tallyUp\nend\nlocal function more()\n  local tallyUp = 3\n  return tallyUp\nend\n",
		}, "function tallyUp() return 1 end\n"},
		"bash": {"sh_a/decl.sh", map[string]string{
			"sh_b/real.sh": "show() {\n  tallyUp\n}\n",
		}, map[string]string{
			"sh_b/fake.sh": "render() {\n  local tallyUp=3\n  echo \"$tallyUp\"\n}\n",
		}, "function tallyUp() { echo 1; }\n"},
		"scala": {"sc_a/decl.scala", map[string]string{
			"sc_b/real.scala": "object Use {\n  def show(given: Ledger): Int = {\n    val other = new Ledger()\n    1\n  }\n}\n",
		}, map[string]string{
			"sc_b/fake.scala": "object Fake {\n  def render(Ledger: Int): Int = {\n    val other = Ledger + 1\n    other\n  }\n  def more(): Int = {\n    val Ledger = 3\n    Ledger\n  }\n}\n",
		}, "class Ledger\n"},
		"ocaml": {"ml/decl.ml", map[string]string{
			"ml/real.ml": "let run () = tally_up 2\n",
		}, map[string]string{
			"ml/fake.ml": "let render tally_up = tally_up + 1\nlet more () =\n  let tally_up = 3 in\n  tally_up\n",
		}, "let tally_up x = x + 1\n"},
		"haskell": {"hs/decl.hs", map[string]string{
			"hs/real.hs": "value :: Ledger\nvalue = 3\n",
		}, map[string]string{}, "type Ledger = Int\n"},
		"elixir": {"ex/decl.exs", map[string]string{
			"ex/real.exs": "IO.puts(tally_up(2))\n",
		}, map[string]string{
			"ex/fake.exs": "tally_up = 3\nIO.puts(tally_up)\n",
		}, "def tally_up(x), do: x\n"},
		"dart": {"dart/decl.dart", map[string]string{
			"dart/real.dart":  "void show() {\n  final s = const Ledger();\n  print(s);\n}\n",
			"dart/real2.dart": "void two(Ledger given) {\n  Ledger other = given;\n  print(other);\n}\n",
		}, map[string]string{
			"dart/fake.dart": "int render(int Ledger) {\n  final other = Ledger + 1;\n  return other;\n}\nint more() {\n  var Ledger = 3;\n  return Ledger;\n}\n",
		}, "class Ledger {\n  const Ledger();\n}\n"},
		"zig": {"zig_a/decl.zig", map[string]string{
			"zig_b/real.zig": "fn show() i32 { return tallyUp(); }\n",
		}, map[string]string{
			"zig_b/fake.zig": "fn render(tallyUp: i32) i32 { return tallyUp; }\nfn more() i32 { const tallyUp: i32 = 3; return tallyUp; }\n",
		}, "pub fn tallyUp() i32 { return 1; }\n"},
	}
	// What gives a local name its value in another way.
	for _, more := range []struct{ lang, file, text string }{
		{"go", "gopkg/more.go", "package calc\nfunc more2(xs []int) {\n\tvar Ledger = 3\n\tfor tallyUp := range xs {\n\t\t_ = tallyUp + Ledger\n\t}\n}\n"},
		{"ts", "ts/more.ts", "function many(xs: number[], o: any) {\n  for (const tallyUp of xs) { console.log(tallyUp) }\n  const { Ledger, x: other } = o\n  return Ledger + other\n}\n"},
		{"python", "py/more.py", "def kw(*, tally_up=3, **Ledger):\n    return tally_up, Ledger\n\ndef opened(x):\n    with x() as tally_up:\n        return tally_up\n"},
		{"rust", "rs/more.rs", "fn many(xs: Vec<i32>) {\n    for tally_up in xs { show(tally_up); }\n}\n"},
		{"java", "j_b/More.java", "class More {\n    void go() {\n        for (int Ledger : xs) { use(Ledger); }\n        run(Ledger -> Ledger + 1);\n    }\n}\n"},
		{"cs", "cs_b/More.cs", "class More {\n    void Go() {\n        foreach (var Ledger in xs) { Use(Ledger); }\n        Run(Ledger => Ledger + 1);\n    }\n}\n"},
	} {
		cases[more.lang].fake[more.file] = more.text
	}
	// Outside its own block the name is the shared one again.
	for _, more := range []struct{ lang, file, text string }{
		{"go", "gopkg/after.go", "package calc\nfunc after(xs []int) int {\n\tfor _, tallyUp := range xs {\n\t\t_ = tallyUp\n\t}\n\treturn tallyUp()\n}\n"},
		{"ts", "ts/after.ts", "function after(xs: number[]) {\n  for (const tallyUp of xs) { console.log(tallyUp) }\n  return tallyUp()\n}\n"},
		{"python", "py/after.py", "def one(xs):\n    for tally_up in xs:\n        pass\n\ndef two():\n    return tally_up()\n"},
		{"rust", "rs/after.rs", "fn after(x: Option<i32>) -> i32 {\n    if let Some(tally_up) = x { tally_up } else { tally_up() }\n}\n"},
		{"ruby", "rb_b/after.rb", "class After\n  tally_up = 3\n  def go\n    tally_up + 1\n  end\nend\n"},
		{"ocaml", "ml/after.ml", "let after () = (let tally_up = 3 in tally_up) + tally_up 2\n"},
		{"cs", "cs_b/After.cs", "class After {\n    void Go() {\n        foreach (Ledger one in all) { }\n    }\n}\n"},
	} {
		cases[more.lang].real[more.file] = more.text
	}
	files := map[string]string{}
	for _, c := range cases {
		files[c.decl] = c.declText
		maps.Copy(files, c.real)
		maps.Copy(files, c.fake)
	}
	p := standInProject(t, "", files)
	for lang, c := range cases {
		got, err := p.UsedBy(context.Background(), []string{c.decl}, func(string) bool { return false })
		if err != nil {
			t.Fatal(err)
		}
		for name := range c.real {
			if !slices.Contains(got.Direct, name) {
				t.Errorf("%s: %s uses it and is not found (%v)", lang, name, got.Notes)
			}
		}
		for name := range c.fake {
			if slices.Contains(got.Direct, name) {
				t.Errorf("%s: %s only has a local name: %v", lang, name, got.Callers)
			}
		}
	}
}

// A C constant is declared by its own name, never by its type's.
func TestACConstantIsDeclaredByItsName(t *testing.T) {
	p := standInProject(t, "", map[string]string{"a/decl.cpp": "const double tallyRate = 8;\nint tallyTable[4];\nenum { tallyMax = 8 };\n", "a/other.cpp": "double half(double x) { return x / 2; }\n", "b/rate.cpp": "double r() { return tallyRate; }\n", "b/table.cpp": "int t() { return tallyTable[1]; }\n", "b/max.cpp": "int m() { int n{tallyMax}; return n; }\n"})
	got, err := p.UsedBy(context.Background(), []string{"a/decl.cpp"}, func(string) bool { return false })
	if want := []string{"b/max.cpp", "b/rate.cpp", "b/table.cpp"}; err != nil || !slices.Equal(got.Direct, want) {
		t.Errorf("%v %v, want %v", got.Direct, err, want)
	}
}

// A file that had no time for its tree is read again later.
func TestAFileReadTooSlowlyIsReadAgain(t *testing.T) {
	was, again := slowestTree, readAgain
	t.Cleanup(func() { slowestTree, readAgain = was, again })
	p := standInProject(t, "", map[string]string{"a.go": "package a\n\nfunc total() int { return 1 }\n"})
	read := func() *outline {
		all, err := p.structure(context.Background(), []string{"a.go"})
		if err != nil {
			t.Fatal(err)
		}
		return all["a.go"]
	}
	slowestTree = time.Nanosecond
	if !read().Cut {
		t.Fatal("it had time")
	}
	slowestTree = time.Minute
	if !read().Cut {
		t.Fatal("it was tried again at once")
	}
	readAgain = 0
	if read().Cut {
		t.Fatal("it was never tried again")
	}
}
