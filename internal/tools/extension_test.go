package tools

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The helper passes Mr. Code's messages to the browser and back, serves one
// session at a time, and lets the browser know when that session ends.
func TestTheHelperCarriesOneSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sockets in a temporary folder")
	}
	folder, err := os.MkdirTemp("", "mc")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(folder)
	if serveHost("chrome-extension://someone/", strings.NewReader(""), io.Discard, folder) == nil {
		t.Fatal("the helper served another extension")
	}
	fromBrowser, browserSide := io.Pipe()
	toBrowser, out := io.Pipe()
	go serveHost("chrome-extension://"+extensionIDs[0]+"/", fromBrowser, out, folder)
	var place string
	for i := 0; i < 50 && place == ""; i++ {
		found, _ := filepath.Glob(filepath.Join(folder, "*.sock"))
		if len(found) > 0 {
			place = found[0]
		}
		time.Sleep(20 * time.Millisecond)
	}
	w := dialHost(place)
	if w == nil {
		t.Fatal("no session")
	}
	if dialHost(place) != nil {
		t.Fatal("a second session got in")
	}
	if err := w.put([]byte(`{"id":1,"method":"Target.getTargets"}`)); err != nil {
		t.Fatal(err)
	}
	if got, err := readFrame(toBrowser); err != nil || string(got) != `{"id":1,"method":"Target.getTargets"}` {
		t.Fatalf("the browser got %q %v", got, err)
	}
	if err := writeFrame(browserSide, []byte(`{"id":1,"result":{}}`)); err != nil {
		t.Fatal(err)
	}
	if got := <-w.heard; got.ID != 1 {
		t.Fatalf("Mr. Code got %+v", got)
	}
	w.close()
	if got, err := readFrame(toBrowser); err != nil || string(got) != `{"method":"MrCode.bye"}` {
		t.Fatalf("the browser was not told the session ended: %q %v", got, err)
	}
}

// The extension in a real browser: Mr. Code opens a tab of his own there and
// reads it. Set MRCODE_TEST_CHROMIUM to a Chromium (branded Chrome refuses to
// load an extension from a folder).
func TestTheExtensionInARealBrowser(t *testing.T) {
	chromium := os.Getenv("MRCODE_TEST_CHROMIUM")
	if chromium == "" {
		t.Skip("MRCODE_TEST_CHROMIUM is not set")
	}
	// A short home: a socket's path has a length limit.
	home, err := os.MkdirTemp("/tmp", "mc")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	program := filepath.Join(home, "mrcode")
	if out, err := exec.Command("go", "build", "-o", program, "../../cmd/mrcode").CombinedOutput(); err != nil {
		t.Fatalf("%s %v", out, err)
	}
	// The helper keeps its sockets in this home, not the owner's.
	helper := filepath.Join(home, "helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nHOME='"+home+"' exec '"+program+"' \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	hostProgram = func() (string, error) { return helper, nil }
	defer func() { hostProgram = os.Executable }()
	old := hostsFolder
	hostsFolder = func() string {
		config := filepath.Join(home, ".config")
		if runtime.GOOS == "darwin" {
			config = filepath.Join(home, "Library", "Application Support")
		}
		return filepath.Join(config, "mrcode", "browser", "hosts")
	}
	defer func() { hostsFolder = old }()
	profile := filepath.Join(home, "profile")
	installHosts([]ownerBrowser{{name: "Chromium", folder: profile}})
	extension, _ := filepath.Abs("../../extension")
	browser := exec.Command(chromium, "--headless=new", "--user-data-dir="+profile, "--load-extension="+extension, "--no-first-run", "--no-default-browser-check", "--remote-debugging-port=0", "--remote-allow-origins=http://mrcode.invalid", "about:blank")
	if err := browser.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = browser.Process.Kill(); _ = browser.Wait() }()

	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	var w *wire
	for w == nil && ctx.Err() == nil {
		places, _ := filepath.Glob(filepath.Join(hostsFolder(), "*.sock"))
		for _, place := range places {
			if w = dialHost(place); w != nil {
				break
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	if w == nil {
		t.Fatal("the extension never reached its helper")
	}
	defer w.close()
	site := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(rw, `<title>Mr. Code was here</title><input id=name aria-label=Name><button onclick="document.querySelector('p').textContent='Hello '+document.querySelector('#name').value">Greet</button><p>nobody yet`)
	}))
	defer site.Close()
	p, asked := lookProject(t)
	p.ownerPages = &pages{wire: w}
	args, _ := json.Marshal(map[string]any{"whose": "owner", "address": site.URL, "steps": []map[string]string{{"do": "type", "on": "Name", "text": "Mohamed"}, {"do": "click", "on": "Greet"}}})
	result, err := p.browse(ctx, args)
	if err != nil || result.IsError || !strings.Contains(result.Content, "Hello Mohamed") || len(result.Images) == 0 {
		t.Fatalf("the page was not used: %v %+v", err, result)
	}
	if len(*asked) == 0 || !strings.HasPrefix((*asked)[0], OwnerBrowserAction) {
		t.Fatalf("the owner was not asked: %q", *asked)
	}

	// His tabs sit in his own group: asked of the extension itself.
	port, path := openPort(profile)
	inspect, err := dialBrowser(ctx, port, path)
	if err != nil {
		t.Fatal(err)
	}
	defer inspect.close()
	worker := &tab{ctx: ctx, wire: inspect}
	var all struct{ TargetInfos []browserPage }
	if err := worker.call("Target.getTargets", nil, &all); err != nil {
		t.Fatal(err)
	}
	var id string
	for _, target := range all.TargetInfos {
		if target.Type == "service_worker" && strings.Contains(target.URL, extensionIDs[0]) {
			id = target.TargetID
		}
	}
	var made struct{ SessionID string }
	if err := worker.call("Target.attachToTarget", map[string]any{"targetId": id, "flatten": true}, &made); err != nil {
		t.Fatal(err)
	}
	worker.session = made.SessionID
	var groups struct{ Result struct{ Value string } }
	if err := worker.call("Runtime.evaluate", map[string]any{"expression": "chrome.tabGroups.query({}).then(g => JSON.stringify(g.map(x => [x.title, x.color])))", "awaitPromise": true, "returnByValue": true}, &groups); err != nil {
		t.Fatal(err)
	}
	if groups.Result.Value != `[["Mr. Code","cyan"]]` {
		t.Fatalf("groups: %s", groups.Result.Value)
	}
}

// Cancel on the browser's bar is the owner's no: Mr. Code lets go, and the
// next time he is asked again whatever the saved rules say.
func TestCancelInTheBrowserAsksAgain(t *testing.T) {
	p, _ := lookProject(t)
	var again []bool
	p.ApproveCommand = func(ctx context.Context, _, _ string) (bool, error) {
		again = append(again, MustAsk(ctx))
		// The second time is no, so nothing reaches for a real browser.
		return len(again) == 1, nil
	}
	toMrCode := make(chan []byte, 4)
	w := newWire(func() ([]byte, error) {
		data, ok := <-toMrCode
		if !ok {
			return nil, io.EOF
		}
		return data, nil
	}, func([]byte) error {
		toMrCode <- []byte(`{"method":"MrCode.canceled","params":{}}`)
		return nil
	}, func() error { return nil })
	p.ownerPages = &pages{wire: w}
	result, err := p.browse(t.Context(), json.RawMessage(`{"whose":"owner","address":"https://example.com"}`))
	if err != nil || !result.IsError || !strings.Contains(result.Content, "Cancel") || p.ownerPages != nil || !p.ownerCanceled {
		t.Fatalf("Mr. Code held on: %v %+v", err, result)
	}
	_, _ = p.browse(t.Context(), json.RawMessage(`{"whose":"owner","address":"https://example.com"}`))
	if len(again) != 2 || again[0] || !again[1] {
		t.Fatalf("the owner was not asked again: %v", again)
	}
}

// A command Mr. Code runs never reaches the owner's browser through the
// helper, even with the network open.
func TestSandboxedCommandsCannotReachTheBrowser(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("on Linux the folder is hidden with the browser's own")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	folder, err := os.MkdirTemp("/tmp", "mc")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(folder)
	old := hostsFolder
	hostsFolder = func() string { return folder }
	defer func() { hostsFolder = old }()
	place := filepath.Join(folder, "1.sock")
	listener, err := net.Listen("unix", place)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	try := "import socket,sys\ns=socket.socket(socket.AF_UNIX)\ntry:\n s.connect(sys.argv[1]); print('in')\nexcept OSError: print('out')"
	cmd := exec.Command("python3", "-I", "-c", try, place)
	if mode, _ := sandbox(cmd, t.TempDir(), "", true); mode != SandboxSeatbelt {
		t.Skip("no sandbox here")
	}
	if out, _ := cmd.Output(); strings.TrimSpace(string(out)) != "out" {
		t.Fatalf("a sandboxed command reached the helper: %s", out)
	}
	plain, _ := exec.Command("python3", "-I", "-c", try, place).Output()
	if strings.TrimSpace(string(plain)) != "in" {
		t.Fatalf("the check itself is wrong: %s", plain)
	}
}

// The first time Mr. Code goes into the owner's browser without his
// extension, the owner is offered it once; yes puts it where the browser adds
// it from and tells the helper's place to the browser.
func TestTheOwnerIsOfferedTheExtensionOnce(t *testing.T) {
	folder := t.TempDir()
	old := ownerBrowsers
	ownerBrowsers = func() []ownerBrowser { return []ownerBrowser{{"Chromium", "true", folder}} }
	defer func() { ownerBrowsers = old }()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("AppData", t.TempDir())
	p, _ := lookProject(t)
	var asked, opened, registered []string
	open, write := openInBrowser, register
	t.Cleanup(func() { openInBrowser, register = open, write })
	openInBrowser = func(_ ownerBrowser, page string) { opened = append(opened, page) }
	register = func(key, _ string) { registered = append(registered, key) }
	answer := true
	p.ApproveCommand = func(_ context.Context, action, _ string) (bool, error) {
		asked = append(asked, action)
		return answer, nil
	}
	_, problem, err := p.reachOwnerBrowser(t.Context())
	if err != nil || len(asked) != 1 || asked[0] != AddExtensionAction || !strings.Contains(problem, "Load unpacked") {
		t.Fatalf("%v %q %s", err, asked, problem)
	}
	if _, err := os.Stat(filepath.Join(browserHome(), "extension", "manifest.json")); err != nil {
		t.Fatal("the extension was not put in its folder")
	}
	if runtime.GOOS != "windows" {
		if _, err := os.Stat(filepath.Join(folder, "NativeMessagingHosts", extensionHost+".json")); err != nil {
			t.Fatal("the browser was not told where the helper is")
		}
	} else if len(registered) != 1 || !strings.HasSuffix(registered[0], extensionHost) {
		t.Fatalf("the browser was not told where the helper is: %q", registered)
	}
	if len(opened) != 1 || opened[0] != extensionsPage {
		t.Fatalf("opened: %q", opened)
	}
	answer = false
	if _, problem, _ = p.reachOwnerBrowser(t.Context()); len(asked) != 1 || !strings.Contains(problem, "remote debugging") {
		t.Fatalf("asked again in the same session: %q %s", asked, problem)
	}
}

// A frame that claims more than the browser ever sends is refused before any
// room is taken for it, and the helper's folder is this user's alone even when
// it was made before with a looser mode.
func TestTheHelperRefusesAnOversizedFrameAndKeepsItsFolderPrivate(t *testing.T) {
	if _, err := readFrame(strings.NewReader("\xff\xff\xff\xff")); err == nil || !strings.Contains(err.Error(), "larger than the browser sends") {
		t.Fatalf("an oversized frame was taken: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	folder := filepath.Join(t.TempDir(), "hosts")
	if err := os.Mkdir(folder, 0o777); err != nil {
		t.Fatal(err)
	}
	os.Chmod(folder, 0o777)
	_ = serveHost("chrome-extension://"+extensionIDs[0]+"/", strings.NewReader(""), io.Discard, folder)
	info, err := os.Stat(folder)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("the helper's folder is %v", info.Mode().Perm())
	}
}
