package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// desktop is how programs reach the screen here: X11 lets them, Sway has
// commands of its own, and any other Wayland desktop asks the owner first.
func desktop() string {
	switch {
	case os.Getenv("SWAYSOCK") != "":
		return "sway"
	case os.Getenv("WAYLAND_DISPLAY") != "" || strings.EqualFold(os.Getenv("XDG_SESSION_TYPE"), "wayland"):
		return "portal"
	case os.Getenv("DISPLAY") != "":
		return "x11"
	}
	return ""
}

// screenProgram is the first program here that takes a picture of the screen.
func screenProgram(file string) []string {
	for _, program := range [][]string{{"maim", file}, {"scrot", "-o", file}, {"import", "-window", "root", file}, {"gnome-screenshot", "-f", file}} {
		if _, err := exec.LookPath(program[0]); err == nil {
			return program
		}
	}
	return nil
}

// tell runs one of the desktop's own programs and gives what it said.
func tell(ctx context.Context, program string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, program, args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func xdo(ctx context.Context, args ...string) (string, error) { return tell(ctx, "xdotool", args...) }

// lacks names the programs a desktop needs that are not installed.
func lacks(programs ...string) (need []string) {
	for _, program := range programs {
		if _, err := exec.LookPath(program); err != nil {
			need = append(need, program)
		}
	}
	return need
}

func screenReady(ctx context.Context, _ bool) (areas []screenArea, missing string, err error) {
	var need []string
	switch desktop() {
	case "":
		return nil, "There is no screen here: Mr. Code runs on a computer without a desktop.", nil
	case "portal":
		if given == nil || !given.alive() {
			if given, err = askPortal(ctx); err != nil {
				given = nil
				if ctx.Err() != nil {
					return nil, "", ctx.Err()
				}
				return nil, "Nothing was seen or done. This desktop (Wayland) asks the owner first, and the answer was: " + err.Error() + ".\nGNOME and KDE ask in a window of their own. Elsewhere it works in Sway, or in an X11 session.", nil
			}
		}
		return []screenArea{given.area}, "", nil
	case "sway":
		need = lacks("swaymsg", "grim", "wtype")
	case "x11":
		need = lacks("xdotool", "xwininfo", "xmodmap")
		for i, name := range need {
			switch name {
			case "xwininfo":
				need[i] = "xwininfo (in x11-utils)"
			case "xmodmap":
				need[i] = "xmodmap (in x11-xserver-utils)"
			}
		}
		if screenProgram("") == nil {
			need = append(need, "scrot")
		}
	}
	if len(need) > 0 {
		return nil, "Using the screen here needs " + strings.Join(need, " and ") + ", which this computer does not have. Ask the owner whether to install it with their package manager.", nil
	}
	if desktop() == "sway" {
		areas, err = swayScreens(ctx)
	} else {
		areas, err = xScreens(ctx)
	}
	return areas, "", err
}

var xMonitor = regexp.MustCompile(`(?m)^\s*\d+: \+?(\*?)\S*\s+(\d+)/\d+x(\d+)/\d+\+(-?\d+)\+(-?\d+)`)

// xMonitors reads xrandr's list, the main screen first.
func xMonitors(said string) (areas []screenArea) {
	for _, m := range xMonitor.FindAllStringSubmatch(said, -1) {
		var n [4]float64
		for i := range n {
			n[i], _ = strconv.ParseFloat(m[i+2], 64)
		}
		area := screenArea{X: n[2], Y: n[3], Width: n[0], Height: n[1]}
		if m[1] == "*" {
			areas = append([]screenArea{area}, areas...)
		} else {
			areas = append(areas, area)
		}
	}
	return areas
}

func xScreens(ctx context.Context) ([]screenArea, error) {
	if said, err := tell(ctx, "xrandr", "--listmonitors"); err == nil {
		if areas := xMonitors(said); len(areas) > 0 {
			return areas, nil
		}
	}
	// Without xrandr all screens are one wide picture.
	var all screenArea
	size, err := xdo(ctx, "getdisplaygeometry")
	if err == nil {
		_, err = fmt.Sscan(size, &all.Width, &all.Height)
	}
	return []screenArea{all}, err
}

// swayNode is a screen, a group or a window in Sway's own tree.
type swayNode struct {
	Type, Name string
	Rect       screenArea
	WindowRect screenArea `json:"window_rect"`
	Pid        int
	AppID      string                 `json:"app_id"`
	Window     struct{ Class string } `json:"window_properties"`
	Focused    bool
	Visible    bool
	Nodes      []swayNode
	Floating   []swayNode `json:"floating_nodes"`
	Active     bool
}

func (n swayNode) calls() string {
	if n.AppID != "" {
		return n.AppID
	}
	return n.Window.Class
}

func (n swayNode) windows() (all []swayNode) {
	if n.Pid > 0 {
		all = append(all, n)
	}
	for _, inside := range append(append([]swayNode{}, n.Nodes...), n.Floating...) {
		all = append(all, inside.windows()...)
	}
	return all
}

func sway(ctx context.Context, kind string, into any) error {
	out, err := exec.CommandContext(ctx, "swaymsg", "-r", "-t", kind).Output()
	if err != nil {
		return err
	}
	return json.Unmarshal(out, into)
}

func swayScreens(ctx context.Context) (areas []screenArea, err error) {
	var screens []swayNode
	if err := sway(ctx, "get_outputs", &screens); err != nil {
		return nil, err
	}
	for _, screen := range screens {
		if screen.Active {
			areas = append(areas, screen.Rect)
		}
	}
	// Sway has no main screen; the one at the corner comes first.
	slices.SortFunc(areas, func(a, b screenArea) int { return cmp.Or(cmp.Compare(a.X, b.X), cmp.Compare(a.Y, b.Y)) })
	if len(areas) == 0 {
		return nil, errors.New("sway names no screen that is on")
	}
	return areas, nil
}

// frontNow is the program that has the keyboard, its pid, and where its
// window's own corner lies, when the desktop says so.
func frontNow(ctx context.Context, may func(string, bool) error) (program string, pid int, corner *[2]float64, err error) {
	var host bool
	switch desktop() {
	case "sway":
		var tree swayNode
		if err := sway(ctx, "get_tree", &tree); err != nil {
			return "", 0, nil, err
		}
		for _, window := range tree.windows() {
			if window.Focused {
				program, host = programOfPID(window.Pid, window.calls())
				pid, corner = window.Pid, &[2]float64{window.Rect.X + window.WindowRect.X, window.Rect.Y + window.WindowRect.Y}
			}
		}
	case "x11":
		window, err := xdo(ctx, "getactivewindow")
		if err != nil {
			return "", 0, nil, errors.New("no window is in front; bring an app there with open")
		}
		if reader, err := openReader(ctx); err == nil {
			// Only to learn whether the desktop itself asks something.
			one, asks := reader.front(0)
			_ = reader.bus.Close()
			if asks != nil && isShell(one.name) {
				return "", 0, nil, asks
			}
		}
		program, pid, host = xProgram(ctx, window)
		where, _ := xdo(ctx, "getwindowgeometry", "--shell", window)
		var x, y float64
		for _, line := range strings.Split(where, "\n") {
			_, _ = fmt.Sscanf(line, "X=%f", &x)
			_, _ = fmt.Sscanf(line, "Y=%f", &y)
		}
		corner = &[2]float64{x, y}
	default:
		reader, err := openReader(ctx)
		if err != nil {
			return "", 0, nil, err
		}
		defer reader.bus.Close()
		front, err := reader.front(0)
		if err != nil {
			return "", 0, nil, err
		}
		pid = front.pid
		program, host = programOfPID(front.pid, front.name)
	}
	return program, pid, corner, may(program, host)
}

var xWindow = regexp.MustCompile(`(?m)^\s+(0x[0-9a-f]+)`)

// xUnder names the program under the pointer. The window found there is often
// the frame the desktop put around the app's own.
func xUnder(ctx context.Context, window string) (string, bool) {
	program, pid, host := xProgram(ctx, window)
	if pid > 0 || program != "" {
		return program, host
	}
	tree, _ := tell(ctx, "xwininfo", "-id", window, "-tree")
	_, inside, _ := strings.Cut(tree, "child")
	for _, m := range xWindow.FindAllStringSubmatch(inside, 40) {
		if program, pid, host := xProgram(ctx, m[1]); pid > 0 {
			return program, host
		}
	}
	return "", false
}

// xProgram names the program an X11 window belongs to.
func xProgram(ctx context.Context, window string) (string, int, bool) {
	class, _ := xdo(ctx, "getwindowclassname", window)
	said, err := xdo(ctx, "getwindowpid", window)
	pid, convErr := strconv.Atoi(said)
	if err != nil || convErr != nil {
		return class, 0, false
	}
	program, host := programOfPID(pid, class)
	return program, pid, host
}

func screenWords(ctx context.Context, may func(string, bool) error) (string, []screenWord, error) {
	program, pid, corner, err := frontNow(ctx, may)
	if err != nil {
		return "", nil, err
	}
	reader, err := openReader(ctx)
	if err != nil {
		return "", nil, err
	}
	// The words are used within this step; the channel closes with it.
	context.AfterFunc(ctx, func() { _ = reader.bus.Close() })
	front, err := reader.front(pid)
	if err != nil {
		return program, nil, err
	}
	return program, reader.words(front.window, corner), nil
}

func windowApps(ctx context.Context) (apps []string) {
	switch desktop() {
	case "sway":
		var tree swayNode
		_ = sway(ctx, "get_tree", &tree)
		for _, window := range tree.windows() {
			name, _ := programOfPID(window.Pid, window.calls())
			apps = append(apps, name)
		}
	case "x11":
		all, _ := xdo(ctx, "search", "--onlyvisible", "--name", ".")
		for _, window := range strings.Fields(all) {
			if name, pid, _ := xProgram(ctx, window); pid > 0 {
				apps = append(apps, name)
			}
		}
	case "portal":
		reader, err := openReader(ctx)
		if err != nil {
			return nil
		}
		defer reader.bus.Close()
		for _, window := range reader.windows() {
			if !isShell(window.name) {
				name, _ := programOfPID(window.pid, window.name)
				apps = append(apps, name)
			}
		}
	}
	return apps
}

func screenDo(ctx context.Context, step screenStep, may func(string, bool) error) error {
	if step.Do == "open" {
		return openApp(ctx, step.Text)
	}
	var points [][2]float64
	for _, at := range [][2]*float64{{step.X, step.Y}, {step.ToX, step.ToY}} {
		if at[0] != nil {
			points = append(points, [2]float64{*at[0], *at[1]})
		}
	}
	if len(points) == 0 {
		if _, _, _, err := frontNow(ctx, may); err != nil {
			return err
		}
	}
	switch desktop() {
	case "sway":
		return swayDo(ctx, step, points, may)
	case "x11":
		return xDo(ctx, step, points, may)
	}
	if len(points) > 0 {
		if err := given.reaches(ctx, may); err != nil {
			return err
		}
	}
	return given.do(ctx, step)
}

// reaches says whether a click would land in the app in front. Wayland tells
// no program what lies under the mouse, so that app has to fill the screen.
func (d *portal) reaches(ctx context.Context, may func(string, bool) error) error {
	if _, _, _, err := frontNow(ctx, may); err != nil {
		return err
	}
	if d.many {
		return errors.New("with more than one screen, this desktop does not say which window a click would reach. Name the button or field in on instead")
	}
	reader, err := openReader(ctx)
	if err != nil {
		return err
	}
	defer reader.bus.Close()
	front, err := reader.front(0)
	if err != nil {
		return err
	}
	for _, window := range reader.windows() {
		if _, _, width, height := reader.box(window.window); window.pid == front.pid && width >= d.area.Width-120 && height >= d.area.Height-120 {
			return nil
		}
	}
	return errors.New("this desktop does not say which window a click would reach. Name the button or field in on instead, or make the app fill the screen first: press cmd+arrowup on GNOME, cmd+pageup on KDE")
}

func swayDo(ctx context.Context, step screenStep, points [][2]float64, may func(string, bool) error) error {
	var tree swayNode
	if err := sway(ctx, "get_tree", &tree); err != nil {
		return err
	}
	for _, at := range points {
		// Every window at that place counts: one may lie over another.
		for _, window := range tree.windows() {
			if r := window.Rect; window.Visible && at[0] >= r.X && at[1] >= r.Y && at[0] < r.X+r.Width && at[1] < r.Y+r.Height {
				if err := may(programOfPID(window.Pid, window.calls())); err != nil {
					return err
				}
			}
		}
	}
	mouse := func(words ...string) error {
		_, err := tell(ctx, "swaymsg", append([]string{"seat", "-", "cursor"}, words...)...)
		return err
	}
	move := func(at [2]float64) error { return mouse("set", strconv.Itoa(int(at[0])), strconv.Itoa(int(at[1]))) }
	click := func(button string, times int) (err error) {
		for i := 0; i < times && err == nil; i++ {
			if err = mouse("press", button); err == nil {
				err = mouse("release", button)
			}
		}
		return err
	}
	if len(points) > 0 {
		if err := move(points[0]); err != nil {
			return err
		}
	}
	switch step.Do {
	case "click":
		return click("button1", 1)
	case "right_click":
		return click("button3", 1)
	case "double_click":
		return click("button1", 2)
	case "scroll":
		return click(map[string]string{"up": "button4", "down": "button5"}[step.Text], 8)
	case "drag":
		err := mouse("press", "button1")
		for i := 1.0; i <= 10 && err == nil; i++ {
			err = move([2]float64{points[0][0] + (points[1][0]-points[0][0])*i/10, points[0][1] + (points[1][1]-points[0][1])*i/10})
		}
		// Let go also when the owner stops it.
		_, lifted := tell(context.WithoutCancel(ctx), "swaymsg", "seat", "-", "cursor", "release", "button1")
		return errors.Join(err, lifted)
	case "type":
		_, err := tell(ctx, "wtype", append(slices.Clone(swayReady), "-d", "12", "--", step.Text)...)
		return err
	case "press":
		held, key, err := keyCombo(step.Text)
		if err != nil {
			return err
		}
		args := slices.Clone(swayReady)
		for _, name := range held {
			args = append(args, "-M", swayMods[name])
		}
		args = append(args, "-k", pressable[key].x11)
		for _, name := range held {
			args = append(args, "-m", swayMods[name])
		}
		_, err = tell(ctx, "wtype", args...)
		return err
	}
	return nil
}

// swayReady lets the app take up the new keyboard; it loses the first key otherwise.
var swayReady = []string{"-s", "150", "-M", "shift", "-m", "shift", "-s", "150"}

var swayMods = map[string]string{"cmd": "logo", "ctrl": "ctrl", "alt": "alt", "shift": "shift"}

func xDo(ctx context.Context, step screenStep, points [][2]float64, may func(string, bool) error) error {
	spot := func(at [2]float64) []string {
		return []string{"mousemove", strconv.Itoa(int(at[0])), strconv.Itoa(int(at[1]))}
	}
	for i := len(points) - 1; i >= 0; i-- {
		// The pointer goes there first: X11 then says which window is under it.
		said, err := xdo(ctx, append(spot(points[i]), "getmouselocation", "--shell")...)
		if err != nil {
			return err
		}
		_, window, _ := strings.Cut(said, "WINDOW=")
		if err := may(xUnder(ctx, strings.TrimSpace(window))); err != nil {
			return err
		}
	}
	var args []string
	switch step.Do {
	case "move":
		return nil
	case "click":
		args = []string{"click", "1"}
	case "right_click":
		args = []string{"click", "3"}
	case "double_click":
		args = []string{"click", "--repeat", "2", "--delay", "80", "1"}
	case "drag":
		args = append(append([]string{"mousedown", "1"}, spot(points[1])...), "sleep", "0.2", "mouseup", "1")
	case "scroll":
		args = []string{"click", "--repeat", "8", map[string]string{"up": "4", "down": "5"}[step.Text]}
	case "type":
		return xType(ctx, step.Text)
	case "press":
		held, key, err := keyCombo(step.Text)
		if err != nil {
			return err
		}
		for i := range held {
			if held[i] == "cmd" {
				held[i] = "super"
			}
		}
		args = []string{"key", "--clearmodifiers", strings.Join(append(held, pressable[key].x11), "+")}
	}
	_, err := xdo(ctx, args...)
	return err
}

var xFreeKey = regexp.MustCompile(`(?m)^keycode +(\d{2,3}) =[ \t]*$`)

// xType types text. X11 only types letters that some key holds, so the others
// are lent keys nobody uses, all before the typing: xdotool lends one key to
// each letter in turn, and an app that looks late finds the next letter on it.
func xType(ctx context.Context, text string) error {
	keys, _ := tell(ctx, "xmodmap", "-pke")
	free := xFreeKey.FindAllStringSubmatch(keys, 64)
	odd := func(r rune) bool { return r > 126 }
	if len(free) == 0 || !strings.ContainsFunc(text, odd) {
		_, err := xdo(ctx, "type", "--delay", "12", "--", text)
		return err
	}
	for letters := []rune(text); len(letters) > 0; {
		lent := map[rune]string{' ': "space"}
		var lend, back []string
		now := 0
		for ; now < len(letters); now++ {
			letter := letters[now]
			if !odd(letter) || lent[letter] != "" {
				continue
			}
			if len(back)/2 == len(free) {
				break
			}
			key := free[len(back)/2][1]
			lent[letter] = key
			lend = append(lend, "-e", fmt.Sprintf("keycode %s = U%04X", key, letter))
			back = append(back, "-e", "keycode "+key+" =")
		}
		err := xTypeLent(ctx, letters[:now], lent, lend, odd)
		if _, left := tell(context.WithoutCancel(ctx), "xmodmap", back...); err == nil && len(back) > 0 {
			err = left
		}
		if err != nil {
			return err
		}
		letters = letters[now:]
	}
	return nil
}

func xTypeLent(ctx context.Context, letters []rune, lent map[rune]string, lend []string, odd func(rune) bool) error {
	if len(lend) > 0 {
		if _, err := tell(ctx, "xmodmap", lend...); err != nil {
			return err
		}
	}
	time.Sleep(300 * time.Millisecond) // the app takes up the new keys
	for len(letters) > 0 {
		end := slices.IndexFunc(letters, odd)
		args := []string{"type", "--delay", "12", "--"}
		if end == 0 {
			args = []string{"key", "--delay", "12"}
			for end < len(letters) && lent[letters[end]] != "" {
				args = append(args, lent[letters[end]])
				end++
			}
		} else {
			if end < 0 {
				end = len(letters)
			}
			args = append(args, string(letters[:end]))
		}
		if _, err := xdo(ctx, args...); err != nil {
			return err
		}
		letters = letters[end:]
	}
	time.Sleep(300 * time.Millisecond) // and the last letters, before the keys go back
	return nil
}

// openApp starts an app by its name, as the desktop's own menu does.
func openApp(ctx context.Context, name string) error {
	plain := strings.ReplaceAll(strings.ToLower(name), " ", "-")
	if _, err := exec.LookPath("gtk-launch"); err == nil {
		for _, id := range []string{name, plain} {
			launch := exec.CommandContext(ctx, "gtk-launch", id)
			launch.Env = CommandEnv(os.Environ())
			if launch.Run() == nil {
				return nil
			}
		}
	}
	// Only what the desktop's menu holds: a name alone could be any program.
	program, err := exec.LookPath(plain)
	if err != nil || !inMenu(plain) {
		return fmt.Errorf("no app is called %q here", name)
	}
	cmd := exec.Command(program)
	cmd.Env = CommandEnv(os.Environ())
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// inMenu reports a program that one of the desktop's menu entries starts.
func inMenu(program string) bool {
	home, _ := os.UserHomeDir()
	for _, folder := range []string{"/usr/share/applications", "/usr/local/share/applications", filepath.Join(home, ".local/share/applications")} {
		entries, _ := filepath.Glob(filepath.Join(folder, "*.desktop"))
		for _, entry := range entries {
			text, _ := os.ReadFile(entry)
			for _, found := range menuProgram.FindAllStringSubmatch(string(text), -1) {
				if filepath.Base(found[1]) == program {
					return true
				}
			}
		}
	}
	return false
}

var menuProgram = regexp.MustCompile(`(?m)^(?:Try)?Exec="?([^\s"]+)`)

func screenPicture(ctx context.Context, file string, area screenArea) (string, error) {
	var open []string
	add := func(name string) {
		if line := "- " + name; strings.TrimSpace(name) != "" && len(open) < 30 && (len(open) == 0 || line != open[0]) {
			open = append(open, line)
		}
	}
	switch desktop() {
	case "portal":
		if err := given.picture(ctx, file); err != nil {
			return "", err
		}
		if reader, err := openReader(ctx); err == nil {
			defer reader.bus.Close()
			if front, err := reader.front(0); err == nil {
				add(front.name + ": " + reader.name(front.window))
			}
			for _, window := range reader.windows() {
				if !isShell(window.name) {
					add(window.name + ": " + reader.name(window.window))
				}
			}
		}
	case "sway":
		if _, err := tell(ctx, "grim", "-g", fmt.Sprintf("%.0f,%.0f %.0fx%.0f", area.X, area.Y, area.Width, area.Height), file); err != nil {
			return "", err
		}
		var tree swayNode
		if err := sway(ctx, "get_tree", &tree); err != nil {
			return "", err
		}
		for _, front := range []bool{true, false} {
			for _, window := range tree.windows() {
				if window.Focused == front {
					add(window.calls() + ": " + window.Name)
				}
			}
		}
	default:
		program := screenProgram(file)
		if _, err := tell(ctx, program[0], program[1:]...); err != nil {
			return "", err
		}
		if err := cutPicture(file, area); err != nil {
			return "", err
		}
		if front, err := xdo(ctx, "getactivewindow", "getwindowname"); err == nil {
			add(front)
		}
		all, _ := xdo(ctx, "search", "--onlyvisible", "--name", ".", "getwindowname", "%@")
		for _, name := range strings.Split(all, "\n") {
			add(name)
		}
	}
	return strings.Join(open, "\n"), nil
}

// cutPicture keeps one screen's part of a picture that holds them all.
func cutPicture(file string, area screenArea) error {
	in, err := os.Open(file)
	if err != nil {
		return err
	}
	full, _, err := image.Decode(in)
	_ = in.Close()
	if err != nil || full.Bounds() == area.rectangle() {
		return err
	}
	return savePart(full, area.rectangle(), file)
}
