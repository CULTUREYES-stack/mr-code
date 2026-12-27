package tools

import (
	"context"
	"encoding/json"
	"fmt"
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
