package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
)

// findBrowser is a browser on this computer that can run without a window.
func findBrowser() string {
	switch runtime.GOOS {
	case "darwin":
		home, _ := os.UserHomeDir()
		for _, root := range []string{"/Applications", filepath.Join(home, "Applications")} {
			for _, name := range []string{"Google Chrome", "Chromium", "Microsoft Edge", "Brave Browser"} {
				if file := filepath.Join(root, name+".app", "Contents", "MacOS", name); isFile(file) {
					return file
				}
			}
		}
	case "windows":
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
			for _, name := range []string{`Google\Chrome\Application\chrome.exe`, `Microsoft\Edge\Application\msedge.exe`, `BraveSoftware\Brave-Browser\Application\brave.exe`} {
				if file := filepath.Join(root, name); root != "" && isFile(file) {
					return file
				}
			}
		}
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "brave-browser"} {
		if file, err := exec.LookPath(name); err == nil {
			return file
		}
	}
	return ""
}

// tab is one page in a browser.
type tab struct {
	ctx     context.Context
	wire    *wire
	session string
	// reported is what went wrong in the page, as its console says it.
	reported []string
	// pictures are the screens a walk stopped at on its way.
	pictures [][]byte
	// careful answers a website's question with no, as nobody chose yes; agree
	// answers the next one with yes. boxed is a question answered with no.
	careful, agree bool
	boxed          string
	// file is given to the field that asks for one; given says it was.
	file  string
	given int
	// dragged is what a page's own drag carries, once one began.
	dragged json.RawMessage
}

type devtools struct {
	ID        int             `json:"id,omitempty"`
	Session   string          `json:"sessionId,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	ErrorInfo *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (t *tab) report(text string) {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" || len(t.reported) > 20 {
		return
	}
	if len(t.reported) == 20 {
		t.reported = append(t.reported, "(more followed; these are the first 20)")
		return
	}
	if len(text) > 400 {
		text = strings.ToValidUTF8(text[:400], "") + "…"
	}
	for _, old := range t.reported {
		if old == text {
			return
		}
	}
	t.reported = append(t.reported, text)
}

// call sends one command and waits for its answer, hearing what the page
// reports meanwhile.
func (t *tab) call(method string, params, into any) error {
	id, err := t.send(method, params)
	if err != nil {
		return err
	}
	late := time.After(2 * time.Minute)
	for {
		var message devtools
		select {
		case <-late:
			return errors.New("the page did not answer for two minutes")
		case <-t.ctx.Done():
			return t.ctx.Err()
		case heard, open := <-t.wire.heard:
			if !open {
				return errBrowserGone
			}
			message = heard
		}
		if message.ID == id {
			if message.ErrorInfo != nil {
				return errors.New(message.ErrorInfo.Message)
			}
			if into != nil {
				return json.Unmarshal(message.Result, into)
			}
			return nil
		}
		if err := t.hear(message); err != nil {
			return err
		}
	}
}

func (t *tab) send(method string, params any) (int, error) {
	if params == nil {
		params = struct{}{}
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return 0, err
	}
	id := t.wire.number()
	return id, t.wire.send(devtools{ID: id, Session: t.session, Method: method, Params: raw})
}

func (t *tab) hear(message devtools) error {
	var event struct {
		Type, Message string
		BackendNodeID int
		Data          json.RawMessage
		Args          []struct {
			Value       any
			Description string
		}
		ExceptionDetails struct {
			Text      string
			Exception struct{ Description string }
		}
		Entry struct{ Level, Text, URL string }
	}
	if json.Unmarshal(message.Params, &event) != nil {
		return nil
	}
	switch message.Method {
	case "MrCode.canceled":
		return errOwnerCanceled
	case "Runtime.exceptionThrown":
		t.report("error: " + event.ExceptionDetails.Text + " " + event.ExceptionDetails.Exception.Description)
	case "Runtime.consoleAPICalled":
		if event.Type == "error" {
			text := "error:"
			for _, arg := range event.Args {
				if arg.Value != nil {
					text += fmt.Sprint(" ", arg.Value)
				} else {
					text += " " + arg.Description
				}
			}
			t.report(text)
		}
	case "Log.entryAdded":
		if event.Entry.Level == "error" && !strings.HasSuffix(event.Entry.URL, "/favicon.ico") {
			t.report("error: " + event.Entry.Text + " " + event.Entry.URL)
		}
	case "Page.javascriptDialogOpening":
		// A dialog holds the page still until it is answered.
		accept, answer := !t.careful || t.agree || event.Type == "alert", "OK"
		if !accept {
			answer = "Cancel"
			t.boxed = event.Message
			if t.boxed == "" {
				t.boxed = "Leave the page?"
			}
		}
		if event.Type != "alert" {
			t.agree = false
		}
		t.report("the page showed a " + event.Type + " box: " + event.Message + " (answered " + answer + ")")
		_, err := t.send("Page.handleJavaScriptDialog", map[string]any{"accept": accept})
		return err
	case "Input.dragIntercepted":
		t.dragged = event.Data
	case "Page.fileChooserOpened":
		if t.file != "" {
			t.given++
			_, err := t.send("DOM.setFileInputFiles", map[string]any{"files": []string{t.file}, "backendNodeId": event.BackendNodeID})
			return err
		}
	}
	return nil
}

func (t *tab) run(script string, into any) error {
	var answer struct {
		Result           struct{ Value json.RawMessage }
		ExceptionDetails *struct {
			Text      string
			Exception struct{ Description string }
		}
	}
	if err := t.call("Runtime.evaluate", map[string]any{"expression": script, "awaitPromise": true, "returnByValue": true}, &answer); err != nil {
		return err
	}
	if failed := answer.ExceptionDetails; failed != nil {
		return errors.New(failed.Text + " " + failed.Exception.Description)
	}
	if into != nil && len(answer.Result.Value) > 0 {
		return json.Unmarshal(answer.Result.Value, into)
	}
	return nil
}

// settle waits until the page is loaded and has stopped changing. A page that
// never stops (a clock, an animation) is taken as it is after ten seconds.
func (t *tab) settle() error {
	const still = `new Promise(done => {
  const end = setTimeout(done, 10000);
  let quiet;
  const wait = () => { clearTimeout(quiet); quiet = setTimeout(() => document.readyState === 'complete' ? (clearTimeout(end), done()) : wait(), 600); };
  new MutationObserver(wait).observe(document, {subtree: true, childList: true, attributes: true, characterData: true});
  wait();
})`
	err := t.run(still, nil)
	if err != nil && t.ctx.Err() == nil {
		// The step moved to another page, and the wait went with the old one.
		err = t.run(still, nil)
	}
	return err
}

// place finds what a person would point at: by a CSS selector, or by the
// words on it or beside it. It brings it into view and says where it is.
const place = `((want) => {
  const shown = e => { const r = e.getBoundingClientRect(), s = getComputedStyle(e); return r.width > 0 && r.height > 0 && s.visibility !== 'hidden'; };
  const clean = s => (s || '').replace(/\s+/g, ' ').trim().toLowerCase();
  const all = [];
  const walk = root => { for (const e of root.querySelectorAll('*')) { all.push(e); if (e.shadowRoot) walk(e.shadowRoot); } };
  walk(document);
  const names = e => [e.getAttribute('aria-label'), e.getAttribute('placeholder'), e.getAttribute('title'), e.getAttribute('alt'), e.name, /^(button|submit)$/.test(e.type) ? e.value : '', ...[...(e.labels || [])].map(l => l.innerText), e.innerText].map(clean);
  const usable = e => e.matches('a,button,input,textarea,select,summary,label,[role],[onclick],[tabindex],[contenteditable]');
  const w = clean(want), seen = all.filter(shown);
  let found = null;
  for (const test of [n => n === w, n => n.includes(w)]) {
    const hits = seen.filter(e => names(e).some(test));
    found = hits.filter(usable).pop() || hits.pop();
    if (found) break;
  }
  if (!found) { try { found = seen.find(e => e.matches(want)); } catch {} }
  if (!found) return null;
  found.scrollIntoView({block: 'center', inline: 'center', behavior: 'instant'});
  const r = found.getBoundingClientRect();
  return {x: r.x + r.width / 2, y: r.y + r.height / 2};
})`

// fill readies the field a click chose: what it holds is replaced by what is
// typed, and a list takes the choice with those words.
const fill = `((text) => {
  let e = document.activeElement;
  while (e && e.shadowRoot && e.shadowRoot.activeElement) e = e.shadowRoot.activeElement;
  if (!e) return false;
  if (e.matches('input,textarea')) { try { e.select(); } catch {} return false; }
  if (!e.matches('select')) return false;
  const clean = s => s.replace(/\s+/g, ' ').trim().toLowerCase(), all = [...e.options];
  const choice = all.find(o => clean(o.text) === clean(text) || o.value === text) || all.find(o => clean(o.text).includes(clean(text)));
  if (!choice) throw new Error('the list has no choice ' + JSON.stringify(text) + '; it has ' + all.map(o => o.text.trim()).join(', '));
  e.value = choice.value;
  e.dispatchEvent(new Event('input', {bubbles: true}));
  e.dispatchEvent(new Event('change', {bubbles: true}));
  return true;
})`

var lookKeys = map[string]struct {
	code int
	text string
}{"Enter": {13, "\r"}, "Tab": {9, ""}, "Escape": {27, ""}, "Backspace": {8, ""}, "ArrowUp": {38, ""}, "ArrowDown": {40, ""}, "ArrowLeft": {37, ""}, "ArrowRight": {39, ""}, "Space": {32, " "}}

var pixels = regexp.MustCompile(`^\s*([+-]?\d+)\s*,\s*([+-]?\d+)\s*$`)

func (t *tab) do(step lookStep) error {
	find := func(name string) (float64, float64, error) {
		want, _ := json.Marshal(name)
		var at *struct{ X, Y float64 }
		if err := t.run(place+"("+string(want)+")", &at); err != nil {
			return 0, 0, err
		}
		if at == nil {
			return 0, 0, fmt.Errorf("nothing on the screen is called %q", name)
		}
		return at.X, at.Y, nil
	}
	point := func() (float64, float64, error) { return find(step.On) }
	click := func() error {
		x, y, err := point()
		for _, kind := range []string{"mouseMoved", "mousePressed", "mouseReleased"} {
			if err == nil {
				err = t.call("Input.dispatchMouseEvent", map[string]any{"type": kind, "x": x, "y": y, "button": "left", "clickCount": 1}, nil)
			}
		}
		return err
	}
	var err error
	switch step.Do {
	case "click":
		err = click()
	case "type":
		if step.On != "" {
			err = click()
		}
		text, _ := json.Marshal(step.Text)
		picked := false
		if err == nil && step.On != "" {
			err = t.run(fill+"("+string(text)+")", &picked)
		}
		if err == nil && !picked {
			err = t.call("Input.insertText", map[string]any{"text": step.Text}, nil)
		}
	case "hover":
		var x, y float64
		if x, y, err = point(); err == nil {
			err = t.call("Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": y}, nil)
		}
	case "drag":
		err = t.drag(step, find)
	case "agree":
		t.agree = true
		return nil
	case "upload":
		t.file, t.given = step.file, 0
		if err = t.call("Page.setInterceptFileChooserDialog", map[string]any{"enabled": true}, nil); err == nil {
			err = click()
		}
		for wait := 0; err == nil && t.given == 0 && wait < 20; wait++ {
			err = t.run("new Promise(done => setTimeout(done, 100))", nil)
		}
		if err == nil && t.given == 0 {
			err = errors.New("the page did not ask for a file there")
		}
		t.file = ""
		_ = t.call("Page.setInterceptFileChooserDialog", map[string]any{"enabled": false}, nil)
	case "press":
		if strings.Contains(step.Text, "+") && len(step.Text) > 1 {
			err = t.combo(step.Text)
			break
		}
		key, known := lookKeys[step.Text]
		if !known {
			return fmt.Errorf("the key %q is not one of Enter, Tab, Escape, Backspace, Space and the arrows, nor keys held together such as ctrl+a", step.Text)
		}
		name := step.Text
		if name == "Space" {
			name = " "
		}
		event := map[string]any{"type": "keyDown", "key": name, "code": step.Text, "windowsVirtualKeyCode": key.code, "text": key.text}
		if err = t.call("Input.dispatchKeyEvent", event, nil); err == nil {
			event["type"], event["text"] = "keyUp", ""
			err = t.call("Input.dispatchKeyEvent", event, nil)
		}
	case "scroll":
		if step.On == "" {
			err = t.run("window.scrollBy({top: innerHeight * 0.9, behavior: 'instant'})", nil)
		} else {
			_, _, err = point()
		}
	case "back":
		err = t.run("history.back()", nil)
	case "wait":
		seconds, parseErr := strconv.ParseFloat(strings.TrimSpace(step.Text), 64)
		if parseErr != nil || seconds < 0 || seconds > 60 {
			return errors.New("give the seconds to wait, up to 60")
		}
		return t.run(fmt.Sprintf("new Promise(done => setTimeout(done, %d))", int(seconds*1000)), nil)
	default:
		return fmt.Errorf("unknown step %q", step.Do)
	}
	if err != nil {
		return err
	}
	return t.settle()
}

// drag holds one thing and lets go of it elsewhere. A page that moves things
// itself hears the mouse; one that hands them over hears a drag and a drop.
func (t *tab) drag(step lookStep, find func(string) (float64, float64, error)) error {
	x, y, err := find(step.On)
	if err != nil {
		return err
	}
	if strings.TrimSpace(step.To) == "" {
		return errors.New("drag needs to: where to let go")
	}
	t.dragged = nil
	if err := t.call("Input.setInterceptDrags", map[string]any{"enabled": true}, nil); err != nil {
		return err
	}
	defer func() { _ = t.call("Input.setInterceptDrags", map[string]any{"enabled": false}, nil) }()
	mouse := func(kind string, x, y float64, held int) error {
		return t.call("Input.dispatchMouseEvent", map[string]any{"type": kind, "x": x, "y": y, "button": "left", "buttons": held, "clickCount": 1}, nil)
	}
	if err := t.call("Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": x, "y": y}, nil); err != nil {
		return err
	}
	if err := mouse("mousePressed", x, y, 1); err != nil {
		return err
	}
	toX, toY, err := x, y, error(nil)
	if far := pixels.FindStringSubmatch(step.To); far != nil {
		right, _ := strconv.Atoi(far[1])
		down, _ := strconv.Atoi(far[2])
		toX, toY = x+float64(right), y+float64(down)
	} else if toX, toY, err = find(step.To); err != nil {
		_ = mouse("mouseReleased", x, y, 0)
		return err
	}
	for i := 1.0; i <= 10 && t.dragged == nil; i++ {
		if err := mouse("mouseMoved", x+(toX-x)*i/10, y+(toY-y)*i/10, 1); err != nil {
			return err
		}
	}
	if t.dragged == nil {
		return mouse("mouseReleased", toX, toY, 0)
	}
	for _, kind := range []string{"dragEnter", "dragOver", "drop"} {
		if err := t.call("Input.dispatchDragEvent", map[string]any{"type": kind, "x": toX, "y": toY, "data": t.dragged}, nil); err != nil {
			return err
		}
	}
	return nil
}

// combo presses keys held together, such as ctrl+a.
func (t *tab) combo(text string) error {
	held, key, err := keyCombo(text)
	if err != nil {
		return err
	}
	modifiers := 0
	for _, name := range held {
		modifiers |= map[string]int{"alt": 1, "ctrl": 2, "cmd": 4, "shift": 8}[name]
	}
	event := map[string]any{"type": "rawKeyDown", "key": key, "modifiers": modifiers, "windowsVirtualKeyCode": pressable[key].windows}
	if edit, ok := map[string]string{"a": "selectAll", "c": "copy", "v": "paste", "x": "cut", "z": "undo"}[key]; ok && modifiers&6 != 0 && modifiers&9 == 0 {
		// On a Mac the menu does these, so the page is told by name.
		event["commands"] = []string{edit}
	}
	if err := t.call("Input.dispatchKeyEvent", event, nil); err != nil {
		return err
	}
	event["type"] = "keyUp"
	delete(event, "commands")
	return t.call("Input.dispatchKeyEvent", event, nil)
}

// see opens an address in a private browser, takes the steps and brings back
// the picture. The browser has its own empty profile, deleted afterwards.
func (p *Project) see(ctx context.Context, browser, address string, phone bool, steps []lookStep) (agent.ToolResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute+time.Duration(len(steps))*time.Minute)
	defer cancel()
	profile, err := os.MkdirTemp("", "mrcode-look-")
	if err != nil {
		return agent.ToolResult{}, err
	}
	opened, err := startBrowser(ctx, browser, profile, "--headless=new", "--disable-extensions", "--disable-sync", "--disable-background-networking", "--disable-component-update", "--use-mock-keychain", "--password-store=basic", "--mute-audio", "--hide-scrollbars")
	defer func() {
		if opened != nil {
			opened.kill()
		}
		// Its helpers may still be writing for a moment.
		for try := 0; try < 20 && os.RemoveAll(profile) != nil; try++ {
			time.Sleep(100 * time.Millisecond)
		}
	}()
	if err != nil {
		return agent.ToolResult{}, err
	}
	t := &tab{ctx: ctx, wire: opened.wire, careful: true}
	var made struct{ TargetID string }
	if err := t.call("Target.createTarget", map[string]any{"url": "about:blank"}, &made); err != nil {
		return agent.ToolResult{}, err
	}
	if err := t.attach(made.TargetID); err != nil {
		return agent.ToolResult{}, err
	}
	size := map[string]any{"width": 1280, "height": 800, "deviceScaleFactor": 1, "mobile": false}
	if phone {
		size = phoneSize
	}
	if err := t.call("Emulation.setDeviceMetricsOverride", size, nil); err != nil {
		return agent.ToolResult{}, err
	}
	if failed, err := t.open(address); err != nil || failed != "" {
		return agent.ToolResult{Content: "The app did not open: " + failed, IsError: true}, err
	}
	// A link or a redirect may lead away; nothing is done or read there.
	here := func([]lookStep) (string, error) {
		var at string
		if err := t.run("location.href", &at); err != nil {
			return "", err
		}
		if site, err := url.Parse(at); err == nil && website(site) && !onThisComputer(site.Hostname()) {
			return "The app led to " + site.Host + ", which is not on this computer, so nothing was done there. " + WebsiteBrowser, nil
		}
		return "", nil
	}
	did, stuck, err := t.take(steps, here)
	if err == nil {
		if away, _ := here(nil); away != "" {
			return agent.ToolResult{Content: fmt.Sprintf("Steps done: %d of %d\n%s", did, len(steps), away), IsError: true}, nil
		}
	}
	if err != nil {
		return agent.ToolResult{}, err
	}
	return p.report(t, "app.png", did, len(steps), stuck, 6000)
}

var phoneSize = map[string]any{"width": 390, "height": 844, "deviceScaleFactor": 2, "mobile": true}

// attach listens to one page.
func (t *tab) attach(target string) error {
	var made struct{ SessionID string }
	t.session = ""
	if err := t.call("Target.attachToTarget", map[string]any{"targetId": target, "flatten": true}, &made); err != nil {
		return err
	}
	t.session = made.SessionID
	for _, part := range []string{"Page.enable", "Runtime.enable", "Log.enable"} {
		if err := t.call(part, nil, nil); err != nil {
			return err
		}
	}
	return nil
}

// open goes to an address and waits for the page, or says why it did not open.
func (t *tab) open(address string) (string, error) {
	var opened struct{ ErrorText string }
	if err := t.call("Page.navigate", map[string]any{"url": address}, &opened); err != nil || opened.ErrorText != "" {
		return opened.ErrorText, err
	}
	return "", t.settle()
}

// take does the steps in order until one cannot be done. before, when set,
// is asked ahead of each one and stops them with the reason it gives.
func (t *tab) take(steps []lookStep, before func(left []lookStep) (string, error)) (did int, stuck string, err error) {
	for i, step := range steps {
		if before != nil {
			if reason, err := before(steps[i:]); err != nil || reason != "" {
				return did, reason, err
			}
		}
		if step.Do == "picture" {
			picture, err := t.picture()
			if err != nil {
				return did, "", err
			}
			t.pictures = append(t.pictures, picture)
			did++
			continue
		}
		if err := t.do(step); err != nil {
			if t.ctx.Err() != nil || errors.Is(err, errBrowserGone) {
				return did, "", err
			}
			return did, fmt.Sprintf("Stopped at step %d (%s): %v. The picture shows the screen at that moment.", did+1, step, err), nil
		}
		if t.boxed != "" {
			stuck = fmt.Sprintf("Stopped at step %d (%s): the page asked %q, and it was answered Cancel, since nobody chose yes. When the owner wants yes, do the step again with the step agree right before it.", did+1, step, t.boxed)
			t.boxed = ""
			return did, stuck, nil
		}
		did++
	}
	return did, "", nil
}

// picture is the screen as it is now.
func (t *tab) picture() ([]byte, error) {
	var shot struct{ Data string }
	if err := t.call("Page.captureScreenshot", map[string]any{"format": "png"}, &shot); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(shot.Data)
}

// report is what the page shows now: its words, its errors and its picture.
func (p *Project) report(t *tab, name string, did, steps int, stuck string, room int) (agent.ToolResult, error) {
	var page struct{ Title, Address, Words string }
	if err := t.run("({title: document.title, address: location.href, words: document.body ? document.body.innerText : ''})", &page); err != nil {
		return agent.ToolResult{}, err
	}
	picture, err := t.picture()
	if err != nil {
		return agent.ToolResult{}, err
	}
	result := agent.ToolResult{IsError: stuck != ""}
	out := "Opened " + page.Address
	if page.Title != "" {
		out += " · " + page.Title
	}
	if steps > 0 {
		out += fmt.Sprintf("\nSteps done: %d of %d", did, steps)
	}
	if stuck != "" {
		out += "\n" + stuck
	}
	if len(t.reported) > 0 {
		out += "\nThe page reported:\n- " + strings.Join(t.reported, "\n- ")
	} else {
		out += "\nThe page reported no errors."
	}
	for i, earlier := range t.pictures {
		out += p.keep(&result, earlier, fmt.Sprintf("%d-%s", i+1, name))
	}
	out += p.keep(&result, picture, name)
	words := strings.TrimSpace(page.Words)
	if len(words) > room {
		words = strings.ToValidUTF8(words[:room], "") + "\n[more words on the page]"
	}
	result.Content = out + "\nWords on the page:\n" + words
	return result, nil
}

// keep saves a picture for the owner and the model, and says where it is.
func (p *Project) keep(result *agent.ToolResult, picture []byte, name string) string {
	if p.KeepPicture == nil {
		return ""
	}
	file, err := p.KeepPicture(picture, name)
	if err != nil {
		return "\nThe picture could not be kept: " + err.Error()
	}
	result.Images = append(result.Images, file)
	return "\nPicture: " + file
}
