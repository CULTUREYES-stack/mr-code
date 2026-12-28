package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png" // the screen arrives as PNG
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CULTUREYES-stack/mr-code/internal/agent"
	"golang.org/x/image/draw"
)

// ComputerAction asks before Mr. Code sees the screen or uses the mouse and
// the keyboard. It is asked below trusted until the owner's own
// rule covers it.
const ComputerAction = "Use this computer"

// WholeComputer names what one yes covers on the card.
const WholeComputer = "this computer's screen, mouse and keyboard"

// screenSide is the longest side of the picture the model points in.
const screenSide = 1280

// screenArea is one screen, where it lies beside the others.
type screenArea struct{ X, Y, Width, Height float64 }

// screenWord is a button, a field or a text of the app in front, as the
// system names it to those who cannot see the screen. X and Y are its middle.
type screenWord struct {
	Kind, Name, Value string
	X, Y              float64
	// NoPlace says the system does not tell where it is. use clicks it through
	// the app itself, where the system has a way; nil means with the mouse.
	NoPlace bool
	use     func(do string) error
}

type screenStep struct {
	Do   string   `json:"do"`
	On   string   `json:"on,omitempty"`
	X    *float64 `json:"x,omitempty"`
	Y    *float64 `json:"y,omitempty"`
	ToX  *float64 `json:"to_x,omitempty"`
	ToY  *float64 `json:"to_y,omitempty"`
	Text string   `json:"text,omitempty"`
}

func (s screenStep) String() string {
	out := strings.ReplaceAll(s.Do, "_", " ")
	if s.On != "" {
		out += fmt.Sprintf(" on %q", s.On)
	}
	if s.X != nil && s.Y != nil {
		out += fmt.Sprintf(" at %.0f,%.0f", *s.X, *s.Y)
	}
	if s.ToX != nil && s.ToY != nil {
		out += fmt.Sprintf(" to %.0f,%.0f", *s.ToX, *s.ToY)
	}
	if s.Text != "" {
		out += fmt.Sprintf(" %q", s.Text)
	}
	return out
}

func (p *Project) computerTool() agent.Tool {
	words := func(text string) map[string]any { return map[string]any{"type": "string", "description": text} }
	at := func(text string) map[string]any { return map[string]any{"type": "number", "description": text} }
	return tool("computer", "Use this computer's screen and its apps, with the mouse and keyboard. No steps: only look.\n- Name a button or field in on, or point with x and y in the last picture.\n- For what needs an app's window. Files, commands and websites have their own tools.\n- Terminal windows, passwords and the system's own permission questions are the owner's.\n- A step that sends, pays, publishes or deletes needs the owner's yes in words first. No way to ask here: leave it and say so.", map[string]any{
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{
			"screen": map[string]any{"type": "integer", "minimum": 1, "description": "Which screen to look at when there are more: 1 is the main one. Empty keeps the last one"},
			"steps": map[string]any{"type": "array", "description": "What to do, in order, before the picture. None only looks", "items": map[string]any{
				"type": "object", "required": []string{"do"}, "additionalProperties": false, "properties": map[string]any{
					"do":   map[string]any{"type": "string", "enum": []string{"open", "click", "double_click", "right_click", "move", "drag", "type", "press", "scroll", "wait"}},
					"on":   words("For click, double_click, right_click, move, type and scroll: the words of a button, field or text of the app in front, instead of x and y"),
					"x":    at("Where in the last picture, from the left"),
					"y":    at("Where in the last picture, from the top"),
					"to_x": at("For drag: where to let go"),
					"to_y": at("For drag: where to let go"),
					"text": words("For open: the app's name. For type: the words. For press: a key or a combination (Enter, Escape, cmd+s, ctrl+c). For scroll: up or down. For wait: the seconds"),
				}}},
		}}, p.computer)
}

func (p *Project) computer(ctx context.Context, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Screen int
		Steps  []screenStep
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	refuse := func(text string) (agent.ToolResult, error) {
		return agent.ToolResult{Content: text, IsError: true}, nil
	}
	if p.ApproveCommand == nil {
		return agent.ToolResult{}, errors.New("using this computer needs the owner's approval")
	}
	p.browsing.Lock()
	defer p.browsing.Unlock()
	for _, step := range a.Steps {
		if problem := step.problem(p.sawScreen > 0); problem != "" {
			return refuse("Nothing was done: " + problem)
		}
		if step.Do == "open" && p.kept(step.Text) {
			return refuse("Nothing was done: the owner keeps " + step.Text + " from you. Do without it, or tell them why it is needed.")
		}
		if step.X != nil && a.Screen > 0 && a.Screen != p.sawScreen {
			return refuse(fmt.Sprintf("Nothing was done: x and y belong to the last picture, of screen %d. Look at screen %d first, with no steps.", p.sawScreen, a.Screen))
		}
	}
	if a.Screen < 1 {
		a.Screen = max(1, p.sawScreen)
	}
	detail := "Look at the screen: the picture goes to your model, with everything that is open on it"
	for _, step := range a.Steps {
		detail += "\n- " + step.String()
	}
	ok, err := p.ApproveCommand(ctx, ComputerAction, detail)
	if err != nil {
		return agent.ToolResult{}, err
	}
	if !ok {
		return refuse("The owner said no to using this computer. Nothing was seen or done.")
	}
	areas, missing, err := screenReady(ctx, len(a.Steps) > 0)
	if err != nil || missing != "" {
		return agent.ToolResult{Content: missing, IsError: true}, err
	}
	if a.Screen > len(areas) {
		return refuse(fmt.Sprintf("Nothing was done: there is no screen %d here; there are %d.", a.Screen, len(areas)))
	}
	area := areas[a.Screen-1]
	scale := min(1, screenSide/max(area.Width, area.Height))
	may := func(program string, host bool) error {
		if err := offLimits(program, host); err != nil {
			return err
		}
		if p.kept(program) {
			return fmt.Errorf("the owner keeps %s from you; go on without it, or say why it is needed", program)
		}
		return nil
	}
	did, stuck := 0, ""
	for _, step := range a.Steps {
		inside := area.place(scale, step.X, step.Y) && area.place(scale, step.ToX, step.ToY)
		var err error
		switch {
		case !inside:
			err = fmt.Errorf("that point is outside the picture, which is %.0f by %.0f", area.Width*scale, area.Height*scale)
		case step.On != "":
			err = onWord(ctx, step, may)
		case step.Do == "wait":
			seconds, _ := strconv.ParseFloat(step.Text, 64)
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(seconds * float64(time.Second))):
			}
		default:
			err = screenDo(ctx, step, may)
		}
		if ctx.Err() != nil {
			return agent.ToolResult{}, ctx.Err()
		}
		if err != nil {
			stuck = fmt.Sprintf("Stopped at step %d (%s): %v", did+1, step.Do, err)
			break
		}
		did++
		// The screen needs a moment to show what a step did.
		time.Sleep(300 * time.Millisecond)
	}
	folder, err := os.MkdirTemp("", "mrcode-screen-")
	if err != nil {
		return agent.ToolResult{}, err
	}
	defer os.RemoveAll(folder)
	file := filepath.Join(folder, "screen.png")
	windows, err := screenPicture(ctx, file, area)
	if err != nil {
		if ctx.Err() != nil {
			return agent.ToolResult{}, ctx.Err()
		}
		return refuse("The screen could not be seen: " + err.Error())
	}
	picture, size, err := smallerScreen(file, int(area.Width*scale+0.5), int(area.Height*scale+0.5))
	if err != nil {
		return agent.ToolResult{}, err
	}
	p.sawScreen = a.Screen
	result := agent.ToolResult{IsError: stuck != ""}
	out := fmt.Sprintf("Screen %d of %d, as a picture of %s. Point with x and y in it.", a.Screen, len(areas), size)
	if len(a.Steps) > 0 {
		out += fmt.Sprintf("\nSteps done: %d of %d", did, len(a.Steps))
	}
	if stuck != "" {
		out += "\n" + stuck
	}
	out += p.keep(&result, picture, "screen.jpg")
	result.Content = out + "\nOpen windows, the front one first:\n" + p.withoutKept(windows) + "\n" + wordList(ctx, may, area, scale)
	return result, ctx.Err()
}

// withoutKept leaves out the titles of the apps the owner keeps. A line is
// "- App: title", or on some desktops the title alone, which ends in the app.
func (p *Project) withoutKept(windows string) string {
	lines := strings.Split(windows, "\n")
	for i, line := range lines {
		name := strings.TrimPrefix(line, "- ")
		app, _, _ := strings.Cut(name, ": ")
		from := 0
		if at := strings.LastIndex(name, " - "); at >= 0 {
			from = max(from, at+len(" - "))
		}
		if at := strings.LastIndex(name, " — "); at >= 0 {
			from = max(from, at+len(" — "))
		}
		last := name[from:]
		for _, app := range []string{app, last} {
			if strings.TrimSpace(app) != "" && p.kept(app) {
				lines[i] = "- " + app + ": kept from you by the owner"
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}

// kept reports an app the owner keeps from Mr. Code.
func (p *Project) kept(program string) bool {
	return p.KeepsApp != nil && p.KeepsApp(program)
}

// place turns a point in the picture into one among the screens, and says
// whether it lies on this one.
func (s screenArea) place(scale float64, x, y *float64) bool {
	if x == nil || y == nil {
		return true
	}
	*x, *y = *x/scale, *y/scale
	if *x >= s.Width || *y >= s.Height {
		return false
	}
	*x, *y = *x+s.X, *y+s.Y
	return true
}

// wordList is the app in front as words, with each place in the picture.
func wordList(ctx context.Context, may func(string, bool) error, area screenArea, scale float64) string {
	program, words, err := screenWords(ctx, may)
	if err != nil {
		return "The app in front is not given as words: " + err.Error() + "."
	}
	var lines []string
	for _, word := range words {
		line := "- " + word.Kind
		if word.Name != "" {
			line += fmt.Sprintf(" %q", word.Name)
		}
		if word.Value != "" && word.Value != word.Name {
			line += fmt.Sprintf(" holds %q", word.Value)
		}
		if !word.NoPlace {
			x, y := (word.X-area.X)*scale, (word.Y-area.Y)*scale
			if x < 0 || y < 0 || x >= area.Width*scale || y >= area.Height*scale {
				continue
			}
			line += fmt.Sprintf(" at %.0f,%.0f", x, y)
		}
		if len(lines) == 0 || lines[len(lines)-1] != line {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return program + " is in front and gives no words; only the picture shows it. A model that reads no pictures says so to the owner instead of guessing."
	}
	if len(words) >= mostWords {
		lines = append(lines, "- and more; scroll or open the part you need")
	}
	return program + " is in front. On it, as words:\n" + strings.Join(lines, "\n")
}

// mostWords is how many buttons, fields and texts one look names.
const mostWords = 250

// onWord does a step on what is called by those words in the app in front.
func onWord(ctx context.Context, step screenStep, may func(string, bool) error) error {
	program, words, err := screenWords(ctx, may)
	if err != nil {
		return err
	}
	word := findWord(words, step.On)
	if word == nil {
		return fmt.Errorf("nothing in %s is called %q", program, step.On)
	}
	click := step
	if step.Do == "type" {
		click.Do, click.Text = "click", ""
	}
	taken := false
	if word.use != nil && (step.Do == "click" || step.Do == "type") {
		err = word.use(step.Do)
		taken = err == nil
	}
	switch {
	case taken:
	case word.NoPlace && err != nil:
		return err
	case word.NoPlace:
		return fmt.Errorf("this system does not say where %q is, so it can only be clicked or typed in", step.On)
	default:
		click.On, click.X, click.Y = "", &word.X, &word.Y
		err = screenDo(ctx, click, may)
	}
	if err != nil || step.Do != "type" {
		return err
	}
	time.Sleep(200 * time.Millisecond)
	return screenDo(ctx, screenStep{Do: "type", Text: step.Text}, may)
}

// findWord is what a person would mean by those words: the exact name before
// one that holds it, and what can be used before plain text.
func findWord(words []screenWord, want string) *screenWord {
	clean := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	want = clean(want)
	for _, fits := range []func(string) bool{func(s string) bool { return s == want }, func(s string) bool { return strings.Contains(s, want) }} {
		for _, text := range []bool{false, true} {
			for i := range words {
				if (words[i].Kind == "text") == text && fits(clean(words[i].Name)) {
					return &words[i]
				}
			}
		}
	}
	for i := range words {
		// A field without a name is called what it is.
		if words[i].Kind == want {
			return &words[i]
		}
	}
	return nil
}

// problem says what is missing in a step before anything is done.
func (s screenStep) problem(seen bool) string {
	inside := func(values ...*float64) bool {
		for _, v := range values {
			if v == nil || *v < 0 {
				return false
			}
		}
		return true
	}
	if s.On != "" {
		switch s.Do {
		case "click", "double_click", "right_click", "move", "type", "scroll":
		default:
			return "on belongs to click, double_click, right_click, move, type and scroll."
		}
		if s.X != nil || s.Y != nil {
			return "give on, or x and y, not both."
		}
	}
	if s.On != "" && strings.TrimSpace(s.On) == "" {
		return "on needs the words of the button or field."
	}
	if (s.Do == "type" || s.Do == "press") && (s.X != nil || s.Y != nil || s.ToX != nil || s.ToY != nil) {
		return s.Do + " goes to the app in front, not to a point: click there first, or name the field in on."
	}
	switch s.Do {
	case "click", "double_click", "right_click", "move", "drag":
		if s.On != "" {
			break
		}
		if !inside(s.X, s.Y) || s.Do == "drag" && !inside(s.ToX, s.ToY) {
			return s.Do + " needs on, or x and y (and to_x and to_y for drag) in the last picture."
		}
		if !seen {
			return "look first: call computer with no steps, then point in the picture it gives."
		}
	case "scroll":
		if s.Text != "up" && s.Text != "down" || (s.X != nil || s.Y != nil) && !inside(s.X, s.Y) {
			return "scroll needs text up or down, and both x and y when it has one."
		}
	case "open":
		if strings.TrimSpace(s.Text) == "" || strings.HasPrefix(s.Text, "-") || strings.ContainsAny(s.Text, `/\"'`+"\n") {
			return "open needs the app's name alone, such as Calendar."
		}
		if terminalName(s.Text) {
			return "a terminal is the owner's own place; commands run with run_command."
		}
	case "type":
		if s.Text == "" {
			return "type needs the words in text."
		}
	case "press":
		if _, _, err := keyCombo(s.Text); err != nil {
			return err.Error()
		}
	case "wait":
		if seconds, err := strconv.ParseFloat(s.Text, 64); err != nil || seconds < 0 || seconds > 60 {
			return "wait needs the seconds in text, up to 60."
		}
	default:
		return fmt.Sprintf("there is no step %q. The steps: open, click, double_click, right_click, move, drag, type, press, scroll, wait.", s.Do)
	}
	if (s.ToX != nil || s.ToY != nil) && s.Do != "drag" {
		return "to_x and to_y belong to drag."
	}
	return ""
}

// terminals are the programs a person types commands in, and answers Mr. Code
// in: his own cards are there, and he never answers them himself.
var terminals = []string{"terminal", "iterm", "iterm2", "ghostty", "kitty", "wezterm", "wezterm-gui", "alacritty", "warp", "hyper", "tabby", "rio", "cmd", "command prompt", "powershell", "pwsh", "windowsterminal", "windows terminal", "wt", "conhost", "openconsole", "mintty", "gnome-terminal", "gnome-terminal-server", "ptyxis", "kgx", "konsole", "xterm", "uxterm", "urxvt", "st", "foot", "tilix", "terminator", "xfce4-terminal", "lxterminal", "mate-terminal", "qterminal", "x-terminal-emulator", "mrcode", "tmux", "screen"}

// systemAsks are the programs that put a password or a permission to the owner.
var systemAsks = []string{"securityagent", "usernotificationcenter", "coreauthd", "universalaccessauthwarn", "consent", "credentialuibroker", "polkit-gnome-authentication-agent-1", "polkit-kde-authentication-agent-1", "gcr-prompter", "pinentry"}

func oneOf(name string, names []string) bool {
	return slices.Contains(names, AppName(name))
}

// AppName is a program's name the way the owner's list holds it.
func AppName(name string) string {
	return strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".exe"), ".app")
}

// RunningApps names the apps that have a window open now.
func RunningApps(ctx context.Context) []string {
	var apps []string
	for _, name := range windowApps(ctx) {
		if offLimits(name, false) == nil && !slices.Contains(apps, name) {
			apps = append(apps, name)
		}
	}
	return apps
}

func terminalName(name string) bool { return oneOf(name, terminals) }

// offLimits says why a step may not reach the program it would land on. An
// unknown one is refused: a step never lands where nobody can say.
func offLimits(program string, host bool) error {
	switch {
	case strings.TrimSpace(program) == "":
		return errors.New("nothing says which app this would reach, so it was not done")
	case host || terminalName(program):
		return fmt.Errorf("%s is where the owner types and answers you; that window is theirs. Bring another app to the front with open", program)
	case oneOf(program, systemAsks):
		return fmt.Errorf("%s is the system asking the owner for a password or a permission; only they answer it. Say that it waits for them", program)
	}
	return nil
}

// keyCombo splits "cmd+shift+s" into its held keys and the key itself, by the
// names every system's own table knows.
func keyCombo(text string) (held []string, key string, err error) {
	parts := strings.Split(strings.ToLower(strings.ReplaceAll(text, " ", "")), "+")
	if strings.HasSuffix(text, "+") && len(parts) > 1 {
		// "ctrl++" presses the plus key.
		parts = append(parts[:len(parts)-2], "+")
	}
	same := map[string]string{"command": "cmd", "super": "cmd", "win": "cmd", "meta": "cmd", "control": "ctrl", "option": "alt", "opt": "alt", "return": "enter", "esc": "escape", "del": "delete", "up": "arrowup", "down": "arrowdown", "left": "arrowleft", "right": "arrowright", "+": "="}
	for i, part := range parts {
		if known, ok := same[part]; ok {
			part = known
		}
		if i < len(parts)-1 {
			if part != "cmd" && part != "ctrl" && part != "alt" && part != "shift" {
				return nil, "", fmt.Errorf("%q is not a key that is held; use cmd, ctrl, alt or shift", part)
			}
			held = append(held, part)
			continue
		}
		key = part
	}
	if _, known := pressable[key]; !known {
		return nil, "", fmt.Errorf("the key %q is not known; use a letter, a number, Enter, Tab, Escape, Space, Backspace, Delete, Home, End, PageUp, PageDown, the arrows or F1 to F12", text)
	}
	return held, key, nil
}

// smallerScreen is the screen's picture at the size the model points in.
func smallerScreen(file string, width, height int) ([]byte, string, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, "", err
	}
	full, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "", err
	}
	small := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(small, small.Bounds(), full, full.Bounds(), draw.Src, nil)
	var out bytes.Buffer
	err = jpeg.Encode(&out, small, &jpeg.Options{Quality: 80})
	return out.Bytes(), fmt.Sprintf("%d by %d", width, height), err
}

// pressable holds each key by name: its code on a Mac, on Windows, and its
// name for X11.
var pressable = map[string]struct {
	mac, windows int
	x11          string
}{
	"enter": {36, 0x0D, "Return"}, "tab": {48, 0x09, "Tab"}, "escape": {53, 0x1B, "Escape"}, "space": {49, 0x20, "space"},
	"backspace": {51, 0x08, "BackSpace"}, "delete": {117, 0x2E, "Delete"}, "home": {115, 0x24, "Home"}, "end": {119, 0x23, "End"},
	"pageup": {116, 0x21, "Prior"}, "pagedown": {121, 0x22, "Next"},
	"arrowleft": {123, 0x25, "Left"}, "arrowright": {124, 0x27, "Right"}, "arrowdown": {125, 0x28, "Down"}, "arrowup": {126, 0x26, "Up"},
	"f1": {122, 0x70, "F1"}, "f2": {120, 0x71, "F2"}, "f3": {99, 0x72, "F3"}, "f4": {118, 0x73, "F4"}, "f5": {96, 0x74, "F5"}, "f6": {97, 0x75, "F6"},
	"f7": {98, 0x76, "F7"}, "f8": {100, 0x77, "F8"}, "f9": {101, 0x78, "F9"}, "f10": {109, 0x79, "F10"}, "f11": {103, 0x7A, "F11"}, "f12": {111, 0x7B, "F12"},
	"a": {0, 0x41, "a"}, "b": {11, 0x42, "b"}, "c": {8, 0x43, "c"}, "d": {2, 0x44, "d"}, "e": {14, 0x45, "e"}, "f": {3, 0x46, "f"}, "g": {5, 0x47, "g"},
	"h": {4, 0x48, "h"}, "i": {34, 0x49, "i"}, "j": {38, 0x4A, "j"}, "k": {40, 0x4B, "k"}, "l": {37, 0x4C, "l"}, "m": {46, 0x4D, "m"}, "n": {45, 0x4E, "n"},
	"o": {31, 0x4F, "o"}, "p": {35, 0x50, "p"}, "q": {12, 0x51, "q"}, "r": {15, 0x52, "r"}, "s": {1, 0x53, "s"}, "t": {17, 0x54, "t"}, "u": {32, 0x55, "u"},
	"v": {9, 0x56, "v"}, "w": {13, 0x57, "w"}, "x": {7, 0x58, "x"}, "y": {16, 0x59, "y"}, "z": {6, 0x5A, "z"},
	"0": {29, 0x30, "0"}, "1": {18, 0x31, "1"}, "2": {19, 0x32, "2"}, "3": {20, 0x33, "3"}, "4": {21, 0x34, "4"}, "5": {23, 0x35, "5"}, "6": {22, 0x36, "6"},
	"7": {26, 0x37, "7"}, "8": {28, 0x38, "8"}, "9": {25, 0x39, "9"},
	"-": {27, 0xBD, "minus"}, "=": {24, 0xBB, "equal"}, ",": {43, 0xBC, "comma"}, ".": {47, 0xBE, "period"}, "/": {44, 0xBF, "slash"},
}
