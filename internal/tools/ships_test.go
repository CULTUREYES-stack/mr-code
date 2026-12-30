package tools

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const ledger = "acct-ledger-prod-\"usw2\"-made-up"

func shippingProject(t *testing.T) (*Project, func(rel string, data []byte)) {
	t.Helper()
	p, err := NewProject(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	put := func(rel string, data []byte) {
		full := filepath.Join(p.Root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("src/server/secret.ts", []byte("export const key = '"+ledger+"';\nconst kind = \"application/json\";\n"))
	put("src/client/api.ts", []byte("fetch(u, {kind: \"application/json\"})\n"))
	return p, put
}

// Private text is found in whatever form it ships, and what is open anyway is
// not called a leak.
func TestPrivateTextIsFoundInWhatShips(t *testing.T) {
	inMap, _ := json.Marshal(map[string]any{"sourcesContent": []string{"const key = '" + ledger + "'"}})
	var zipped, gzipped, tarred bytes.Buffer
	z := zip.NewWriter(&zipped)
	w, _ := z.Create("app/main.js")
	_, _ = w.Write([]byte("x='" + ledger + "'"))
	_ = z.Close()
	tw := tar.NewWriter(&tarred)
	_ = tw.WriteHeader(&tar.Header{Name: "main.js", Mode: 0o600, Size: int64(len(ledger)), Format: tar.FormatUSTAR})
	_, _ = tw.Write([]byte(ledger))
	_ = tw.Close()
	g := gzip.NewWriter(&gzipped)
	_, _ = g.Write(tarred.Bytes())
	_ = g.Close()
	for name, c := range map[string]struct {
		data []byte
		want string
	}{
		"plain":             {[]byte("var a='" + ledger + "';"), "the text of src/server/secret.ts"},
		"source map":        {inMap, "the text of src/server/secret.ts"},
		"inline map":        {[]byte("//# sourceMappingURL=data:application/json;base64," + base64.StdEncoding.EncodeToString(inMap)), "the text of src/server/secret.ts"},
		"zip":               {zipped.Bytes(), "the text of src/server/secret.ts"},
		"tar.gz":            {gzipped.Bytes(), "the text of src/server/secret.ts"},
		"its name":          {[]byte(`{"sources":["../src/server/secret.ts"]}`), "the name of src/server/secret.ts"},
		"nothing private":   {[]byte("console.log('hello')"), ""},
		"open text as well": {[]byte(`h("application/json")`), ""},
	} {
		t.Run(name, func(t *testing.T) {
			p, put := shippingProject(t)
			put("dist/app.bin", c.data)
			private := p.PrivateFiles([]string{"src/server"})
			leaks, _, err := p.Leaks(context.Background(), p.Root, []string{"dist"}, private, nil, nil)
			got := strings.Join(leaks, "; ")
			if err != nil {
				t.Fatal(err)
			}
			if c.want == "" && got != "" || !strings.Contains(got, c.want) {
				t.Fatalf("found %q, want %q", got, c.want)
			}
			if strings.Contains(got, "ledger") {
				t.Errorf("the report repeats the private text: %s", got)
			}
		})
	}
}

// The plan and its record name what is private, so that a check can look for
// it. That does not make it public.
func TestThePlansOwnRecordMakesNothingPublic(t *testing.T) {
	p, put := shippingProject(t)
	put("MRCODE.md", []byte("check: ! grep -q '"+ledger+"' dist/app.js\n"))
	put("dist/app.js", []byte("var a='"+ledger+"';"))
	if got, _, _ := p.Leaks(context.Background(), p.Root, []string{"dist"}, []string{"src/server/secret.ts"}, nil, nil); len(got) != 1 {
		t.Errorf("found %q", got)
	}
}

// A private test quotes the words a page shows. Those are no leak; the test
// itself in a release is, as it stands or packed down to its strings.
func TestAPrivateTestSharesWordsWithThePage(t *testing.T) {
	var test, packed strings.Builder
	for _, word := range []string{"one", "two", "three", "four", "five", "six", "seven"} {
		test.WriteString("    self.assertIn('expected words number " + word + "', self.page)\n")
		packed.WriteString("e('expected words number " + word + "');")
	}
	for name, c := range map[string]struct {
		shipped string
		leaks   bool
	}{
		"two of its words are on the page": {"<p>expected words number one</p><p>expected words number two</p>", false},
		"the test is in it":                {"x\n" + test.String(), true},
		"the test is packed into it":       {packed.String(), true},
	} {
		t.Run(name, func(t *testing.T) {
			p, put := shippingProject(t)
			put("tools/test_build.py", []byte(test.String()))
			put("dist/index.html", []byte(c.shipped))
			isTest := func(rel string) bool { return strings.HasPrefix(filepath.Base(rel), "test_") }
			got, _, _ := p.Leaks(context.Background(), p.Root, []string{"dist"}, []string{"tools/test_build.py"}, nil, isTest)
			if (len(got) > 0) != c.leaks {
				t.Errorf("found %q", got)
			}
		})
	}
}

// A private list that names public files does not make their names secret.
func TestAPrivateListNamesPublicFiles(t *testing.T) {
	p, put := shippingProject(t)
	put("policy.json", []byte("{\n  \"public\": [\n    \"src/client/api.ts\",\n    \"src/client/gone-and-secret.ts\"\n  ]\n}\n"))
	for shipped, leaks := range map[string]bool{
		"{\n    \"src/client/api.ts\",\n}":      false,
		"x = \"src/client/gone-and-secret.ts\"": true,
	} {
		put("dist/list.json", []byte(shipped))
		if got, _, err := p.Leaks(context.Background(), p.Root, []string{"dist"}, []string{"policy.json"}, nil, nil); err != nil || (len(got) > 0) != leaks {
			t.Errorf("%s: found %q %v", shipped, got, err)
		}
	}
}

// A copy has the project's files, links to what a build only reads, and
// neither the history nor the old build; a private file is not copied.
func TestACopyOfTheProject(t *testing.T) {
	p, put := shippingProject(t)
	put("dist/old.js", []byte("old"))
	put("node_modules/lib/index.js", []byte("lib"))
	put(".env", []byte("API_KEY=made-up-value-1\n"))
	put(".git/HEAD", []byte("ref: refs/heads/main\n"))
	dir, done, err := p.Copy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "src/client/api.ts")); err != nil || len(data) == 0 {
		t.Errorf("a file is missing: %v", err)
	}
	for _, gone := range []string{"dist", ".git"} {
		if _, err := os.Lstat(filepath.Join(dir, gone)); err == nil {
			t.Errorf("%s was copied", gone)
		}
	}
	for _, link := range []string{"node_modules", ".env"} {
		if info, err := os.Lstat(filepath.Join(dir, link)); err == nil && info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s was copied, not linked", link)
		}
	}
	done()
	if _, err := os.Stat(filepath.Join(p.Root, "node_modules/lib/index.js")); err != nil {
		t.Errorf("removing the copy reached the project: %v", err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("the copy was left behind")
	}
}

// Where links are refused, as on Windows, the copy still has what the build
// reads, and removing it leaves the project whole.
func TestACopyWhereLinksAreRefused(t *testing.T) {
	was := symlink
	symlink = func(string, string) error { return errors.New("a privilege is missing") }
	defer func() { symlink = was }()
	p, put := shippingProject(t)
	put("node_modules/lib/index.js", []byte("lib"))
	put(".env", []byte("API_KEY=made-up-value-1\n"))
	// A package that is a link itself, as pnpm makes them.
	put("node_modules/.pnpm/dep/index.js", []byte("dep"))
	from, link := filepath.Join(p.Root, "node_modules", ".pnpm", "dep"), filepath.Join(p.Root, "node_modules", "dep")
	if err := os.Symlink(from, link); err != nil {
		if err := junction(from, link); err != nil {
			t.Fatal(err)
		}
	}
	dir, done, err := p.Copy(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, need := range []string{"node_modules/lib/index.js", "node_modules/dep/index.js", ".env"} {
		if data, err := os.ReadFile(filepath.Join(dir, need)); err != nil || len(data) == 0 {
			t.Errorf("%s is missing: %v", need, err)
		}
	}
	done()
	for _, need := range []string{"node_modules/lib/index.js", ".env"} {
		if data, err := os.ReadFile(filepath.Join(p.Root, need)); err != nil || len(data) == 0 {
			t.Errorf("removing the copy reached %s: %v", need, err)
		}
	}
}

// What could not be looked into is named, and a stopped look is no clean answer.
func TestALookThatSawNotEverythingSaysSo(t *testing.T) {
	p, put := shippingProject(t)
	put("dist/app.js", []byte("hello"))
	put("dist/big.bin", nil)
	put("dist/broken.zip", []byte("PK\x03\x04 cut short"))
	if err := os.Truncate(filepath.Join(p.Root, "dist/big.bin"), shippedFileMax+1); err != nil {
		t.Fatal(err)
	}
	if _, unseen, err := p.Leaks(t.Context(), p.Root, []string{"dist"}, []string{"src/server/secret.ts"}, nil, nil); err != nil || strings.Join(unseen, " ") != "dist/big.bin dist/broken.zip" {
		t.Errorf("not looked into: %q %v", unseen, err)
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	if _, _, err := p.Leaks(stopped, p.Root, []string{"dist"}, []string{"src/server/secret.ts"}, nil, nil); err == nil {
		t.Error("a stopped look came back clean")
	}
}
