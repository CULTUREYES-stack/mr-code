package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Every library built into a release (for any of its systems) has its license
// in THIRD_PARTY_NOTICES.txt, taken from the library's own license files.
// MRCODE_WRITE_NOTICES=1 rewrites the file from the libraries.
func TestThirdPartyNoticesCoverEveryDependency(t *testing.T) {
	modules := map[string]bool{}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		cmd := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{with .Module}}{{.Path}}{{end}}{{end}}", "../../...")
		cmd.Env = append(os.Environ(), "GOOS="+goos)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list for %s: %v", goos, err)
		}
		for _, path := range strings.Fields(string(out)) {
			if !strings.HasPrefix(path, "github.com/CULTUREYES-stack/") {
				modules[path] = true
			}
		}
	}
	names := make([]string, 0, len(modules))
	for path := range modules {
		names = append(names, path)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("License notices for dependencies included in Mr. Code binaries.\n")
	for _, path := range names {
		out, err := exec.Command("go", "list", "-m", "-json", path).Output()
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		var module struct{ Dir string }
		if err := json.Unmarshal(out, &module); err != nil || module.Dir == "" {
			t.Fatalf("%s has no local copy; run go mod download", path)
		}
		entries, _ := os.ReadDir(module.Dir)
		found := false
		for _, entry := range entries {
			upper := strings.ToUpper(entry.Name())
			if entry.IsDir() || !(strings.HasPrefix(upper, "LICENSE") || strings.HasPrefix(upper, "LICENCE") || strings.HasPrefix(upper, "COPYING") || strings.HasPrefix(upper, "NOTICE") || strings.HasPrefix(upper, "THIRD_PARTY_NOTICES")) {
				continue
			}
			text, err := os.ReadFile(filepath.Join(module.Dir, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			b.WriteString("\n" + strings.Repeat("=", 72) + "\n\n" + path + " — " + entry.Name() + "\n\n" + strings.TrimSpace(string(text)) + "\n")
			found = true
		}
		if holder, ok := mitWithoutFile[path]; ok && !found {
			b.WriteString("\n" + strings.Repeat("=", 72) + "\n\n" + path + " — MIT (stated in its README; it ships no license file)\n\n" + strings.Replace(mitText, "HOLDER", holder, 1) + "\n")
			found = true
		}
		if !found {
			t.Errorf("%s has no license file", path)
		}
	}
	b.WriteString("\n" + strings.Repeat("=", 72) + "\n\n" + meaningModel + " — MIT (stated in its model card)\n\n" + strings.Replace(mitText, "HOLDER", "2024 Thomas van Dongen", 1) + "\n")
	names = append(names, meaningModel)
	file := filepath.Join("..", "..", "THIRD_PARTY_NOTICES.txt")
	current, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// The fonts are no library: their notices stand last and stay as they are.
	fonts := strings.Index(string(current), pageFonts[0])
	for _, font := range pageFonts {
		if !strings.Contains(string(current), font) {
			t.Fatalf("%s has no notice", font)
		}
	}
	if strings.Contains(b.String(), "OR COPYRIGHT 2") {
		t.Error("a holder stands inside the text of a license")
	}
	if os.Getenv("MRCODE_WRITE_NOTICES") == "1" {
		b.WriteString("\n" + strings.Repeat("=", 72) + "\n\n" + string(current[fonts:]))
		if err := os.WriteFile(file, []byte(b.String()), 0644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b.WriteString("\n" + strings.Repeat("=", 72) + "\n\n" + string(current[fonts:]))
	if strings.ReplaceAll(b.String(), "\r\n", "\n") != strings.ReplaceAll(string(current), "\r\n", "\n") {
		t.Error("the notices differ from the licenses of what is built in; run MRCODE_WRITE_NOTICES=1 go test ./cmd/mrcode -run ThirdPartyNotices")
	}
	for _, path := range names {
		if !strings.Contains(string(current), "\n"+path+" — ") {
			t.Errorf("%s is built in but has no notice; run MRCODE_WRITE_NOTICES=1 go test ./cmd/mrcode -run ThirdPartyNotices", path)
		}
	}
}

var pageFonts = []string{"Instrument Sans (font in the phone remote page) — ", "Geist Mono (font in the phone remote page) — "}

// meaningModel is internal/tools/meaning.bin.
const meaningModel = "huggingface.co/minishlab/potion-code-16M-v2"

// A release leaves out the grammars whose licenses bind what is built with
// them, and so does every build that is checked.
func TestEveryBuildLeavesOutCopyleft(t *testing.T) {
	for _, file := range []string{".goreleaser.yaml", ".github/workflows/ci.yml", "Makefile", "CONTRIBUTING.md"} {
		if text, err := os.ReadFile(filepath.Join("..", "..", file)); err != nil || !strings.Contains(string(text), "gotreesitter_no_copyleft") {
			t.Errorf("%s builds without the tag: %v", file, err)
		}
	}
}

// Libraries that state MIT in their README but ship no license file, with the
// holder the README names.
var mitWithoutFile = map[string]string{
	"github.com/mattn/go-localereader": "Yasuhiro Matsumoto",
}

const mitText = `MIT License

Copyright (c) HOLDER

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.`
