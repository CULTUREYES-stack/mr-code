package tools

import (
	"context"
	"encoding/json"
	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func lookProject(t *testing.T) (*Project, *[]string) {
	t.Helper()
	var asked []string
	p, err := NewProject(t.TempDir(), func(_ context.Context, action, detail string) (bool, error) {
		asked = append(asked, action+"\n"+detail)
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	p.KeepPicture = func(data []byte, name string) (string, error) {
		file := filepath.Join(t.TempDir(), name)
		return file, os.WriteFile(file, data, 0o600)
	}
	return p, &asked
}

const lookPage = `<!doctype html><title>Notes</title><body>
<input placeholder="Your name"><button onclick="hi()">Say hello</button><p id=out>Nobody yet</p>
<div style="height:3000px"></div><p>The very end</p>
<script>function hi(){ alert('Sure?'); out.textContent='Hello '+document.querySelector('input').value; console.error('the mic is missing') }
fetch('/.env').then(r=>r.text().then(x=>{document.body.append(r.ok?'LEAK '+x:'kept private')}))</script>`

// The app is opened and used like a person would, and the picture, the words
// and the page's own errors come back. A private file never reaches the page.
func TestTheAppIsOpenedUsedAndSeen(t *testing.T) {
	if findBrowser() == "" {
		t.Skip("no browser on this computer")
	}
	// Its own temp folder: another window's browser keeps one in the shared one.
	t.Setenv("TMPDIR", t.TempDir())
	p, asked := lookProject(t)
	_ = os.WriteFile(filepath.Join(p.Root, "index.html"), []byte(lookPage), 0o600)
	_ = os.WriteFile(filepath.Join(p.Root, ".env"), []byte("KEY=abc"), 0o600)
	result, err := p.look(t.Context(), json.RawMessage(`{"address":"index.html","size":"phone","steps":[{"do":"type","on":"your name","text":"Salma"},{"do":"click","on":"Say hello"},{"do":"scroll","on":"The very end"}]}`))
	if err != nil || result.IsError {
		t.Fatalf("%v %s", err, result.Content)
	}
	for _, want := range []string{"Hello Salma", "Steps done: 3 of 3", "the mic is missing", "Sure?", "kept private"} {
		if !strings.Contains(result.Content, want) {
			t.Errorf("missing %q in\n%s", want, result.Content)
		}
	}
	if strings.Contains(result.Content, "LEAK") || len(result.Images) != 1 || len(*asked) != 1 || !strings.Contains((*asked)[0], OwnPages+" · index.html") || !strings.Contains((*asked)[0], "Salma") {
		t.Fatalf("%v %q", result.Images, *asked)
	}
	if picture, err := os.ReadFile(result.Images[0]); err != nil || http.DetectContentType(picture) != "image/png" {
		t.Fatal("no picture", err)
	}
	// A step that cannot be done says so, and still shows the screen.
	result, err = p.look(t.Context(), json.RawMessage(`{"address":"index.html","steps":[{"do":"click","on":"Delete everything"}]}`))
	if err != nil || !result.IsError || len(result.Images) != 1 || !strings.Contains(result.Content, "Stopped at step 1") {
		t.Fatalf("%v %+v", err, result)
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "mrcode-look-*")); len(left) != 0 {
		t.Errorf("the browser's folder was left behind: %v", left)
	}
}

// The app's own command is started for the look, with its own approval, and
// stopped after it.
func TestTheAppIsStartedForTheLookAndStopped(t *testing.T) {
	needsPython(t)
	if findBrowser() == "" {
		t.Skip("needs a browser")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	listener.Close()
	p, asked := lookProject(t)
	_ = os.WriteFile(filepath.Join(p.Root, "index.html"), []byte("<h1>It is up</h1>"), 0o600)
	address := "http://127.0.0.1:" + port + "/"
	arguments, _ := json.Marshal(map[string]any{"address": address, "start": "echo hi > made.txt; python3 -m http.server --bind 127.0.0.1 " + port})
	result, err := p.look(t.Context(), arguments)
	if err != nil || result.IsError || !strings.Contains(result.Content, "It is up") || !strings.Contains(result.Content, "made.txt") {
		t.Fatalf("%v %s", err, result.Content)
	}
	if len(*asked) != 2 || !strings.Contains((*asked)[1], "Network: open") {
		t.Fatalf("%q", *asked)
	}
	if answers(t.Context(), address) {
		t.Fatal("the app was left running")
	}
	dead, _ := json.Marshal(map[string]any{"address": address, "start": "echo 'port is missing'; exit 3"})
	result, err = p.look(t.Context(), dead)
	if err != nil || !result.IsError || !strings.Contains(result.Content, "port is missing") {
		t.Fatalf("%v %s", err, result.Content)
	}
}

// Nothing outside this computer opens, and a no is a no.
func TestTheLookStaysOnThisComputer(t *testing.T) {
	if findBrowser() == "" {
		t.Skip("no browser on this computer")
	}
	p, asked := lookProject(t)
	_ = os.WriteFile(filepath.Join(p.Root, ".env"), []byte("KEY=abc"), 0o600)
	for _, address := range []string{"https://example.com", "http://localhost.example.com", "http://192.168.1.1", "file:///etc/hosts", "/etc/hosts", "../x.html", ".env", "http://u:p@localhost:1"} {
		arguments, _ := json.Marshal(map[string]string{"address": address})
		if result, err := p.look(t.Context(), arguments); err != nil || !result.IsError {
			t.Errorf("%s opened: %v %s", address, err, result.Content)
		}
	}
	if len(*asked) != 0 {
		t.Errorf("asked for what can never open: %q", *asked)
	}
}

// The finished work opens for the owner once it was seen, never a file the
// system would run, and never an app that stops after the look.
func TestTheOwnerIsShownTheFinishedWork(t *testing.T) {
	if findBrowser() == "" {
		t.Skip("no browser here")
	}
	p, _ := lookProject(t)
	var shown []string
	p.ShowOwner = func(page string) { shown = append(shown, page) }
	for _, name := range []string{"index.html", "run.command"} {
		if err := os.WriteFile(filepath.Join(p.Root, name), []byte("<p>Hello"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	look := func(args string) agent.ToolResult {
		t.Helper()
		result, err := p.look(t.Context(), json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	for _, refused := range []string{`{"address":"run.command","show":true}`, `{"address":"localhost:1","start":"sleep 1","show":true}`} {
		if got := look(refused); !got.IsError || len(shown) != 0 {
			t.Fatalf("%s: %s %q", refused, got.Content, shown)
		}
	}
	look(`{"address":"index.html"}`)
	if len(shown) != 0 {
		t.Fatalf("a look alone opened %q", shown)
	}
	got := look(`{"address":"index.html","show":true}`)
	if p.hidden() {
		if len(shown) != 0 || !strings.Contains(got.Content, "Give them the address") {
			t.Fatal(got.Content)
		}
	} else if len(shown) != 1 || !strings.HasSuffix(shown[0], "index.html") {
		t.Fatalf("%q %s", shown, got.Content)
	}
	if p.hidden() {
		return
	}
	// Their own browser has its own answer, and a no keeps it shut.
	var action string
	p.ApproveCommand = func(_ context.Context, asked, _ string) (bool, error) { action = asked; return false, nil }
	if got := look(`{"address":"index.html","show":true}`); action != OwnerBrowserAction || !got.IsError || len(shown) != 1 {
		t.Fatalf("%q %q %s", action, shown, got.Content)
	}
}

// One walk brings a picture of each screen it stops at, and of the last.
func TestOneWalkPicturesEveryScreen(t *testing.T) {
	if findBrowser() == "" {
		t.Skip("no browser here")
	}
	p, _ := lookProject(t)
	page := `<button onclick="document.body.textContent='second'">Next</button>`
	if err := os.WriteFile(filepath.Join(p.Root, "index.html"), []byte(page), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := p.look(t.Context(), json.RawMessage(`{"address":"index.html","steps":[{"do":"picture"},{"do":"click","on":"Next"}]}`))
	if err != nil || got.IsError || len(got.Images) != 2 || !strings.Contains(got.Content, "second") || !strings.Contains(got.Content, "Steps done: 2 of 2") {
		t.Fatalf("%v %q %s", err, got.Images, got.Content)
	}
}
