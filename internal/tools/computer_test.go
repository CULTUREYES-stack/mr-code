package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Nothing is done on the screen before the owner's yes, nor when a step is
// wrong, points before a look, or would reach where the owner answers.
func TestTheComputerIsAskedForAndKeepsOffTheOwnersPlaces(t *testing.T) {
	p, asked := lookProject(t)
	step := func(args string) string {
		result, err := p.computer(t.Context(), json.RawMessage(args))
		if err != nil || !result.IsError {
			t.Fatalf("%v %s", err, result.Content)
		}
		return result.Content
	}
	for args, want := range map[string]string{
		`{"steps":[{"do":"click","x":5,"y":5}]}`:              "look first",
		`{"steps":[{"do":"click","x":5}]}`:                    "needs on, or x and y",
		`{"steps":[{"do":"click","on":"Save","x":1,"y":1}]}`:  "not both",
		`{"steps":[{"do":"press","on":"Save","text":"Tab"}]}`: "on belongs to",
		`{"steps":[{"do":"open","text":"Terminal"}]}`:         "the owner's own place",
		`{"steps":[{"do":"open","text":"/bin/sh"}]}`:          "the app's name alone",
		`{"steps":[{"do":"press","text":"cmd+nothing"}]}`:     "not known",
		`{"steps":[{"do":"wait","text":"1"},{"do":"shout"}]}`: "no step",
	} {
		if said := step(args); !strings.Contains(said, want) {
			t.Errorf("%s: %s", args, said)
		}
	}
	if len(*asked) != 0 {
		t.Errorf("the owner was asked about steps that cannot be done: %q", *asked)
	}
	p.ApproveCommand = func(_ context.Context, action, detail string) (bool, error) {
		if action != ComputerAction || !strings.Contains(detail, "goes to your model") || !strings.Contains(detail, `open "Calendar"`) {
			t.Errorf("%s %q", action, detail)
		}
		return false, nil
	}
	if said := step(`{"steps":[{"do":"open","text":"Calendar"}]}`); !strings.Contains(said, "said no") {
		t.Error(said)
	}
	for program, fine := range map[string]bool{"Calendar": true, "Terminal": false, "WindowsTerminal.exe": false, "SecurityAgent": false, "": false} {
		if (offLimits(program, false) == nil) != fine {
			t.Errorf("%q", program)
		}
	}
	if offLimits("Code", true) == nil {
		t.Error("the app Mr. Code runs in was let through")
	}
	p.KeepsApp = func(program string) bool { return AppName(program) == "mail" }
	if said := step(`{"steps":[{"do":"open","text":"Mail"}]}`); !strings.Contains(said, "keeps Mail from you") {
		t.Error(said)
	}
	if held, key, err := keyCombo("Cmd+Shift+S"); err != nil || key != "s" || strings.Join(held, " ") != "cmd shift" {
		t.Error(held, key, err)
	}
}

// A point in the picture of a screen that lies left of the main one, above
// it, and is larger than the picture, comes out where that screen shows it.
func TestAPointLandsOnItsOwnScreen(t *testing.T) {
	left := screenArea{X: -2560, Y: -300, Width: 2560, Height: 1440}
	x, y := 640.0, 360.0
	if !left.place(0.5, &x, &y) || x != -1280 || y != 420 {
		t.Error(x, y)
	}
	x, y = 1280, 10
	if left.place(0.5, &x, &y) {
		t.Error("a point past the screen's edge was taken")
	}
	words := []screenWord{{Kind: "text", Name: "Save your work"}, {Kind: "button", Name: "Save as"}, {Kind: "button", Name: "Save"}, {Kind: "field"}}
	for want, at := range map[string]int{"save": 2, "save a": 1, "your work": 0, "field": 3} {
		if got := findWord(words, want); got != &words[at] {
			t.Errorf("%s: %+v", want, got)
		}
	}
	if findWord(words, "Delete") != nil {
		t.Error("a button that is not there was found")
	}
}

// picture is what the last look kept.
var picture []byte

// realScreen lets a test use the real screen, where that was asked for.
func realScreen(t *testing.T) (use func(...map[string]any) string, p *Project) {
	if os.Getenv("MRCODE_SCREEN_TEST") == "" && (runtime.GOOS != "windows" || os.Getenv("CI") == "") {
		t.Skip("set MRCODE_SCREEN_TEST=1 to let this test use the mouse")
	}
	ownerAnswers(t)
	p, _ = lookProject(t)
	p.KeepPicture = func(data []byte, name string) (string, error) { picture = data; return name, nil }
	return func(todo ...map[string]any) string {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"steps": todo})
		result, err := p.computer(t.Context(), raw)
		if err != nil {
			t.Fatal(err)
		}
		if result.IsError {
			t.Fatal(result.Content)
		}
		return result.Content
	}, p
}

// fruitWindow opens a small window that asks for a word, and gives back what
// was answered in it.
func fruitWindow(t *testing.T) (answer func() string) {
	t.Helper()
	var cmd *exec.Cmd
	kept := filepath.Join(t.TempDir(), "kept.txt")
	ok := "OK"
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(t.Context(), "osascript", "-e", `text returned of (display dialog "Name a fruit" default answer "" buttons {"Leave", "`+ok+`"} with title "mrcode test" giving up after 60)`)
	case "linux":
		cmd = exec.CommandContext(t.Context(), "zenity", "--entry", "--title=mrcode test", "--text=Name a fruit")
	case "windows":
		program := filepath.Join(filepath.Dir(kept), "fruitwindow.exe")
		const source = `using System; using System.Windows.Forms; public static class P { [STAThread] public static void Main(string[] a) {
 Form f = new Form(); f.Text = "mrcode test"; f.TopMost = true; Label l = new Label(); l.Text = "Name a fruit"; l.Top = 10; TextBox t = new TextBox(); t.Top = 40; t.Width = 200; t.TabIndex = 1; Button b = new Button(); b.Text = "OK"; b.Top = 80; b.TabIndex = 2;
 TextBox s = new TextBox(); s.Top = 120; s.UseSystemPasswordChar = true; s.Text = "hunter2";
 b.Click += delegate { System.IO.File.WriteAllText(a[0], t.Text); f.Close(); }; f.Controls.Add(l); f.Controls.Add(t); f.Controls.Add(b); f.Controls.Add(s); f.Shown += delegate { f.Activate(); }; Application.Run(f); } }`
		build := exec.CommandContext(t.Context(), "powershell.exe", "-NoProfile", "-Command", "Add-Type -TypeDefinition ([Console]::In.ReadToEnd()) -ReferencedAssemblies System.Windows.Forms -OutputType WindowsApplication -OutputAssembly '"+program+"'")
		build.Stdin = strings.NewReader(source)
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		cmd = exec.CommandContext(t.Context(), program, kept)
	}
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	time.Sleep(3 * time.Second)
	return func() string {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatal("the window was not closed")
		}
		if data, err := os.ReadFile(kept); err == nil {
			return string(data)
		}
		return strings.TrimSpace(out.String())
	}
}

// The app in front as words, used by them: what a model that reads no
// pictures has. Then the same by the place the words gave.
func TestAnAppIsReadAndUsedByItsWords(t *testing.T) {
	use, p := realScreen(t)
	answer := fruitWindow(t)
	seen := use()
	if !strings.Contains(seen, `"Name a fruit"`) || !strings.Contains(seen, `button "OK"`) || !strings.Contains(seen, "\n- field") || strings.Contains(seen, "hunter2") {
		showTree(t)
		t.Fatal(seen)
	}
	fruit := "Fig مشمش"
	if os.Getenv("MRCODE_PORTAL_OWNER") != "" { // GNOME
		said, err := p.computer(t.Context(), []byte(`{"steps":[{"do":"type","on":"field","text":"Fig مشمش"}]}`))
		if err != nil || !said.IsError || !strings.Contains(said.Content, "nothing was typed") {
			t.Fatal(err, said.Content)
		}
		fruit = "Fig"
	}
	use(map[string]any{"do": "type", "on": "field", "text": fruit}, map[string]any{"do": "click", "on": "OK"})
	if got := answer(); got != fruit {
		t.Fatalf("%q", got)
	}

	answer = fruitWindow(t)
	seen = use()
	place := func(line string) (x, y float64) {
		t.Helper()
		at := regexp.MustCompile(`(?m)^- ` + line + `.* at (\d+),(\d+)$`).FindStringSubmatch(seen)
		if at == nil {
			t.Fatalf("%s has no place in\n%s", line, seen)
		}
		x, _ = strconv.ParseFloat(at[1], 64)
		y, _ = strconv.ParseFloat(at[2], 64)
		return x, y
	}
	if strings.Contains(seen, `button "OK" at `) {
		x, y := place("field")
		okX, okY := place(`button "OK"`)
		use(map[string]any{"do": "click", "x": x, "y": y}, map[string]any{"do": "type", "text": "Plum"}, map[string]any{"do": "click", "x": okX, "y": okY})
	} else {
		use(map[string]any{"do": "type", "text": "Plum"}, map[string]any{"do": "press", "text": "Enter"})
	}
	if got := answer(); got != "Plum" {
		t.Fatalf("%q", got)
	}

	// An app the owner keeps is neither read nor used.
	answer = fruitWindow(t)
	front := regexp.MustCompile(`(?m)^(.+) is in front\.`).FindStringSubmatch(seen)
	if front == nil {
		t.Fatalf("no program is named as in front: %s", seen)
	}
	program := front[1]
	p.KeepsApp = func(name string) bool { return name == program }
	if seen = use(); !strings.Contains(seen, "keeps "+program+" from you") || strings.Contains(seen, "button") {
		t.Fatal(seen)
	}
	p.KeepsApp = nil
	use(map[string]any{"do": "click", "on": "OK"})
	answer()
}

// The real screen, mouse and keyboard, on a small page of the test's own. It
// takes the mouse for a few seconds, so on a person's computer it runs only
// when asked for with MRCODE_SCREEN_TEST=1.
func TestTheRealScreenMouseAndKeyboard(t *testing.T) {
	use, _ := realScreen(t)
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		t.Skip("a page on Wayland does not know where it lies; the words' test covers the mouse there")
	}
	use()
	if http.DetectContentType(picture) != "image/jpeg" {
		t.Fatal("no picture of the screen")
	}
	browser := findBrowser()
	if browser == "" {
		t.Skip("no browser to try the mouse on")
	}
	profile := t.TempDir()
	started, err := startBrowser(t.Context(), browser, profile, "--use-mock-keychain", "--window-size=700,500", "--window-position=200,120")
	if err != nil {
		t.Fatal(err)
	}
	defer started.kill()
	page := &tab{ctx: t.Context(), wire: started.wire}
	b := &pages{wire: started.wire, run: started}
	time.Sleep(time.Second)
	if err := b.choose(page, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := page.open("data:text/html,<meta charset=utf-8><body style='margin:0;height:3000px'><input id=a style='position:absolute;left:100px;top:100px;width:300px;height:60px'><button id=b style='position:absolute;left:100px;top:200px;width:300px;height:60px' ondblclick='this.title=1'>x</button>"); err != nil {
		t.Fatal(err)
	}
	if err := page.call("Page.bringToFront", nil, nil); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	var at struct{ X, Y, Dpr, Width, Height float64 }
	if err := page.run("({x: screenX, y: screenY + outerHeight - innerHeight, dpr: devicePixelRatio, width: screen.width, height: screen.height})", &at); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "darwin" {
		at.Dpr = 1
	}
	scale := min(1, screenSide/(max(at.Width, at.Height)*at.Dpr)) * at.Dpr
	point := func(do string, x, y float64) map[string]any {
		return map[string]any{"do": do, "x": (at.X + x) * scale, "y": (at.Y + y) * scale}
	}
	text := "Hello مرحبا 👋 (ok)"
	if runtime.GOOS == "linux" {
		text = "Hello مرحبا (ok)" // Chrome on X11 takes no emoji from a keyboard
	}
	use(point("click", 250, 130), map[string]any{"do": "type", "text": text}, point("double_click", 250, 230), map[string]any{"do": "scroll", "text": "down", "x": (at.X + 300) * scale, "y": (at.Y + 300) * scale})
	var now struct {
		Typed, Twice string
		Down         float64
	}
	if err := page.run("({typed: a.value, twice: b.title, down: scrollY})", &now); err != nil {
		t.Fatal(err)
	}
	if now.Typed != text || now.Twice != "1" || now.Down == 0 {
		t.Fatalf("%+v", now)
	}
}

// Keys go to the app in front, so a step that also points somewhere is
// refused: what is checked must be what gets them. An empty name fits all.
func TestScreenStepsSayWhereTheyGo(t *testing.T) {
	at := 5.0
	for _, step := range []screenStep{{Do: "type", Text: "x", X: &at, Y: &at}, {Do: "press", Text: "enter", ToX: &at, ToY: &at}, {Do: "click", On: "  "}} {
		if step.problem(true) == "" {
			t.Errorf("%+v went ahead", step)
		}
	}
	for _, step := range []screenStep{{Do: "type", Text: "x"}, {Do: "type", Text: "x", On: "Name"}, {Do: "press", Text: "enter"}} {
		if why := step.problem(true); why != "" {
			t.Errorf("%+v: %s", step, why)
		}
	}
	p := &Project{KeepsApp: func(name string) bool { return name == "Firefox" || name == "Mail" }}
	if got := p.withoutKept("- Mail: Your bill\n- Notes: List\n- My bank - Firefox"); got != "- Mail: kept from you by the owner\n- Notes: List\n- Firefox: kept from you by the owner" {
		t.Errorf("titles of kept apps: %q", got)
	}
	if got := p.withoutKept("- \n- a\nX - \n"); got != "- \n- a\nX - \n" {
		t.Errorf("short or empty titles: %q", got)
	}
	if !onThisComputer("0.0.0.0") || onThisComputer("8.8.8.8") {
		t.Error("the address many servers print")
	}
}
