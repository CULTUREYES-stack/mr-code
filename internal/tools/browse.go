package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

const (
	// UseSiteAction asks before Mr. Code clicks or types on a website in its
	// own browser. Opening and reading a page asks as the web does.
	UseSiteAction = "Use a website"
	// OwnerBrowserAction asks before a site is opened or used in the owner's
	// own browser, where they are signed in. It is asked below trusted
	// until the owner's own rule covers the site.
	OwnerBrowserAction = "Use your own browser"
	// OpenTabs names, on that card, the tabs the owner has open.
	OpenTabs = "The titles of your open tabs"
	// AddExtensionAction offers the owner Mr. Code's own extension, the first
	// time in a session that he goes into their browser without it.
	AddExtensionAction = "Add Mr. Code's extension"
)

// pages is the browser one side works in, and the page that is open there.
type pages struct {
	wire   *wire
	run    *runningBrowser // nil for the owner's browser
	target string
	made   bool // Mr. Code opened this tab, so it may close it
}

func (b *pages) gone() bool { return b.run != nil && b.run.gone() }

func (p *Project) browserTool() agent.Tool {
	words := func(text string) map[string]any { return map[string]any{"type": "string", "description": text} }
	return tool("browser", "Open any website and use it as a person does. You get a picture, its words, and what can be clicked.\n- Your own window keeps its sign-ins between projects. Beside another Mr. Code window it is a second browser, with sign-ins of its own.\n- A sign-in, a payment or a \"are you human\" check: the owner does it there. Never type a password.\n- whose=owner: the owner's own Chrome, when they ask or their sign-in is needed.\n- The app being built: look_at_app. Only reading a page: web_fetch.", map[string]any{
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{
			"address": words("The page to open (https://...). Empty goes on with the open page"),
			"whose":   map[string]any{"type": "string", "enum": []string{"mine", "owner"}, "description": "mine (the default) is your own browser; owner is the owner's own browser"},
			"tab":     words("With whose=owner: words in the title or address of a tab the owner has open, to work in that tab instead of a new one"),
			"size":    map[string]any{"type": "string", "enum": []string{"computer", "phone"}},
			"close":   map[string]any{"type": "boolean", "description": "Close the page when you are done with it"},
			"steps": map[string]any{"type": "array", "description": "What to do on the page, in order, before the picture", "items": map[string]any{
				"type": "object", "required": []string{"do"}, "additionalProperties": false, "properties": map[string]any{
					"do":   map[string]any{"type": "string", "enum": []string{"click", "type", "press", "scroll", "hover", "drag", "upload", "back", "agree", "wait"}, "description": "agree answers yes to the question box the next step brings up; without it such a box is answered Cancel"},
					"to":   words(dragTo),
					"on":   words("For click, type, hover, drag and upload: the words on the button, link or field, or a CSS selector. For scroll: what to bring into view; empty goes one screen down"),
					"text": words("The words to type or choose; the key to press (Enter, ctrl+a); for upload a file of the project; for wait the seconds"),
				}}},
		}}, p.browse)
}

func (p *Project) browse(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Address, Whose, Tab, Size string
		Close                     bool
		Steps                     []lookStep
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	refuse := func(text string) (agent.ToolResult, error) {
		return agent.ToolResult{Content: text, IsError: true}, nil
	}
	if p.ApproveCommand == nil {
		return agent.ToolResult{}, errors.New("using a browser needs the owner's approval")
	}
	owner := a.Whose == "owner"
	if a.Tab != "" && !owner {
		return refuse("tab names a tab in the owner's browser: give it with whose owner.")
	}
	var goal *url.URL
	if a.Address = strings.TrimSpace(a.Address); a.Address != "" {
		if !strings.Contains(a.Address, "://") {
			a.Address = "https://" + a.Address
		}
		var err error
		if goal, err = url.Parse(a.Address); err != nil || !website(goal) || goal.User != nil {
			return refuse("Not opened: give a website's address (https://...) without a sign-in in it. A file of the project opens with look_at_app.")
		}
	}
	for i, step := range a.Steps {
		if step.Do != "upload" {
			continue
		}
		file, err := p.resolve(step.Text, false)
		if err != nil || p.privateAt(file) || p.privateAt(filepath.Join(p.Root, step.Text)) || !isFile(file) {
			return refuse("Not done: upload gives a file of the open project that is not private, by its path there.")
		}
		a.Steps[i].file = file
	}
	p.browsing.Lock()
	defer p.browsing.Unlock()
	if goal == nil && a.Tab == "" && p.openPages(owner) == nil {
		return refuse("No page is open yet: give address.")
	}

	// Each site is put to the owner's rules before it is opened, read or used,
	// also one a click led to.
	yes := map[string]bool{}
	allow := func(site *url.URL, steps []lookStep) (string, error) {
		if site.Scheme == "about" || site.Scheme == "chrome-error" {
			return "", nil
		}
		if !website(site) {
			return "The open page is " + site.Scheme + "://" + site.Host + ", not a website. Give the address of a website.", nil
		}
		if handsOutKeys(ctx, site.Hostname()) {
			return "Not opened: this address hands out a cloud machine's keys; it is never read.", nil
		}
		action, detail := siteStep(site, owner, steps)
		host := strings.TrimPrefix(site.Host, "www.")
		key := action + " " + host
		// Leave to use a site is leave to read it.
		if yes[key] || action == "fetch web page" && (yes[UseSiteAction+" "+host] || yes[LookAction+" "+host]) {
			return "", nil
		}
		asking := ctx
		if owner && p.ownerCanceled {
			asking = AskingAgain(ctx)
		}
		ok, err := p.ApproveCommand(asking, action, detail)
		if err != nil {
			return "", err
		}
		if !ok {
			return "The owner said no to " + site.Host + ", so nothing more was done or read there.", nil
		}
		if owner {
			p.ownerCanceled = false
		}
		yes[key] = true
		return "", nil
	}
	if goal != nil {
		if no, err := allow(goal, a.Steps); err != nil || no != "" {
			return agent.ToolResult{Content: no, IsError: true}, err
		}
	}

	if a.Tab != "" {
		// Finding a tab reads what the owner has open, before any site is known.
		ok, err := p.ApproveCommand(ctx, OwnerBrowserAction, OpenTabs+" · looks for "+fmt.Sprintf("%q", a.Tab))
		if err != nil {
			return agent.ToolResult{}, err
		}
		if !ok {
			return refuse("The owner said no to looking through their open tabs. Nothing was read.")
		}
	}
	b, problem, err := p.reachPages(ctx, owner)
	if err != nil || problem != "" {
		return agent.ToolResult{Content: problem, IsError: true}, err
	}
	t := &tab{ctx: ctx, wire: b.wire, careful: true}
	if err := b.choose(t, a.Tab); err != nil {
		if errors.Is(err, errOwnerCanceled) {
			p.dropPages(owner)
			p.ownerCanceled = true
			return refuse("The owner pressed Cancel on the Mr. Code bar in their browser, so Mr. Code let go of it. That is their no: ask them before you use their browser again.")
		}
		if errors.Is(err, errBrowserGone) {
			p.dropPages(owner)
			return refuse("The browser was closed. Call browser again with the address to open it anew.")
		}
		return agent.ToolResult{Content: err.Error(), IsError: true}, ctx.Err()
	}
	defer func() {
		// Nothing is heard from the page between two steps.
		quiet, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer done()
		session := t.session
		t.ctx, t.session = quiet, ""
		_ = t.call("Target.detachFromTarget", map[string]any{"sessionId": session}, nil)
	}()

	result, err := func() (agent.ToolResult, error) {
		size, params := "Emulation.clearDeviceMetricsOverride", map[string]any(nil)
		if a.Size == "phone" {
			size, params = "Emulation.setDeviceMetricsOverride", phoneSize
		}
		if err := t.call(size, params, nil); err != nil {
			return agent.ToolResult{}, err
		}
		if goal != nil {
			if failed, err := t.open(goal.String()); err != nil || failed != "" {
				if t.boxed != "" {
					failed = fmt.Sprintf("the page that is open asked %q, and it was answered Cancel", t.boxed)
				}
				return agent.ToolResult{Content: "The page did not open: " + failed, IsError: true}, err
			}
		}
		here := func(left []lookStep) (string, error) {
			if err := b.follow(t); err != nil {
				return "", err
			}
			var address string
			if err := t.run("location.href", &address); err != nil {
				return "", err
			}
			site, err := url.Parse(address)
			if err != nil {
				return "", err
			}
			return allow(site, left)
		}
		did, stuck, err := t.take(a.Steps, here)
		if err != nil {
			return agent.ToolResult{}, err
		}
		// What is open at the end is read only where the owner allows it.
		if no, err := here(nil); err != nil || no != "" {
			return agent.ToolResult{Content: fmt.Sprintf("Steps done: %d of %d\n%s", did, len(a.Steps), no), IsError: true}, err
		}
		result, err := p.report(t, "page.png", did, len(a.Steps), stuck, 12000)
		if err != nil {
			return result, err
		}
		var controls []string
		if err := t.run(whatCanBeUsed, &controls); err == nil && len(controls) > 0 {
			result.Content += "\nWhat can be used on it:\n- " + strings.Join(controls, "\n- ")
		}
		if b.run != nil && p.hidden() {
			result.Content += "\nThis browser runs without a window here, so the owner cannot see it or sign in there."
		}
		return result, nil
	}()
	if errors.Is(err, errOwnerCanceled) {
		p.dropPages(owner)
		p.ownerCanceled = true
		return refuse("The owner pressed Cancel on the Mr. Code bar in their browser, so Mr. Code let go of it. That is their no: ask them before you use their browser again.")
	}
	if errors.Is(err, errBrowserGone) {
		p.dropPages(owner)
		return refuse("The browser was closed. Call browser again with the address to open it anew.")
	}
	if err == nil && a.Close && b.target != "" && (b.made || !owner) {
		over := *t
		over.session = ""
		_ = over.call("Target.closeTarget", map[string]any{"targetId": b.target}, nil)
		b.target = ""
	} else if err == nil && a.Close && b.target != "" {
		result.Content += "\nNot closed: this tab was open before you came, so it stays the owner's to close."
	}
	return result, err
}

// siteStep is how a step on a site is put to the owner: only reading asks as
// the web does, using it asks for that site, and in their own browser both do.
func siteStep(site *url.URL, owner bool, steps []lookStep) (action, detail string) {
	acts := slices.ContainsFunc(steps, func(s lookStep) bool { return s.Do != "scroll" && s.Do != "wait" && s.Do != "back" })
	switch {
	case owner:
		action = OwnerBrowserAction
	case !acts:
		return "fetch web page", site.Redacted()
	case onThisComputer(site.Hostname()):
		action = LookAction
	default:
		action = UseSiteAction
	}
	detail = site.Scheme + "://" + site.Host + " · " + site.RequestURI()
	for _, step := range steps {
		detail += "\n- " + step.String()
	}
	return action, detail
}

func website(address *url.URL) bool {
	return (address.Scheme == "http" || address.Scheme == "https") && address.Hostname() != ""
}

// whatCanBeUsed names the buttons, links and fields on the page.
const whatCanBeUsed = `(() => {
  const clean = s => (s || '').replace(/\s+/g, ' ').trim().slice(0, 80), said = new Set();
  const walk = root => { for (const e of root.querySelectorAll('*')) {
    if (e.shadowRoot) walk(e.shadowRoot);
    if (said.size >= 80 || !e.matches('a[href],button,input:not([type=hidden]),textarea,select,summary,[role=button],[role=link],[role=tab],[role=menuitem],[role=checkbox],[contenteditable=true]')) continue;
    const r = e.getBoundingClientRect();
    if (!r.width || !r.height || getComputedStyle(e).visibility === 'hidden') continue;
    const name = [e.getAttribute('aria-label'), ...[...(e.labels || [])].map(l => l.innerText), e.getAttribute('placeholder'), /^(button|submit)$/.test(e.type) ? e.value : '', e.matches('select') ? '' : e.innerText, e.getAttribute('title'), e.name].map(clean).find(Boolean);
    if (!name) continue;
    const kind = e.matches('a,[role=link]') ? 'link' : e.matches('select') ? 'list' : /^(checkbox|radio)$/.test(e.type) ? e.type + (e.checked ? ' (on)' : ' (off)') : e.matches('input:not([type=button]):not([type=submit]),textarea,[contenteditable=true]') ? 'field' : 'button';
    said.add(kind + ': ' + name + (e.disabled ? ' (not available)' : ''));
  } };
  walk(document);
  return [...said];
})()`

type browserPage struct{ TargetID, Type, Title, URL, OpenerID string }

func pagesOf(t *tab) ([]browserPage, error) {
	over := *t
	over.session = ""
	var all struct{ TargetInfos []browserPage }
	err := over.call("Target.getTargets", nil, &all)
	return slices.DeleteFunc(all.TargetInfos, func(page browserPage) bool { return page.Type != "page" }), err
}

// choose attaches to the page to work in: the owner's tab with those words,
// the page already open, or a new one.
func (b *pages) choose(t *tab, words string) error {
	open, err := pagesOf(t)
	if err != nil {
		return err
	}
	find := func(is func(browserPage) bool) string {
		if i := slices.IndexFunc(open, is); i >= 0 {
			return open[i].TargetID
		}
		return ""
	}
	if words != "" {
		want := strings.ToLower(words)
		found := find(func(page browserPage) bool {
			return strings.Contains(strings.ToLower(page.Title+" "+page.URL), want)
		})
		if found == "" {
			return fmt.Errorf("no open tab in the owner's browser is called %q; ask them for its title, or give address", words)
		}
		b.target, b.made = found, false
	} else if find(func(page browserPage) bool { return page.TargetID == b.target }) == "" {
		b.target, b.made = "", true
		if b.run != nil {
			// The window a browser starts with.
			b.target = find(func(page browserPage) bool { return page.URL == "about:blank" })
		}
		if b.target == "" {
			var made struct{ TargetID string }
			if err := t.call("Target.createTarget", map[string]any{"url": "about:blank"}, &made); err != nil {
				return err
			}
			b.target = made.TargetID
		}
	}
	return t.attach(b.target)
}

// follow goes to the new tab a click opened, as a person would.
func (b *pages) follow(t *tab) error {
	open, err := pagesOf(t)
	if err != nil {
		return err
	}
	for _, page := range open {
		if page.OpenerID == b.target && page.TargetID != b.target {
			b.target, b.made = page.TargetID, true
			if err := t.attach(b.target); err != nil {
				return err
			}
			return t.settle()
		}
	}
	return nil
}

func (p *Project) openPages(owner bool) *pages {
	if owner {
		return p.ownerPages
	}
	return p.myPages
}

func (p *Project) dropPages(owner bool) {
	b := p.openPages(owner)
	if b == nil {
		return
	}
	if b.run != nil {
		b.run.kill()
	} else {
		b.wire.close()
	}
	if owner {
		p.ownerPages = nil
	} else {
		p.myPages = nil
	}
}

// reachPages is the open browser, started or connected when there is none.
// The text says what is missing when there can be none.
func (p *Project) reachPages(ctx context.Context, owner bool) (*pages, string, error) {
	if b := p.openPages(owner); b != nil {
		if !b.gone() {
			return b, "", nil
		}
		p.dropPages(owner)
	}
	if owner {
		w, problem, err := p.reachOwnerBrowser(ctx)
		if w != nil {
			p.ownerPages = &pages{wire: w}
		}
		return p.ownerPages, problem, err
	}
	browser := findBrowser()
	if browser == "" {
		return nil, "Not opened: there is no Chrome, Chromium, Edge or Brave on this computer, and Mr. Code works in one of them. Tell the owner to install one.", nil
	}
	args := []string{"--window-size=1280,900", "--hide-crash-restore-bubble"}
	if p.browserFolder != "" {
		args = append(args, "--use-mock-keychain")
	}
	if p.hidden() {
		args = append(args, "--headless=new", "--mute-audio")
	}
	var ended error
	for n := 1; n <= browserWindows; n++ {
		// A browser started on a profile in use hands over to the one that has
		// it and ends: the next Mr. Code window takes a profile of its own.
		profile := p.browserProfile()
		if n > 1 {
			profile += fmt.Sprintf("-%d", n)
		}
		if err := os.MkdirAll(profile, 0o700); err != nil {
			return nil, "", err
		}
		started, err := startBrowser(ctx, browser, profile, args...)
		if err == nil {
			if _, err = pagesOf(&tab{ctx: ctx, wire: started.wire}); err == nil {
				p.myPages = &pages{wire: started.wire, run: started}
				return p.myPages, "", nil
			}
			started.kill()
		}
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		if ended = err; started == nil && !errors.Is(err, errBrowserGone) {
			return nil, "", err
		}
	}
	return nil, "The browser ended as it started (" + ended.Error() + ").\nThe owner closes it in another Mr. Code window, or you work in their own browser.", nil
}

// browserWindows is how many Mr. Code windows can each have a browser open.
const browserWindows = 5

// browserProfile is his browser's profile for every project: the owner signs
// in once. Only a window opened beside another takes the next one.
func (p *Project) browserProfile() string {
	if p.browserFolder != "" {
		return filepath.Join(p.browserFolder, "profile")
	}
	return filepath.Join(browserHome(), "profile")
}

// hidden reports that there is no screen, or no person, to show a window to.
func (p *Project) hidden() bool {
	return p.HideBrowser || runtime.GOOS != "darwin" && runtime.GOOS != "windows" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == ""
}

// CloseBrowser ends Mr. Code's own browser and lets go of the owner's. Its
// sign-ins are written down first.
func (p *Project) CloseBrowser() {
	p.browsing.Lock()
	defer p.browsing.Unlock()
	if b := p.myPages; b != nil && !b.gone() {
		ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		_ = (&tab{ctx: ctx, wire: b.wire}).call("Browser.close", nil, nil)
		select {
		case <-b.run.exited:
		case <-ctx.Done():
		}
		stop()
	}
	p.dropPages(false)
	p.dropPages(true)
}

// ownerBrowser is a browser the owner uses, and where it keeps its profile.
type ownerBrowser struct{ name, program, folder string }

// ownerBrowsers are the owner's browsers on this computer. A variable for
// tests, which never touch the owner's own.
var ownerBrowsers = func() []ownerBrowser {
	config, _ := os.UserConfigDir()
	all := []ownerBrowser{
		{"Google Chrome", "google-chrome", filepath.Join(config, "google-chrome")},
		{"Microsoft Edge", "microsoft-edge", filepath.Join(config, "microsoft-edge")},
		{"Brave Browser", "brave-browser", filepath.Join(config, "BraveSoftware", "Brave-Browser")},
		{"Chromium", "chromium", filepath.Join(config, "chromium")},
	}
	switch runtime.GOOS {
	case "darwin":
		for i, folder := range []string{"Google/Chrome", "Microsoft Edge", "BraveSoftware/Brave-Browser", "Chromium"} {
			all[i].program, all[i].folder = all[i].name, filepath.Join(config, filepath.FromSlash(folder))
		}
	case "windows":
		local := os.Getenv("LocalAppData")
		for i, at := range [][2]string{{"chrome", `Google\Chrome`}, {"msedge", `Microsoft\Edge`}, {"brave", `BraveSoftware\Brave-Browser`}, {"chromium", "Chromium"}} {
			all[i].program, all[i].folder = at[0], filepath.Join(local, at[1], "User Data")
		}
	}
	return slices.DeleteFunc(all, func(b ownerBrowser) bool { return !isDir(b.folder) })
}

// inspectPage is the browser's own page where its owner lets a program in.
const inspectPage = "chrome://inspect/#remote-debugging"

// extensionsPage is where the owner adds an extension from a folder.
const extensionsPage = "chrome://extensions"

// openInBrowser opens one of the browser's own pages in the owner's browser.
// Tests replace it.
var openInBrowser = func(b ownerBrowser, page string) {
	open := exec.Command(b.program, page)
	switch runtime.GOOS {
	case "darwin":
		open = exec.Command("open", "-a", b.program, page)
	case "windows":
		open = exec.Command("cmd", "/c", "start", "", b.program, page)
	}
	if open.Start() == nil {
		go func() { _ = open.Wait() }()
	}
}

// reachOwnerBrowser connects to the browser the owner has open: through Mr.
// Code's extension, which the owner is offered once a session, or else
// through the browser's own door, where it asks them once more itself.
func (p *Project) reachOwnerBrowser(ctx context.Context) (*wire, string, error) {
	all := ownerBrowsers()
	browsers := slices.DeleteFunc(slices.Clone(all), func(b ownerBrowser) bool { return p.kept(b.name) })
	if len(all) > 0 && len(browsers) == 0 {
		return nil, "The owner keeps their browser from you. Use your own browser (whose mine), or say why theirs is needed.", nil
	}
	installed := extensionInstalled(browsers)
	if installed {
		// The one added from a folder is as new as this Mr. Code.
		if isDir(filepath.Join(browserHome(), "extension")) {
			_, _ = unpackExtension()
		}
		installHosts(browsers)
		if w := reachExtension(ctx); w != nil {
			return w, "", nil
		}
	} else if len(browsers) > 0 && !p.extensionOffered {
		p.extensionOffered = true
		b := browsers[0]
		ok, err := p.ApproveCommand(ctx, AddExtensionAction, b.name+" · Mr. Code's name on the browser's bar, his own tab group, and no question from the browser each time. You add it yourself, once.")
		if err != nil {
			return nil, "", err
		}
		if ok {
			folder, err := unpackExtension()
			if err != nil {
				return nil, "", err
			}
			installHosts(browsers)
			openInBrowser(b, extensionsPage)
			// shortcut: added from a folder until the Chrome Web Store has it;
			// then this opens the store's page, where one button adds it.
			return nil, "The extension is in the folder " + folder + ". " + b.name + "'s page " + extensionsPage + " was opened; if not, the owner types it.\nTell the owner, in their language: Developer mode on, Load unpacked, choose that folder (Mac: Cmd+Shift+G to paste its path). Then call browser again.", nil
		}
	}
	for _, b := range browsers {
		port, path := openPort(b.folder)
		if path == "" {
			continue
		}
		wait, done := context.WithTimeout(ctx, 2*time.Minute)
		w, err := dialBrowser(wait, port, path)
		late := wait.Err() != nil
		done()
		switch {
		case err == nil:
			return w, "", nil
		case ctx.Err() != nil:
			return nil, "", ctx.Err()
		case late:
			return nil, b.name + " asked the owner whether Mr. Code may come in, and nobody answered. Tell them to look at " + b.name + " and press Allow, then try again.", nil
		case errors.Is(err, errBrowserRefused):
			return nil, b.name + " did not let Mr. Code in: the owner pressed no, or closed the question. Ask them before you try again; your own browser (whose mine) needs no such step.", nil
		}
		// Nothing answers there: the file is left from an earlier time.
	}
	if len(browsers) == 0 {
		return nil, "The owner has no Chrome, Edge, Brave or Chromium here, and no other browser lets a program in. Use your own browser (whose mine); the owner can sign in there.", nil
	}
	b := browsers[0]
	if installed {
		return nil, "Mr. Code's extension is in the owner's browser, and it did not answer.\nWith ask_owner (a Coder tells Main): they open the browser and see on " + extensionsPage + " that the extension is on, then call browser again. Or use your own browser (whose mine).", nil
	}
	openInBrowser(b, inspectPage)
	return nil, b.name + " lets a program in only after its owner allows it, once. Its page " + inspectPage + " was opened; if not, the owner types it.\nWith ask_owner (a Coder tells Main), in their language: tick \"Allow remote debugging for this browser instance\", then call browser again and they press Allow. It needs version 144 or newer.\nThey would rather not: use your own browser (whose mine).", nil
}
