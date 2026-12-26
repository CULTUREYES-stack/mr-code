package tools

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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
