package tools

import (
	"context"
	"encoding/json"
	"errors"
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
	was, second := slowestTree, secondTry
	t.Cleanup(func() { slowestTree, secondTry = was, second })
	slowestTree, secondTry = time.Nanosecond, 0
	p := standInProject(t, "", map[string]string{"m/Models.cs": "public class Account {\n  public static int Load() { return 1; }\n}\n", "p/Page.cs": "class Page {\n  void Show(Account given) {\n  }\n}\n", "q/Other.cs": "class Other {\n}\n"})
	got, err := p.UsedBy(context.Background(), []string{"m/Models.cs"}, func(string) bool { return false })
	if err != nil || !slices.Equal(got.Direct, []string{"p/Page.cs"}) || !strings.Contains(strings.Join(got.Notes, " "), "a user can be missing") {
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
	findsOnlyRealUsers(t, cases)
}

// findsOnlyRealUsers asks for the users of each case's own file.
func findsOnlyRealUsers(t *testing.T, cases map[string]langCase) {
	t.Helper()
	t.Run("one late", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		t.Setenv("HOME", t.TempDir())
		oneLate(t, cases)
	})
	was, second := slowestTree, secondTry
	defer func() { slowestTree, secondTry = was, second }()
	for _, slowestTree = range []time.Duration{time.Minute, time.Nanosecond} { // in time, and all of them late
		secondTry = time.Minute
		onlyRealUsers(t, cases)
	}
}

// oneLate has time run out for one file at a time: no real user is lost by it.
func oneLate(t *testing.T, cases map[string]langCase) {
	t.Helper()
	was, again := secondTry, readAgain
	defer func() { secondTry, readAgain = was, again }()
	readAgain = time.Hour
	for lang, c := range cases {
		files := map[string]string{c.decl: c.declText}
		maps.Copy(files, c.real)
		maps.Copy(files, c.fake)
		p := standInProject(t, "", files)
		ask := func() []string {
			got, err := p.UsedBy(context.Background(), []string{c.decl}, func(string) bool { return false })
			if err != nil {
				t.Fatal(err)
			}
			return got.Direct
		}
		ask()
		for late := range files {
			whole := p.outlines.of[late]
			if whole == nil {
				continue
			}
			cut := outlineWithin(context.Background(), time.Nanosecond, late, []byte(files[late]))
			cut.stamp, cut.late = whole.stamp, time.Now()
			p.outlines.of[late] = cut
			found := ask()
			for name := range c.real {
				if !slices.Contains(found, name) {
					t.Errorf("%s: with %s late, %s is lost", lang, late, name)
				}
			}
			p.outlines.of[late] = whole
		}
	}
}

func onlyRealUsers(t *testing.T, cases map[string]langCase) {
	t.Helper()
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	for lang, c := range cases {
		files := map[string]string{c.decl: c.declText}
		maps.Copy(files, c.real)
		maps.Copy(files, c.fake)
		p := standInProject(t, "", files)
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
	was, second, again := slowestTree, secondTry, readAgain
	t.Cleanup(func() { slowestTree, secondTry, readAgain = was, second, again })
	secondTry = 0
	if again > time.Minute {
		t.Errorf("a slow file is read again only after %v", again)
	}
	p := standInProject(t, "", map[string]string{"a.go": "package a\n\nfunc total() int { return 1 }\n"})
	read := func() *outline {
		all, err := p.structure(context.Background(), []string{"a.go"})
		if err != nil {
			t.Fatal(err)
		}
		return all["a.go"]
	}
	slowestTree = -1 // over before it starts, however coarse the clock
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

// The same, for the ways a real user names a thing and a local one hides it.
func TestRealUsersInEachLanguage(t *testing.T) {
	findsOnlyRealUsers(t, map[string]langCase{
		"c3": {decl: "c_a/limits.c", declText: "#define TALLY_LEN 16\nenum { tallyMax = 8 };\nint tallyTable[4];\nstatic const int tallyStep = 2;\nint tallyUp(void) { return 1; }\n", real: map[string]string{
			"c_b/macro.c":  "int f(void) {\n    char buf[TALLY_LEN];\n    return sizeof buf;\n}\n",
			"c_b/idx.c":    "int g(int *a) {\n    return a[tallyMax];\n}\n",
			"c_b/ext.c":    "extern int tallyTable[];\nint h(void) { return tallyTable[0]; }\n",
			"c_b/init.c":   "int k(void) {\n    int n = tallyStep, m[2] = { tallyMax, tallyStep };\n    return n + m[0];\n}\n",
			"c_b/sw.c":     "int s(int x) {\n    switch (x) {\n    case tallyMax: return 1;\n    }\n    return 0;\n}\n",
			"c_b/cb.c":     "void run(int (*cb)(void));\nvoid go(void) { run(tallyUp); }\n",
			"c_b/static.c": "int z(void) {\n    static int cache[tallyMax];\n    return cache[0];\n}\n",
		}, fake: map[string]string{
			"c_b/fakeenum.c": "enum Other { tallyOther = 1 };\nint q(void) { int tallyStep = 1; return tallyStep; }\n",
		}},
		"py3": {decl: "py/decl.py", declText: "def tally_up():\n    return 1\n\nclass Ledger:\n    pass\n\ntally_max = 8\n", real: map[string]string{
			"py/cls.py":     "class Use:\n    book = Ledger()\n    def go(self):\n        self.tally_up = tally_up\n        return tally_max\n",
			"py/before.py":  "def before(flag):\n    n = tally_up()\n    if flag:\n        Ledger = None\n    return n\n",
			"py/inner.py":   "def outer():\n    def inner():\n        tally_max = 1\n        return tally_max\n    return tally_up()\n",
			"py/glob2.py":   "def setit():\n    global tally_max\n    tally_max = 9\n",
			"py/modlvl.py":  "tally_max = tally_max + 1\nfor Ledger in []:\n    pass\nx = tally_up\n",
			"py/comp.py":    "def comp(xs):\n    return [tally_up() for x in xs if x < tally_max]\n",
			"py/exc.py":     "def exc():\n    try:\n        pass\n    except Ledger as e:\n        raise\n",
			"py/kwarg.py":   "def kwarg(f):\n    return f(key=tally_up, other=Ledger)\n",
			"py/loopret.py": "def lr(xs):\n    for x in xs:\n        return tally_max\n",
		}, fake: map[string]string{
			"py/fakeaug.py": "def aug():\n    tally_max = 0\n    tally_max += 1\n    return tally_max\n",
			"py/faketup.py": "def tup(p):\n    tally_up, Ledger = p\n    return tally_up, Ledger\n",
		}},
		"js3": {decl: "js/decl.js", declText: "function tallyUp() { return 1 }\nclass Ledger {}\nconst tallyMax = 8\n", real: map[string]string{
			"js/arrowbody.js": "const f = x => tallyUp\nconst g = () => tallyMax\n",
			"js/key.js":       "const o = { key: tallyUp, [tallyMax]: 1 }\n",
			"js/catchuse.js":  "function c() {\n  try { tallyUp() } catch (e) { return new Ledger() }\n}\n",
			"js/forbody.js":   "function fb(xs) {\n  for (const x of xs) return tallyMax\n  for (let i = tallyMax; i > 0; i--) {}\n}\n",
			"js/tern.js":      "function tn(a) {\n  return a ? tallyUp : tallyMax\n}\n",
			"js/label.js":     "function lb(a) {\n  switch (a) { case tallyMax: return 1 }\n}\n",
			"js/cb.js":        "[1].map(tallyUp)\nsetTimeout(tallyUp, tallyMax)\n",
			"js/deflt.js":     "function d({ a = tallyMax, b = tallyUp } = {}) { return a }\n",
		}, fake: map[string]string{
			"js/fakekey.js": "const o = { tallyUp: 1, tallyMax: 2, Ledger: 3 }\n",
			"js/fakearr.js": "const f = tallyUp => tallyUp + 1\nconst g = (Ledger, tallyMax) => Ledger + tallyMax\n",
		}},
		"rb3": {decl: "rb_a/decl.rb", declText: "def tally_up\n  1\nend\n\nclass Ledger\nend\n", real: map[string]string{
			"rb_b/before.rb": "def before\n  n = tally_up\n  n\nend\n",
			"rb_b/top.rb":    "x = tally_up\nputs x\nbook = Ledger.new\n",
			"rb_b/blk.rb":    "[1].each do |x|\n  puts tally_up + x\nend\n",
			"rb_b/cond.rb":   "def cond(a)\n  tally_up if a == Ledger\nend\n",
		}, fake: map[string]string{
			"rb_b/fakeopt.rb": "def opt(tally_up = 3)\n  tally_up\nend\n",
		}},
		"rs3": {decl: "rs/decl.rs", declText: "pub fn tally_up() -> i32 { 1 }\npub struct Ledger { pub n: i32 }\npub const tally_max: i32 = 8;\npub enum Kind { Open }\n", real: map[string]string{
			"rs/guard.rs":  "fn g(x: i32) -> i32 {\n    match x {\n        n if n == tally_up() => n,\n        _ => tally_max,\n    }\n}\n",
			"rs/iflet.rs":  "fn il(x: Option<i32>) -> i32 {\n    if let Some(n) = x { n + tally_up() } else { tally_max }\n}\n",
			"rs/clos.rs":   "fn cl() -> i32 {\n    let f = |a: i32| a + tally_up();\n    f(tally_max)\n}\n",
			"rs/strct.rs":  "fn st() -> Ledger {\n    let n = 1;\n    Ledger { n }\n}\n",
			"rs/whilel.rs": "fn wl(mut it: std::vec::IntoIter<i32>) -> i32 {\n    while let Some(v) = it.next() { return v + tally_up(); }\n    0\n}\n",
		}, fake: map[string]string{
			"rs/fakearm.rs": "fn fa(x: (i32, i32)) -> i32 {\n    match x {\n        (tally_up, 0) => tally_up,\n        _ => 0,\n    }\n}\n",
		}},
		"go3": {decl: "gp/decl.go", declText: "package calc\nconst tallyMax = 8\nvar tallyRunning = true\nfunc tallyUp() int { return 1 }\ntype Ledger struct{ N int }\n", real: map[string]string{
			"gp/forcond.go": "package calc\nfunc fc() int {\n\tn := 0\n\tfor tallyRunning {\n\t\tn++\n\t}\n\tfor i := tallyMax; i > 0; i-- {\n\t}\n\treturn n\n}\n",
			"gp/rangefn.go": "package calc\nfunc rf(xs []int) int {\n\tfor range xs {\n\t\treturn tallyMax\n\t}\n\tfor i := range tallyMax {\n\t\t_ = i\n\t}\n\treturn 0\n}\n",
			"gp/varval.go":  "package calc\nvar keep = tallyUp\nvar size int = tallyMax\nvar book Ledger\n",
			"gp/sel.go":     "package calc\nfunc sel(ch chan int) int {\n\tselect {\n\tcase v := <-ch:\n\t\treturn v + tallyMax\n\t}\n}\n",
			"gp/lit.go":     "package calc\nvar table = map[string]func() int{\"a\": tallyUp}\nvar arr = []int{tallyMax}\n",
			"gp/lbl.go":     "package calc\nfunc lbl(x int) int {\n\tswitch x {\n\tcase tallyMax:\n\t\treturn 1\n\t}\n\treturn 0\n}\n",
		}, fake: map[string]string{
			"gp/fakeparm.go": "package calc\nfunc fp(tallyMax, tallyRunning int) (Ledger string) {\n\tLedger = \"x\"\n\treturn\n}\n",
		}},
		"kt3": {decl: "kt_a/decl.kt", declText: "class Ledger\nfun tallyUp(): Int = 1\nconst val tallyMax = 8\n", real: map[string]string{
			"kt_b/prop.kt":  "class Use(val book: Ledger) {\n    var other: Ledger? = null\n}\n",
			"kt_b/dflt.kt":  "fun dflt(n: Int = tallyMax): Int {\n    return n\n}\n",
			"kt_b/lam.kt":   "fun lam(): Int {\n    val f = { x: Int -> x + tallyUp() }\n    return f(1)\n}\n",
			"kt_b/catch.kt": "fun ct(): Int {\n    try { return tallyUp() } catch (e: Exception) { return tallyMax }\n}\n",
			"kt_b/whenb.kt": "fun wb(x: Int): Int = when (x) {\n    tallyMax -> 1\n    else -> 0\n}\n",
		}, fake: map[string]string{
			"kt_b/fake.kt":    "fun fk(xs: List<Int>): Int {\n    var n = 0\n    for (tallyUp in xs) { n += tallyUp }\n    return n\n}\n",
			"kt_b/fakelam.kt": "fun fl(xs: List<Int>): List<Int> {\n    return xs.map { tallyUp -> tallyUp + 1 }\n}\n",
		}},
		"sw3": {decl: "sw_a/decl.swift", declText: "struct Ledger {}\nfunc tallyUp() -> Int { return 1 }\nlet tallyMax = 8\n", real: map[string]string{
			"sw_b/prop.swift":  "class Use {\n    var book: Ledger?\n    let n = tallyMax\n}\n",
			"sw_b/dflt.swift":  "func dflt(n: Int = tallyMax) -> Int {\n    return n\n}\n",
			"sw_b/guard.swift": "func g(x: Any) -> Int {\n    guard let book = x as? Ledger else { return 0 }\n    return 1\n}\n",
			"sw_b/clo.swift":   "func cl(xs: [Int]) -> [Int] {\n    return xs.map { $0 + tallyUp() }\n}\n",
		}, fake: map[string]string{
			"sw_b/fake.swift":    "func fk(xs: [Int]) -> Int {\n    var n = 0\n    for tallyUp in xs { n += tallyUp }\n    return n\n}\n",
			"sw_b/fakeclo.swift": "func fc(xs: [Int]) -> [Int] {\n    return xs.map { tallyUp in tallyUp + 1 }\n}\n",
		}},
		"php3": {decl: "php_a/decl.php", declText: "<?php\nfunction tallyUp() { return 1; }\nclass Ledger {}\nconst TALLY_MAX = 8;\n", real: map[string]string{
			"php_b/typed.php": "<?php\nclass UseIt {\n    private Ledger $book;\n    public function go(?Ledger $given = null): Ledger { return $given; }\n}\n",
			"php_b/dflt.php":  "<?php\nfunction dflt($n = TALLY_MAX) { return $n; }\n",
			"php_b/cb.php":    "<?php\n$r = array_map('tallyUp', [1]);\n$f = tallyUp(...);\n",
			"php_b/catch.php": "<?php\ntry { tallyUp(); } catch (Ledger $e) { }\n",
			"php_b/stat.php":  "<?php\n$x = Ledger::class;\n$y = new Ledger;\n",
		}, fake: map[string]string{
			"php_b/fakevar.php": "<?php\n$tallyUp = 3;\n$Ledger = [$tallyUp];\necho $Ledger[0];\n",
		}},
		"dart3": {decl: "dart/decl.dart", declText: "class Ledger {\n  const Ledger();\n}\nint tallyUp() => 1;\n", real: map[string]string{
			"dart/on.dart":   "void go() {\n  try {\n    tallyUp();\n  } on Ledger catch (e) {\n    print(e);\n  }\n}\n",
			"dart/list.dart": "void ls() {\n  final all = <Ledger>[];\n  for (final one in all) { print(one); }\n}\n",
		}, fake: map[string]string{
			"dart/fakefor.dart": "void ff(List<int> xs) {\n  for (final tallyUp in xs) { print(tallyUp); }\n}\n",
		}},
		"sh3": {decl: "sh_a/decl.sh", declText: "tally_up() { echo 1; }\nTALLY_MAX=8\n", real: map[string]string{
			"sh_b/sub.sh":  "n=$(tally_up)\necho \"$n\"\n",
			"sh_b/cond.sh": "if tally_up; then echo ok; fi\n",
			"sh_b/pipe.sh": "tally_up | cat\n",
		}, fake: map[string]string{
			"sh_b/fakevar.sh": "tally_up=3\necho \"$tally_up\"\n",
		}},
		"ex3": {decl: "ex/decl.exs", declText: "def tally_up(x), do: x\n", real: map[string]string{
			"ex/pipe.exs":  "x = 2 |> tally_up()\nIO.puts(x)\n",
			"ex/after.exs": "y = 3\nIO.puts(tally_up(y))\n",
		}},
		"ml3": {decl: "ml/decl.ml", declText: "let tally_up x = x + 1\n", real: map[string]string{
			"ml/letin.ml": "let run () =\n  let n = tally_up 2 in\n  n\n",
			"ml/top.ml":   "let again = tally_up 3\n",
		}},
		"sc3": {decl: "sc_a/decl.scala", declText: "class Ledger\nobject Tally { def up(): Int = 1 }\n", real: map[string]string{
			"sc_b/valt.scala": "object Use {\n  val book: Ledger = null\n  var other = new Ledger()\n}\n",
			"sc_b/gen.scala":  "object Gen {\n  def all(xs: List[Ledger]): Int = xs.size\n}\n",
			"sc_b/mat.scala":  "object Mat {\n  def m(x: Any): Int = x match {\n    case l: Ledger => 1\n    case _ => 0\n  }\n}\n",
		}, fake: map[string]string{
			"sc_b/fakefor.scala": "object FakeFor {\n  def f(xs: List[Int]): Int = {\n    var n = 0\n    for (Ledger <- xs) n += Ledger\n    n\n  }\n}\n",
		}},
		"zig3": {decl: "zig_a/decl.zig", declText: "pub fn tallyUp() i32 { return 1; }\npub const tallyMax: i32 = 8;\n", real: map[string]string{
			"zig_b/c.zig": "fn show() i32 {\n    const n: i32 = tallyMax;\n    var buf: [tallyMax]u8 = undefined;\n    _ = buf;\n    return n + tallyUp();\n}\n",
		}},
		"lua3": {decl: "lua_a/decl.lua", declText: "function tallyUp() return 1 end\n", real: map[string]string{
			"lua_b/assign.lua": "local n = tallyUp()\nlocal f = tallyUp\nreturn n\n",
			"lua_b/tbl.lua":    "local t = { cb = tallyUp }\nreturn t\n",
		}, fake: map[string]string{
			"lua_b/fakefor.lua": "for tallyUp = 1, 3 do print(tallyUp) end\nfor _, tallyUp in ipairs({}) do print(tallyUp) end\n",
		}},
		"c array": {decl: "ca/limits.c", declText: "enum { tallyMax = 8 };\n", real: map[string]string{
			"cb/local.c": "int f(void) {\n    char buf[tallyMax];\n    return sizeof buf;\n}\n",
			"cb/macro.c": "#define TWICE (tallyMax * 2)\n",
		}},
		"objc": {decl: "oa/decl.m", declText: "#import <Foundation/Foundation.h>\nint tallyUp(void) { return 1; }\n@interface Ledger : NSObject\n@end\n", real: map[string]string{
			"ob/real.m":  "int show(void) {\n    int n = tallyUp();\n    return n;\n}\n",
			"ob/type.mm": "void show(void) {\n    Ledger *book = [Ledger new];\n}\n",
		}, fake: map[string]string{
			"ob/fake.m": "int more(void) {\n    int tallyUp = 3;\n    return tallyUp;\n}\n",
		}},
		"perl": {decl: "pa/decl.pl", declText: "sub tally_up { return 1; }\n", real: map[string]string{
			"pb/mod.pm":  "package Mod;\nsub other { return tally_up(); }\n1;\n",
			"pb/real.pl": "sub show { return tally_up(); }\n",
		}, fake: map[string]string{
			"pb/fake.pl": "sub render { my $tally_up = 3; return $tally_up; }\n",
		}},
		"python package": {decl: "pkg/utils/union_find.py", declText: "class UnionFind:\n    pass\n\ndef same(a, b):\n    return a == b\n", real: map[string]string{
			"pkg/algo/mst.py":       "from pkg.utils import UnionFind\n\ndef mst():\n    return UnionFind()\n",
			"pkg/algo/many.py":      "from pkg.utils import (\n    other,\n    UnionFind,\n)\n",
			"pkg/algo/rel.py":       "from ..utils import UnionFind\n",
			"pkg/algo/attr.py":      "import pkg\n\ndef go():\n    return pkg.utils.UnionFind()\n",
			"pkg/algo/short.py":     "import pkg.utils as u\nx = u.same(1, 2)\n",
			"pkg/algo/all.py":       "from pkg.utils import *\nx = UnionFind()\n",
			"pkg/utils/__init__.py": "from pkg.utils.union_find import *\n",
		}, fake: map[string]string{
			"pkg/algo/lib.py":   "from otherlib import UnionFind\nx = UnionFind()\n",
			"pkg/algo/self.py":  "class A:\n    def go(self):\n        return self.same(1)\n",
			"pkg/algo/apart.py": "import json\nx = json.same(1)\n",
		}},
		"ts package": {decl: "src/utils/union.ts", declText: "export class UnionFind { join(a: number) { return a } }\n", real: map[string]string{
			"src/utils/index.ts":  "export * from './union'\n",
			"src/algo/mst.ts":     "import { UnionFind } from '../utils'\nexport const f = new UnionFind()\n",
			"src/algo/alias.ts":   "import { UnionFind } from '@/utils'\nexport const g = new UnionFind()\n",
			"src/algo/view.tsx":   "import type { UnionFind } from '@/utils'\nexport const h = (x: UnionFind) => x\n",
			"src/algo/whole.ts":   "import * as u from '@/utils'\nexport const k = new u.UnionFind()\n",
			"src/algo/require.js": "const { UnionFind } = require('@/utils')\nnew UnionFind()\n",
		}, fake: map[string]string{
			"src/algo/lib.ts": "import { UnionFind } from 'mnemonist'\nexport const m = new UnionFind()\n",
		}},
		"rust package": {decl: "src/utils/union.rs", declText: "pub struct UnionFind;\nimpl UnionFind { pub fn new() -> Self { UnionFind } }\n", real: map[string]string{
			"src/utils/mod.rs": "mod union;\npub use union::UnionFind;\n",
			"src/algo/mst.rs":  "use crate::utils::UnionFind;\npub fn mst() -> UnionFind { UnionFind::new() }\n",
			"src/algo/many.rs": "use crate::utils::{other, UnionFind};\n",
			"src/algo/part.rs": "use crate::utils;\npub fn go() -> utils::UnionFind { utils::UnionFind::new() }\n",
			"src/algo/all.rs":  "use crate::utils::*;\npub fn go() -> UnionFind { UnionFind::new() }\n",
		}, fake: map[string]string{
			"src/algo/lib.rs": "use petgraph::unionfind::UnionFind;\npub fn go(x: UnionFind) {}\n",
		}},
		"go's own word": {decl: "gp/util.go", declText: "package gp\n\nfunc print(s string) {}\n", real: map[string]string{
			"gp/useprint.go": "package gp\n\nfunc go1() { print(\"hi\") }\n",
		}},
		"ruby module": {decl: "lib/shop/price_rules.rb", declText: "module Shop\n  module PriceRules\n    def self.tally(x)\n      x\n    end\n  end\n\n  class TaxTable\n  end\nend\n", real: map[string]string{
			"lib/shop.rb":            "require 'shop/price_rules'\n",
			"lib/shop/cart.rb":       "module Shop\n  class Cart\n    def go\n      PriceRules.tally(1)\n    end\n  end\nend\n",
			"lib/shop/cli/run.rb":    "Shop::PriceRules.tally(2)\n",
			"spec/tax_table_spec.rb": "table = Shop::TaxTable.new\n",
		}, fake: map[string]string{
			"lib/shop/plain.rb": "module Shop\n  class Plain\n    def tally(x)\n      x\n    end\n  end\nend\n",
		}},
		"elixir module": {decl: "lib/shop/pricing.ex", declText: "defmodule Shop.Pricing do\n  def tally_tithe(x), do: x\nend\n", real: map[string]string{
			"lib/shop/full.ex":  "defmodule Shop.Full do\n  def go, do: Shop.Pricing.tally_tithe(1)\nend\n",
			"lib/shop/short.ex": "defmodule Shop.Short do\n  alias Shop.Pricing\n  def go, do: Pricing.tally_tithe(1)\nend\n",
			"lib/shop/group.ex": "defmodule Shop.Group do\n  alias Shop.{Pricing, Other}\nend\n",
			"test/run.exs":      "IO.puts(Shop.Pricing.tally_tithe(2))\n",
		}, fake: map[string]string{
			"lib/shop/other.ex": "defmodule Shop.Other do\n  def go(pricing), do: pricing\nend\n",
		}},
		"python same names": {decl: "shop/models.py", declText: "class Order:\n    pass\n", real: map[string]string{
			"shop/views.py":      "from .models import Order\n",
			"shop/admin.py":      "from . import models\n",
			"shop/tests/test.py": "from ..models import Order\n",
			"blog/orders.py":     "from shop.models import Order\n",
			"main.py":            "import shop.models\n",
		}, fake: map[string]string{
			"blog/models.py":  "class Post:\n    pass\n",
			"blog/views.py":   "from .models import Post\n",
			"users/models.py": "class User:\n    pass\n",
			"users/views.py":  "from users.models import User\n",
		}},
		"ts same names": {decl: "src/shop/types.ts", declText: "export type Order = { n: number }\n", real: map[string]string{
			"src/shop/view.ts":  "import type { Order } from './types'\n",
			"src/shop/js.ts":    "import type { Order } from './types.js'\n",
			"src/blog/order.ts": "import type { Order } from '../shop/types'\n",
		}, fake: map[string]string{
			"src/blog/types.ts": "export type Post = { n: number }\n",
			"src/blog/view.ts":  "import type { Post } from './types'\n",
		}},
		"rust paths": {decl: "src/core/ledger.rs", declText: "pub fn tally_books() -> i32 { 1 }\n", real: map[string]string{
			"src/core/mod.rs": "mod ledger;\npub use ledger::*;\n",
			"src/third.rs":    "pub fn go() -> i32 { crate::core::tally_books() }\n",
		}, fake: map[string]string{
			"src/other/mod.rs":    "mod ledger;\n",
			"src/other/ledger.rs": "pub fn other_books() -> i32 { 2 }\n",
		}},
		"rust outside name": {decl: "src/wire.rs", declText: "pub trait Serialize { fn go(&self); }\n", real: map[string]string{
			"src/own.rs": "use crate::wire::Serialize;\n",
		}, fake: map[string]string{
			"src/model.rs": "use serde::Serialize;\npub fn go<T: Serialize>(x: T) {}\n",
		}},
		"c static": {decl: "c/log.c", declText: "static int printf(const char *f) { return 1; }\nint log_all(void) { return printf(\"a\"); }\n", real: map[string]string{
			"app/uses.c": "int main(void) { return log_all(); }\n",
		}, fake: map[string]string{
			"app/plain.c": "#include <stdio.h>\nint other(void) { return printf(\"b\"); }\n",
		}},
		"a folder by its name": {decl: "lib/tool.js", declText: "module.exports = 1\n", real: map[string]string{
			"bin/run.js": "require('../lib/tool')\n",
		}, fake: map[string]string{
			"package.json": "{\"directories\": {\"lib\": \"./lib\"}}\n",
		}},
		"c beside":     {decl: "net/util.h", declText: "int net_up(void);\n", real: map[string]string{"net/sock.c": "#include \"util.h\"\nint a(void) { return net_up(); }\n"}, fake: map[string]string{"disk/util.h": "int disk_up(void);\n", "disk/io.c": "#include \"util.h\"\nint b(void) { return disk_up(); }\n"}},
		"ruby beside":  {decl: "shop/helpers.rb", declText: "def shop_help\n  1\nend\n", real: map[string]string{"shop/post.rb": "require_relative 'helpers'\n"}, fake: map[string]string{"blog/helpers.rb": "def blog_help\n  1\nend\n", "blog/post.rb": "require_relative 'helpers'\n"}},
		"php beside":   {decl: "Shop/helpers.php", declText: "<?php\nfunction shop_help() {}\n", real: map[string]string{"Shop/post.php": "<?php\nrequire_once __DIR__ . '/helpers.php';\n"}, fake: map[string]string{"Blog/helpers.php": "<?php\nfunction blog_help() {}\n", "Blog/post.php": "<?php\nrequire_once __DIR__ . '/helpers.php';\n"}},
		"shell beside": {decl: "a/common.sh", declText: "up_a() { echo a; }\n", real: map[string]string{"a/run.sh": "source ./common.sh\n"}, fake: map[string]string{"b/common.sh": "up_b() { echo b; }\n", "b/run.sh": "source ./common.sh\n"}},
		"css beside":   {decl: "a/base.css", declText: ".a { color: red }\n", real: map[string]string{"a/main.css": "@import 'base.css';\n"}, fake: map[string]string{"b/base.css": ".b { color: red }\n", "b/main.css": "@import 'base.css';\n"}},
		"dart beside":  {decl: "lib/a/item.dart", declText: "class ItemA {}\n", real: map[string]string{"lib/a/list.dart": "import 'item.dart';\nfinal x = ItemA();\n"}, fake: map[string]string{"lib/b/item.dart": "class ItemB {}\n", "lib/b/list.dart": "import 'item.dart';\nfinal y = ItemB();\n"}},
		"c through its folder": {decl: "net/util.h", declText: "int net_up(void);\n", real: map[string]string{
			"app/main.c": "#include \"net/util.h\"\nint a(void) { return net_up(); }\n",
		}, fake: map[string]string{
			"disk/util.h": "int disk_up(void);\n",
			"app/disk.c":  "#include \"disk/util.h\"\nint b(void) { return disk_up(); }\n",
		}},
		"ruby opened again": {decl: "lib/shop/basket.rb", declText: "module Shop\n  class Basket\n    def self.load(x)\n      x\n    end\n  end\nend\n", real: map[string]string{
			"lib/shop/basket/item.rb": "module Shop\n  class Basket\n    class Item\n      def go\n        1\n      end\n    end\n  end\nend\n",
			"lib/shop/cli.rb":         "module Shop\n  class Cli\n    def run\n      Basket.load(1)\n    end\n  end\nend\n",
		}, fake: map[string]string{
			"lib/shop/plain.rb": "module Shop\n  class Plain\n    def go\n      1\n    end\n  end\nend\n",
		}},
		"ruby two of a name": {decl: "lib/one/basket.rb", declText: "module One\n  class Basket\n    def go\n      1\n    end\n  end\nend\n", real: map[string]string{
			"lib/one.rb": "require 'one/basket'\n",
		}, fake: map[string]string{
			"lib/two/basket.rb": "module Two\n  class Basket\n    def go\n      2\n    end\n  end\nend\n",
			"lib/two.rb":        "require 'two/basket'\n",
		}},
		"c# in parts": {decl: "App/Crate.cs", declText: "namespace App;\npublic partial class CrateBox { public int N; }\n", real: map[string]string{
			"App/Use.cs": "namespace App;\nclass Use { int Go() { return new CrateBox().Total(); } }\n",
		}, fake: map[string]string{
			"App/Crate.Totals.cs": "namespace App;\npublic partial class CrateBox { public int Total() { return 1; } }\n",
		}},
		"python same file and name": {decl: "both/a/models.py", declText: "class Member:\n    pass\n", real: map[string]string{
			"both/a/views.py": "from .models import Member\nx = Member()\n",
		}, fake: map[string]string{
			"users/models.py": "class Member:\n    pass\n",
			"users/views.py":  "from .models import Member\ny = Member()\n",
		}},
		"rust two modules": {decl: "src/store/disk.rs", declText: "pub fn read_platter() -> i32 { 1 }\n", real: map[string]string{
			"src/main.rs": "mod store;\nfn main() { store::disk::read_platter(); }\n",
		}, fake: map[string]string{
			"src/lone.rs": "pub fn go() { other::disk::read_platter(); }\n",
		}},
		"a web address": {decl: "hub/logs.py", declText: "class TensorLog:\n    pass\n", real: map[string]string{
			"hub/run.py": "from .logs import TensorLog\n",
		}, fake: map[string]string{
			"hub/utils/http.py": "HELP = 'https://github.com/face/hub'\n",
		}},
		"ruby roof":                                        {decl: "lib/shop/version.rb", declText: "module Shop\n  VERSION = \"1.0.0\"\nend\n", real: map[string]string{"lib/shop.rb": "require 'shop/version'\n", "lib/shop/cli.rb": "module Shop\n  class Cli\n    def go\n      Shop::VERSION\n    end\n  end\nend\n", "lib/shop/tell.rb": "module Shop\n  class Tell\n    def go\n      VERSION\n    end\n  end\nend\n"}, fake: map[string]string{"lib/shop/cart.rb": "module Shop\n  class Cart\n    def go\n      1\n    end\n  end\nend\n", "lib/shop/item.rb": "module Shop\n  class Item\n  end\nend\n", "lib/shop/own.rb": "module Shop\n  class Own\n    VERSION = 2\n    def go\n      VERSION\n    end\n  end\nend\n"}},
		"ruby roof's own work":                             {decl: "lib/shop/base.rb", declText: "module Shop\n  def self.setup(x)\n    x\n  end\nend\n", real: map[string]string{"bin/run.rb": "Shop.setup(1)\n", "lib/shop/mix.rb": "class Mix\n  include Shop\nend\n"}, fake: map[string]string{"lib/shop/cart.rb": "module Shop\n  class Cart\n    def go(x)\n      x.setup(1)\n    end\n  end\nend\n", "lib/shop/more.rb": "module Shop\n  def self.setup_all\n    1\n  end\nend\n", "bin/all.rb": "Shop.setup_all\n"}},
		"ruby joined name":                                 {decl: "lib/depot/shelf.rb", declText: "class Depot::Shelf\n  def go\n    1\n  end\nend\n", real: map[string]string{"ri/names.rb": "module Depot::RI\n  Shelf = Depot::Shelf\nend\n", "lib/depot/loader.rb": "class Depot::Loader\n  def go\n    Depot::Shelf.new\n  end\nend\n", "bin/run.rb": "Depot::Shelf.new\n"}, fake: map[string]string{"lib/depot/word.rb": "class Depot::Word\n  def go(shelf)\n    source = shelf\n  end\nend\n", "lib/depot/line.rb": "module Depot\n  class Line\n    def go(x)\n      load = x\n      source x, shelf\n    end\n  end\nend\n", "lib/depot/door.rb": "class Depot::Door\n  def go\n    1\n  end\nend\n", "lib/depot.rb": "module Depot\n  LIMIT = 3\nend\n"}},
		"ruby joined module":                               {decl: "lib/depot/room.rb", declText: "module Depot::Deep::Room\n  def self.make_room\n    1\n  end\nend\n", real: map[string]string{"bin/run.rb": "Depot::Deep::Room.make_room\n"}, fake: map[string]string{"lib/depot/hall.rb": "module Depot::Deep::Hall\n  def self.go\n    1\n  end\nend\n"}},
		"ruby both ways":                                   {decl: "lib/depot/shelf.rb", declText: "class Depot::Shelf\n  def go\n    1\n  end\nend\n", real: map[string]string{"lib/depot/shelf/leg.rb": "module Depot\n  class Shelf\n    class Leg\n    end\n  end\nend\n", "bin/run.rb": "Depot::Shelf.new\n"}, fake: map[string]string{"lib/depot/door.rb": "class Depot::Door\nend\n"}},
		"c# two of a name":                                 {decl: "One/One.cs", declText: "namespace One;\npublic class CrateBox { public int N; }\n", real: map[string]string{"App/Uses.cs": "namespace App;\nclass Uses { One u; string f = \"One.cs\"; }\n"}, fake: map[string]string{"Two/Two.cs": "namespace Two;\npublic class CrateBox { public int M; }\n", "App/Go.cs": "namespace Two;\nclass Go { int Run() { return new CrateBox().M; } }\n"}},
		"c++ joined name":                                  {decl: "src/shelf.h", declText: "class Depot::Shelf { public: int legs(); };\n", real: map[string]string{"src/run.cpp": "#include \"shelf.h\"\nint go() { Depot::Shelf s; return s.legs(); }\n"}, fake: map[string]string{"src/door.h": "class Depot::Door { public: int knob(); };\n"}},
		"lua table":                                        {decl: "account.lua", declText: "Account = {}\nfunction Account.open_book(x) return x end\nfunction Account:close_book() end\n", real: map[string]string{"run.lua": "local a = Account.open_book(1)\n"}, fake: map[string]string{"more.lua": "function Other.shut(x) return x end\n"}},
		"perl joined name":                                 {decl: "lib/Depot/Shelf.pm", declText: "package Depot::Shelf;\nsub Depot::Shelf::far_leg { 2 }\n1;\n", real: map[string]string{"run.pl": "use Depot::Shelf;\nDepot::Shelf::far_leg();\n"}, fake: map[string]string{"lib/Depot/Door.pm": "package Depot::Door;\nsub Depot::Door::knob { 2 }\n1;\n"}},
		"ruby path":                                        {decl: "lib/shop.rb", declText: "require 'shop/cart'\n", real: map[string]string{"bin/run.rb": "require \"shop\"\n"}, fake: map[string]string{"lib/shop/cart.rb": "require \"shop/cart/item\"\n", "lib/shop/cart/item.rb": "LIMIT = 1\n"}},
		"ruby class in a class":                            {decl: "lib/plan/maker/step.rb", declText: "class Plan\n  class StepMaker\n    def go\n      1\n    end\n  end\nend\n", real: map[string]string{"lib/plan.rb": "class Plan\n  def go\n    StepMaker.new\n  end\nend\n"}, fake: map[string]string{"lib/other.rb": "class Other\n  def go\n    1\n  end\nend\n"}},
		"ruby same last name":                              {decl: "lib/shop/core/hamper.rb", declText: "class Shop::Core::Hamper\n  def go\n    1\n  end\nend\n", real: map[string]string{"lib/api.rb": "class Api\n  def go\n    Shop::Core::Hamper.new\n  end\nend\n", "lib/both.rb": "Shop::Core::Hamper.new\nShop::Web::Hamper.new\n", "lib/shop/lid.rb": "module Shop\n  module Core\n    class Lid\n      def go\n        Hamper.new\n      end\n    end\n  end\nend\n"}, fake: map[string]string{"lib/shop/web/hamper.rb": "class Shop::Web::Hamper\n  def go\n    2\n  end\nend\n", "lib/page.rb": "class Page\n  def go\n    Shop::Web::Hamper.new\n  end\nend\n"}},
		"ruby same last name, other one":                   {decl: "lib/shop/web/hamper.rb", declText: "module Shop\n  module Web\n    class Hamper\n      def go\n        1\n      end\n    end\n  end\nend\n", real: map[string]string{"lib/page.rb": "class Page\n  def go\n    Shop::Web::Hamper.new\n  end\nend\n", "lib/both.rb": "Shop::Core::Hamper.new\nShop::Web::Hamper.new\n"}, fake: map[string]string{"lib/shop/core/hamper.rb": "module Shop\n  module Core\n    class Hamper\n      def go\n        1\n      end\n    end\n  end\nend\n", "lib/api.rb": "class Api\n  def go\n    Shop::Core::Hamper.new\n  end\nend\n", "lib/shop/lid.rb": "module Shop\n  module Core\n    class Lid\n      def go\n        Hamper.new\n      end\n    end\n  end\nend\n"}},
		"ruby roof and another of its name":                {decl: "lib/shop.rb", declText: "module Shop\n  def self.configure\n    1\n  end\nend\n", real: map[string]string{"lib/shop/item.rb": "module Shop\n  class Item\n    def go\n      Shop.configure\n    end\n  end\nend\n", "bin/run.rb": "Shop.configure\n"}, fake: map[string]string{"lib/plugin/parser.rb": "module Docs\n  class Parser\n    class Shop < Parser\n      def scan\n        1\n      end\n    end\n  end\nend\n", "lib/shop/cart.rb": "module Shop\n  class Cart\n    def go\n      1\n    end\n  end\nend\n"}},
		"ruby other name at the top":                       {decl: "lib/rake/file_list.rb", declText: "module Rake\n  class FileList\n    def go\n      1\n    end\n  end\nend\n", real: map[string]string{"lib/rake.rb": "require 'rake/file_list'\nFileList = Rake::FileList\n", "lib/tasks/clean.rb": "module Rake\n  class Clean\n    def go\n      FileList.new\n    end\n  end\nend\n"}, fake: map[string]string{"lib/tasks/plain.rb": "module Rake\n  class Plain\n    def go\n      1\n    end\n  end\nend\n"}},
		"ruby built path":                                  {decl: "lib/net/sasl/scram_way.rb", declText: "SCRAM = 1\n", real: map[string]string{"lib/net/sasl.rb": "dir = 'x'\nautoload :ScramWay, \"#{dir}/scram_way\"\n"}, fake: map[string]string{"rakelib/prep.rake": "directory \"lib/net/sasl\"\n", "Rakefile": "task(:x) { cd \"lib/net/sasl\" }\n"}},
		"lua joined with a colon":                          {decl: "ledger.lua", declText: "function Ledger:close_book(x) return x end\n", real: map[string]string{"run.lua": "local a = x:close_book(1)\n"}, fake: map[string]string{"more.lua": "function Other:shut(x) return x end\n"}},
		"ruby class as a roof":                             {decl: "lib/net/mail/codes.rb", declText: "module Net\n  class Mail\n    CODES = 3\n    def self.encode(x)\n      x\n    end\n  end\nend\n", real: map[string]string{"lib/net/mail/take.rb": "module Net\n  class Mail\n    class Take\n      def go\n        CODES\n      end\n    end\n  end\nend\n", "lib/net/mail/call.rb": "module Net\n  class Mail\n    class Call\n      def go\n        Mail.encode(1)\n      end\n    end\n  end\nend\n"}, fake: map[string]string{"lib/net/mail/said.rb": "module Net\n  class Mail\n    # See Net::Mail\n    class Said\n      def go\n        1\n      end\n    end\n  end\nend\n", "lib/net/mail/through.rb": "x = Net::Mail::Plain.new\n", "lib/net/mail.rb": "module Net\n  class Mail\n    def start\n      1\n    end\n  end\nend\n", "lib/net/mail/plain.rb": "module Net\n  class Mail\n    class Plain\n      def go\n        1\n      end\n    end\n  end\nend\n"}},
		"ruby one name twice in a file":                    {decl: "lib/feed/atom.rb", declText: "module Feed\n  module Atom\n    class Channel\n      class Entry\n        def a; 1; end\n      end\n    end\n    class Entry\n      def b; 1; end\n    end\n  end\nend\n", real: map[string]string{"lib/make/entry.rb": "module Feed\n  module Maker\n    module Atom\n      class Entry\n        def go; ::Feed::Atom::Entry.new; end\n      end\n    end\n  end\nend\n"}, fake: map[string]string{"lib/make/plain.rb": "module Feed\n  class Plain\n    def go; 1; end\n  end\nend\n"}},
		"ruby empty module":                                {decl: "lib/shop/parser/plain.rb", declText: "module Shop::Parser::Plain; end\n", real: map[string]string{"lib/shop/csv.rb": "class Shop::Csv\n  include Shop::Parser::Plain\nend\n", "lib/shop/report.rb": "def go(parser)\n  parser < Shop::Parser::Plain\nend\n"}, fake: map[string]string{"lib/shop/i18n.rb": "class Shop::I18n::Plain\n  def a; 1; end\nend\nclass Shop::I18n::Words\n  def b; 1; end\nend\n", "lib/shop/say.rb": "x = Shop::I18n::Plain.new\n"}},
		"ruby module as a value":                           {decl: "lib/shop/words.rb", declText: "module Shop::Words\n  def count; 1; end\nend\n", real: map[string]string{"lib/shop/check.rb": "def go(x)\n  case x\n  when String, Shop::Words then 1\n  end\nend\n"}, fake: map[string]string{"lib/shop/i18n.rb": "class Shop::I18n::Plain\n  def a; 1; end\nend\nclass Shop::I18n::Words\n  def b; 1; end\nend\n", "lib/shop/say.rb": "x = Shop::I18n::Words.new\n"}},
		"ruby folder beside the file":                      {decl: "lib/prof/core.rb", declText: "module Prof\n  class Core\n    def go; 1; end\n  end\nend\n", real: map[string]string{"lib/prof.rb": "require_relative \"prof/core\"\n"}, fake: map[string]string{"bin/prof": "#!/usr/bin/env ruby\nrequire_relative \"../lib/prof\"\n", "prof.conf.jsonc": "{\"folders\": [\"lib/prof\"]}\n"}},
		"ruby module in two files":                         {decl: "lib/shop/words.rb", declText: "module Shop::Words\n  def count; 1; end\nend\n", real: map[string]string{"lib/shop/check.rb": "def go(x)\n  x.is_a?(Shop::Words)\nend\n", "lib/shop/page.rb": "class Page; include Shop::Words; end\n", "lib/shop/both.rb": "class Both\n  include Comparable, Shop::Words\nend\n"}, fake: map[string]string{"lib/shop/more.rb": "module Shop::Words\n  def size; 1; end\nend\n", "lib/shop/i18n.rb": "class Shop::I18n::Words\n  def b; 1; end\nend\n", "lib/shop/say.rb": "x = Shop::I18n::Words.new\n"}},
		"ruby innermost name":                              {decl: "lib/shop/rules.rb", declText: "module Shop::Rules\n  def self.load; 1; end\nend\n", real: map[string]string{"lib/shop/top.rb": "module Shop\n  class Top\n    def go; Rules.load; end\n  end\nend\n"}, fake: map[string]string{"lib/shop/web/rules.rb": "module Shop\n  module Web\n    module Rules\n      def self.norm(x); x; end\n    end\n  end\nend\n", "lib/shop/web/page.rb": "module Shop\n  module Web\n    class Page\n      def go; Rules.norm(1); end\n    end\n  end\nend\n"}},
		"ruby module in two files, by its own name":        {decl: "lib/shop/words.rb", declText: "module Shop::Words\n  def count; 1; end\nend\n", real: map[string]string{"lib/shop/later.rb": "def go(x)\n  Shop::Words::Other.new\n  Shop::Words.size\n  x.is_a?(Shop::Words)\nend\n", "lib/shop/alias.rb": "module Shop::Web\n  Words = Shop::Words # its other name\nend\n", "lib/shop/isa.rb": "module Shop\n  def self.go(x)\n    x.is_a?(Words)\n  end\nend\n", "lib/shop/paren.rb": "module Shop\n  class Paren\n    include(Words)\n  end\nend\n", "lib/shop/line.rb": "module Shop\n  class Line; include Words; end\nend\n", "lib/shop/asks.rb": "x = Shop::Words.instance_methods\n"}, fake: map[string]string{"lib/shop/both.rb": "puts \"Shop::Words has #{Shop::Words.size}\"\n", "lib/shop/asked.rb": "return unless defined?(Shop::Words)\n", "lib/shop/made.rb": "module Shop::Words\n  class << self\n    attr_accessor :kept\n  end\nend\n", "lib/shop/keeps.rb": "x = Shop::Words.kept\n", "lib/shop/more.rb": "module Shop::Words\n  def size; 1; end\nend\n", "lib/shop/other.rb": "class Shop::Words::Other\n  def c; 1; end\nend\n", "lib/shop/said.rb": "puts \"Shop::Words runner.\"\nx = 1 # for Shop::Words\nShop::Words::Other.new\n", "lib/shop/size.rb": "x = Shop::Words.size\n"}},
		"ruby name beside and on the path":                 {decl: "lib/log.rb", declText: "def log_all\n  1\nend\n", real: map[string]string{"lib/app/use.rb": "require \"log\"\n"}, fake: map[string]string{"lib/app/log.rb": "def log_app\n  1\nend\n"}},
		"a package's main folder":                          {decl: "lib/index.js", declText: "module.exports = 1\n", real: map[string]string{"package.json": "{\n  \"main\": \"./lib\"\n}\n"}, fake: map[string]string{"src/index.js": "module.exports = 2\n"}},
		"ruby method made by a line":                       {decl: "lib/shop/made.rb", declText: "module Shop::Words\n  class << self\n    attr_accessor :kept\n  end\nend\n", real: map[string]string{"lib/shop/keeps.rb": "x = Shop::Words.kept\n"}, fake: map[string]string{"lib/shop/words.rb": "module Shop::Words\n  def self.count; 1; end\nend\n", "lib/shop/counts.rb": "x = Shop::Words.count\n"}},
		"ruby method said by its module's name":            {decl: "lib/tool.rb", declText: "module Tool\n  def Tool.version; 1; end\nend\n", real: map[string]string{"bin/show.rb": "puts Tool.version\n"}, fake: map[string]string{"lib/again.rb": "module Tool\n  class << Tool\n    def sum; 1; end\n  end\n  def Tool.third; 1; end\nend\n", "lib/tool/tool.rb": "class Tool::Tool\n  def go; 1; end\nend\n", "bin/inner.rb": "run(Tool::Tool)\n", "lib/more.rb": "module Tool\n  def self.other; 1; end\nend\n", "bin/other.rb": "puts Tool.other\n"}},
		"ruby's own module opened":                         {decl: "lib/name.rb", declText: "module Kernel\n  def make_name; 1; end\nend\n", real: map[string]string{"lib/uses.rb": "x = Kernel.make_name\n"}, fake: map[string]string{"lib/type.rb": "module Kernel\n  def make_type; 1; end\nend\n", "lib/asks.rb": "x = Kernel.instance_method(:is_a?)\n"}},
		"ruby new of a class opened, blank":                {decl: "lib/shop/mark/blank.rb", declText: "module Shop\n  class Mark\n    class Blank\n      def self.new\n        @one\n      end\n    end\n  end\nend\n", real: map[string]string{}, fake: map[string]string{"lib/shop/page.rb": "module Shop\n  class Page\n    def go\n      Shop::Mark.new\n    end\n  end\nend\n", "lib/shop/mark.rb": "module Shop\n  class Mark\n    def initialize\n      @a = 1\n    end\n  end\nend\n"}},
		"ruby new of a class opened, note":                 {decl: "lib/shop/mark/note.rb", declText: "module Shop\n  class Mark\n    # See ::new for the arguments.\n    class Note\n      def go\n        1\n      end\n    end\n  end\nend\n", real: map[string]string{}, fake: map[string]string{"lib/shop/page.rb": "module Shop\n  class Page\n    def go\n      Shop::Mark.new\n    end\n  end\nend\n", "lib/shop/mark.rb": "module Shop\n  class Mark\n    def initialize\n      @a = 1\n    end\n  end\nend\n"}},
		"ruby new of a class opened, line":                 {decl: "lib/shop/mark/line.rb", declText: "module Shop\n  class Mark\n    class Line\n      def go\n        :newline\n      end\n    end\n  end\nend\n", real: map[string]string{}, fake: map[string]string{"lib/shop/page.rb": "module Shop\n  class Page\n    def go\n      Shop::Mark.new\n    end\n  end\nend\n", "lib/shop/mark.rb": "module Shop\n  class Mark\n    def initialize\n      @a = 1\n    end\n  end\nend\n"}},
		"ruby new of a class":                              {decl: "lib/shop/mark.rb", declText: "module Shop\n  class Mark\n    def initialize\n      @a = 1\n    end\n  end\nend\n", real: map[string]string{"lib/shop/page.rb": "module Shop\n  class Page\n    def go\n      Shop::Mark.new\n    end\n  end\nend\n"}},
		"ruby dot at a line's end":                         {decl: "lib/shop/a.rb", declText: "module Shop\n  class A\n    def go\n      {a: 1}\n    end\n  end\nend\n", real: map[string]string{}, fake: map[string]string{"lib/shop.rb": "module Shop\n  def self.load(x)\n    x\n  end\nend\n", "lib/chain.rb": "class Chain\n  def go\n    Shop.\n      load(1)\n  end\nend\n"}},
		"ruby dot at a line's end, its owner":              {decl: "lib/shop.rb", declText: "module Shop::Kit\n  def self.load(x)\n    x\n  end\nend\n", real: map[string]string{"lib/chain.rb": "class Chain\n  def go\n    Shop::Kit.\n      load(1)\n  end\nend\n"}, fake: map[string]string{"lib/more.rb": "module Shop::Kit\n  SIZE = 1\nend\n"}},
		"ruby call on another of its name":                 {decl: "lib/shop/command/more.rb", declText: "module Shop\n  class Command\n    class More\n      attr_accessor :kept\n    end\n  end\nend\n", real: map[string]string{}, fake: map[string]string{"lib/shop/command.rb": "module Shop\n  class Command\n    def self.load_it(x)\n      x\n    end\n  end\nend\n", "lib/shop/statement.rb": "module Shop\n  class Statement\n    class Command\n      attr_accessor :kept\n    end\n  end\nend\n", "lib/shop/ctx.rb": "module Shop\n  class Ctx\n    def go\n      Command.load_it(1)\n      Statement::Command.kept\n    end\n  end\nend\n"}},
		"ruby after a setter, class's own":                 {decl: "lib/unit.rb", declText: "module Unit\n  class << self\n    def run=(v)\n      @run = v\n    end\n\n    def hooks\n      1\n    end\n  end\nend\n", real: map[string]string{"lib/med.rb": "class Med\n  def go\n    Unit.hooks\n  end\nend\n"}, fake: map[string]string{"lib/unit/version.rb": "module Unit\n  VERSION = \"1\"\nend\n"}},
		"ruby after a setter, class's own, the other file": {decl: "lib/unit/version.rb", declText: "module Unit\n  VERSION = \"1\"\nend\n", real: map[string]string{}, fake: map[string]string{"lib/unit.rb": "module Unit\n  class << self\n    def run=(v)\n      @run = v\n    end\n\n    def hooks\n      1\n    end\n  end\nend\n", "lib/med.rb": "class Med\n  def go\n    Unit.hooks\n  end\nend\n"}},
		"ruby after a setter, self":                        {decl: "lib/unit.rb", declText: "module Unit\n  def run=(v)\n    @run = v\n  end\n\n  def self.hooks\n    1\n  end\nend\n", real: map[string]string{"lib/med.rb": "class Med\n  def go\n    Unit.hooks\n  end\nend\n"}, fake: map[string]string{"lib/unit/version.rb": "module Unit\n  VERSION = \"1\"\nend\n"}},
		"ruby after a setter, self, the other file":        {decl: "lib/unit/version.rb", declText: "module Unit\n  VERSION = \"1\"\nend\n", real: map[string]string{}, fake: map[string]string{"lib/unit.rb": "module Unit\n  def run=(v)\n    @run = v\n  end\n\n  def self.hooks\n    1\n  end\nend\n", "lib/med.rb": "class Med\n  def go\n    Unit.hooks\n  end\nend\n"}},
		"ruby one name at two levels, the top":             {decl: "lib/rules.rb", declText: "class Rules\n  def self.load\n    1\n  end\nend\n", real: map[string]string{"lib/shop/web/page.rb": "module Shop\n  module Web\n    class Page\n      def go\n        ::Rules.load\n      end\n    end\n  end\nend\n", "lib/shop/far.rb": "module Shop\n  class Far\n    def go\n      Rules.load\n    end\n  end\nend\n", "lib/shop/both.rb": "module Shop\n  class Both\n    def go\n      Rules.load\n      Web::Rules.norm(2)\n    end\n  end\nend\n", "lib/shop/said.rb": "module Shop\n  class Said\n    def go\n      puts \"see Web::Rules\"\n      Rules.load\n    end\n  end\nend\n"}, fake: map[string]string{"lib/shop/web/rules.rb": "module Shop\n  module Web\n    class Rules\n      def self.norm(x)\n        x\n      end\n    end\n  end\nend\n", "lib/shop/web/near.rb": "module Shop\n  module Web\n    class Near\n      def go\n        Rules.norm(1)\n      end\n    end\n  end\nend\n"}},
		"ruby one name at two levels, the inner":           {decl: "lib/shop/web/rules.rb", declText: "module Shop\n  module Web\n    class Rules\n      def self.norm(x)\n        x\n      end\n    end\n  end\nend\n", real: map[string]string{"lib/shop/web/near.rb": "module Shop\n  module Web\n    class Near\n      def go\n        Rules.norm(1)\n      end\n    end\n  end\nend\n", "lib/shop/both.rb": "module Shop\n  class Both\n    def go\n      Rules.load\n      Web::Rules.norm(2)\n    end\n  end\nend\n"}, fake: map[string]string{"lib/rules.rb": "class Rules\n  def self.load\n    1\n  end\nend\n", "lib/shop/web/page.rb": "module Shop\n  module Web\n    class Page\n      def go\n        ::Rules.load\n      end\n    end\n  end\nend\n", "lib/shop/far.rb": "module Shop\n  class Far\n    def go\n      Rules.load\n    end\n  end\nend\n", "lib/shop/said.rb": "module Shop\n  class Said\n    def go\n      puts \"see Web::Rules\"\n      Rules.load\n    end\n  end\nend\n"}},
		"ruby name given to another":                       {decl: "lib/shop/words.rb", declText: "module Shop\n  module Words\n    def self.count; 1; end\n  end\nend\n", real: map[string]string{}, fake: map[string]string{"lib/shop/words/more.rb": "module Shop\n  module Words\n    SIZE = 1\n  end\nend\n", "lib/shop/own.rb": "module Other\n  Words = 3\nend\n", "lib/tool.rb": "def Words.shout\n  1\nend\n"}},
		"ruby made by a line, said in a comment":           {decl: "lib/more.rb", declText: "module Shop::Kit\n  # see :kept there\n  SIZE = 1\nend\n", real: map[string]string{}, fake: map[string]string{"lib/made.rb": "module Shop::Kit\n  class << self\n    attr_accessor :kept\n  end\nend\n", "lib/use.rb": "x = Shop::Kit.kept\n"}},
		"ruby made by a line, a longer name":               {decl: "lib/more.rb", declText: "module Shop::Kit\n  class << self\n    attr_accessor :kept_long\n  end\n  SIZE = 1\nend\n", real: map[string]string{}, fake: map[string]string{"lib/made.rb": "module Shop::Kit\n  class << self\n    attr_accessor :kept\n  end\nend\n", "lib/use.rb": "x = Shop::Kit.kept\n"}},
		"ruby dot at a line's end, beside a made one":      {decl: "lib/load.rb", declText: "module Shop::Kit\n  def self.load(x)\n    x\n  end\nend\n", real: map[string]string{"lib/chain.rb": "class Chain\n  def go\n    Shop::Kit.\n      load(1)\n  end\nend\n"}, fake: map[string]string{"lib/made.rb": "module Shop::Kit\n  class << self\n    attr_accessor :kept\n  end\nend\n"}},
		"ruby name given in the same place":                {decl: "lib/shop/words.rb", declText: "module Shop\n  module Words\n    def self.count; 1; end\n  end\nend\n", real: map[string]string{}, fake: map[string]string{"lib/shop/words/more.rb": "module Shop\n  module Words\n    SIZE = 1\n  end\nend\n", "lib/shop/own.rb": "module Shop\n  Words = 3\nend\n"}},
		"ruby another of its name as a value":              {decl: "lib/shop/command/size.rb", declText: "module Shop\n  module Command\n    SIZE = 1\n  end\nend\n", fake: map[string]string{"lib/shop/command.rb": "module Shop\n  module Command\n    def self.load_it(x)\n      x\n    end\n  end\nend\n", "lib/shop/statement.rb": "module Shop\n  class Statement\n    class Command\n      def go; 1; end\n    end\n  end\nend\n", "lib/shop/ctx.rb": "module Shop\n  class Ctx\n    def go(x)\n      x.is_a?(Statement::Command)\n      Command.load_it(1)\n    end\n  end\nend\n"}},
		"ruby another of its name as a value, that one":    {decl: "lib/shop/statement.rb", declText: "module Shop\n  class Statement\n    class Command\n      def go; 1; end\n    end\n  end\nend\n", real: map[string]string{"lib/shop/ctx.rb": "module Shop\n  class Ctx\n    def go(x)\n      x.is_a?(Statement::Command)\n      Command.load_it(1)\n    end\n  end\nend\n"}, fake: map[string]string{"lib/shop/command.rb": "module Shop\n  module Command\n    def self.load_it(x)\n      x\n    end\n  end\nend\n", "lib/shop/command/size.rb": "module Shop\n  module Command\n    SIZE = 1\n  end\nend\n"}},
		"python word": {decl: "pw/helpers.py", declText: "def open(path):\n    return path\n\ndef unpack(x):\n    return x\n", real: map[string]string{
			"pw/brings.py": "from helpers import open\nx = open('a')\n",
			"pw/other.py":  "x = unpack(1)\n",
		}, fake: map[string]string{
			"pw/fake.py": "with open('a') as f:\n    pass\n",
		}},
		"ruby word": {decl: "rw/helpers.rb", declText: "def puts(x)\n  x\nend\n", fake: map[string]string{
			"app/e.rb": "puts 'hi'\n",
		}},
		"c header": {decl: "inc/limits.h", declText: "#define TALLY_LEN 16\nenum { tallyMax = 8 };\nint tallyUp(void);\n", real: map[string]string{
			"src/noinc.c": "int f(void) {\n    return tallyUp() + tallyMax;\n}\n",
		}},
		"a page by its address": {decl: "site/about.html", declText: "<p>About</p>\n", real: map[string]string{
			"site/index.html": "<a href=\"/about\">About</a>\n",
		}},
		"a path in another language": {decl: "typeutil/map.go", declText: "package typeutil\n\ntype Map struct{}\n", fake: map[string]string{
			"static/query.js": "var a = b\n/map/.test(a)\nx/map\n",
		}},
		"java file": {decl: "ja/Ledger.java", declText: "class Ledger { }\n", real: map[string]string{
			"jb/Arr.java": "class Arr {\n    Ledger[] all = new Ledger[2];\n}\n",
		}, fake: map[string]string{
			"jb/FakeLam.java": "class FakeLam {\n    void go(java.util.List<String> xs) {\n        xs.forEach(Ledger -> System.out.println(Ledger));\n    }\n}\n",
			"jb/FakeFor.java": "class FakeFor {\n    void go(int[] xs) {\n        for (int Ledger : xs) { System.out.println(Ledger); }\n    }\n}\n",
		}},
		"cs file": {decl: "csa/Ledger.cs", declText: "class Ledger {\n    public static Ledger Open() { return null; }\n}\n", real: map[string]string{
			"csb/Prop.cs": "class Prop {\n    public Ledger Book { get; set; }\n}\n",
		}, fake: map[string]string{
			"csb/FakeEach.cs": "class FakeEach {\n    void Go(int[] xs) {\n        foreach (var Ledger in xs) { System.Console.WriteLine(Ledger); }\n    }\n}\n",
		}},
		"ts more": {decl: "tsa/decl.ts", declText: "export function tallyUp(): number { return 1 }\nexport const tallyMax = 8\n", real: map[string]string{
			"tsa/opt.ts": "function opt({ a = tallyMax }, n = tallyUp) { return a + n }\n",
		}, fake: map[string]string{
			"tsa/fakedes.ts": "function fd(o: any) {\n  const { tallyUp, x: tallyMax } = o\n  return [tallyUp, tallyMax]\n}\n",
		}},
	})
}

// What stands between const and the name is not what a file declares.
func TestTheWordAfterConstIsNotAlwaysTheName(t *testing.T) {
	for _, tc := range []struct{ file, text, want string }{
		{"a.kt", "const val LIMIT = 8\n", "LIMIT"},
		{"a.dart", "const double rate = 1.5;\nconst size = 3;\n", "rate size"},
		{"a.ts", "export const enum Kind { Open }\nexport const total: number = 3\n", "Kind total"},
		{"a.rs", "pub const fn total() -> i32 { 1 }\npub const LIMIT: i32 = 8;\n", "total LIMIT"},
		{"a.go", "const limit int = 8\nvar total int\n", "limit total"},
		{"a.py", "LIMIT = 8\nrate: float = 1.5\n    inner = 3\nif rate == 2:\n", "LIMIT rate"},
		{"a.c", "const int limit = 8;\n", ""},
	} {
		var got []string
		for _, at := range declaredNames(tc.file, tc.text) {
			got = append(got, tc.text[at[0]:at[1]])
		}
		if strings.Join(got, " ") != tc.want {
			t.Errorf("%s: %q, want %q", tc.file, got, tc.want)
		}
	}
	o := readOutline(context.Background(), "a.cs", []byte("class Account {\n    public static Account Load() { return null; }\n}\n"))
	places := 0
	for _, d := range o.Declares {
		if d.Name == "Account" {
			places++
		}
	}
	if places != 1 {
		t.Errorf("one class, declared in %d places: %v", places, o.Declares)
	}
}

// The map is led by what the project uses, not by a file that has a name the
// language or another folder has too.
func TestTheMapCountsRealUsersInGo(t *testing.T) {
	files := map[string]string{
		"go.mod":          "module example.com/a\n\ngo 1.25\n",
		"core/core.go":    "package core\n\ntype Ledger struct{}\n",
		"x/testdata/b.go": "package b\n\nfunc append(a []int, b int) []int { return a }\n\nfunc helper() {}\n",
		"one/one.go":      "package one\n\nimport \"example.com/a/core\"\n\nfunc One(xs []int) { _ = append(xs, 1); helper(); _ = core.Ledger{} }\n",
	}
	p := standInProject(t, "", files)
	got, err := p.projectMap(context.Background(), []byte(`{}`))
	if err != nil || !strings.HasPrefix(got.Content, "core/core.go: 1 files use its names") || strings.Contains(got.Content, "b.go: ") && strings.Contains(got.Content, "b.go: 1 files") {
		t.Errorf("%v\n%s", err, got.Content)
	}
}

// On Windows a file's address has three slashes before its drive.
func TestAFilesAddressIsWhole(t *testing.T) {
	for path, want := range map[string]string{"C:/Users/me/a b.ts": "file:///C:/Users/me/a%20b.ts", "/home/me/a.ts": "file:///home/me/a.ts"} {
		if got := fileURI(path); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
}

// A file that only passes names on does not make the whole project a user, and
// a link out of the project is said, never followed.
func TestWhatIsFurtherAndWhatLeadsOut(t *testing.T) {
	p := standInProject(t, "", map[string]string{
		"pkg/utils/__init__.py": "from .union import UnionFind\n\ndef other():\n    return 1\n",
		"pkg/utils/union.py":    "class UnionFind:\n    pass\n",
		"pkg/mst.py":            "from pkg.utils import UnionFind\n",
		"pkg/run.py":            "from pkg.mst import go\n",
		"pkg/apart.py":          "from pkg.utils import other\n",
	})
	all := func(string) bool { return false }
	got, err := p.UsedBy(context.Background(), []string{"pkg/utils/union.py"}, all)
	if err != nil || !slices.Contains(got.Further, "pkg/run.py") || slices.Contains(got.Further, "pkg/apart.py") {
		t.Errorf("%v further %v", err, got.Further)
	}
	around := standInProject(t, "", map[string]string{"a.py": "import b\n", "b.py": "import a\n"})
	if got, err := around.UsedBy(context.Background(), []string{"a.py"}, all); err != nil || !slices.Equal(got.Direct, []string{"b.py"}) || len(got.Further) != 0 {
		t.Errorf("a file is no user of itself: %v %v %v", err, got.Direct, got.Further)
	}
	outside := filepath.Join(t.TempDir(), "away.py")
	if err := os.WriteFile(outside, []byte("hidden_name = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(p.Root, "pkg", "away.py")); err != nil {
		t.Skip("no links here: ", err)
	}
	got, err = p.UsedBy(context.Background(), []string{"pkg/utils/union.py"}, all)
	if err != nil || !slices.Contains(got.Gaps, linksOut(1)) {
		t.Errorf("%v gaps %v", err, got.Gaps)
	}
	said, err := p.projectMap(context.Background(), []byte(`{"filter":"hidden_name"}`))
	if err != nil || !strings.Contains(said.Content, linksOut(1)) || strings.Contains(said.Content, "hidden_name = 1") {
		t.Errorf("%v %s", err, said.Content)
	}
}

// A project too large for one wait is read on behind the work, so asked again
// the answer is whole. The words of a text are those the pattern finds.
func TestWhatHadNoTimeIsReadBehindTheWork(t *testing.T) {
	root := t.TempDir()
	p := &Project{Root: root, StateDir: t.TempDir()}
	var names []string
	for i := range 40 {
		name := fmt.Sprintf("f%02d.go", i)
		names = append(names, name)
		if err := os.WriteFile(filepath.Join(root, name), []byte(fmt.Sprintf("package a\n\nfunc Shared%d() {}\n", i)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	late, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	if _, err := p.structure(late, names); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("there was time: %v", err)
	}
	for end := time.Now().Add(30 * time.Second); p.outlines.trees.Load(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("still reading")
		}
	}
	p.outlines.mu.Lock()
	defer p.outlines.mu.Unlock()
	if len(p.outlines.of) != len(names) {
		t.Fatalf("read behind: %d of %d", len(p.outlines.of), len(names))
	}
	for _, text := range []string{"", "a", "3abc _x9 9 é_ñb-c", "x\ny", "end_"} {
		if got, want := wordsIn(text), wordMark.FindAllString(text, -1); !slices.Equal(got, want) {
			t.Errorf("%q: %q, not %q", text, got, want)
		}
	}
}

// A file known in its state is not read again, a changed one is, and a large
// project is read before it is asked for.
func TestAKnownFileIsNotReadAgain(t *testing.T) {
	defer func(was int) { largeProject = was }(largeProject)
	largeProject = 3
	root := t.TempDir()
	put := func(name, text string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 6 {
		put(fmt.Sprintf("f%d.go", i), fmt.Sprintf("package a\n\nfunc F%d() {}\n", i))
	}
	p, err := NewProject(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	held := func() int {
		p.outlines.mu.Lock()
		defer p.outlines.mu.Unlock()
		return len(p.outlines.of)
	}
	p.ReadAhead()
	for until := time.Now().Add(20 * time.Second); (held() < 6 || p.outlines.trees.Load()) && time.Now().Before(until); time.Sleep(10 * time.Millisecond) {
	}
	if held() != 6 {
		t.Fatalf("%d of 6 files were read ahead", held())
	}
	// A mark in what is kept shows whether the file is read.
	p.outlines.of["f1.go"].Declares[0].Text = "kept"
	p.outlines.of["f2.go"].Declares[0].Text = "kept"
	put("f2.go", "package a\n\nfunc Changed() {}\n")
	got := use(t, p, "project_map", map[string]any{"filter": ""})
	if strings.Count(got, "kept") != 1 || !strings.Contains(got, "func Changed()") || !strings.Contains(got, "func F5()") {
		t.Fatalf("%s", got)
	}
}
