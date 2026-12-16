package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"golang.org/x/net/websocket"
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

// browserOrigin is who speaks to the browser; it refuses every other page.
const browserOrigin = "http://mrcode.invalid"

// tab is one page in the private browser.
type tab struct {
	ctx     context.Context
	conn    *websocket.Conn
	session string
	next    int
	// reported is what went wrong in the page, as its console says it.
	reported []string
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
	if text == "" || len(t.reported) >= 20 {
		return
	}
	for _, old := range t.reported {
		if old == text {
			return
		}
	}
	t.reported = append(t.reported, text[:min(len(text), 400)])
}

// call sends one command and waits for its answer, hearing what the page
// reports meanwhile.
func (t *tab) call(method string, params, into any) error {
	id, err := t.send(method, params)
	if err != nil {
		return err
	}
	for {
		var message devtools
		if err := websocket.JSON.Receive(t.conn, &message); err != nil {
			if t.ctx.Err() != nil {
				return t.ctx.Err()
			}
			return fmt.Errorf("the browser stopped answering: %w", err)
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
	t.next++
	return t.next, websocket.JSON.Send(t.conn, devtools{ID: t.next, Session: t.session, Method: method, Params: raw})
}

func (t *tab) hear(message devtools) error {
	var event struct {
		Type, Message, ErrorText string
		Canceled                 bool
		Args                     []struct {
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
		t.report("the app showed a " + event.Type + " box: " + event.Message + " (answered OK)")
		_, err := t.send("Page.handleJavaScriptDialog", map[string]any{"accept": true})
		return err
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

var lookKeys = map[string]struct {
	code int
	text string
}{"Enter": {13, "\r"}, "Tab": {9, ""}, "Escape": {27, ""}, "Backspace": {8, ""}, "ArrowUp": {38, ""}, "ArrowDown": {40, ""}, "ArrowLeft": {37, ""}, "ArrowRight": {39, ""}, "Space": {32, " "}}

func (t *tab) do(step lookStep) error {
	point := func() (float64, float64, error) {
		want, _ := json.Marshal(step.On)
		var at *struct{ X, Y float64 }
		if err := t.run(place+"("+string(want)+")", &at); err != nil {
			return 0, 0, err
		}
		if at == nil {
			return 0, 0, fmt.Errorf("nothing on the screen is called %q", step.On)
		}
		return at.X, at.Y, nil
	}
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
		if err == nil {
			err = t.call("Input.insertText", map[string]any{"text": step.Text}, nil)
		}
	case "press":
		key, known := lookKeys[step.Text]
		if !known {
			return fmt.Errorf("the key %q is not one of Enter, Tab, Escape, Backspace, Space and the arrows", step.Text)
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

// see opens an address in a private browser, takes the steps and brings back
// the picture. The browser has its own empty profile, deleted afterwards.
func (p *Project) see(ctx context.Context, browser, address string, phone bool, steps []lookStep) (agent.ToolResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute+time.Duration(len(steps))*time.Minute)
	defer cancel()
	profile, err := os.MkdirTemp("", "mrcode-look-")
	if err != nil {
		return agent.ToolResult{}, err
	}
	cmd := exec.CommandContext(ctx, browser, "--headless=new", "--remote-debugging-port=0", "--remote-allow-origins="+browserOrigin, "--user-data-dir="+profile,
		"--no-first-run", "--no-default-browser-check", "--disable-extensions", "--disable-sync", "--disable-background-networking", "--disable-component-update", "--use-mock-keychain", "--password-store=basic", "--mute-audio", "--hide-scrollbars", "about:blank")
	cmd.Env = CommandEnv(os.Environ())
	stopWhole(cmd)
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(profile)
		return agent.ToolResult{}, fmt.Errorf("the browser did not start: %w", err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	defer func() {
		cancel()
		<-exited
		// Its helpers may still be writing for a moment.
		for try := 0; try < 20 && os.RemoveAll(profile) != nil; try++ {
			time.Sleep(100 * time.Millisecond)
		}
	}()
	var port, path string
	for path == "" {
		if data, err := os.ReadFile(filepath.Join(profile, "DevToolsActivePort")); err == nil {
			port, path, _ = strings.Cut(strings.TrimSpace(string(data)), "\n")
		}
		select {
		case <-exited:
			return agent.ToolResult{}, errors.New("the browser closed before it opened the app")
		case <-ctx.Done():
			return agent.ToolResult{}, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	conn, err := websocket.Dial("ws://127.0.0.1:"+strings.TrimSpace(port)+strings.TrimSpace(path), "", browserOrigin)
	if err != nil {
		return agent.ToolResult{}, fmt.Errorf("the browser did not answer: %w", err)
	}
	conn.MaxPayloadBytes = 64 << 20
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()

	t := &tab{ctx: ctx, conn: conn}
	var made struct{ TargetID, SessionID string }
	if err := t.call("Target.createTarget", map[string]any{"url": "about:blank"}, &made); err != nil {
		return agent.ToolResult{}, err
	}
	if err := t.call("Target.attachToTarget", map[string]any{"targetId": made.TargetID, "flatten": true}, &made); err != nil {
		return agent.ToolResult{}, err
	}
	t.session = made.SessionID
	size := map[string]any{"width": 1280, "height": 800, "deviceScaleFactor": 1, "mobile": false}
	if phone {
		size = map[string]any{"width": 390, "height": 844, "deviceScaleFactor": 2, "mobile": true}
	}
	for _, setup := range []struct {
		method string
		params any
	}{{"Page.enable", nil}, {"Runtime.enable", nil}, {"Log.enable", nil}, {"Emulation.setDeviceMetricsOverride", size}} {
		if err := t.call(setup.method, setup.params, nil); err != nil {
			return agent.ToolResult{}, err
		}
	}
	var opened struct{ ErrorText string }
	if err := t.call("Page.navigate", map[string]any{"url": address}, &opened); err != nil {
		return agent.ToolResult{}, err
	}
	if opened.ErrorText != "" {
		return agent.ToolResult{Content: "The app did not open: " + opened.ErrorText, IsError: true}, nil
	}
	if err := t.settle(); err != nil {
		return agent.ToolResult{}, err
	}
	did, stuck := 0, ""
	for _, step := range steps {
		if err := t.do(step); err != nil {
			if ctx.Err() != nil {
				return agent.ToolResult{}, ctx.Err()
			}
			stuck = fmt.Sprintf("Stopped at step %d (%s): %v. The picture shows the screen at that moment.", did+1, step, err)
			break
		}
		did++
	}
	var page struct{ Title, Address, Words string }
	if err := t.run("({title: document.title, address: location.href, words: document.body ? document.body.innerText : ''})", &page); err != nil {
		return agent.ToolResult{}, err
	}
	var shot struct{ Data string }
	if err := t.call("Page.captureScreenshot", map[string]any{"format": "png"}, &shot); err != nil {
		return agent.ToolResult{}, err
	}
	picture, err := base64.StdEncoding.DecodeString(shot.Data)
	if err != nil {
		return agent.ToolResult{}, err
	}
	result := agent.ToolResult{IsError: stuck != ""}
	out := "Opened " + page.Address
	if page.Title != "" {
		out += " · " + page.Title
	}
	if len(steps) > 0 {
		out += fmt.Sprintf("\nSteps done: %d of %d", did, len(steps))
	}
	if stuck != "" {
		out += "\n" + stuck
	}
	if len(t.reported) > 0 {
		out += "\nThe page reported:\n- " + strings.Join(t.reported, "\n- ")
	} else {
		out += "\nThe page reported no errors."
	}
	if p.KeepPicture != nil {
		file, err := p.KeepPicture(picture, "app.png")
		if err != nil {
			out += "\nThe picture could not be kept: " + err.Error()
		} else {
			result.Images = []string{file}
			out += "\nPicture: " + file
		}
	}
	words := strings.TrimSpace(page.Words)
	if len(words) > 6000 {
		words = strings.ToValidUTF8(words[:6000], "") + "\n[more words on the page]"
	}
	result.Content = out + "\nWords on the page:\n" + words
	return result, nil
}
