package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/CULTUREYES-stack/mr-code/internal/tools"
)

func reachProject(t *testing.T) *model {
	m, root := workerModel(t, "")
	for name, text := range map[string]string{
		"src/colors.js": "export function red() { return 1 }\n",
		"src/page.js":   "import { red } from './colors.js'\nexport function show() { return red() }\n",
		"src/app.js":    "import { show } from './page.js'\nexport function start() { return show() }\n",
	} {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(full), 0700), os.WriteFile(full, []byte(text), 0600)); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func reachOf(t *testing.T, m *model, file string) string {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"files": []string{file}, "unknown": []string{}, "can_undo": true, "undo": "git"})
	got, err := m.judgeChangeTool().Call(context.Background(), raw)
	if err != nil || got.IsError {
		t.Fatalf("%v %s", err, got.Content)
	}
	return got.Content
}

// A change to a shared helper names who uses it and who uses those before any
// study or design, with no language server too, and then it says so.
func TestAChangeNamesWhoItReachesBeforeTheDesign(t *testing.T) {
	m := reachProject(t)
	t.Setenv("PATH", t.TempDir())
	got := reachOf(t, m, "src/colors.js")
	for _, want := range []string{"1 file names what changes, or its folder: src/page.js, and 1 more through them: src/app.js.",
		"are found by name, in the syntax tree and the text: typescript-language-server is not installed.",
		"Who it reaches:\n- src/page.js:2 show uses red (syntax tree, by name)\n- src/app.js:2 start uses show (syntax tree, by name)"} {
		if !strings.Contains(got, want) {
			t.Fatalf("lacks %q:\n%s", want, got)
		}
	}
	if card := m.beginText("size"); !strings.Contains(card, "src/app.js") || !strings.Contains(card, "are found by name, in the syntax tree") {
		t.Fatalf("the card does not say it: %s", card)
	}
	// Nobody found is never said as nobody.
	if got := reachOf(t, m, "src/app.js"); !strings.Contains(got, "not proof") || !strings.Contains(got, "What changes uses: src/page.js.") {
		t.Fatal(got)
	}
}

// languageServerScript answers as typescript-language-server for this project.
const languageServerScript = `#!/usr/bin/env python3
import sys, json, re, glob, os
def send(id, result):
    body = json.dumps({"jsonrpc": "2.0", "id": id, "result": result})
    sys.stdout.write("Content-Length: %d\r\n\r\n%s" % (len(body), body)); sys.stdout.flush()
def at(line, a, b): return {"start": {"line": line, "character": a}, "end": {"line": line, "character": b}}
def path(uri): return uri[len("file://"):]
while True:
    size = 0
    while True:
        line = sys.stdin.buffer.readline()
        if not line: sys.exit()
        if not line.strip(): break
        if line.startswith(b"Content-Length:"): size = int(line.split(b":")[1])
    msg = json.loads(sys.stdin.buffer.read(size))
    if "id" not in msg: continue
    p = msg.get("params") or {}
    if msg["method"] == "textDocument/documentSymbol":
        found = [(i, l, re.search(r"function (\w+)", l)) for i, l in enumerate(open(path(p["textDocument"]["uri"])))]
        send(msg["id"], [{"name": m[1], "kind": 12, "range": at(i, 0, len(l)), "selectionRange": at(i, m.start(1), m.end(1))} for i, l, m in found if m])
    elif msg["method"] == "textDocument/references":
        line = open(path(p["textDocument"]["uri"])).readlines()[p["position"]["line"]]
        name = re.match(r"\w+", line[p["position"]["character"]:])[0]
        send(msg["id"], [{"uri": "file://" + os.path.abspath(f), "range": at(i, 0, 1)} for f in sorted(glob.glob("**/*.js", recursive=True)) for i, l in enumerate(open(f)) if re.search(r"\b" + name + r"\b", l) and "function " + name not in l])
    else: send(msg["id"], {"capabilities": {}})
`

// An installed language server's callers inform the study and its card, and
// the model that studies can follow a name with code_navigation itself.
func TestAnInstalledLanguageServerInformsTheStudy(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil || runtime.GOOS == "windows" {
		t.Skip("no python3 to stand in for a language server")
	}
	m := reachProject(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "typescript-language-server"), []byte(languageServerScript), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	m.project.Trusted = func() bool { return true }
	got := reachOf(t, m, "src/colors.js")
	for _, want := range []string{"src/page.js:2 show uses red (language server)", "src/app.js:2 start uses show (language server)"} {
		if !strings.Contains(got, want) {
			t.Fatalf("lacks %q:\n%s", want, got)
		}
	}
	if card := m.beginText("size"); !strings.Contains(card, "Seen in the code by its language server: src/page.js:2 show uses red, src/app.js:2 start uses show.") {
		t.Fatalf("the card does not say it: %s", card)
	}
	there := false
	for _, tool := range m.project.Tools() {
		there = there || tool.Spec().Name == "code_navigation"
	}
	if !there || !readTools["code_navigation"] {
		t.Fatal("the study cannot follow a name itself")
	}
}

// A user only the server sees, found once it had read the project, opens a
// study that rested on nobody using the change; it never does the opposite.
func TestAUserFoundLaterReopensTheStudy(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil || runtime.GOOS == "windows" {
		t.Skip("no python3 to stand in for a language server")
	}
	m := reachProject(t)
	m.project.Trusted = func() bool { return true }
	if err := os.WriteFile(filepath.Join(m.root, "late.js"), []byte("function late() { return start() }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	yes := true
	said, path := saidOfChange{Unknown: answers{}, CanUndo: &yes, Undo: "git"}, os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	before := m.judgeChange(context.Background(), []string{"src/app.js"}, said)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "typescript-language-server"), []byte(languageServerScript), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
	after := m.judgeChange(context.Background(), []string{"src/app.js"}, said)
	if before.Size != smallChange || after.Size != largeChange || contradicted(before, after) == "" || contradicted(after, before) != "" {
		t.Fatalf("before %s %v, after %s %v", before.Size, before.Uses, after.Size, after.Uses)
	}
}

// Every file that uses a change is named before more places in one of them.
func TestEveryFileComesBeforeMorePlaces(t *testing.T) {
	var found tools.Uses
	for i := range 60 {
		found.Callers = append(found.Callers, tools.Caller{File: "busy.go", Line: i + 1, In: "go", Uses: "x", Read: true})
	}
	for i := range 20 {
		found.Direct = append(found.Direct, fmt.Sprintf("other%d.go", i))
	}
	got := reachText(found)
	if !strings.Contains(got, "and 57 more places in it") || strings.Count(got, "busy.go:") != placesShown {
		t.Error(got)
	}
	for _, f := range found.Direct {
		if !strings.Contains(got, f+" (by name)") {
			t.Errorf("%s is left out", f)
		}
	}
}
