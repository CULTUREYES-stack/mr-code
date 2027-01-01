package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// localPages lets a test browse this computer's test servers, which web
// callers never reach.
func localPages(t *testing.T) {
	old := blockedAddress
	blockedAddress = func(netip.Addr) bool { return false }
	t.Cleanup(func() { blockedAddress = old })
}

// Mr. Code's own browser opens a site, uses it, follows the tab a click opens,
// keeps its sign-in, and asks for each site before it reads or uses it.
func TestHisOwnBrowserIsUsedAndStaysOpen(t *testing.T) {
	localPages(t)
	if findBrowser() == "" {
		t.Skip("no browser on this computer")
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "<title>Other</title>the other site") }))
	defer other.Close()
	elsewhere := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	shop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("who"); err == nil {
			fmt.Fprintf(w, "<title>Shop</title>signed in as %s <a href='%s' target=_blank>Our partner</a>", c.Value, elsewhere)
			return
		}
		fmt.Fprint(w, `<title>Shop</title><label>Name <input value="old name"></label><select aria-label="Size"><option>Small</option><option value=l>Large one</option></select>
<button onclick="document.cookie='who='+document.querySelector('input').value+'-'+document.querySelector('select').value+';max-age=9999';location.reload()">Sign in</button>`)
	}))
	defer shop.Close()

	ask := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<p id=o>still here</p><button onclick="if(confirm('Delete all?'))o.textContent='all gone'">Delete</button><label>Attach<input type=file onchange="this.files[0].text().then(x=>f.textContent='got '+x)"></label><p id=f></p><input type=range aria-label=Volume value=0 max=100 style="width:200px" oninput="v.textContent=+this.value>30?'louder':''"><p id=v></p><div draggable=true ondragstart="event.dataTransfer.setData('text/plain','milk card')">Milk</div><div ondragover="event.preventDefault()" ondrop="event.preventDefault();this.textContent='Done has '+event.dataTransfer.getData('text/plain')" style="height:60px">Done column</div><input aria-label=Note value=old oninput="if(!this.value)n.textContent='note is empty'"><p id=n></p>`)
	}))
	defer ask.Close()
	p, asked := lookProject(t)
	p.HideBrowser, p.browserFolder = true, t.TempDir()
	defer p.CloseBrowser()
	step := func(args string) string {
		t.Helper()
		result, err := p.browse(t.Context(), json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		return result.Content
	}
	said := step(`{"address":"` + shop.URL + `"}`)
	for _, want := range []string{"field: Name", "list: Size", "button: Sign in", "Picture: "} {
		if !strings.Contains(said, want) {
			t.Errorf("missing %q in\n%s", want, said)
		}
	}
	if said = step(`{"steps":[{"do":"type","on":"Name","text":"Salma"},{"do":"type","on":"Size","text":"large"},{"do":"click","on":"Sign in"}]}`); !strings.Contains(said, "signed in as Salma-l") {
		t.Fatal(said)
	}
	if len(*asked) != 2 || !strings.HasPrefix((*asked)[0], "fetch web page\n"+shop.URL) || !strings.HasPrefix((*asked)[1], LookAction+"\n"+shop.URL) || !strings.Contains((*asked)[1], `type "Name" "Salma"`) {
		t.Fatalf("%q", *asked)
	}
	// The click leads to another site in a new tab: that one is asked too.
	if said = step(`{"steps":[{"do":"click","on":"Our partner"}]}`); !strings.Contains(said, "the other site") || !strings.Contains((*asked)[len(*asked)-1], "fetch web page\n"+elsewhere) {
		t.Fatalf("%s\n%q", said, *asked)
	}
	yes := p.ApproveCommand
	p.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
		return !strings.Contains(detail, "localhost"), nil
	}
	if said = step(`{}`); strings.Contains(said, "the other site") || !strings.Contains(said, "said no") {
		t.Fatal(said)
	}
	p.ApproveCommand = yes
	// A question box gets Cancel unless yes was among the steps; keys held
	// together and a file reach the page.
	_ = os.WriteFile(filepath.Join(p.Root, "list.txt"), []byte("milk"), 0o600)
	_ = os.WriteFile(filepath.Join(p.Root, ".env"), []byte("KEY=1"), 0o600)
	if said = step(`{"address":"` + ask.URL + `","steps":[{"do":"click","on":"Delete"},{"do":"click","on":"Delete"}]}`); !strings.Contains(said, `asked "Delete all?"`) || !strings.Contains(said, "still here") || !strings.Contains(said, "Steps done: 0 of 2") {
		t.Fatal(said)
	}
	if said = step(`{"steps":[{"do":"agree"},{"do":"click","on":"Delete"},{"do":"upload","on":"Attach","text":"list.txt"},{"do":"hover","on":"Attach"},{"do":"click","on":"Note"},{"do":"press","text":"ctrl+a"},{"do":"press","text":"Backspace"}]}`); !strings.Contains(said, "all gone") || !strings.Contains(said, "got milk") || !strings.Contains(said, "note is empty") {
		t.Fatal(said)
	}
	// A page's own drag and drop, and a slider that follows the mouse.
	if said = step(`{"steps":[{"do":"drag","on":"Milk","to":"Done column"},{"do":"drag","on":"Volume","to":"70,0"}]}`); !strings.Contains(said, "Done has milk card") || !strings.Contains(said, "louder") {
		t.Fatal(said)
	}
	if last := (*asked)[len(*asked)-1]; !strings.Contains(last, `to "Done column"`) {
		t.Fatal(last)
	}
	if said = step(`{"steps":[{"do":"upload","on":"Attach","text":".env"}]}`); !strings.Contains(said, "Not done") {
		t.Fatal(said)
	}
	// Closed and opened again, it is still signed in; a closed one says so.
	p.CloseBrowser()
	if said = step(`{"steps":[{"do":"scroll"}]}`); !strings.Contains(said, "No page is open") {
		t.Fatal(said)
	}
	if said = step(`{"address":"` + shop.URL + `"}`); !strings.Contains(said, "signed in as Salma-l") {
		t.Fatal(said)
	}
	// When Mr. Code ends without a word, his browser ends with him.
	p.myPages.wire.close()
	if runtime.GOOS == "windows" {
		p.myPages.run.stop()
	}
	select {
	case <-p.myPages.run.exited:
	case <-time.After(15 * time.Second):
		t.Fatal("the browser outlived Mr. Code")
	}
	if said = step(`{"address":"` + shop.URL + `"}`); !strings.Contains(said, "signed in as") {
		t.Fatal(said)
	}
	for _, bad := range []string{"file:///etc/passwd", "chrome://settings", "javascript:alert(1)", "https://a:b@example.com"} {
		if said = step(`{"address":"` + bad + `"}`); !strings.Contains(said, "Not opened") {
			t.Errorf("%s: %s", bad, said)
		}
	}
}

// Reading asks as the web does, using a site asks for that site, and the
// owner's own browser has a question of its own for both.
func TestEachSiteIsAskedByWhatIsDoneThere(t *testing.T) {
	site, _ := url.Parse("https://shop.example/cart?x=1")
	click := []lookStep{{Do: "click", On: "Pay"}}
	for _, c := range []struct {
		owner  bool
		steps  []lookStep
		action string
	}{{false, nil, "fetch web page"}, {false, []lookStep{{Do: "scroll"}}, "fetch web page"}, {false, click, UseSiteAction}, {true, nil, OwnerBrowserAction}, {true, click, OwnerBrowserAction}} {
		if action, detail := siteStep(site, c.owner, c.steps); action != c.action || !strings.HasPrefix(detail, "https://shop.example") || len(c.steps) == 1 && c.steps[0].Do == "click" && !strings.Contains(detail, `click "Pay"`) {
			t.Errorf("%+v: %s %q", c, action, detail)
		}
	}
}

// The owner's open tabs are not even listed before their yes.
func TestTheOwnersTabsWaitForTheirYes(t *testing.T) {
	p, _ := lookProject(t)
	var asked []string
	p.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
		asked = append(asked, action+"\n"+detail)
		return false, nil
	}
	result, err := p.browse(t.Context(), json.RawMessage(`{"whose":"owner","tab":"bank"}`))
	if err != nil || !result.IsError || p.ownerPages != nil || len(asked) != 1 || !strings.HasPrefix(asked[0], OwnerBrowserAction+"\n"+OpenTabs) {
		t.Fatalf("%v %s %q", err, result.Content, asked)
	}
}

// A browser that takes connections is reached without naming an origin: it
// turns away every caller that does, as each web page must.
func TestTheOwnersBrowserIsReached(t *testing.T) {
	browser := findBrowser()
	if browser == "" {
		t.Skip("no browser on this computer")
	}
	folder := t.TempDir()
	cmd := exec.CommandContext(t.Context(), browser, "--headless=new", "--remote-debugging-port=0", "--user-data-dir="+folder, "--no-first-run", "--use-mock-keychain", "about:blank")
	stopWhole(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// The browser and every helper it started stop before the folder goes:
	// a helper still writing there leaves it not empty.
	defer func() { _ = cmd.Cancel(); _ = cmd.Wait(); _ = os.RemoveAll(filepath.Join(folder, "Default")) }()
	ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
	defer stop()
	var path, port string
	for path == "" && ctx.Err() == nil {
		time.Sleep(50 * time.Millisecond)
		port, path = openPort(folder)
	}
	w, err := dialBrowser(ctx, port, path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	b := &pages{wire: w}
	tab := &tab{ctx: ctx, wire: w}
	if err := b.choose(tab, "no such tab"); err == nil || !strings.Contains(err.Error(), "no open tab") {
		t.Fatal(err)
	}
	if err := b.choose(tab, ""); err != nil || !b.made {
		t.Fatal(err)
	}
	if _, err := tab.open("data:text/html,<title>hi</title>"); err != nil {
		t.Fatal(err)
	}
}

// A command that uses a browser works inside the sandbox once the network is
// open, and the reason it fails without it is said.
func TestACommandMayUseABrowserInsideTheSandbox(t *testing.T) {
	browser := findBrowser()
	if browser == "" || sandboxAvailableForTest() != SandboxSeatbelt {
		t.Skip("needs a browser and the macOS sandbox")
	}
	p, _ := lookProject(t)
	command := fmt.Sprintf("%q --headless=new --no-sandbox --use-mock-keychain --no-first-run --user-data-dir=\"$TMPDIR/b$$\" --dump-dom 'data:text/html,<b>seen it</b>' 2>&1", browser)
	result, err := p.RunCommand(context.WithValue(t.Context(), networkKey{}, true), command, time.Minute)
	if err != nil || !strings.Contains(result.Content, "seen it") {
		t.Fatalf("%v %s", err, result.Content)
	}
	if result, err = p.RunCommand(t.Context(), command, time.Minute); err == nil || !strings.Contains(result.Content, "network true") {
		t.Fatalf("%v %s", err, result.Content)
	}
}

// A command leaves the sandbox only with the owner's yes to its own question,
// which carries the reason; everything else about a command still holds.
func TestACommandLeavesTheSandboxWithTheOwnersYes(t *testing.T) {
	if sandboxAvailableForTest() == SandboxNone {
		t.Skip("no sandbox on this system")
	}
	p, asked := lookProject(t)
	outside, err := os.MkdirTemp(os.Getenv("HOME"), ".mrcode-test-")
	if err != nil {
		t.Skip(err)
	}
	defer os.RemoveAll(outside)
	call := func(args map[string]any) string {
		raw, _ := json.Marshal(args)
		result, _ := p.runCommand(t.Context(), raw)
		return result.Content
	}
	file := filepath.Join(outside, "made")
	if call(map[string]any{"command": "echo hi > " + file}); isFile(file) {
		t.Fatal("the sandbox let a command write in the home folder")
	}
	if said := call(map[string]any{"command": "echo hi > " + file, "outside_sandbox": true}); isFile(file) || !strings.Contains(said, "reason") {
		t.Fatal(said)
	}
	said := call(map[string]any{"command": "echo hi > " + file, "outside_sandbox": true, "reason": "the file lives in the home folder. Command: ls"})
	if last := (*asked)[len(*asked)-1]; !isFile(file) || !strings.HasPrefix(last, OutsideSandboxAction+"\n") || !strings.Contains(last, "Why: the file lives") || strings.Count(last, "Command:") != 1 || !strings.Contains(said, "not sandboxed") {
		t.Fatalf("%s\n%q", said, *asked)
	}
	if said = call(map[string]any{"command": "cat .env", "outside_sandbox": true, "reason": "x"}); !strings.Contains(said, "blocked") {
		t.Fatal(said)
	}
}

// Every project opens his browser on the same profile, so a sign-in holds in all.
func TestEveryProjectSharesHisBrowserProfile(t *testing.T) {
	one, two := &Project{Root: t.TempDir()}, &Project{Root: t.TempDir()}
	if one.browserProfile() != two.browserProfile() || one.browserProfile() != filepath.Join(browserHome(), "profile") || !filepath.IsAbs(one.browserProfile()) {
		t.Fatalf("%q and %q", one.browserProfile(), two.browserProfile())
	}
}

// Two Mr. Code windows each have a browser: the second takes its own profile.
func TestTwoWindowsEachHaveABrowser(t *testing.T) {
	localPages(t)
	if findBrowser() == "" {
		t.Skip("no browser here")
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<p>open here") }))
	defer site.Close()
	home := t.TempDir()
	for _, window := range []string{"first", "second"} {
		p, _ := lookProject(t)
		p.HideBrowser, p.browserFolder = true, home
		defer p.CloseBrowser()
		result, err := p.browse(t.Context(), json.RawMessage(`{"address":"`+site.URL+`"}`))
		if err != nil || result.IsError || !strings.Contains(result.Content, "open here") {
			t.Fatalf("%s: %v %s", window, err, result.Content)
		}
	}
}
